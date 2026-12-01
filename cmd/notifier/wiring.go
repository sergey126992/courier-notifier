package main

import (
	"context"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/maintenance"
	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/app/preferences"
	"github.com/sergey126992/courier-notifier/internal/app/scheduler"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
	"github.com/sergey126992/courier-notifier/internal/infra/fcm"
	"github.com/sergey126992/courier-notifier/internal/infra/mail"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/infra/push"
	"github.com/sergey126992/courier-notifier/internal/infra/telegram"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
	"github.com/sergey126992/courier-notifier/internal/ports"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
	"github.com/sergey126992/courier-notifier/templates"
)

// newLogger собирает структурный журнал процесса в переданный поток.
func newLogger(w io.Writer, cfg *config.Config) *slog.Logger {
	return observability.NewLogger(w, cfg.LogLevel.SlogLevel())
}

// newHealthChecker описывает проверки состояния сервиса.
//
// Пороговые проверки подключаются вместе с Outbox и потребителем брокера,
// поэтому здесь передаются только настройки порогов.
func newHealthChecker(cfg *config.Config, thresholds health.Thresholds, version string) *health.Checker {
	return health.NewChecker(
		[]health.Check{
			contracts.NewCheck(cfg.ContractsDir),
			postgres.NewCheck(cfg.DatabaseDSN),
			amqp.NewCheck(cfg.BrokerURL),
		},
		health.Options{
			Timeout:            cfg.Health.CheckTimeout,
			CacheTTL:           cfg.Health.CacheTTL,
			OutboxAgeThreshold: cfg.Health.OutboxAgeThreshold,
			PendingThreshold:   cfg.Health.PendingThreshold,
			Thresholds:         thresholds,
			Mode: health.Mode{
				SenderEnabled:        cfg.Mode.SenderEnabled,
				PublishReverseEvents: cfg.Mode.PublishReverseEvents,
			},
			Version: version,
		},
	)
}

// newReadyChecker описывает готовность принимать трафик.
//
// Готовность строже живости: схема должна быть применена, а топология
// объявлена. Сбой готовности не роняет процесс: внешний мониторинг просто
// не направляет трафик.
func newReadyChecker(cfg *config.Config, pool *postgres.Pool, version string) *health.Checker {
	return health.NewChecker(
		[]health.Check{
			postgres.NewCheck(cfg.DatabaseDSN),
			postgres.NewMigrationsCheck(pool),
			amqp.NewCheck(cfg.BrokerURL),
			amqp.NewTopologyCheck(amqp.NewTopology(cfg.Broker), amqp.BuildTopology(cfg.Broker)),
		},
		health.Options{
			Timeout:  cfg.Health.CheckTimeout,
			CacheTTL: cfg.Health.CacheTTL,
			Mode: health.Mode{
				SenderEnabled:        cfg.Mode.SenderEnabled,
				PublishReverseEvents: cfg.Mode.PublishReverseEvents,
			},
			Version: version,
		},
	)
}

// newMetrics собирает реестр показателей процесса.
func newMetrics(cfg *config.Config) *metrics.Registry {
	return metrics.New(metrics.Options{SendBuckets: cfg.Metrics.SendBuckets})
}

// newSnapshotter собирает задачу снимка тяжёлых показателей.
func newSnapshotter(cfg *config.Config, pool *postgres.Pool, registry *metrics.Registry, supervisor *amqp.Supervisor, logger *slog.Logger) *metrics.Snapshotter {
	sources := &postgres.MetricsSources{
		Database: postgres.NewMetricsRepository(pool, clock.New()),
		Broker:   amqp.NewProbe(supervisor, cfg.Broker),
	}

	return metrics.NewSnapshotter(metrics.SnapshotOptions{
		Sources:  sources,
		Registry: registry,
		TTL:      cfg.Metrics.SnapshotTTL,
		Logger:   logger,
	})
}

// newBrokerSupervisor создаёт одно соединение процесса с брокером.
func newBrokerSupervisor(cfg *config.Config, logger *slog.Logger) *amqp.Supervisor {
	return amqp.NewSupervisor(cfg.Broker, logger)
}

