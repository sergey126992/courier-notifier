package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/sergey126992/courier-notifier/internal/app/emit"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// runEmit публикует событие в общий обмен без записи в базу сервиса.
//
// Утилита нужна проверкам, демонстрации и нагрузочным прогонам: конверт
// собирается по общей схеме и публикуется существующим публикатором.
func runEmit(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("emit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	eventType := flags.String("event", "order.delivered", "тип события")
	orderID := flags.Int64("order-id", 0, "номер заказа")
	senderID := flags.Int64("sender-id", 0, "идентификатор отправителя")
	courierID := flags.Int64("courier-id", 0, "идентификатор курьера")
	userID := flags.Int64("user-id", 0, "идентификатор пользователя события контактов")
	email := flags.String("email", "", "адрес события контактов; в журнал не пишется")
	trackingCode := flags.String("tracking-code", "", "код отслеживания; по умолчанию из номера заказа")
	locale := flags.String("locale", "", "язык события")
	eventID := flags.String("event-id", "", "идентификатор события; по умолчанию создаётся")
	correlationID := flags.String("correlation-id", "", "сквозной идентификатор; по умолчанию создаётся")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	if *orderID < 0 || *senderID < 0 || *courierID < 0 || *userID < 0 {
		fmt.Fprintln(stderr, "идентификаторы должны быть положительными")
		return exitUsage
	}

	event, err := emit.Build(emit.Request{
		EventType:     *eventType,
		OrderID:       *orderID,
		SenderID:      *senderID,
		CourierID:     *courierID,
		UserID:        *userID,
		Email:         *email,
		TrackingCode:  *trackingCode,
		Locale:        *locale,
		EventID:       *eventID,
		CorrelationID: *correlationID,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	cfg, configErr := config.LoadFromEnv()
	if configErr != nil {
		fmt.Fprintln(stderr, configErr)
		return exitUsage
	}

	logger := newLogger(stderr, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, correlationIDValue := observability.EnsureCorrelation(ctx)

	validator, validatorErr := newContractValidator(cfg)
	if validatorErr != nil {
		logger.ErrorContext(ctx, "Схемы событий не загружены.",
			slog.String(observability.FieldErrorCode, "contracts"))
		return exitUnavailable
	}

	supervisor := newBrokerSupervisor(cfg, logger)
	publisher := newPublisher(cfg, supervisor, validator, logger)

	if publishErr := publisher.Publish(ctx, event); publishErr != nil {
		logger.ErrorContext(ctx, "Событие не опубликовано.",
			slog.String(observability.FieldErrorCode, "emit"),
			slog.String(observability.FieldRoutingKey, event.EventType))
		return exitUnavailable
	}

	logger.InfoContext(ctx, "Событие опубликовано.",
		slog.String(observability.FieldCorrelationID, correlationIDValue),
		slog.String(observability.FieldEventID, event.MessageID),
		slog.String(observability.FieldRoutingKey, event.EventType))

	fmt.Fprintf(stdout, "опубликовано: %s, событие %s\n", event.EventType, event.MessageID)

	return exitOK
}
