package amqp

import (
	"testing"

	amqp091 "github.com/rabbitmq/amqp091-go"
)

// death запись о причине смерти сообщения.
func death(queue, reason string, count int64) amqp091.Table {
	return amqp091.Table{
		"queue":  queue,
		"reason": reason,
		"count":  count,
	}
}

func TestAttemptWithoutHeaders(t *testing.T) {
	t.Parallel()

	if got := attemptFromHeaders(nil, "events.orders.notifier"); got != 1 {
		t.Errorf("попытка без отметок = %d, ожидалась 1", got)
	}
	if got := attemptFromHeaders(amqp091.Table{}, "events.orders.notifier"); got != 1 {
		t.Errorf("попытка с пустыми заголовками = %d, ожидалась 1", got)
	}
}

func TestAttemptWithSingleDeath(t *testing.T) {
	t.Parallel()

	headers := amqp091.Table{xDeathHeader: []any{death("events.orders.notifier", "expired", 1)}}

	if got := attemptFromHeaders(headers, "events.orders.notifier"); got != 2 {
		t.Errorf("попытка = %d, ожидалась 2", got)
	}
}

func TestAttemptIgnoresOtherQueues(t *testing.T) {
	t.Parallel()

	headers := amqp091.Table{xDeathHeader: []any{
		death("events.contacts.notifier", "rejected", 3),
		death("events.orders.notifier", "expired", 2),
	}}

	if got := attemptFromHeaders(headers, "events.orders.notifier"); got != 3 {
		t.Errorf("попытка = %d, ожидалась 3", got)
	}
}

func TestAttemptWithSeveralDeaths(t *testing.T) {
	t.Parallel()

	headers := amqp091.Table{xDeathHeader: []any{
		death("events.orders.notifier", "expired", 1),
		death("events.orders.notifier", "rejected", 2),
	}}

	if got := attemptFromHeaders(headers, "events.orders.notifier"); got != 4 {
		t.Errorf("попытка = %d, ожидалась 4", got)
	}
}

func TestAttemptWithAttemptHeader(t *testing.T) {
	t.Parallel()

	headers := amqp091.Table{attemptHeader: int64(4)}

	if got := attemptFromHeaders(headers, "events.orders.notifier"); got != 5 {
		t.Errorf("попытка = %d, ожидалась 5", got)
	}
}

func TestAttemptWithCorruptedHeaders(t *testing.T) {
	t.Parallel()

	headers := amqp091.Table{
		xDeathHeader:  "не список",
		attemptHeader: "не число",
	}

	if got := attemptFromHeaders(headers, "events.orders.notifier"); got != 1 {
		t.Errorf("попытка при повреждённых отметках = %d, ожидалась 1", got)
	}

	headers = amqp091.Table{xDeathHeader: []any{"строка", amqp091.Table{"count": "много"}}}

	if got := attemptFromHeaders(headers, "events.orders.notifier"); got != 1 {
		t.Errorf("попытка при повреждённых записях = %d, ожидалась 1", got)
	}
}
