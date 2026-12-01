package ports

import (
	"context"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// PreferenceRepository — сохранённые настройки получателя по типам событий.
//
// Строки хранятся целиком: набор «получатель — тип события» либо есть,
// либо его нет, а отсутствие строки означает значение матрицы.
type PreferenceRepository interface {
	// Find читает настройку пары «получатель — тип события»;
	// отсутствие возвращает ErrNotFound.
	Find(ctx context.Context, q Querier, recipientID domain.RecipientID, eventType domain.EventType) (domain.Preference, error)
	// ListByUser читает все сохранённые настройки получателя.
	ListByUser(ctx context.Context, q Querier, recipientID domain.RecipientID) ([]domain.Preference, error)
	// Upsert сохраняет строку целиком или обновляет существующую.
	Upsert(ctx context.Context, q Querier, preference domain.Preference) (domain.Preference, error)
	// Delete сбрасывает строку к значению матрицы; отсутствие не ошибка.
	Delete(ctx context.Context, q Querier, recipientID domain.RecipientID, eventType domain.EventType) error
}
