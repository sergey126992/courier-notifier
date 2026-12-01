package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Коды причин неудачной публикации.
const (
	// CodePublishFailed — брокер не принял событие.
	CodePublishFailed = "NOTIFICATION_OUTBOX_PUBLISH_FAILED"
	// CodeContractInvalid — исходящее событие не соответствует схеме.
	CodeContractInvalid = "NOTIFICATION_OUTBOX_CONTRACT_INVALID"
	// CodeContractUnknown — тип или версия исходящего события неизвестны.
	CodeContractUnknown = "NOTIFICATION_OUTBOX_CONTRACT_UNKNOWN"
)

// Summary — сводка прохода публикатора.
type Summary struct {
	// Claimed — событий взято в работу.
	Claimed int
	// Published — опубликовано с подтверждением брокера.
	Published int
	// Failed — публикация не удалась или событие непубликуемо.
	Failed int
}

// PublisherOptions — зависимости публикатора обратных событий.
type PublisherOptions struct {
	Queries      ports.Querier
	Transactions ports.TxBeginner
	Events       ports.OutboxRepository
	Sender       ports.EventPublisher
	Validator    ports.EnvelopeValidator
	Backoff      domain.Backoff
	Clock        ports.Clock
	Logger       *slog.Logger
	Interval     time.Duration
	BatchSize    int
	MaxAttempts  int
	Lease        time.Duration
	// PublishTimeout ограничивает ожидание подтверждения брокера.
	PublishTimeout time.Duration
	// Disabled запрещает публикацию: теневой режим не публикует обратные события.
	Disabled bool
}

// Publisher публикует накопленные обратные события.
//
// Строки берутся пачкой под блокировкой и арендуются на время прохода:
// сеть вызывается вне транзакции, отметка публикации ставится только после
// подтверждения брокера.
type Publisher struct {
	queries        ports.Querier
	transactions   ports.TxBeginner
	events         ports.OutboxRepository
	sender         ports.EventPublisher
	validator      ports.EnvelopeValidator
	backoff        domain.Backoff
	clock          ports.Clock
	logger         *slog.Logger
	batchSize      int
	maxAttempts    int
	lease          time.Duration
	interval       time.Duration
	publishTimeout time.Duration
	disabled       bool
}

// NewPublisher создаёт публикатор обратных событий.
func NewPublisher(options PublisherOptions) *Publisher {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	batchSize := options.BatchSize
	if batchSize < 1 {
		batchSize = 50
	}
	maxAttempts := options.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 5
	}
	lease := options.Lease
	if lease <= 0 {
		lease = time.Minute
	}
	interval := options.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	publishTimeout := options.PublishTimeout
	if publishTimeout <= 0 {
		publishTimeout = 10 * time.Second
	}

	return &Publisher{
		disabled:       options.Disabled,
		queries:        options.Queries,
		transactions:   options.Transactions,
		events:         options.Events,
		sender:         options.Sender,
		validator:      options.Validator,
		backoff:        options.Backoff,
		clock:          options.Clock,
		logger:         logger,
		batchSize:      batchSize,
		maxAttempts:    maxAttempts,
		lease:          lease,
		interval:       interval,
		publishTimeout: publishTimeout,
	}
}

// Run выполняет проходы до отмены контекста.
func (p *Publisher) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}

		if _, err := p.RunOnce(ctx); err != nil && ctx.Err() == nil {
			p.logger.WarnContext(ctx, "Проход публикации Outbox не выполнен.",
				slog.String(observability.FieldErrorCode, "outbox-pass"))
		}

		timer.Reset(p.interval)
	}
}

// RunOnce публикует одну пачку событий.
//
// Сбой одной строки не прерывает проход: каждая строка учитывается отдельно.
func (p *Publisher) RunOnce(ctx context.Context) (Summary, error) {
	if p.disabled {
		// Теневой режим: публикация запрещена, строки остаются нетронутыми.
		return Summary{}, nil
	}

	now := p.clock.Now()

	claimed, err := p.claim(ctx, now.Add(p.lease))
	if err != nil {
		return Summary{}, err
	}

	summary := Summary{Claimed: len(claimed)}

	for _, record := range claimed {
		if publishErr := p.publishOne(ctx, record); publishErr != nil {
			summary.Failed++
			continue
		}
		summary.Published++
	}

	return summary, nil
}

// claim арендует пачку строк на время прохода.
func (p *Publisher) claim(ctx context.Context, leaseUntil time.Time) ([]ports.OutboxRecord, error) {
	var claimed []ports.OutboxRecord

	err := app.WithinTransaction(ctx, p.transactions, func(ctx context.Context, tx ports.Tx) error {
		records, claimErr := p.events.ClaimPending(ctx, tx, p.batchSize, leaseUntil, p.maxAttempts)
		if claimErr != nil {
			return claimErr
		}
		claimed = records
		return nil
	})
	if err != nil {
		return nil, err
	}

	return claimed, nil
}

