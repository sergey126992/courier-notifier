package sending

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// AttemptResult — итог попытки для побочных эффектов той же транзакции.
type AttemptResult struct {
	// Notification — строка журнала в итоговом состоянии.
	Notification domain.Notification
	// Status — итоговый статус попытки.
	Status domain.NotificationStatus
	// Attempt — номер попытки.
	Attempt int
	// Class — класс причины (пусто при успехе).
	Class domain.AttemptClass
	// Code — код причины (пусто при успехе).
	Code domain.ErrorCode
	// At — момент итога попытки.
	At time.Time
}

// FinalizeHook — побочный эффект итога попытки в той же транзакции.
//
// Точка расширения: очередь необработанных и обратное событие
// добавляются сюда, не переписывая сценарий.
type FinalizeHook func(ctx context.Context, tx ports.Tx, result AttemptResult) error

// Options — зависимости сценария отправки.
type Options struct {
	Queries       ports.Querier
	Transactions  ports.TxBeginner
	Notifications ports.NotificationRepository
	Attempts      ports.AttemptRepository
	Senders       map[domain.Channel]ports.ChannelSender
	Texts         *Texts
	Backoff       domain.Backoff
	Clock         ports.Clock
	Logger        *slog.Logger
	MessageLimit  int
	Hooks         []FinalizeHook
	// Fallback — правила замещения недоступного канала.
	Fallback FallbackOptions
	// Metrics — приёмник итогов попыток; nil отключает учёт.
	Metrics Metrics
	// Shadow — теневой режим: каналы не вызываются, журнал зеркалит ожидаемый итог.
	Shadow bool
}

// Metrics принимает итог попытки отправки для показателей.
//
// Идентификаторы в приёмник не передаются: только канал, итоговое состояние
// и длительность попытки.
type Metrics interface {
	ObserveSend(channel domain.Channel, status domain.NotificationStatus, duration time.Duration)
}

// Scenario выполняет одну попытку отправки строки журнала.
//
// Сценарий не читает расписание: он отправляет строку, если она готова,
// и возвращает итоговый статус. Решение «когда» принимает поллер.
type Scenario struct {
	queries       ports.Querier
	transactions  ports.TxBeginner
	notifications ports.NotificationRepository
	attempts      ports.AttemptRepository
	senders       map[domain.Channel]ports.ChannelSender
	texts         *Texts
	backoff       domain.Backoff
	clock         ports.Clock
	logger        *slog.Logger
	messageLimit  int
	hooks         []FinalizeHook
	fallback      FallbackOptions
	metrics       Metrics
	shadow        bool
}

// NewScenario собирает сценарий отправки.
func NewScenario(options Options) *Scenario {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	limit := options.MessageLimit
	if limit < 32 {
		limit = domain.DefaultAttemptMessageLimit
	}

	return &Scenario{
		queries:       options.Queries,
		transactions:  options.Transactions,
		notifications: options.Notifications,
		attempts:      options.Attempts,
		senders:       options.Senders,
		texts:         options.Texts,
		backoff:       options.Backoff,
		clock:         options.Clock,
		logger:        logger,
		messageLimit:  limit,
		hooks:         options.Hooks,
		fallback:      options.Fallback,
		metrics:       options.Metrics,
		shadow:        options.Shadow,
	}
}

// Send выполняет одну попытку отправки строки и возвращает итоговый статус.
//
// Отправленное и окончательно неудачное дальше не отправляются. Готовая
// строка переводится в «в очереди», сеть вызывается вне транзакции,
// итог фиксируется одной транзакцией.
func (s *Scenario) Send(ctx context.Context, id domain.NotificationID) (domain.NotificationStatus, error) {
	notification, err := s.notifications.FindByID(ctx, s.queries, id)
	if err != nil {
		return "", err
	}
	if notification.Status.IsTerminal() {
		// «Отправлено» повторно не отправляется; необработанное — только вручную.
		return notification.Status, nil
	}

	now := s.clock.Now()
	if !ready(notification, now) {
		// Сценарий не отправляет раньше назначенного момента.
		return notification.Status, nil
	}

	notification, err = s.begin(ctx, notification)
	if err != nil {
		return notification.Status, err
	}

	attempt := notification.Attempts
	started := s.clock.Now()

	// Теневой режим: канал не вызывается, итог зеркалит отправку активного
	// сервиса. Обратные события в этом режиме не записываются и не публикуются.
	var sendErr error
	if !s.shadow {
		sendErr = s.deliver(ctx, notification)
	}

	status, finalizeErr := s.finalize(ctx, notification, attempt, sendErr, s.clock.Now())
	if finalizeErr != nil {
		return status, finalizeErr
	}

	duration := s.clock.Now().Sub(started)

	s.logResult(ctx, notification, status, attempt, sendErr, duration)
	if s.metrics != nil {
		s.metrics.ObserveSend(notification.Channel, status, duration)
	}

	return status, nil
}

