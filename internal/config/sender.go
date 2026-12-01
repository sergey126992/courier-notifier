package config

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Имена переменных окружения отправки, SMTP, push и ссылки трекинга.
const (
	EnvSenderInterval      = "NOTIFIER_SEND_INTERVAL"
	EnvSenderBatchSize     = "NOTIFIER_SEND_BATCH_SIZE"
	EnvSenderMaxAttempts   = "NOTIFIER_SEND_MAX_ATTEMPTS"
	EnvSenderBackoff       = "NOTIFIER_SEND_BACKOFF"
	EnvSenderJitter        = "NOTIFIER_SEND_JITTER"
	EnvAttemptMessageLimit = "NOTIFIER_ATTEMPT_MESSAGE_LIMIT"
	EnvTrackingURL         = "NOTIFIER_TRACKING_URL"

	EnvSMTPHost    = "NOTIFIER_SMTP_HOST"
	EnvSMTPPort    = "NOTIFIER_SMTP_PORT"
	EnvSMTPTLS     = "NOTIFIER_SMTP_TLS"
	EnvSMTPTimeout = "NOTIFIER_SMTP_TIMEOUT"
	EnvSMTPFrom    = "NOTIFIER_SMTP_FROM"

	EnvPushFakeFailRecipients = "NOTIFIER_PUSH_FAKE_FAIL_RECIPIENTS"
)

// Безопасные значения по умолчанию: Mailpit в разработке, ряд пауз M7.
const (
	defaultSenderInterval      = 5 * time.Second
	defaultSenderBatchSize     = 50
	defaultSenderMaxAttempts   = 5
	defaultSenderBackoff       = "10s,30s,60s,120s,300s"
	defaultSenderJitter        = 0.2
	defaultAttemptMessageLimit = 200
	defaultTrackingURL         = "https://kargo.ru/track/{tracking_code}"

	defaultSMTPHost    = "127.0.0.1"
	defaultSMTPPort    = 1027
	defaultSMTPTLS     = "none"
	defaultSMTPTimeout = 10 * time.Second
	defaultSMTPFrom    = "notifier@kargo.local"

	// trackingCodePlaceholder — обязательная подстановка ссылки трекинга.
	trackingCodePlaceholder = "{tracking_code}"
)

// Режимы TLS для SMTP.
const (
	SMTPTLSNone     = "none"
	SMTPTLSStartTLS = "starttls"
	SMTPTLSTLS      = "tls"
)

// smtpTLSModes — закрытый перечень режимов TLS.
var smtpTLSModes = []string{SMTPTLSNone, SMTPTLSStartTLS, SMTPTLSTLS}

// SenderConfig — настройки поллера отправки и повторов.
type SenderConfig struct {
	// Interval — пауза между проходами поллера.
	Interval time.Duration
	// BatchSize — размер пачки готовых строк.
	BatchSize int
	// MaxAttempts — предел попыток до окончательного отказа.
	MaxAttempts int
	// Backoff — ряд пауз между попытками.
	Backoff []time.Duration
	// JitterRatio — доля детерминированного разброса паузы.
	JitterRatio float64
	// AttemptMessageLimit — предел длины безопасного текста причины.
	AttemptMessageLimit int
}

// SMTPConfig — настройки почтового сервера.
type SMTPConfig struct {
	// Host — адрес сервера.
	Host string
	// Port — порт сервера.
	Port int
	// TLS — режим шифрования: none, starttls или tls.
	TLS string
	// Timeout ограничивает подключение и передачу.
	Timeout time.Duration
	// From — отправитель письма.
	From string
}

// Addr возвращает адрес почтового сервера.
func (s SMTPConfig) Addr() string {
	return s.Host + ":" + strconv.Itoa(s.Port)
}

// PushConfig — настройки канала push и провайдера.
type PushConfig struct {
	// Provider — fake или fcm; неизвестное значение останавливает старт.
	Provider string
	// FakeFailRecipients — получатели с детерминированным отказом.
	FakeFailRecipients []int64
	// ProjectID — идентификатор проекта Firebase для FCM.
	ProjectID string
	// CredentialsPath — путь к service account JSON.
	CredentialsPath string
	// Timeout ограничивает запрос к FCM.
	Timeout time.Duration
	// Retries — число внутренних повторов идемпотентных ответов.
	Retries int
	// RetrySleep — пауза внутреннего повтора.
	RetrySleep time.Duration
}