// newContractValidator компилирует общие схемы событий из каталога настроек.
func newContractValidator(cfg *config.Config) (*contracts.Validator, error) {
	return contracts.NewValidator(cfg.ContractsDir)
}

// newPublisher собирает публикатор событий с проверкой конверта по общей схеме.
func newPublisher(cfg *config.Config, supervisor *amqp.Supervisor, validator *contracts.Validator, logger *slog.Logger) *amqp.Publisher {
	return amqp.NewPublisher(cfg.Broker, supervisor, validator, logger)
}

// routerMode выбирает режим Gin по окружению.
func routerMode(cfg *config.Config) string {
	if cfg.IsDevelopment() {
		return gin.DebugMode
	}
	return gin.ReleaseMode
}

// globalRand — источник разброса повторов; безопасен при одновременных вызовах.
type globalRand struct{}

// Float64 возвращает значение в диапазоне [0, 1).
func (globalRand) Float64() float64 { return rand.Float64() } //nolint:gosec // разброс паузы повтора не требует криптостойкости

// newSendStack собирает сценарий отправки и поллер.
func newSendStack(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger, registry *metrics.Registry) (*sending.Poller, *sending.Scenario, error) {
	scenario, err := newScenarioForSend(cfg, pool, logger, registry)
	if err != nil {
		return nil, nil, err
	}

	notifications := postgres.NewNotificationRepository(pool)
	poller := sending.NewPoller(scenario, notifications, logger, cfg.Sender.BatchSize, cfg.Sender.Interval)

	return poller, scenario, nil
}

// newScenarioForSend собирает сценарий отправки с побочными эффектами.
//
// Очередь необработанных и обратное событие пишутся в той же транзакции,
// что смена статуса уведомления.
func newScenarioForSend(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger, registry *metrics.Registry) (*sending.Scenario, error) {
	notifications := postgres.NewNotificationRepository(pool)
	clockSource := clock.New()

	backoff, err := domain.NewBackoff(cfg.Sender.Backoff, cfg.Sender.MaxAttempts, cfg.Sender.JitterRatio, globalRand{})
	if err != nil {
		return nil, err
	}

	contacts := postgres.NewContactRepository()
	bindings := postgres.NewChannelBindingRepository()
	tokens := postgres.NewDeviceTokenRepository()
	entries := postgres.NewDlqRepository()
	events := postgres.NewOutboxRepository()

	scenario := sending.NewScenario(sending.Options{
		Queries:       pool,
		Transactions:  pool,
		Notifications: notifications,
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelEmail:    mail.NewSender(cfg.SMTP, contacts, pool),
			domain.ChannelPush:     newPushChannel(cfg, pool, clockSource, logger),
			domain.ChannelTelegram: newTelegramChannel(cfg, pool, logger),
		},
		Texts:        sending.NewTexts(templates.FS, cfg.TrackingURL),
		Backoff:      backoff,
		Clock:        clockSource,
		Logger:       logger,
		MessageLimit: cfg.Sender.AttemptMessageLimit,
		Hooks: []sending.FinalizeHook{
			// Очередь необработанных ведётся всегда: теневой режим тоже её наполняет.
			dlq.NewWriter(entries).Record,
			outbox.NewRecorder(events, logger, outboxRecorderOptions(cfg)...).Record,
		},
		// Замещение: детерминированный отказ канала создаёт строку
		// следующего канала в той же транзакции, что и отказ.
		Fallback: sending.FallbackOptions{
			DepthLimit: cfg.Preferences.MaxFallbackDepth,
			Codes:      cfg.Preferences.FallbackErrorCodes,
			Planner:    newPreferencesResolver(cfg, contacts, bindings, tokens),
			Dedup:      postgres.NewDedupRepository(),
		},
		Metrics: sendMetrics(registry),
		// Теневой режим: каналы не вызываются, журнал зеркалит ожидаемый итог.
		Shadow: cfg.Mode.Shadow(),
	})

	return scenario, nil
}

