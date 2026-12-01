package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

const notificationColumns = `id, event_id, correlation_id, order_id, tracking_code,
	recipient_id, recipient_role, channel, event_type, template, status, attempts,
	last_error_code, sent_at, next_attempt_at, deferred_until,
	fallback_from_notification_id, created_at, updated_at`

// NotificationRepository — журнал уведомлений на явном SQL.
type NotificationRepository struct {
	beginner ports.TxBeginner
}

var _ ports.NotificationRepository = (*NotificationRepository)(nil)

// NewNotificationRepository создаёт репозиторий журнала.
func NewNotificationRepository(beginner ports.TxBeginner) *NotificationRepository {
	return &NotificationRepository{beginner: beginner}
}

// Insert создаёт строку журнала.
func (r *NotificationRepository) Insert(ctx context.Context, q ports.Querier, notification domain.Notification) (domain.Notification, error) {
	orderID, err := nullableOrderID(notification.OrderID)
	if err != nil {
		return domain.Notification{}, err
	}

	row := q.QueryRow(ctx, `INSERT INTO notifications (
		event_id, correlation_id, order_id, tracking_code, recipient_id,
		recipient_role, channel, event_type, template, status, attempts,
		last_error_code, sent_at, next_attempt_at, deferred_until,
		fallback_from_notification_id
	) VALUES (
		$1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16
	) RETURNING `+notificationColumns,
		string(notification.EventID),
		nullableString(notification.CorrelationID),
		orderID,
		string(notification.TrackingCode),
		int64(notification.RecipientID),
		string(notification.Role),
		string(notification.Channel),
		string(notification.EventType),
		string(notification.Template),
		string(notification.Status),
		smallintClamp(notification.Attempts),
		nullableErrorCode(notification.LastErrorCode),
		notification.SentAt,
		notification.NextAttemptAt,
		notification.DeferredUntil,
		nullableNotificationID(notification.FallbackFrom),
	)

	saved, err := scanNotification(row)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.Notification{}, fmt.Errorf("%w: уведомление", ports.ErrAlreadyExists)
		}
		return domain.Notification{}, fmt.Errorf("вставка уведомления: %w", err)
	}
	return saved, nil
}

// FindByID читает строку журнала.
func (r *NotificationRepository) FindByID(ctx context.Context, q ports.Querier, id domain.NotificationID) (domain.Notification, error) {
	row := q.QueryRow(ctx, `SELECT `+notificationColumns+` FROM notifications WHERE id = $1`, id.Int64())
	notification, err := scanNotification(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Notification{}, fmt.Errorf("%w: уведомление %d", ports.ErrNotFound, id)
		}
		return domain.Notification{}, fmt.Errorf("чтение уведомления: %w", err)
	}
	return notification, nil
}

