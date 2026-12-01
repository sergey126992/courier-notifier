package ports

import (
	"context"
	"errors"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Типизированные ошибки слоя данных.
var (
	// ErrNotFound — запись не найдена.
	ErrNotFound = errors.New("запись не найдена")
	// ErrAlreadyExists — запись уже существует; конфликт уникальности штатный.
	ErrAlreadyExists = errors.New("запись уже существует")
	// ErrStateConflict — исходное состояние не совпало с ожидаемым.
	ErrStateConflict = errors.New("состояние записи не совпало")
	// ErrInvalidArgument — некорректный аргумент запроса.
	ErrInvalidArgument = errors.New("некорректный аргумент запроса")
	// ErrStorage — операция хранилища не выполнена; безопасный текст без ПДн.
	ErrStorage = errors.New("ошибка хранилища")
)

// Row — одна строка результата запроса.
type Row interface {
	Scan(dest ...any) error
}

// Rows — поток строк результата запроса.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}

// Result — итог выполнения команды.
type Result interface {
	RowsAffected() int64
}

// Querier — минимальная поверхность пула и транзакции.
//
// Интерфейс не зависит от драйвера: инфраструктура подставляет адаптер pgx.
type Querier interface {
	Exec(ctx context.Context, query string, args ...any) (Result, error)
	Query(ctx context.Context, query string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) Row
}

// Tx — транзакция базы.
type Tx interface {
	Querier
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// TxBeginner открывает транзакцию.
type TxBeginner interface {
	BeginTx(ctx context.Context) (Tx, error)
}

// TransactionManager — порт менеджера транзакций для сценариев.
type TransactionManager = TxBeginner

// NotificationFilter — фильтры журнала с keyset-курсором.
type NotificationFilter struct {
	Status         *domain.NotificationStatus
	OrderID        *domain.OrderID
	RecipientID    *domain.RecipientID
	Channel        *domain.Channel
	AfterCreatedAt *time.Time
	AfterID        *domain.NotificationID
	Limit          int
}

// NotificationPageFilter — фильтры страницы журнала уведомлений.
//
// Страница читается по идентификатору в порядке убывания: новые записи
// не сдвигают уже прочитанные страницы.
type NotificationPageFilter struct {
	Status      *domain.NotificationStatus
	Channel     *domain.Channel
	OrderID     *domain.OrderID
	RecipientID *domain.RecipientID
	From        *time.Time
	To          *time.Time
	BeforeID    *int64
	Limit       int
}

// DlqPageFilter — фильтры страницы очереди разбора отказов.
type DlqPageFilter struct {
	Channel  *domain.Channel
	State    *domain.DlqState
	From     *time.Time
	To       *time.Time
	BeforeID *int64
	Limit    int
}

// NotificationRepository — журнал уведомлений.
type NotificationRepository interface {
	// Insert создаёт строку; конфликт уникальности возвращает ErrAlreadyExists.
	Insert(ctx context.Context, q Querier, notification domain.Notification) (domain.Notification, error)
	// FindByID читает строку; отсутствие возвращает ErrNotFound.
	FindByID(ctx context.Context, q Querier, id domain.NotificationID) (domain.Notification, error)
	// Save меняет состояние только если текущее состояние равно expected.
	Save(ctx context.Context, q Querier, notification domain.Notification, expected domain.NotificationStatus) (domain.Notification, error)
	// List отдаёт журнал по курсору (created_at, id).
	List(ctx context.Context, q Querier, filter NotificationFilter) ([]domain.Notification, error)
	// FindLastByOrderRole ищет последнюю запись заказа с указанной ролью получателя.
	// Отсутствие возвращает ErrNotFound.
	FindLastByOrderRole(ctx context.Context, q Querier, orderID domain.OrderID, role domain.RecipientRole) (domain.Notification, error)
	// ClaimReady атомарно берёт пачку готовых строк и помечает их queued.
	ClaimReady(ctx context.Context, limit int) ([]domain.Notification, error)
	// ListPage отдаёт страницу журнала по идентификатору вниз.
	ListPage(ctx context.Context, q Querier, filter NotificationPageFilter) ([]domain.Notification, error)
}

// AttemptStatus — состояние попытки отправки.
type AttemptStatus string

// Допустимые состояния попытки.
const (
	AttemptStatusSent   AttemptStatus = "sent"
	AttemptStatusError  AttemptStatus = "error"
	AttemptStatusFailed AttemptStatus = "failed"
)

// Valid сообщает, что состояние попытки допустимо.
func (s AttemptStatus) Valid() bool {
	return s == AttemptStatusSent || s == AttemptStatusError || s == AttemptStatusFailed
}

// AttemptRecord — сохранённая попытка.
type AttemptRecord struct {
	ID             int64
	NotificationID domain.NotificationID
	Attempt        domain.Attempt
	Status         AttemptStatus
	CreatedAt      time.Time
}

// AttemptRepository — история попыток.
type AttemptRepository interface {
	Insert(ctx context.Context, q Querier, record AttemptRecord) (AttemptRecord, error)
	ListByNotification(ctx context.Context, q Querier, notificationID domain.NotificationID) ([]AttemptRecord, error)
}

// InboxRepository — обработанные входящие сообщения.
type InboxRepository interface {
	// Register фиксирует принятое сообщение; повтор возвращает false.
	Register(ctx context.Context, q Querier, messageID, consumer, stream string, receivedAt time.Time) (bool, error)
	// Mark фиксирует терминальное состояние сообщения.
	Mark(ctx context.Context, q Querier, messageID, consumer string, status domain.InboxStatus, errorCode string, processedAt time.Time) error
}

// DedupRepository — ключи дедупликации.
type DedupRepository interface {
	// Claim захватывает ключ; повтор возвращает false.
	Claim(ctx context.Context, q Querier, eventID domain.EventID, recipientID domain.RecipientID, channel domain.Channel, notificationID *domain.NotificationID) (bool, error)
}

// OutboxRecord — обратное событие.
type OutboxRecord struct {
	ID            int64
	MessageID     string
	EventType     string
	SchemaVersion string
	AggregateType string
	AggregateID   int64
	Payload       []byte
	CorrelationID *string
	PublishedAt   *time.Time
	Attempts      int
	LastError     *string
	AvailableAt   time.Time
	CreatedAt     time.Time
}

// OutboxRepository — очередь обратных событий.
type OutboxRepository interface {
	Insert(ctx context.Context, q Querier, record OutboxRecord) (OutboxRecord, error)
	MarkPublished(ctx context.Context, q Querier, messageID string, at time.Time) error
	MarkFailed(ctx context.Context, q Querier, messageID, errorText string, availableAt time.Time) (int, error)
	ListPending(ctx context.Context, q Querier, limit int) ([]OutboxRecord, error)
	// ClaimPending берёт пачку неопубликованных событий и переносит их момент
	// готовности на leaseUntil, чтобы сеть вызывалась вне транзакции.
	ClaimPending(ctx context.Context, q Querier, limit int, leaseUntil time.Time, maxAttempts int) ([]OutboxRecord, error)
	// MarkUnprocessable помечает событие непубликуемым: причина без повторов.
	MarkUnprocessable(ctx context.Context, q Querier, messageID, errorText string, maxAttempts int) error
}

// ContactRecord — контакт получателя.
type ContactRecord struct {
	UserID        int64
	Email         string
	Locale        string
	SourceEventID *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ContactRepository — контакты получателей.
type ContactRepository interface {
	Upsert(ctx context.Context, q Querier, record ContactRecord) (ContactRecord, error)
	// Find читает контакт пользователя; отсутствие возвращает ErrNotFound.
	Find(ctx context.Context, q Querier, userID int64) (ContactRecord, error)
}

// ChannelBindingRecord — привязка канала.
type ChannelBindingRecord struct {
	ID         int64
	UserID     int64
	Channel    domain.Channel
	Address    string
	VerifiedAt *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// ChannelBindingRepository — привязки каналов.
type ChannelBindingRepository interface {
	Insert(ctx context.Context, q Querier, record ChannelBindingRecord) (ChannelBindingRecord, error)
	// Verify отмечает привязку подтверждённой в момент at.
	Verify(ctx context.Context, q Querier, id int64, at time.Time) error
	// Revoke отзывает привязку; строка остаётся в истории.
	Revoke(ctx context.Context, q Querier, id int64, at time.Time) error
	FindActive(ctx context.Context, q Querier, userID int64, channel domain.Channel) (ChannelBindingRecord, error)
	// ListByUser читает все привязки получателя в порядке убывания идентификатора.
	ListByUser(ctx context.Context, q Querier, userID int64) ([]ChannelBindingRecord, error)
}

// DlqRecord — запись очереди разбора.
type DlqRecord struct {
	ID             int64
	NotificationID domain.NotificationID
	Channel        domain.Channel
	State          domain.DlqState
	EventID        domain.EventID
	EventType      domain.EventType
	OrderID        *int64
	RecipientID    domain.RecipientID
	RecipientRole  domain.RecipientRole
	ErrorClass     *string
	ErrorCode      *string
	Attempts       int
	CorrelationID  *string
	FailedAt       time.Time
	ReplayCount    int
	LastReplayedAt *time.Time
	ResolvedAt     *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// DlqRepository — очередь разбора отказов.
type DlqRepository interface {
	Insert(ctx context.Context, q Querier, record DlqRecord) (DlqRecord, error)
	SetState(ctx context.Context, q Querier, notificationID domain.NotificationID, channel domain.Channel, state domain.DlqState, resolvedAt *time.Time) error
	// UpsertOpen создаёт запись отказа или возвращает существующую в «открыто»
	// с обновлённым снимком; счётчик повторов не сбрасывается.
	UpsertOpen(ctx context.Context, q Querier, record DlqRecord) (DlqRecord, error)
	// Resolve закрывает запись канала; отсутствие записи не является ошибкой.
	Resolve(ctx context.Context, q Querier, notificationID domain.NotificationID, channel domain.Channel, at time.Time) error
	// FindByID читает запись под блокировкой строки; отсутствие — ErrNotFound.
	FindByID(ctx context.Context, q Querier, id int64) (DlqRecord, error)
	// MarkReplayed фиксирует повтор и увеличивает счётчик разбора.
	MarkReplayed(ctx context.Context, q Querier, id int64, at time.Time) (DlqRecord, error)
	// PurgeResolved удаляет разобранные записи старше момента.
	PurgeResolved(ctx context.Context, q Querier, before time.Time) (int64, error)
	// ListPage отдаёт страницу очереди по идентификатору вниз.
	ListPage(ctx context.Context, q Querier, filter DlqPageFilter) ([]DlqRecord, error)
}