// newPreferencesResolver собирает подбор каналов и выбор следующего
// канала цепочки замещения.
//
// Порядок каналов и предел глубины — операционные настройки окружения;
// получатель выбирает состав каналов, но не приоритет.
func newPreferencesResolver(cfg *config.Config, contacts ports.ContactRepository, bindings ports.ChannelBindingRepository, tokens ports.DeviceTokenRepository) *preferences.Resolver {
	enabled := cfg.EnabledChannelSet()

	return &preferences.Resolver{
		Preferences: postgres.NewPreferenceRepository(cfg.Preferences.DefaultQuietTimezone),
		Policy:      domain.DefaultPolicy(),
		Enabled:     enabled,
		Availability: preferences.Availability{
			Contacts: contacts,
			Bindings: bindings,
			Tokens:   tokens,
			Enabled:  enabled,
		},
		Priority: cfg.Preferences.ChannelPriority,
	}
}

// newPushChannel собирает канал push с провайдером из конфигурации.
//
// Фейковый провайдер не ходит в сеть и пишет журнал push; реальный работает
// по активным токенам устройств через FCM HTTP v1.
func newPushChannel(cfg *config.Config, pool *postgres.Pool, clockSource ports.Clock, logger *slog.Logger) ports.ChannelSender {
	var provider ports.PushProvider

	if cfg.Push.Provider == config.PushProviderFCM {
		provider = fcm.NewProvider(fcm.ProviderOptions{
			ProjectID:  cfg.Push.ProjectID,
			HTTP:       &http.Client{Timeout: cfg.Push.Timeout},
			Tokens:     fcm.NewServiceAccountSource(cfg.Push.CredentialsPath, cfg.Push.Timeout),
			Retries:    cfg.Push.Retries,
			RetrySleep: cfg.Push.RetrySleep,
			Clock:      clockSource,
			Logger:     logger,
		})
	} else {
		provider = push.NewFakeProvider(push.FakeOptions{
			Transactions:   pool,
			Messages:       postgres.NewPushRepository(),
			Clock:          clockSource,
			FailRecipients: cfg.Push.FakeFailRecipients,
		})
	}

	return push.NewChannel(push.ChannelOptions{
		Tokens:   postgres.NewDeviceTokenRepository(),
		Queries:  pool,
		Provider: provider,
		Clock:    clockSource,
		Logger:   logger,
	})
}

// newTelegramChannel собирает канал Telegram с реальным или фейковым ботом.
func newTelegramChannel(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger) ports.ChannelSender {
	return telegram.NewSender(telegram.ChannelOptions{
		Bot:               newTelegramBot(cfg),
		Bindings:          postgres.NewChannelBindingRepository(),
		Queries:           pool,
		Clock:             clock.New(),
		Logger:            logger,
		MessageLimit:      cfg.Telegram.MessageLimit,
		DefaultRetryAfter: cfg.Telegram.RetryAfter,
	})
}

// newTelegramBot выбирает клиент Bot API по конфигурации.
func newTelegramBot(cfg *config.Config) ports.TelegramBot {
	if cfg.Telegram.Client == config.TelegramClientFake {
		return telegram.NewFake(ports.BotInfo{Username: cfg.Telegram.BotUsername})
	}

	return telegram.NewHTTPBot(telegram.HTTPOptions{
		Token:   cfg.Telegram.BotToken,
		APIURL:  cfg.Telegram.APIURL,
		Timeout: cfg.Telegram.Timeout,
		Retries: cfg.Telegram.Retries,
	})
}

// newPreferencesService собирает сценарий настроек получателя для API.
func newPreferencesService(cfg *config.Config, pool *postgres.Pool) (*preferences.Service, error) {
	rules, err := cfg.Preferences.Rules()
	if err != nil {
		return nil, err
	}

	return &preferences.Service{
		Transactions:  pool,
		Queries:       pool,
		Preferences:   postgres.NewPreferenceRepository(cfg.Preferences.DefaultQuietTimezone),
		Policy:        domain.DefaultPolicy(),
		Rules:         rules,
		Enabled:       cfg.EnabledChannelSet(),
		DefaultLocale: domain.DefaultLocale(),
	}, nil
}

