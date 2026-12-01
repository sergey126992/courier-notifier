package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/events"
	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/internal/worker"
)

// Имена потоков в аргументах подкоманды.
const (
	streamAll      = "all"
	streamOrders   = "orders"
	streamContacts = "contacts"
)

// runConsume запускает процесс обработки событий.
//
// Каждый поток обслуживается своим потребителем: проверка конверта, эффект
// в транзакции с ключами Inbox и дедупликации, подтверждение после фиксации.
// Остановка по сигналу дожидается начатых сообщений.
func runConsume(args []string, _ io.Writer, stderr io.Writer) int {
	flags := flag.NewFlagSet("consume", flag.ContinueOnError)
	flags.SetOutput(stderr)
	streamName := flags.String("stream", streamAll, "поток: all, orders или contacts")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	streams, err := selectStreams(cfg.Broker, *streamName)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	logger := newLogger(stderr, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, correlationID := observability.EnsureCorrelation(ctx)
	logger.InfoContext(ctx, "Потребитель запускается.",
		slog.String(observability.FieldCorrelationID, correlationID))
	logMode(ctx, logger, cfg, "consume")

	pool, poolErr := postgres.NewPool(ctx, cfg.DatabaseDSN, cfg.Database)
	if poolErr != nil {
		logger.ErrorContext(ctx, "База данных недоступна.",
			slog.String(observability.FieldErrorCode, "database"))
		return exitUnavailable
	}
	defer pool.Close()

	validator, validatorErr := newContractValidator(cfg)
	if validatorErr != nil {
		logger.ErrorContext(ctx, "Схемы событий не загружены.",
			slog.String(observability.FieldErrorCode, "contracts"))
		return exitUnavailable
	}

	supervisor := newBrokerSupervisor(cfg, logger)
	retry := amqp.NewRepublisher(cfg.Broker, supervisor)

	clockSource := clock.New()
	inbox := postgres.NewInboxRepository()
	repository := postgres.NewNotificationRepository(pool)
	dedup := postgres.NewDedupRepository()
	contacts := postgres.NewContactRepository()
	bindings := postgres.NewChannelBindingRepository()
	tokens := postgres.NewDeviceTokenRepository()
	rules, rulesErr := cfg.Preferences.DispatchRules()
	if rulesErr != nil {
		fmt.Fprintln(stderr, rulesErr)
		return exitUsage
	}
	resolver := newPreferencesResolver(cfg, contacts, bindings, tokens)

	// Побочные эффекты строки, которой некуда отправлять: очередь отказов
	// и обратное событие пишутся в той же транзакции, что и журнал.
	hooks := []sending.FinalizeHook{
		dlq.NewWriter(postgres.NewDlqRepository()).Record,
		outbox.NewRecorder(postgres.NewOutboxRepository(), logger, outboxRecorderOptions(cfg)...).Record,
	}

	var group sync.WaitGroup

	failures := make(chan error, len(streams))

	for _, stream := range streams {
		queue := cfg.Broker.QueueName(stream.Name, stream.Group)

		processor := newProcessor(stream, cfg, processorDeps{
			transactions:  pool,
			notifications: repository,
			inbox:         inbox,
			dedup:         dedup,
			contacts:      contacts,
			clock:         clockSource,
			resolver:      resolver,
			rules:         rules,
			hooks:         hooks,
		})

		handler := events.NewConsumer(events.ConsumerOptions{
			Reader:       validator,
			Processor:    processor,
			Inbox:        inbox,
			Transactions: pool,
			Clock:        clockSource,
			Logger:       logger,
			ConsumerName: stream.Group,
			Stream:       stream.Name,
		})

		consumer := worker.NewConsumer(
			amqp.NewOpener(cfg.Broker, supervisor, queue, logger),
			logger,
			worker.Options{
				ShutdownTimeout: cfg.ShutdownTimeout,
				MaxAttempts:     cfg.Broker.MaxAttempts,
				MaxInFlight:     cfg.Broker.Prefetch,
				Retry:           retry,
			},
		)

		group.Add(1)

		go func(queue string, consumer *worker.Consumer) {
			defer group.Done()

			result, runErr := consumer.Consume(ctx, handler.Handle)
			if runErr != nil {
				failures <- runErr
			}

			logger.InfoContext(context.WithoutCancel(ctx), "Итог приёма потока.",
				slog.String(observability.FieldQueue, queue),
				slog.String(observability.FieldStatus, "stopped"),
				slog.Int(observability.FieldReceived, result.Received),
				slog.Int(observability.FieldProcessed, result.Processed),
				slog.Int(observability.FieldSkipped, result.Skipped),
				slog.Int(observability.FieldInvalid, result.Invalid),
				slog.Int(observability.FieldReturned, result.Returned),
				slog.Int(observability.FieldDeadLettered, result.DeadLettered))
		}(queue, consumer)
	}

	group.Wait()
	close(failures)

	for range failures {
		logger.ErrorContext(context.WithoutCancel(ctx), "Потребитель остановлен с ошибкой.",
			slog.String(observability.FieldErrorCode, "consumer"))
		return exitUnavailable
	}

	return exitOK
}

// processorDeps — зависимости сценариев обработки событий.
type processorDeps struct {
	transactions  ports.TxBeginner
	notifications ports.NotificationRepository
	inbox         ports.InboxRepository
	dedup         ports.DedupRepository
	contacts      ports.ContactRepository
	clock         ports.Clock
	resolver      events.ChannelResolver
	rules         domain.DispatchRules
	hooks         []sending.FinalizeHook
}

// newProcessor выбирает сценарий потока по его имени из настроек.
func newProcessor(stream config.Stream, cfg *config.Config, deps processorDeps) events.Processor {
	if stream.Name == cfg.Broker.OrdersStream {
		return events.NewOrderProcessor(events.OrderOptions{
			Transactions:  deps.transactions,
			Notifications: deps.notifications,
			Inbox:         deps.inbox,
			Dedup:         deps.dedup,
			Policy:        domain.DefaultPolicy(),
			Enabled:       cfg.EnabledChannelSet(),
			Clock:         deps.clock,
			ConsumerName:  stream.Group,
			Stream:        stream.Name,
			Resolver:      deps.resolver,
			Rules:         deps.rules,
			Hooks:         deps.hooks,
		})
	}

	return events.NewContactProcessor(events.ContactOptions{
		Transactions: deps.transactions,
		Contacts:     deps.contacts,
		Inbox:        deps.inbox,
		Clock:        deps.clock,
		ConsumerName: stream.Group,
		Stream:       stream.Name,
	})
}

// selectStreams выбирает потоки по аргументу подкоманды.
func selectStreams(broker config.BrokerConfig, name string) ([]config.Stream, error) {
	streams := broker.Streams()

	switch strings.ToLower(strings.TrimSpace(name)) {
	case streamAll, "":
		return streams, nil
	case streamOrders:
		return streams[:1], nil
	case streamContacts:
		return streams[1:], nil
	default:
		return nil, fmt.Errorf("неизвестный поток; ожидается %s, %s или %s", streamAll, streamOrders, streamContacts)
	}
}
