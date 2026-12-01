package amqp

import (
	"context"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// TopologyCheck проверяет, что топология брокера объявлена.
//
// Объявление идемпотентно: проверка повторяет его и потому ловит и
// недоступный брокер, и расхождение аргументов очередей.
type TopologyCheck struct {
	topology ports.BrokerTopology
	spec     ports.Topology
}

// NewTopologyCheck создаёт проверку объявленной топологии.
func NewTopologyCheck(topology ports.BrokerTopology, spec ports.Topology) *TopologyCheck {
	return &TopologyCheck{topology: topology, spec: spec}
}

// Name возвращает техническое имя проверки.
func (c *TopologyCheck) Name() string {
	return "topology"
}

// Check объявляет топологию и сообщает об отказе.
func (c *TopologyCheck) Check(ctx context.Context) error {
	if c.topology == nil {
		return nil
	}

	return c.topology.Declare(ctx, c.spec)
}
