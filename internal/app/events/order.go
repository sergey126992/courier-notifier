package events

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// orderPayload — поля события заказа, которые нужны журналу.
//
// Обязательность и типы проверены схемой; здесь поля разбираются в типы домена.
type orderPayload struct {
	EventID      string `json:"event_id"`
	OrderID      int64  `json:"order_id"`
	TrackingCode string `json:"tracking_code"`
	SenderID     int64  `json:"sender_id"`
	CourierID    *int64 `json:"courier_id"`
}

// ChannelResolver подбирает каналы получателя с учётом настроек и доступности.
//
// Реализация живёт в сценарии настроек: домен и приём событий не знают,
// откуда берутся строки настроек и контакты.
type ChannelResolver interface {
	Resolve(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, eventType domain.EventType, role domain.RecipientRole, hasAssignment bool) (domain.ResolvedChannels, error)
}

// OrderOptions — зависимости сценария события заказа.
type OrderOptions struct {
	Transactions  ports.TxBeginner
	Notifications ports.NotificationRepository
	Inbox         ports.InboxRepository
	Dedup         ports.DedupRepository
	Policy        domain.Policy
	Enabled       domain.ChannelSet
	Clock         ports.Clock
	ConsumerName  string
	Stream        string
	// Resolver — подбор каналов; без него работает только матрица.
	Resolver ChannelResolver
	// Rules — критичные события и откладываемые окном каналы.
	Rules domain.DispatchRules
	// Hooks — побочные эффекты терминального отказа строки в той же транзакции.
	Hooks []sending.FinalizeHook
}

// OrderProcessor применяет событие заказа к журналу уведомлений.
type OrderProcessor struct {
	transactions  ports.TxBeginner
	notifications ports.NotificationRepository
	inbox         ports.InboxRepository
	dedup         ports.DedupRepository
	policy        domain.Policy
	enabled       domain.ChannelSet
	clock         ports.Clock
	consumerName  string
	stream        string
	resolver      ChannelResolver
	rules         domain.DispatchRules
	hooks         []sending.FinalizeHook
}

// NewOrderProcessor собирает сценарий события заказа.
func NewOrderProcessor(options OrderOptions) *OrderProcessor {
	resolver := options.Resolver
	if resolver == nil {
		// Без сценария настроек каналы берутся только из матрицы:
		// проверка доступности тогда не выполняется.
		resolver = matrixResolver{policy: options.Policy, enabled: options.Enabled}
	}

	return &OrderProcessor{
		transactions:  options.Transactions,
		notifications: options.Notifications,
		inbox:         options.Inbox,
		dedup:         options.Dedup,
		policy:        options.Policy,
		enabled:       options.Enabled,
		clock:         options.Clock,
		consumerName:  options.ConsumerName,
		stream:        options.Stream,
		resolver:      resolver,
		rules:         options.Rules,
		hooks:         options.Hooks,
	}
}

// Process выполняет эффект события заказа в одной транзакции.
func (p *OrderProcessor) Process(ctx context.Context, event ports.InboundEvent) (Result, error) {
	result := Result{Status: domain.InboxStatusProcessed}

	err := app.WithinTransaction(ctx, p.transactions, func(ctx context.Context, tx ports.Tx) error {
		now := p.clock.Now()

		registered, err := p.inbox.Register(ctx, tx, event.MessageID, p.consumerName, p.stream, now)
		if err != nil {
			return err
		}
		if !registered {
			// Сообщение уже обработано: повтор не даёт второго эффекта.
			result.Status = domain.InboxStatusSkipped
			result.ErrorCode = CodeDuplicate
			return nil
		}

		eventType, err := domain.ParseEventType(event.EventType)
		if err != nil || !isOrderEvent(eventType) {
			result.Status = domain.InboxStatusInvalid
			result.ErrorCode = CodeEventType
			return p.inbox.Mark(ctx, tx, event.MessageID, p.consumerName, result.Status, result.ErrorCode, now)
		}

		payload, err := parseOrderPayload(event.Payload)
		if err != nil {
			result.Status = domain.InboxStatusInvalid
			result.ErrorCode = CodePayload
			return p.inbox.Mark(ctx, tx, event.MessageID, p.consumerName, result.Status, result.ErrorCode, now)
		}

		created, duplicates, err := p.apply(ctx, tx, event, eventType, payload, now)
		if err != nil {
			return err
		}
		result.Created = created

		switch {
		case created > 0:
			result.Status = domain.InboxStatusProcessed
			result.ErrorCode = ""
		case duplicates:
			result.Status = domain.InboxStatusSkipped
			result.ErrorCode = CodeDuplicate
		default:
			result.Status = domain.InboxStatusSkipped
			result.ErrorCode = CodeNoRules
		}

		return p.inbox.Mark(ctx, tx, event.MessageID, p.consumerName, result.Status, result.ErrorCode, now)
	})
	if err != nil {
		return Result{}, err
	}

	return result, nil
}

