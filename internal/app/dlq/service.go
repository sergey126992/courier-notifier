package dlq

import (
	"context"
	"errors"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Options — зависимости сценария повтора записи очереди.
type Options struct {
	Transactions  ports.TxBeginner
	Entries       ports.DlqRepository
	Notifications ports.NotificationRepository
	Backoff       domain.Backoff
	Clock         ports.Clock
}

// Service выполняет повтор записи очереди.
type Service struct {
	transactions  ports.TxBeginner
	entries       ports.DlqRepository
	notifications ports.NotificationRepository
	backoff       domain.Backoff
	clock         ports.Clock
}

// NewService создаёт сценарий повтора.
func NewService(options Options) *Service {
	return &Service{
		transactions:  options.Transactions,
		entries:       options.Entries,
		notifications: options.Notifications,
		backoff:       options.Backoff,
		clock:         options.Clock,
	}
}

// Replay возвращает ту же строку журнала в «ошибку» и помечает запись.
//
// Второго уведомления и второй записи нет. Разобранная запись отклоняется
// причиной «уже разобрано», отсутствующая — «не найдено».
func (s *Service) Replay(ctx context.Context, entryID int64) (ports.DlqRecord, error) {
	var replayed ports.DlqRecord

	err := app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		entry, err := s.entries.FindByID(ctx, tx, entryID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return domain.ErrDlqNotFound
			}
			return err
		}
		if !entry.State.CanRequestReplay() {
			return domain.ErrDlqAlreadyResolved
		}

		notification, err := s.notifications.FindByID(ctx, tx, entry.NotificationID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				// Журнал очищен по сроку: запись остаётся, повтора нет.
				return domain.ErrDlqNotFound
			}
			return err
		}

		now := s.clock.Now()

		if notification.Status != domain.NotificationStatusError {
			nextAttemptAt := now.Add(s.backoff.DelayFor(1))
			updated, transitionErr := notification.RetryManually(nextAttemptAt)
			if transitionErr != nil {
				return transitionErr
			}
			if _, saveErr := s.notifications.Save(ctx, tx, updated, notification.Status); saveErr != nil {
				if !errors.Is(saveErr, ports.ErrStateConflict) {
					return saveErr
				}
				// Параллельный повтор уже перевёл строку: эффект один.
			}
		}

		replayed, err = s.entries.MarkReplayed(ctx, tx, entryID, now)
		return err
	})
	if err != nil {
		return ports.DlqRecord{}, err
	}

	return replayed, nil
}
