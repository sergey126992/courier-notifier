// Package ports объявляет интерфейсы между слоями сервиса.
//
// Сценарии знают порты, инфраструктура их реализует. Пакет не зависит
// от драйверов, транспорта и конфигурации.
package ports

import "context"

// Exchange — объявление обмена брокера.
type Exchange struct {
	Name    string
	Kind    string
	Durable bool
}

// Queue — объявление очереди брокера.
type Queue struct {
	Name      string
	Durable   bool
	Arguments map[string]any
}

// Binding — привязка очереди к обмену.
type Binding struct {
	Queue      string
	Exchange   string
	RoutingKey string
}

// Topology — описание топологии брокера.
type Topology struct {
	Exchanges []Exchange
	Queues    []Queue
	Bindings  []Binding
}

// Empty сообщает, что описание не содержит объявлений.
func (t Topology) Empty() bool {
	return len(t.Exchanges) == 0 && len(t.Queues) == 0 && len(t.Bindings) == 0
}

// BrokerTopology объявляет топологию брокера и проверяет тем самым,
// что сервис имеет право её создавать.
type BrokerTopology interface {
	Declare(ctx context.Context, topology Topology) error
}
