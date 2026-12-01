package scheduler

import "errors"

// errPanic — задача завершилась паникой.
var errPanic = errors.New("паника в задаче расписания")
