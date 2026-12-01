package metrics

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Допустимые значения метки канала: закрытый перечень домена.
var channelLabels = []string{
	domain.ChannelEmail.String(),
	domain.ChannelPush.String(),
	domain.ChannelTelegram.String(),
}

// Допустимые значения метки состояния: состояния журнала и очереди отказов.
var stateLabels = []string{
	domain.NotificationStatusCreated.String(),
	domain.NotificationStatusQueued.String(),
	domain.NotificationStatusSent.String(),
	domain.NotificationStatusError.String(),
	domain.NotificationStatusFailed.String(),
	domain.DlqStateOpen.String(),
	domain.DlqStateResolved.String(),
	domain.DlqStateReplayed.String(),
}

// Допустимые значения метки метода запроса.
var methodLabels = []string{
	"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS",
}

// routePattern разрешает только шаблоны маршрутов: буквы, цифры, «/», «_», «-»,
// «.» и двоеточие параметра. Идентификаторы и произвольные пути отбрасываются.
var routePattern = regexp.MustCompile(`^/[A-Za-z0-9_\-/.:{}]*$`)

// maxRouteLength ограничивает длину метки маршрута.
const maxRouteLength = 120

// ChannelLabel переводит канал в допустимую метку.
func ChannelLabel(channel domain.Channel) string {
	value := channel.String()
	if contains(channelLabels, value) {
		return value
	}

	return unknownLabel
}

// StateLabel переводит состояние журнала или записи отказов в допустимую метку.
func StateLabel(state interface{ String() string }) string {
	value := state.String()
	if contains(stateLabels, value) {
		return value
	}

	return unknownLabel
}

// QueueLabel очищает имя очереди: допускаются только буквы, цифры, «.», «-», «_».
func QueueLabel(queue string) string {
	value := strings.TrimSpace(queue)
	if value == "" || len(value) > maxRouteLength {
		return unknownLabel
	}

	for _, symbol := range value {
		switch {
		case symbol >= 'a' && symbol <= 'z',
			symbol >= 'A' && symbol <= 'Z',
			symbol >= '0' && symbol <= '9',
			symbol == '.', symbol == '-', symbol == '_':
		default:
			return unknownLabel
		}
	}

	return value
}

// RouteLabel очищает шаблон маршрута.
func RouteLabel(route string) string {
	value := strings.TrimSpace(route)
	if value == "" || len(value) > maxRouteLength || !routePattern.MatchString(value) {
		return unknownLabel
	}

	return value
}

// MethodLabel переводит метод запроса в допустимую метку.
func MethodLabel(method string) string {
	value := strings.ToUpper(strings.TrimSpace(method))
	if contains(methodLabels, value) {
		return value
	}

	return unknownLabel
}

// StatusLabel переводит код ответа в допустимую метку.
func StatusLabel(status int) string {
	if status < 100 || status > 999 {
		return "0"
	}

	return strconv.Itoa(status)
}

// contains сообщает, входит ли значение в закрытый перечень.
func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}

	return false
}
