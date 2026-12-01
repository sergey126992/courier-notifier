package amqp

import (
	"math"

	amqp091 "github.com/rabbitmq/amqp091-go"
)

// Имена служебных заголовков брокера.
const (
	xDeathHeader  = "x-death"
	attemptHeader = "x-attempt"
	deathCountKey = "count"
	deathQueueKey = "queue"
)

// attemptFromHeaders вычисляет номер попытки обработки по служебным отметкам.
//
// Брокер добавляет x-death, когда сообщение попадает в обмен отказов или
// истекает срок его жизни; обычная повторная доставка отметок не добавляет,
// поэтому счётчик не растёт от обрыва соединения. Заголовок x-attempt
// учитывается, если публикатор уже считал попытки сам.
func attemptFromHeaders(headers amqp091.Table, queue string) int {
	attempt := 1

	if entries, ok := headers[xDeathHeader].([]any); ok {
		for _, entry := range entries {
			record, ok := asTable(entry)
			if !ok {
				continue
			}
			if name, named := record[deathQueueKey].(string); named && name != "" && name != queue {
				continue
			}
			count, ok := asInt(record[deathCountKey])
			if !ok || count < 0 {
				continue
			}
			attempt += count
		}
	}

	if value, ok := asInt(headers[attemptHeader]); ok && value >= 0 && value+1 > attempt {
		attempt = value + 1
	}

	return attempt
}

// asTable приводит значение отметки к таблице AMQP.
func asTable(value any) (amqp091.Table, bool) {
	switch record := value.(type) {
	case amqp091.Table:
		return record, true
	case map[string]any:
		return amqp091.Table(record), true
	default:
		return nil, false
	}
}

// asInt читает число из значения AMQP-таблицы.
func asInt(value any) (int, bool) {
	switch number := value.(type) {
	case int:
		return number, true
	case int32:
		return int(number), true
	case int64:
		return int(number), true
	case uint32:
		return int(number), true
	case uint64:
		if number > math.MaxInt {
			return 0, false
		}

		return int(number), true
	case float64:
		return int(number), true
	default:
		return 0, false
	}
}