// RetryManually возвращает окончательно неудачную строку в повтор.
//
// Второго уведомления не создаётся: меняется состояние той же строки.
// Повтор уже отправленной отклоняется, повтор строки в повторе ничего не меняет.
func (s *Scenario) RetryManually(ctx context.Context, id domain.NotificationID) (domain.Notification, error) {
	notification, err := s.notifications.FindByID(ctx, s.queries, id)
	if err != nil {
		return domain.Notification{}, err
	}

	switch notification.Status {
	case domain.NotificationStatusSent:
		return notification, domain.ErrAlreadySent
	case domain.NotificationStatusFailed:
	default:
		// Уже в работе или в повторе: повтор идемпотентен.
		return notification, nil
	}

	updated, err := notification.RetryManually(s.clock.Now())
	if err != nil {
		return notification, err
	}

	saved, err := s.notifications.Save(ctx, s.queries, updated, domain.NotificationStatusFailed)
	if err != nil {
		return notification, err
	}

	return saved, nil
}

// begin переводит созданную или ошибочную строку в «в очереди».
func (s *Scenario) begin(ctx context.Context, notification domain.Notification) (domain.Notification, error) {
	if notification.Status == domain.NotificationStatusQueued {
		// Строку уже взял поллер: номер попытки увеличен при выборке.
		return notification, nil
	}

	taken, err := notification.Take()
	if err != nil {
		return notification, err
	}

	saved, err := s.notifications.Save(ctx, s.queries, taken, notification.Status)
	if err != nil {
		if errors.Is(err, ports.ErrStateConflict) {
			// Строку забрал другой процесс: это не сбой.
			return notification, nil
		}
		return notification, err
	}

	return saved, nil
}

// deliver вызывает канал отправки вне транзакции базы.
//
// Паника канала ограничивается одной строкой и превращается в программную
// ошибку: строка получает окончательный отказ, процесс продолжает работу.
func (s *Scenario) deliver(ctx context.Context, notification domain.Notification) (err error) {
	defer func() {
		if recover() != nil {
			err = domain.WrapError(domain.ErrProgram, errors.New("сбой канала отправки"))
		}
	}()

	sender, ok := s.senders[notification.Channel]
	if !ok {
		return domain.WrapError(domain.ErrProgram, errors.New("канал без отправителя"))
	}

	text := func(locale domain.Locale) (ports.ChannelText, error) {
		return s.texts.Render(notification.Template, locale, notification.OrderID, notification.TrackingCode, notification.EventType)
	}

	message := ports.ChannelMessage{
		NotificationID: notification.ID,
		RecipientID:    notification.RecipientID,
		Role:           notification.Role,
		Channel:        notification.Channel,
		Template:       notification.Template,
		OrderID:        notification.OrderID,
		TrackingCode:   notification.TrackingCode,
		EventType:      notification.EventType,
		CorrelationID:  notification.CorrelationID,
	}

	return sender.Send(ctx, message, text)
}

