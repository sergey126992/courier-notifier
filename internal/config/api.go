package config

import (
	"strings"
	"time"
)

// Имена переменных окружения служебного API.
const (
	EnvAPIToken           = "NOTIFIER_API_TOKEN" //nolint:gosec // имя переменной окружения, а не секрет
	EnvAPIPageLimit       = "NOTIFIER_API_PAGE_LIMIT"
	EnvAPIMaxPageLimit    = "NOTIFIER_API_MAX_PAGE_LIMIT"
	EnvAPIRequestTimeout  = "NOTIFIER_API_REQUEST_TIMEOUT"
	EnvAPIBodyLimitBytes  = "NOTIFIER_API_BODY_LIMIT_BYTES"
	EnvAPIProblemTypeBase = "NOTIFIER_API_PROBLEM_TYPE_BASE"
	EnvMetricsEnabled     = "NOTIFIER_METRICS_ENABLED"
)

// Значения по умолчанию служебного API.
const (
	defaultAPIPageLimit       = 50
	defaultAPIMaxPageLimit    = 200
	defaultAPIRequestTimeout  = 5 * time.Second
	defaultAPIBodyLimitBytes  = 1 << 20
	defaultAPIProblemTypeBase = "https://notifier.local/problems"
)

// APIConfig — настройки служебного HTTP-интерфейса.
type APIConfig struct {
	// Token — сервисный токен; без него служебные маршруты не поднимаются.
	Token string
	// PageLimit — размер страницы журналов по умолчанию.
	PageLimit int
	// MaxPageLimit — предел размера страницы.
	MaxPageLimit int
	// RequestTimeout ограничивает обработку одного запроса.
	RequestTimeout time.Duration
	// BodyLimitBytes ограничивает тело запроса.
	BodyLimitBytes int64
	// ProblemTypeBase — база адресов типов ошибок problem+json.
	ProblemTypeBase string
	// MetricsEnabled включает маршрут метрик.
	MetricsEnabled bool
}

// api читает настройки служебного API.
func (r *reader) api() APIConfig {
	api := APIConfig{
		Token:           strings.TrimSpace(r.raw(EnvAPIToken)),
		PageLimit:       r.intAtLeast(EnvAPIPageLimit, defaultAPIPageLimit, 1),
		MaxPageLimit:    r.intAtLeast(EnvAPIMaxPageLimit, defaultAPIMaxPageLimit, 1),
		RequestTimeout:  r.duration(EnvAPIRequestTimeout, defaultAPIRequestTimeout),
		BodyLimitBytes:  int64(r.intAtLeast(EnvAPIBodyLimitBytes, defaultAPIBodyLimitBytes, 1024)),
		ProblemTypeBase: r.brokerName(EnvAPIProblemTypeBase, defaultAPIProblemTypeBase),
		MetricsEnabled:  r.boolean(EnvMetricsEnabled, true),
	}

	if api.Token == "" {
		r.problem(EnvAPIToken, "служебный API требует сервисный токен")
	}
	if api.PageLimit > api.MaxPageLimit {
		r.problem(EnvAPIPageLimit, "размер страницы по умолчанию не может превышать предел")
	}
	if !hasScheme(api.ProblemTypeBase, "http", "https") {
		r.problem(EnvAPIProblemTypeBase, "ожидается адрес вида https://…")
	}

	return api
}

// boolean читает логическое значение.
func (r *reader) boolean(name string, fallback bool) bool {
	raw := strings.ToLower(strings.TrimSpace(r.raw(name)))
	if raw == "" {
		return fallback
	}

	switch raw {
	case "true", "1", "yes":
		return true
	case "false", "0", "no":
		return false
	default:
		r.problem(name, "ожидается true или false")
		return fallback
	}
}
