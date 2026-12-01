package http

import nethttp "net/http"

// apiCode — машинный код ошибки служебного API.
//
// Внешний потребитель различает причины по коду, а не по тексту: коды
// стабильны и совпадают с кодами заменяемого сервиса.
type apiCode string

// Коды ошибок служебного API.
const (
	codeInvalidServiceToken     apiCode = "INVALID_SERVICE_TOKEN"
	codeNotFound                apiCode = "NOT_FOUND"
	codeMethodNotAllowed        apiCode = "METHOD_NOT_ALLOWED"
	codeValidationFailed        apiCode = "VALIDATION_FAILED"
	codeInvalidCursor           apiCode = "INVALID_CURSOR"
	codeRequestTooLarge         apiCode = "REQUEST_TOO_LARGE"
	codeInternalError           apiCode = "INTERNAL_ERROR"
	codeServiceUnavailable      apiCode = "SERVICE_UNAVAILABLE"
	codeNotificationAlreadySent apiCode = "NOTIFICATION_ALREADY_SENT"
	codeDlqNotFound             apiCode = "DLQ_ENTRY_NOT_FOUND"
	codeDlqAlreadyResolved      apiCode = "DLQ_ENTRY_ALREADY_RESOLVED"
	codeDeviceTokenInvalid      apiCode = "DEVICE_TOKEN_INVALID"
	codeDeviceTokenUnknown      apiCode = "DEVICE_TOKEN_UNKNOWN" //nolint:gosec // код ошибки API, а не секрет
	codeTelegramLinkInvalid     apiCode = "TELEGRAM_LINK_TOKEN_INVALID"
	codeTelegramLinkExpired     apiCode = "TELEGRAM_LINK_TOKEN_EXPIRED"
	codeTelegramBindingAbsent   apiCode = "TELEGRAM_BINDING_ABSENT"
	codeTelegramChannelDisabled apiCode = "TELEGRAM_CHANNEL_DISABLED"
	codeTelegramWebhookSecret   apiCode = "TELEGRAM_WEBHOOK_SECRET_INVALID"
)

// statusOf возвращает код состояния HTTP для кода ошибки.
func statusOf(code apiCode) int {
	switch code {
	case codeInvalidServiceToken:
		return nethttp.StatusUnauthorized
	case codeNotFound, codeDeviceTokenUnknown, codeDlqNotFound:
		return nethttp.StatusNotFound
	case codeMethodNotAllowed:
		return nethttp.StatusMethodNotAllowed
	case codeNotificationAlreadySent, codeDlqAlreadyResolved,
		codeTelegramLinkInvalid, codeTelegramBindingAbsent:
		return nethttp.StatusConflict
	case codeTelegramLinkExpired:
		return nethttp.StatusGone
	case codeTelegramWebhookSecret:
		return nethttp.StatusForbidden
	case codeRequestTooLarge:
		return nethttp.StatusRequestEntityTooLarge
	case codeValidationFailed, codeDeviceTokenInvalid, codeTelegramChannelDisabled:
		return nethttp.StatusUnprocessableEntity
	case codeInvalidCursor:
		return nethttp.StatusBadRequest
	case codeServiceUnavailable:
		return nethttp.StatusServiceUnavailable
	default:
		return nethttp.StatusInternalServerError
	}
}

// titleOf возвращает человекочитаемый заголовок ошибки без внутренних деталей.
func titleOf(code apiCode) string {
	switch code {
	case codeInvalidServiceToken:
		return "Недействительный сервисный токен"
	case codeNotFound:
		return "Не найдено"
	case codeMethodNotAllowed:
		return "Метод не поддерживается"
	case codeValidationFailed:
		return "Некорректный запрос"
	case codeInvalidCursor:
		return "Некорректный курсор страницы"
	case codeRequestTooLarge:
		return "Слишком большое тело запроса"
	case codeServiceUnavailable:
		return "Сервис недоступен"
	case codeNotificationAlreadySent:
		return "Уведомление уже отправлено"
	case codeDlqNotFound:
		return "Запись очереди отказов не найдена"
	case codeDlqAlreadyResolved:
		return "Запись очереди отказов уже разобрана"
	case codeDeviceTokenInvalid:
		return "Некорректные поля токена устройства"
	case codeDeviceTokenUnknown:
		return "Токен устройства не найден"
	case codeTelegramLinkInvalid:
		return "Токен привязки недействителен"
	case codeTelegramLinkExpired:
		return "Срок действия токена привязки истёк"
	case codeTelegramBindingAbsent:
		return "Активной привязки Telegram нет"
	case codeTelegramChannelDisabled:
		return "Канал Telegram выключен"
	case codeTelegramWebhookSecret:
		return "Секрет вебхука не совпал"
	default:
		return "Внутренняя ошибка"
	}
}
