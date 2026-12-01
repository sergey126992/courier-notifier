// Package dlq содержит сценарии очереди необработанных и её очистки.
//
// Запись очереди фиксируется в той же транзакции, что смена статуса
// уведомления: «окончательный отказ без записи» невозможен.
package dlq

import (
	"context"
	"slices"
	"strconv"

	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// skipCodes — причины, по которым запись очереди отказов не создаётся.
//
// Отсутствие действующего токена устройства — не сбой канала: сообщение
// заменяется следующим каналом, а разбирать в очереди нечего.
var skipCodes = []domain.ErrorCode{domain.ErrorCodePushTokenMissing}

// Writer фиксирует запись очереди необработанных в транзакции итога попытки.
type Writer struct {
	entries ports.DlqRepository
}

// NewWriter создаёт писатель очереди необработанных.
func NewWriter(entries ports.DlqRepository) *Writer {
	return &Writer{entries: entries}
}

// Record применяет терминальный итог попытки к записи канала.
//
// Окончательный отказ создаёт или возвращает запись в «открыто» с обновлённым
// снимком; успех закрывает запись того же канала. Снимок не содержит тела
// сообщения и персональных данных.
func (w *Writer) Record(ctx context.Context, tx ports.Tx, result sending.AttemptResult) error {
	notification := result.Notification

	switch result.Status {
	case domain.NotificationStatusFailed:
		if slices.Contains(skipCodes, result.Code) {
			return nil
		}

		record := ports.DlqRecord{
			NotificationID: notification.ID,
			Channel:        notification.Channel,
			State:          domain.DlqStateOpen,
			EventID:        notification.EventID,
			EventType:      notification.EventType,
			OrderID:        orderIDPointer(notification.OrderID),
			RecipientID:    notification.RecipientID,
			RecipientRole:  notification.Role,
			ErrorClass:     classPointer(result.Class),
			ErrorCode:      codePointer(result.Code),
			Attempts:       result.Attempt,
			CorrelationID:  correlationPointer(notification.CorrelationID),
			FailedAt:       result.At,
		}
		_, err := w.entries.UpsertOpen(ctx, tx, record)
		return err
	case domain.NotificationStatusSent:
		return w.entries.Resolve(ctx, tx, notification.ID, notification.Channel, result.At)
	default:
		return nil
	}
}

// orderIDPointer переводит номер заказа в указатель; мусор — nil.
func orderIDPointer(orderID domain.OrderID) *int64 {
	if orderID == "" {
		return nil
	}
	value, err := strconv.ParseInt(string(orderID), 10, 64)
	if err != nil || value < 1 {
		return nil
	}
	return &value
}

// classPointer переводит класс причины в указатель.
func classPointer(class domain.AttemptClass) *string {
	if class == "" {
		return nil
	}
	value := class.String()
	return &value
}

// codePointer переводит код причины в указатель.
func codePointer(code domain.ErrorCode) *string {
	if code == "" {
		return nil
	}
	value := code.String()
	return &value
}

// correlationPointer переводит сквозной идентификатор в указатель.
func correlationPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