// sender читает настройки отправки, SMTP, push и ссылки трекинга.
func (r *reader) sender() (SenderConfig, SMTPConfig, PushConfig, string) {
	sender := SenderConfig{
		Interval:            r.duration(EnvSenderInterval, defaultSenderInterval),
		BatchSize:           r.intAtLeast(EnvSenderBatchSize, defaultSenderBatchSize, 1),
		MaxAttempts:         r.intAtLeast(EnvSenderMaxAttempts, defaultSenderMaxAttempts, 1),
		Backoff:             r.delays(EnvSenderBackoff, defaultSenderBackoff),
		JitterRatio:         r.ratio(EnvSenderJitter, defaultSenderJitter),
		AttemptMessageLimit: r.intAtLeast(EnvAttemptMessageLimit, defaultAttemptMessageLimit, 1),
	}

	smtp := SMTPConfig{
		Host:    r.brokerName(EnvSMTPHost, defaultSMTPHost),
		Port:    defaultSMTPPort,
		TLS:     strings.ToLower(strings.TrimSpace(r.raw(EnvSMTPTLS))),
		Timeout: r.duration(EnvSMTPTimeout, defaultSMTPTimeout),
		From:    r.brokerName(EnvSMTPFrom, defaultSMTPFrom),
	}
	if smtp.TLS == "" {
		smtp.TLS = defaultSMTPTLS
	}
	if !slices.Contains(smtpTLSModes, smtp.TLS) {
		r.problem(EnvSMTPTLS, "режим должен быть none, starttls или tls")
	}

	if raw := strings.TrimSpace(r.raw(EnvSMTPPort)); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			r.problem(EnvSMTPPort, "порт должен быть в диапазоне 1–65535")
		} else {
			smtp.Port = port
		}
	}

	if !strings.Contains(smtp.From, "@") {
		r.problem(EnvSMTPFrom, "ожидается адрес отправителя вида name@domain")
	}

	push := PushConfig{
		Provider:           strings.ToLower(strings.TrimSpace(r.raw(EnvPushProvider))),
		FakeFailRecipients: r.int64List(EnvPushFakeFailRecipients),
		ProjectID:          strings.TrimSpace(r.raw(EnvFCMProjectID)),
		CredentialsPath:    strings.TrimSpace(r.raw(EnvFCMCredentials)),
		Timeout:            r.duration(EnvFCMTimeout, defaultFCMTimeout),
		Retries:            r.intAtLeast(EnvFCMRetries, defaultFCMRetries, 0),
		RetrySleep:         r.duration(EnvFCMRetrySleep, defaultFCMRetrySleep),
	}
	if push.Provider == "" {
		push.Provider = PushProviderFake
	}

	trackingURL := strings.TrimSpace(r.raw(EnvTrackingURL))
	if trackingURL == "" {
		trackingURL = defaultTrackingURL
	}
	if !strings.Contains(trackingURL, trackingCodePlaceholder) {
		r.problem(EnvTrackingURL, "ссылка трекинга должна содержать подстановку "+trackingCodePlaceholder)
	}

	return sender, smtp, push, trackingURL
}

// delays читает ряд пауз через запятую.
func (r *reader) delays(name, fallback string) []time.Duration {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		raw = fallback
	}

	delays := make([]time.Duration, 0)

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parsed, err := time.ParseDuration(item)
		if err != nil || parsed <= 0 {
			r.problem(name, "ожидается список положительных длительностей через запятую")
			continue
		}
		delays = append(delays, parsed)
	}

	if len(delays) == 0 {
		r.problem(name, "ряд пауз не может быть пустым")
	}

	return delays
}

// ratio читает долю разброса в диапазоне [0, 1].
func (r *reader) ratio(name string, fallback float64) float64 {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		return fallback
	}

	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || parsed < 0 || parsed > 1 {
		r.problem(name, "доля должна быть числом от 0 до 1")
		return fallback
	}

	return parsed
}

// int64List читает список целых через запятую; пустое значение — пустой список.
func (r *reader) int64List(name string) []int64 {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		return nil
	}

	values := make([]int64, 0)

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		value, err := strconv.ParseInt(item, 10, 64)
		if err != nil || value <= 0 {
			r.problem(name, "ожидается список положительных целых через запятую")
			continue
		}
		values = append(values, value)
	}

	return values
}
