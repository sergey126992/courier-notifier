// Package clock реализует системные часы сервиса.
//
// Сценарии принимают часы портом: в проверках момент времени задаётся
// детерминированно, а не читается из системных часов.
package clock

import "time"

// System — системные часы процесса.
type System struct{}

// New создаёт системные часы.
func New() System { return System{} }

// Now возвращает текущий момент времени в UTC.
func (System) Now() time.Time { return time.Now().UTC() }
