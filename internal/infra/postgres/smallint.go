package postgres

import "math"

// smallintClamp приводит число к типу колонки smallint.
//
// Значения за пределами диапазона smallint невозможны по смыслу (число попыток
// и счётчики), но приведение без проверки теряло бы данные молча.
func smallintClamp(value int) int16 {
	switch {
	case value > math.MaxInt16:
		return math.MaxInt16
	case value < math.MinInt16:
		return math.MinInt16
	default:
		return int16(value)
	}
}
