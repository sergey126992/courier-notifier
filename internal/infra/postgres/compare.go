package postgres

import (
	"context"
	"errors"

	"github.com/sergey126992/courier-notifier/internal/app/compare"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// CompareSource читает строки журнала для сравнения двух баз.
type CompareSource struct {
	queries ports.Querier
}

var _ compare.Source = (*CompareSource)(nil)

// NewCompareSource создаёт источник строк журнала.
func NewCompareSource(queries ports.Querier) *CompareSource {
	return &CompareSource{queries: queries}
}

// Rows читает строки журнала в порядке идентификаторов.
//
// Выборка содержит только технические поля: адресов и тел сообщений нет.
func (s *CompareSource) Rows(ctx context.Context, limit int) ([]compare.Row, error) {
	if s.queries == nil {
		return nil, errors.New("источник журнала не настроен")
	}

	rows, err := s.queries.Query(ctx, `SELECT id, event_id, recipient_id, channel, template, status
		FROM notifications ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, errors.New("журнал сравнения недоступен")
	}
	defer rows.Close()

	result := make([]compare.Row, 0, limit)
	for rows.Next() {
		var row compare.Row
		if scanErr := rows.Scan(&row.NotificationID, &row.EventID, &row.RecipientID,
			&row.Channel, &row.Template, &row.Status); scanErr != nil {
			return nil, errors.New("строка журнала сравнения не прочитана")
		}

		result = append(result, row)
	}
	if rows.Err() != nil {
		return nil, errors.New("журнал сравнения не прочитан")
	}

	return result, nil
}