// finalize фиксирует итог попытки одной транзакцией.
func (s *Scenario) finalize(ctx context.Context, notification domain.Notification, attempt int, sendErr error, now time.Time) (domain.NotificationStatus, error) {
	status := domain.NotificationStatusSent

	var (
		class   domain.AttemptClass
		code    domain.ErrorCode
		message string
		next    *time.Time
	)

	if sendErr != nil {
		var decision domain.Decision
		class, code, decision = domain.Classify(sendErr)
		message = domain.SanitizeMessageWithLimit(sendErr.Error(), s.messageLimit)

		switch decision {
		case domain.DecisionRetry:
			at, ok := s.backoff.NextAttemptAt(now, attempt, providerRetryAfter(sendErr))
			if !ok {
				status = domain.NotificationStatusFailed
			} else {
				status = domain.NotificationStatusError
				next = &at
			}
		default:
			// Бизнес, программа и контракт повтором не лечатся.
			status = domain.NotificationStatusFailed
		}
	}

	// Замещение планируется до транзакции: выбор канала читает данные
	// получателя, а сеть и чтения не должны держать транзакцию итога.
	var fallback *fallbackTarget
	if status == domain.NotificationStatusFailed {
		target, planErr := s.planFallback(ctx, notification, code)
		if planErr != nil {
			return status, planErr
		}
		fallback = target
	}

	record := ports.AttemptRecord{
		NotificationID: notification.ID,
		Status:         attemptStatus(status),
		Attempt: domain.Attempt{
			Number:  attempt,
			Class:   class,
			Code:    code,
			Message: message,
			At:      now,
		},
	}

	err := app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		updated, changeErr := transition(notification, status, code, next, now)
		if changeErr != nil {
			return changeErr
		}

		if _, saveErr := s.notifications.Save(ctx, tx, updated, domain.NotificationStatusQueued); saveErr != nil {
			return saveErr
		}
		if _, insertErr := s.attempts.Insert(ctx, tx, record); insertErr != nil {
			return insertErr
		}

		// Строка следующего канала создаётся в той же транзакции, что и отказ:
		// «отказ без следующей строки» и обратное невозможно.
		if fallback != nil {
			if fallbackErr := s.createFallback(ctx, tx, updated, fallback.channel, now); fallbackErr != nil {
				return fallbackErr
			}
		}

		result := AttemptResult{
			Notification: updated,
			Status:       status,
			Attempt:      attempt,
			Class:        class,
			Code:         code,
			At:           now,
		}
		for _, hook := range s.hooks {
			if hookErr := hook(ctx, tx, result); hookErr != nil {
				return hookErr
			}
		}
		return nil
	})
	if err != nil {
		return status, err
	}

	return status, nil
}

// transition применяет правило домена для итогового статуса.
func transition(notification domain.Notification, status domain.NotificationStatus, code domain.ErrorCode, next *time.Time, now time.Time) (domain.Notification, error) {
	switch status {
	case domain.NotificationStatusSent:
		return notification.MarkSent(now)
	case domain.NotificationStatusError:
		if next == nil {
			return notification, domain.ErrProgram
		}
		return notification.MarkError(*next)
	default:
		return notification.Fail(code)
	}
}

// ready сообщает, что строка не отложена и не ждёт паузы.
func ready(notification domain.Notification, now time.Time) bool {
	if notification.NextAttemptAt != nil && notification.NextAttemptAt.After(now) {
		return false
	}
	if notification.DeferredUntil != nil && notification.DeferredUntil.After(now) {
		return false
	}
	return true
}

// attemptStatus переводит статус уведомления в статус попытки.
func attemptStatus(status domain.NotificationStatus) ports.AttemptStatus {
	switch status {
	case domain.NotificationStatusSent:
		return ports.AttemptStatusSent
	case domain.NotificationStatusError:
		return ports.AttemptStatusError
	default:
		return ports.AttemptStatusFailed
	}
}

// providerRetryAfter читает момент «не раньше» из ошибки провайдера.
func providerRetryAfter(err error) *time.Time {
	var value interface{ RetryAfter() time.Time }
	if !errors.As(err, &value) {
		return nil
	}
	at := value.RetryAfter()
	if at.IsZero() {
		return nil
	}
	return &at
}

// logResult пишет итог попытки только разрешёнными полями.
func (s *Scenario) logResult(ctx context.Context, notification domain.Notification, status domain.NotificationStatus, attempt int, sendErr error, duration time.Duration) {
	attrs := []any{
		slog.Int64(observability.FieldNotificationID, notification.ID.Int64()),
		slog.String(observability.FieldOrderID, string(notification.OrderID)),
		slog.Int64(observability.FieldRecipientID, notification.RecipientID.Int64()),
		slog.String(observability.FieldChannel, notification.Channel.String()),
		slog.String(observability.FieldStatus, status.String()),
		slog.Int(observability.FieldAttempt, attempt),
		slog.String(observability.FieldCorrelationID, notification.CorrelationID),
		slog.Int64(observability.FieldDurationMS, duration.Milliseconds()),
	}

	if sendErr != nil {
		_, code, _ := domain.Classify(sendErr)
		attrs = append(attrs, slog.String(observability.FieldErrorCode, code.String()))
	}

	if status == domain.NotificationStatusSent {
		s.logger.InfoContext(ctx, "Попытка отправки завершена.", attrs...)
		return
	}

	s.logger.WarnContext(ctx, "Попытка отправки завершена.", attrs...)
}