// publishOne проверяет конверт и публикует событие.
func (p *Publisher) publishOne(ctx context.Context, record ports.OutboxRecord) error {
	body, err := envelope(record)
	if err != nil {
		p.markUnprocessable(ctx, record, CodeContractInvalid)
		return err
	}

	if err := p.validator.Validate(ctx, record.EventType, record.SchemaVersion, body); err != nil {
		code := CodeContractInvalid
		if errors.Is(err, ports.ErrContractUnknown) {
			code = CodeContractUnknown
		}
		p.markUnprocessable(ctx, record, code)
		return err
	}

	event := ports.Event{
		MessageID:     record.MessageID,
		EventType:     record.EventType,
		SchemaVersion: record.SchemaVersion,
		CorrelationID: correlationValue(record.CorrelationID),
		OccurredAt:    record.CreatedAt,
		Body:          body,
	}

	publishCtx, cancel := context.WithTimeout(ctx, p.publishTimeout)
	publishErr := p.sender.Publish(publishCtx, event)
	cancel()

	if publishErr != nil {
		code := CodePublishFailed
		switch {
		case errors.Is(publishErr, ports.ErrContractUnknown):
			code = CodeContractUnknown
		case errors.Is(publishErr, ports.ErrContractInvalid):
			code = CodeContractInvalid
		}
		if code == CodePublishFailed {
			p.markFailed(ctx, record)
		} else {
			p.markUnprocessable(ctx, record, code)
		}
		return publishErr
	}

	if err := p.events.MarkPublished(ctx, p.queries, record.MessageID, p.clock.Now()); err != nil {
		return err
	}

	p.logger.InfoContext(ctx, "Обратное событие опубликовано.",
		slog.String(observability.FieldEventID, record.MessageID),
		slog.String(observability.FieldCorrelationID, correlationValue(record.CorrelationID)),
		slog.Int(observability.FieldAttempt, record.Attempts))

	return nil
}

// markFailed учитывает неудачную публикацию и переносит готовность по паузам.
func (p *Publisher) markFailed(ctx context.Context, record ports.OutboxRecord) {
	attempts := record.Attempts + 1
	availableAt := p.clock.Now().Add(backoffDelay(p.backoff, attempts))

	if _, err := p.events.MarkFailed(ctx, p.queries, record.MessageID, CodePublishFailed, availableAt); err != nil {
		p.logger.WarnContext(ctx, "Неудачная публикация не отмечена.",
			slog.String(observability.FieldEventID, record.MessageID),
			slog.String(observability.FieldErrorCode, "outbox-mark"))
		return
	}

	p.logger.WarnContext(ctx, "Обратное событие не опубликовано; строка остаётся в очереди.",
		slog.String(observability.FieldEventID, record.MessageID),
		slog.String(observability.FieldCorrelationID, correlationValue(record.CorrelationID)),
		slog.Int(observability.FieldAttempt, attempts),
		slog.String(observability.FieldErrorCode, CodePublishFailed))
}

// markUnprocessable помечает событие непубликуемым без серии повторов.
func (p *Publisher) markUnprocessable(ctx context.Context, record ports.OutboxRecord, code string) {
	if err := p.events.MarkUnprocessable(ctx, p.queries, record.MessageID, code, p.maxAttempts); err != nil {
		p.logger.WarnContext(ctx, "Непубликуемое событие не отмечено.",
			slog.String(observability.FieldEventID, record.MessageID),
			slog.String(observability.FieldErrorCode, "outbox-mark"))
		return
	}

	p.logger.ErrorContext(ctx, "Обратное событие не прошло проверку контракта.",
		slog.String(observability.FieldEventID, record.MessageID),
		slog.String(observability.FieldCorrelationID, correlationValue(record.CorrelationID)),
		slog.String(observability.FieldErrorCode, code))
}

// envelope собирает конверт обратного события по форме схемы.
func envelope(record ports.OutboxRecord) ([]byte, error) {
	document := map[string]any{
		"message_id":     record.MessageID,
		"event_type":     record.EventType,
		"schema_version": record.SchemaVersion,
		"occurred_at":    record.CreatedAt.UTC().Format(time.RFC3339),
		"aggregate_type": record.AggregateType,
		"aggregate_id":   record.AggregateID,
		"payload":        json.RawMessage(record.Payload),
	}
	if correlation := correlationValue(record.CorrelationID); correlation != "" {
		document["correlation_id"] = correlation
	}

	return json.Marshal(document)
}

// correlationValue разыменовывает сквозной идентификатор.
func correlationValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// backoffDelay выбирает паузу перед попыткой с номером attempts.
func backoffDelay(backoff domain.Backoff, attempts int) time.Duration {
	return backoff.DelayFor(attempts)
}