// apply создаёт строки журнала по каналам получателей события.
func (p *OrderProcessor) apply(ctx context.Context, tx ports.Tx, event ports.InboundEvent, eventType domain.EventType, payload orderPayload, now time.Time) (int, bool, error) {
	orderID := domain.OrderID(strconv.FormatInt(payload.OrderID, 10))
	eventID := domain.EventID(payload.EventID)

	courierID := int64(0)
	if payload.CourierID != nil {
		courierID = *payload.CourierID
	}
	hasAssignment := courierID > 0

	// Отмена без курьера в событии: курьер берётся из последней записи
	// этого заказа с ролью courier. Нет записи — push курьеру не создаётся.
	if eventType == domain.EventTypeOrderCancelled && !hasAssignment {
		last, err := p.notifications.FindLastByOrderRole(ctx, tx, orderID, domain.RecipientRoleCourier)
		switch {
		case err == nil:
			hasAssignment = true
			courierID = last.RecipientID.Int64()
		case errors.Is(err, ports.ErrNotFound):
		default:
			return 0, false, err
		}
	}

	roles := p.policy.Recipients(eventType, hasAssignment)
	if len(roles) == 0 {
		return 0, false, nil
	}

	created := 0
	duplicates := false

	for _, role := range roles {
		recipientID := payload.SenderID
		if role == domain.RecipientRoleCourier {
			if courierID <= 0 {
				continue
			}
			recipientID = courierID
		}

		// Курьер получает уведомление только при назначении.
		assignment := hasAssignment || role == domain.RecipientRoleCourier

		resolved, err := p.resolver.Resolve(ctx, tx, domain.RecipientID(recipientID), eventType, role, assignment)
		if err != nil {
			return 0, false, err
		}

		if resolved.DisabledByUser() {
			// Получатель отключил тип события: ни строки, ни обратного события.
			continue
		}

		if resolved.Empty() {
			channel, ok := resolved.UnavailableChannel()
			if !ok {
				// Все выбранные каналы выключены в окружении: строк нет.
				continue
			}

			row, inserted, err := p.createRow(ctx, tx, event, eventType, payload, orderID, eventID, recipientID, role, channel, domain.NotificationStatusFailed, nil)
			if err != nil {
				return 0, false, err
			}
			if !inserted {
				duplicates = true
				continue
			}

			created++

			if err := p.notifyFailure(ctx, tx, row, now); err != nil {
				return 0, false, err
			}

			continue
		}

		deferredUntil := p.deferredUntil(eventType, resolved.QuietHours(), now)

		for _, channel := range resolved.Channels() {
			var deferred *time.Time
			if p.rules.DefersQuietHours(channel) {
				deferred = deferredUntil
			}

			_, inserted, err := p.createRow(ctx, tx, event, eventType, payload, orderID, eventID, recipientID, role, channel, domain.NotificationStatusCreated, deferred)
			if err != nil {
				return 0, false, err
			}
			if !inserted {
				duplicates = true
				continue
			}

			created++
		}
	}

	return created, duplicates, nil
}