// newLinkService собирает сценарий привязки Telegram.
func newLinkService(cfg *config.Config, pool *postgres.Pool) *channels.LinkService {
	return channels.NewLinkService(channels.LinkOptions{
		Transactions: pool,
		Queries:      pool,
		Tokens:       postgres.NewTelegramLinkRepository(),
		Bindings:     postgres.NewChannelBindingRepository(),
		Clock:        clock.New(),
		Enabled:      cfg.TelegramEnabled(),
		BotUsername:  cfg.Telegram.BotUsername,
		TokenTTL:     cfg.Telegram.LinkTokenTTL,
	})
}

// newDeviceService собирает сценарий токенов устройств.
func newDeviceService(cfg *config.Config, pool *postgres.Pool) *channels.DeviceService {
	return channels.NewDeviceService(channels.DeviceOptions{
		Transactions: pool,
		Tokens:       postgres.NewDeviceTokenRepository(),
		Clock:        clock.New(),
	})
}

// newWebhookIfEnabled возвращает обработчик вебхука только в режиме вебхука.
//
// В режиме опроса маршрута вебхука нет: апдейты приходят long polling.
func newWebhookIfEnabled(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger) transport.WebhookHandler {
	if cfg.Telegram.UpdatesMode != config.TelegramUpdatesWebhook {
		return nil
	}

	webhook := newTelegramWebhook(cfg, pool, logger)
	if webhook == nil {
		return nil
	}

	return webhookAdapter{inner: webhook}
}

// webhookAdapter переводит итог обработчика апдейтов в итог транспорта:
// транспорт не зависит от инфраструктуры Telegram.
type webhookAdapter struct {
	inner *telegram.Webhook
}

// Serve принимает апдейт и сообщает, совпал ли секрет заголовка.
func (a webhookAdapter) Serve(ctx context.Context, secretHeader string, body []byte) transport.WebhookOutcome {
	result := a.inner.Serve(ctx, secretHeader, body)
	return transport.WebhookOutcome{Forbidden: result.Status == telegram.WebhookForbidden}
}

// newTelegramWebhook собирает обработчик вебхука бота для HTTP-маршрута.
func newTelegramWebhook(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger) *telegram.Webhook {
	bot := newTelegramBot(cfg)

	return telegram.NewWebhook(telegram.WebhookOptions{
		Handler: telegram.NewUpdateHandler(telegram.UpdateOptions{
			Links:  newLinkService(cfg, pool),
			Bot:    bot,
			Logger: logger,
		}),
		Secret: cfg.Telegram.WebhookSecret,
		Logger: logger,
	})
}

// newPurger собирает очистку по срокам хранения.
func newPurger(cfg *config.Config, pool *postgres.Pool) *maintenance.Purger {
	retention := maintenance.Retention{
		DLQ:           cfg.Retention.DLQ,
		Inbox:         cfg.Retention.Inbox,
		Notifications: cfg.Retention.Notifications,
		Push:          cfg.Retention.Push,
		Dedup:         cfg.Retention.Dedup,
	}

	return maintenance.NewPurger(pool, postgres.NewMaintenanceRepository(), clock.New(), retention)
}

// newOutboxPublisher собирает публикатор обратных событий.
func newOutboxPublisher(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger) (*outbox.Publisher, error) {
	backoff, err := domain.NewBackoff(cfg.Outbox.Backoff, cfg.Outbox.MaxAttempts, 0, nil)
	if err != nil {
		return nil, err
	}

	validator, err := newContractValidator(cfg)
	if err != nil {
		return nil, err
	}

	supervisor := amqp.NewSupervisor(cfg.Broker, logger)

	return outbox.NewPublisher(outbox.PublisherOptions{
		Queries:        pool,
		Transactions:   pool,
		Events:         postgres.NewOutboxRepository(),
		Sender:         amqp.NewPublisher(cfg.Broker, supervisor, validator, logger),
		Validator:      validator,
		Backoff:        backoff,
		Clock:          clock.New(),
		Logger:         logger,
		Interval:       cfg.Outbox.Interval,
		BatchSize:      cfg.Outbox.BatchSize,
		MaxAttempts:    cfg.Outbox.MaxAttempts,
		Lease:          cfg.Outbox.Lease,
		PublishTimeout: cfg.Broker.PublishTimeout,
		// Теневой режим не публикует обратные события.
		Disabled: !cfg.Mode.PublishReverseEvents,
	}), nil
}

