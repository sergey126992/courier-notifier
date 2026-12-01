package domain

import "fmt"

// FallbackChain — положение уведомления в цепочке замещения канала.
type FallbackChain struct {
	parent *NotificationID
	depth  int
	limit  int
}

// NewFallbackChain проверяет и создаёт звено цепочки замещения.
func NewFallbackChain(parent *NotificationID, depth, limit int) (FallbackChain, error) {
	if depth < 0 {
		return FallbackChain{}, fmt.Errorf("%w: глубина цепочки %d", ErrInvalidValue, depth)
	}
	if limit < 1 {
		return FallbackChain{}, fmt.Errorf("%w: предел глубины %d", ErrInvalidValue, limit)
	}
	if parent == nil && depth > 0 {
		return FallbackChain{}, fmt.Errorf("%w: глубина без предыдущего уведомления", ErrInvalidValue)
	}
	if parent != nil && depth == 0 {
		return FallbackChain{}, fmt.Errorf("%w: ссылка без глубины", ErrInvalidValue)
	}
	return FallbackChain{parent: parent, depth: depth, limit: limit}, nil
}

// Parent возвращает ссылку на предыдущее уведомление цепочки.
func (c FallbackChain) Parent() *NotificationID { return c.parent }

// Depth возвращает глубину текущей строки.
func (c FallbackChain) Depth() int { return c.depth }

// Limit возвращает предел глубины цепочки.
func (c FallbackChain) Limit() int { return c.limit }

// Allows сообщает, разрешено ли замещение для указанной причины.
//
// Замещение разрешено только при детерминированном бизнес-отказе канала
// и только пока цепочка не достигла предела глубины.
func (c FallbackChain) Allows(err error) bool {
	if c.depth+1 >= c.limit {
		return false
	}
	_, _, decision := Classify(err)
	return decision == DecisionFallback
}