// createRow создаёт строку журнала после захвата ключа дедупликации.
//
// Ключ «событие — получатель — канал» захватывается до вставки, поэтому
// повтор и параллельная обработка не дают второй строки того же канала.
func (p *OrderProcessor) createRow(
	ctx context.Context,
	tx ports.Tx,
	event ports.InboundEvent,
	eventType domain.EventType,
	payload orderPayload,
	orderID domain.OrderID,
	eventID domain.EventID,
	recipientID int64,
	role domain.RecipientRole,
	channel domain.Channel,
	status domain.NotificationStatus,
	deferredUntil *time.Time,
) (domain.Notification, bool, error) {
	template, err := domain.TemplateFor(eventType, channel)
	if err != nil {
		// Канал без шаблона политикой не выдаётся; пропуск безопасен.
		return domain.Notification{}, false, nil
	}

	claimed, err := p.dedup.Claim(ctx, tx, eventID, domain.RecipientID(recipientID), channel, nil)
	if err != nil {
		return domain.Notification{}, false, err
	}
	if !claimed {
		return domain.Notification{}, false, nil
	}

	input := domain.NotificationInput{
		EventID:       eventID,
		CorrelationID: event.CorrelationID,
		EventType:     eventType,
		OrderID:       orderID,
		TrackingCode:  domain.TrackingCode(payload.TrackingCode),
		RecipientID:   domain.RecipientID(recipientID),
		Role:          role,
		Channel:       channel,
		Template:      template,
		Critical:      p.rules.IsCritical(eventType),
		DeferredUntil: deferredUntil,
	}

	var notification domain.Notification
	if status == domain.NotificationStatusFailed {
		// Каналы выбраны, но ни один не доступен заранее.
		notification, err = domain.NewFailedNotification(input, domain.ErrorCodeChannelUnavailable)
	} else {
		notification, err = domain.NewNotification(input)
	}
	if err != nil {
		return domain.Notification{}, false, err
	}

	saved, err := p.notifications.Insert(ctx, tx, notification)
	if err != nil {
		if errors.Is(err, ports.ErrAlreadyExists) {
			return domain.Notification{}, false, nil
		}
		return domain.Notification{}, false, err
	}

	return saved, true, nil
}

// notifyFailure выполняет побочные эффекты строки, которой некуда отправлять.
//
// Обратное событие и запись очереди отказов пишутся в той же транзакции,
// что и строка журнала: «отправить некуда» — объяснимый отказ, а не потеря
// события. Повтор записи не создаёт второго уведомления.
func (p *OrderProcessor) notifyFailure(ctx context.Context, tx ports.Tx, notification domain.Notification, now time.Time) error {
	result := sending.AttemptResult{
		Notification: notification,
		Status:       domain.NotificationStatusFailed,
		Attempt:      1,
		Class:        domain.AttemptClassBusiness,
		Code:         domain.ErrorCodeChannelUnavailable,
		At:           now,
	}

	for _, hook := range p.hooks {
		if err := hook(ctx, tx, result); err != nil {
			return err
		}
	}

	return nil
}

// deferredUntil возвращает момент окончания окна тихих часов.
//
// Критичное событие окно не откладывает; момент считается один раз
// и записывается в строку журнала.
func (p *OrderProcessor) deferredUntil(eventType domain.EventType, quietHours *domain.QuietHours, now time.Time) *time.Time {
	if quietHours == nil || p.rules.IsCritical(eventType) {
		return nil
	}

	at, deferred := quietHours.DeferredUntil(now)
	if !deferred {
		return nil
	}

	return &at
}

// matrixResolver выбирает каналы только по матрице, без настроек получателя.
type matrixResolver struct {
	policy  domain.Policy
	enabled domain.ChannelSet
}

// Resolve возвращает каналы матрицы для роли.
func (m matrixResolver) Resolve(_ context.Context, _ ports.Querier, _ domain.RecipientID, eventType domain.EventType, role domain.RecipientRole, hasAssignment bool) (domain.ResolvedChannels, error) {
	channels := m.policy.Channels(eventType, role, hasAssignment, m.enabled)
	if len(channels) == 0 {
		return domain.NoChannels(), nil
	}

	return domain.AvailableChannels(channels, nil), nil
}

// parseOrderPayload разбирает поля события заказа.
func parseOrderPayload(raw []byte) (orderPayload, error) {
	var payload orderPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return orderPayload{}, err
	}
	if !uuidPattern.MatchString(payload.EventID) || payload.OrderID <= 0 ||
		payload.TrackingCode == "" || payload.SenderID <= 0 || (payload.CourierID != nil && *payload.CourierID <= 0) {
		return orderPayload{}, errors.New("поля события заказа")
	}
	return payload, nil
}

// isOrderEvent сообщает, что тип события относится к потоку заказов.
func isOrderEvent(eventType domain.EventType) bool {
	switch eventType {
	case domain.EventTypeOrderCreated, domain.EventTypeOrderAssigned,
		domain.EventTypeOrderPickedUp, domain.EventTypeOrderDelivered,
		domain.EventTypeOrderFailed, domain.EventTypeOrderCancelled:
		return true
	default:
		return false
	}
}