// newDLQService собирает сценарий повтора записи очереди.
func newDLQService(cfg *config.Config, pool *postgres.Pool, logger *slog.Logger) (*dlq.Service, error) {
	backoff, err := domain.NewBackoff(cfg.Sender.Backoff, cfg.Sender.MaxAttempts, cfg.Sender.JitterRatio, globalRand{})
	if err != nil {
		return nil, err
	}

	return dlq.NewService(dlq.Options{
		Transactions:  pool,
		Entries:       postgres.NewDlqRepository(),
		Notifications: postgres.NewNotificationRepository(pool),
		Backoff:       backoff,
		Clock:         clock.New(),
	}), nil
}

// sendMetrics возвращает приёмник показателей отправки.
//
// nil-реестр допустим: команды, которым показатели не нужны, работают без учёта.
func sendMetrics(registry *metrics.Registry) sending.Metrics {
	if registry == nil {
		return nil
	}

	return registry
}

// newSchedulerTasks собирает задачи расписания из настроек.
//
// Каждая задача — уже существующий проход процесса: расписание только решает,
// когда его запускать.
func newSchedulerTasks(cfg *config.Config, poller *sending.Poller, publisher *outbox.Publisher, purger *maintenance.Purger, snapshotter *metrics.Snapshotter) []scheduler.Task {
	tasks := make([]scheduler.Task, 0, 4)

	if poller != nil {
		tasks = append(tasks, scheduler.Task{
			Name:      "send",
			Interval:  cfg.Scheduler.SendInterval,
			Immediate: true,
			Run: func(ctx context.Context) error {
				_, err := poller.RunOnce(ctx)
				return err
			},
		})
	}

	if publisher != nil {
		tasks = append(tasks, scheduler.Task{
			Name:      "outbox",
			Interval:  cfg.Scheduler.OutboxInterval,
			Immediate: true,
			Run: func(ctx context.Context) error {
				_, err := publisher.RunOnce(ctx)
				return err
			},
		})
	}

	if purger != nil {
		tasks = append(tasks, scheduler.Task{
			Name:     "purge",
			Interval: cfg.Scheduler.PurgeInterval,
			Run: func(ctx context.Context) error {
				_, err := purger.Purge(ctx)
				return err
			},
		})
	}

	if snapshotter != nil {
		tasks = append(tasks, scheduler.Task{
			Name:      "metrics-snapshot",
			Interval:  cfg.Scheduler.SnapshotInterval,
			Immediate: true,
			Run:       snapshotter.Refresh,
		})
	}

	return tasks
}

// outboxRecorderOptions собирает настройки писателя обратных событий.
//
// При выключенной публикации писатель ничего не записывает: статус отправляет
// только активный сервис.
func outboxRecorderOptions(cfg *config.Config) []outbox.RecorderOption {
	if cfg.Mode.PublishReverseEvents {
		return nil
	}

	return []outbox.RecorderOption{outbox.WithoutPublishing()}
}

// logMode выводит активный режим при старте процесса.
//
// В журнал попадают только флаги: ни адресов, ни секретов.
func logMode(ctx context.Context, logger *slog.Logger, cfg *config.Config, process string) {
	logger.InfoContext(ctx, "Активный режим сервиса.",
		slog.String(observability.FieldRoute, process),
		slog.String(observability.FieldVersion, buildVersion),
		slog.Bool(observability.FieldSenderEnabled, cfg.Mode.SenderEnabled),
		slog.Bool(observability.FieldPublishReverseEvents, cfg.Mode.PublishReverseEvents))
}