// FindLastByOrderRole находит последнюю запись заказа с указанной ролью
// получателя: отмена без курьера в событии берёт его из собственной базы.
func (r *NotificationRepository) FindLastByOrderRole(ctx context.Context, q ports.Querier, orderID domain.OrderID, role domain.RecipientRole) (domain.Notification, error) {
	value, err := strconv.ParseInt(string(orderID), 10, 64)
	if err != nil {
		return domain.Notification{}, fmt.Errorf("%w: идентификатор заказа", ports.ErrInvalidArgument)
	}
	if !role.Valid() {
		return domain.Notification{}, fmt.Errorf("%w: роль получателя", ports.ErrInvalidArgument)
	}

	row := q.QueryRow(ctx, `SELECT `+notificationColumns+` FROM notifications
		WHERE order_id = $1 AND recipient_role = $2
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, value, string(role))
	notification, err := scanNotification(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Notification{}, fmt.Errorf("%w: получатель роли %s", ports.ErrNotFound, role)
	}
	if err != nil {
		return domain.Notification{}, fmt.Errorf("чтение последней записи заказа: %w", err)
	}
	return notification, nil
}

// Save меняет состояние с проверкой исходного состояния.
func (r *NotificationRepository) Save(ctx context.Context, q ports.Querier, notification domain.Notification, expected domain.NotificationStatus) (domain.Notification, error) {
	orderID, err := nullableOrderID(notification.OrderID)
	if err != nil {
		return domain.Notification{}, err
	}

	row := q.QueryRow(ctx, `UPDATE notifications SET
		correlation_id = $2,
		order_id = $3,
		tracking_code = $4,
		recipient_id = $5,
		recipient_role = $6,
		channel = $7,
		event_type = $8,
		template = $9,
		status = $10,
		attempts = $11,
		last_error_code = $12,
		sent_at = $13,
		next_attempt_at = $14,
		deferred_until = $15,
		fallback_from_notification_id = $16,
		updated_at = now()
	WHERE id = $1 AND status = $17
	RETURNING `+notificationColumns,
		notification.ID.Int64(),
		nullableString(notification.CorrelationID),
		orderID,
		string(notification.TrackingCode),
		int64(notification.RecipientID),
		string(notification.Role),
		string(notification.Channel),
		string(notification.EventType),
		string(notification.Template),
		string(notification.Status),
		smallintClamp(notification.Attempts),
		nullableErrorCode(notification.LastErrorCode),
		notification.SentAt,
		notification.NextAttemptAt,
		notification.DeferredUntil,
		nullableNotificationID(notification.FallbackFrom),
		string(expected),
	)

	saved, err := scanNotification(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Notification{}, fmt.Errorf("%w: уведомление %d", ports.ErrStateConflict, notification.ID)
		}
		return domain.Notification{}, fmt.Errorf("смена состояния уведомления: %w", err)
	}
	return saved, nil
}

// List отдаёт журнал по keyset-курсору.
func (r *NotificationRepository) List(ctx context.Context, q ports.Querier, filter ports.NotificationFilter) ([]domain.Notification, error) {
	if (filter.AfterCreatedAt == nil) != (filter.AfterID == nil) {
		return nil, fmt.Errorf("%w: курсор требует времени и идентификатора", ports.ErrInvalidArgument)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	var status, channel any
	if filter.Status != nil {
		status = string(*filter.Status)
	}
	if filter.Channel != nil {
		channel = string(*filter.Channel)
	}
	var orderID, recipientID any
	if filter.OrderID != nil {
		value, err := strconv.ParseInt(string(*filter.OrderID), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: идентификатор заказа", ports.ErrInvalidArgument)
		}
		orderID = value
	}
	if filter.RecipientID != nil {
		recipientID = filter.RecipientID.Int64()
	}
	var afterCreated, afterID any
	if filter.AfterCreatedAt != nil {
		afterCreated = *filter.AfterCreatedAt
		afterID = filter.AfterID.Int64()
	}

	rows, err := q.Query(ctx, `SELECT `+notificationColumns+` FROM notifications
		WHERE ($1::text IS NULL OR status = $1)
		  AND ($2::bigint IS NULL OR order_id = $2)
		  AND ($3::bigint IS NULL OR recipient_id = $3)
		  AND ($4::text IS NULL OR channel = $4)
		  AND ($5::timestamptz IS NULL OR (created_at, id) > ($5::timestamptz, $6::bigint))
		ORDER BY created_at, id
		LIMIT $7`,
		status, orderID, recipientID, channel, afterCreated, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("выборка журнала: %w", err)
	}
	defer rows.Close()

	notifications, err := scanNotifications(rows)
	if err != nil {
		return nil, fmt.Errorf("чтение журнала: %w", err)
	}
	return notifications, nil
}

// ClaimReady атомарно забирает пачку готовых уведомлений.
func (r *NotificationRepository) ClaimReady(ctx context.Context, limit int) ([]domain.Notification, error) {
	if limit <= 0 {
		limit = 50
	}
	if r.beginner == nil {
		return nil, fmt.Errorf("%w: менеджер транзакций не задан", ports.ErrInvalidArgument)
	}

	tx, err := r.beginner.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	rows, err := tx.Query(ctx, `WITH ready AS (
			SELECT id FROM notifications
			WHERE (
			        (status IN ('created', 'error')
			         AND (next_attempt_at IS NULL OR next_attempt_at <= now()))
			        -- Зависшая в работе строка возвращается в выборку через пять минут:
			        -- падение процесса между взятием и итогом не оставляет её навсегда.
			        OR (status = 'queued' AND updated_at <= now() - interval '5 minutes')
			      )
			  AND (deferred_until IS NULL OR deferred_until <= now())
			ORDER BY COALESCE(next_attempt_at, created_at), created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		)
		UPDATE notifications n
		SET status = 'queued', attempts = n.attempts + 1, next_attempt_at = NULL, updated_at = now()
		FROM ready
		WHERE n.id = ready.id
		RETURNING `+prefixedColumns("n"), limit)
	if err != nil {
		return nil, fmt.Errorf("захват пачки уведомлений: %w", err)
	}
	notifications, err := scanNotifications(rows)
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("чтение пачки уведомлений: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("фиксация пачки уведомлений: %w", err)
	}

	sort.Slice(notifications, func(i, j int) bool {
		if notifications[i].CreatedAt.Equal(notifications[j].CreatedAt) {
			return notifications[i].ID < notifications[j].ID
		}
		return notifications[i].CreatedAt.Before(notifications[j].CreatedAt)
	})
	return notifications, nil
}

// ListPage читает страницу журнала по идентификатору вниз.
//
// Ключевая пагинация не даёт пропусков и дублей при добавлении записей:
// новая строка получает больший идентификатор и в уже прочитанную страницу
// не попадает.
func (r *NotificationRepository) ListPage(ctx context.Context, q ports.Querier, filter ports.NotificationPageFilter) ([]domain.Notification, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	var status, channel any
	if filter.Status != nil {
		status = string(*filter.Status)
	}
	if filter.Channel != nil {
		channel = string(*filter.Channel)
	}

	var orderID, recipientID, beforeID any
	if filter.OrderID != nil {
		value, err := strconv.ParseInt(string(*filter.OrderID), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: идентификатор заказа", ports.ErrInvalidArgument)
		}
		orderID = value
	}
	if filter.RecipientID != nil {
		recipientID = filter.RecipientID.Int64()
	}
	if filter.BeforeID != nil {
		beforeID = *filter.BeforeID
	}

	var from, to any
	if filter.From != nil {
		from = *filter.From
	}
	if filter.To != nil {
		to = *filter.To
	}

	rows, err := q.Query(ctx, `SELECT `+notificationColumns+` FROM notifications
		WHERE ($1::text IS NULL OR status = $1)
		  AND ($2::text IS NULL OR channel = $2)
		  AND ($3::bigint IS NULL OR order_id = $3)
		  AND ($4::bigint IS NULL OR recipient_id = $4)
		  AND ($5::timestamptz IS NULL OR created_at >= $5)
		  AND ($6::timestamptz IS NULL OR created_at <= $6)
		  AND ($7::bigint IS NULL OR id < $7)
		ORDER BY id DESC
		LIMIT $8`,
		status, channel, orderID, recipientID, from, to, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("выборка страницы журнала: %w", err)
	}
	defer rows.Close()

	notifications, err := scanNotifications(rows)
	if err != nil {
		return nil, fmt.Errorf("чтение страницы журнала: %w", err)
	}

	return notifications, nil
}

func prefixedColumns(alias string) string {
	return alias + `.id, ` + alias + `.event_id, ` + alias + `.correlation_id, ` + alias + `.order_id, ` + alias + `.tracking_code,
		` + alias + `.recipient_id, ` + alias + `.recipient_role, ` + alias + `.channel, ` + alias + `.event_type, ` + alias + `.template, ` + alias + `.status, ` + alias + `.attempts,
		` + alias + `.last_error_code, ` + alias + `.sent_at, ` + alias + `.next_attempt_at, ` + alias + `.deferred_until,
		` + alias + `.fallback_from_notification_id, ` + alias + `.created_at, ` + alias + `.updated_at`
}

func scanNotification(row ports.Row) (domain.Notification, error) {
	var (
		id          int64
		eventID     string
		correlation *string
		orderID     *int64
		tracking    string
		recipient   int64
		role        string
		channel     string
		eventType   string
		template    string
		status      string
		attempts    int16
		lastError   *string
		sentAt      *time.Time
		nextAt      *time.Time
		deferred    *time.Time
		fallback    *int64
		createdAt   time.Time
		updatedAt   time.Time
	)

	if err := row.Scan(&id, &eventID, &correlation, &orderID, &tracking, &recipient,
		&role, &channel, &eventType, &template, &status, &attempts,
		&lastError, &sentAt, &nextAt, &deferred, &fallback, &createdAt, &updatedAt); err != nil {
		return domain.Notification{}, err
	}

	var fallbackID *domain.NotificationID
	if fallback != nil {
		value := domain.NotificationID(*fallback)
		fallbackID = &value
	}

	lastErrorCode := domain.ErrorCode("")
	if lastError != nil {
		lastErrorCode = domain.ErrorCode(*lastError)
	}
	correlationID := ""
	if correlation != nil {
		correlationID = *correlation
	}
	order := domain.OrderID("")
	if orderID != nil {
		order = domain.OrderID(strconv.FormatInt(*orderID, 10))
	}

	return domain.Notification{
		ID:            domain.NotificationID(id),
		EventID:       domain.EventID(eventID),
		CorrelationID: correlationID,
		EventType:     domain.EventType(eventType),
		OrderID:       order,
		TrackingCode:  domain.TrackingCode(tracking),
		RecipientID:   domain.RecipientID(recipient),
		Role:          domain.RecipientRole(role),
		Channel:       domain.Channel(channel),
		Template:      domain.Template(template),
		Status:        domain.NotificationStatus(status),
		Attempts:      int(attempts),
		LastErrorCode: lastErrorCode,
		SentAt:        sentAt,
		NextAttemptAt: nextAt,
		DeferredUntil: deferred,
		FallbackFrom:  fallbackID,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
	}, nil
}

func scanNotifications(rows ports.Rows) ([]domain.Notification, error) {
	notifications := make([]domain.Notification, 0)
	for rows.Next() {
		notification, err := scanNotification(rows)
		if err != nil {
			return nil, err
		}
		notifications = append(notifications, notification)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return notifications, nil
}

func nullableOrderID(id domain.OrderID) (*int64, error) {
	if id == "" {
		return nil, nil
	}
	value, err := strconv.ParseInt(string(id), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: идентификатор заказа должен быть числом", ports.ErrInvalidArgument)
	}
	return &value, nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableErrorCode(code domain.ErrorCode) any {
	if code == "" {
		return nil
	}
	return string(code)
}

func nullableNotificationID(id *domain.NotificationID) any {
	if id == nil {
		return nil
	}
	return id.Int64()
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
