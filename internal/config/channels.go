package config

import (
	"slices"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Имена переменных окружения каналов, Telegram и push.
const (
	EnvEnabledChannels = "NOTIFIER_ENABLED_CHANNELS"

	EnvTelegramBotToken      = "NOTIFIER_TELEGRAM_BOT_TOKEN" //nolint:gosec // имя переменной окружения, а не секрет
	EnvTelegramBotUsername   = "NOTIFIER_TELEGRAM_BOT_USERNAME"
	EnvTelegramAPIURL        = "NOTIFIER_TELEGRAM_API_URL"
	EnvTelegramClient        = "NOTIFIER_TELEGRAM_CLIENT"
	EnvTelegramTimeout       = "NOTIFIER_TELEGRAM_TIMEOUT"
	EnvTelegramRetries       = "NOTIFIER_TELEGRAM_RETRIES"
	EnvTelegramMessageLimit  = "NOTIFIER_TELEGRAM_MESSAGE_LIMIT"
	EnvTelegramRetryAfter    = "NOTIFIER_TELEGRAM_RETRY_AFTER"
	EnvTelegramLinkTTL       = "NOTIFIER_TELEGRAM_LINK_TOKEN_TTL"
	EnvTelegramUpdatesMode   = "NOTIFIER_TELEGRAM_UPDATES_MODE"
	EnvTelegramPollTimeout   = "NOTIFIER_TELEGRAM_POLL_TIMEOUT"
	EnvTelegramPollBatch     = "NOTIFIER_TELEGRAM_POLL_BATCH_SIZE"
	EnvTelegramPollInterval  = "NOTIFIER_TELEGRAM_POLL_INTERVAL"
	EnvTelegramWebhookSecret = "NOTIFIER_TELEGRAM_WEBHOOK_SECRET" //nolint:gosec // имя переменной окружения, а не секрет
	EnvTelegramWebhookURL    = "NOTIFIER_TELEGRAM_WEBHOOK_URL"

	EnvPushProvider   = "NOTIFIER_PUSH_PROVIDER"
	EnvFCMProjectID   = "NOTIFIER_FCM_PROJECT_ID"
	EnvFCMCredentials = "NOTIFIER_FCM_CREDENTIALS_PATH" //nolint:gosec // имя переменной окружения, а не секрет
	EnvFCMTimeout     = "NOTIFIER_FCM_TIMEOUT"
	EnvFCMRetries     = "NOTIFIER_FCM_RETRIES"
	EnvFCMRetrySleep  = "NOTIFIER_FCM_RETRY_SLEEP"
)

// Допустимые значения клиента Bot API и провайдера push.
const (
	TelegramClientHTTP     = "http"
	TelegramClientFake     = "fake"
	TelegramUpdatesPolling = "polling"
	TelegramUpdatesWebhook = "webhook"
	PushProviderFake       = "fake"
	PushProviderFCM        = "fcm"
)

// Безопасные значения по умолчанию каналов, Telegram и push.
const (
	defaultEnabledChannels = "email,push"

	defaultTelegramAPIURL     = "https://api.telegram.org"
	defaultTelegramClient     = TelegramClientHTTP
	defaultTelegramTimeout    = 10 * time.Second
	defaultTelegramMessage    = domain.DefaultTelegramMessageLimit
	defaultTelegramRetryAfter = 30 * time.Second
	defaultTelegramLinkTTL    = 15 * time.Minute
	defaultTelegramUpdates    = TelegramUpdatesPolling
	defaultTelegramPollTmout  = 25 * time.Second
	defaultTelegramPollBatch  = 50
	defaultTelegramPollPause  = time.Second

	defaultFCMTimeout    = 10 * time.Second
	defaultFCMRetries    = 2
	defaultFCMRetrySleep = 200 * time.Millisecond
)

// TelegramConfig — настройки канала Telegram и бота.
type TelegramConfig struct {
	// BotToken — токен бота; пустое значение при выключенном канале.
	BotToken string
	// BotUsername — имя бота для ссылки привязки.
	BotUsername string
	// APIURL — базовый адрес Bot API.
	APIURL string
	// Client — http или fake.
	Client string
	// Timeout ограничивает один запрос.
	Timeout time.Duration
	// Retries — число повторов транспорта.
	Retries int
	// MessageLimit — предел длины сообщения.
	MessageLimit int
	// RetryAfter — пауза лимита по умолчанию.
	RetryAfter time.Duration
	// LinkTokenTTL — срок жизни одноразового токена привязки.
	LinkTokenTTL time.Duration
	// UpdatesMode — polling или webhook.
	UpdatesMode string
	// PollTimeout — таймаут long polling.
	PollTimeout time.Duration
	// PollBatchSize — размер пачки апдейтов.
	PollBatchSize int
	// PollInterval — пауза между проходами опроса.
	PollInterval time.Duration
	// WebhookSecret — секрет вебхука; обязателен в режиме вебхука.
	WebhookSecret string
	// WebhookURL — адрес вебхука для регистрации в Bot API.
	WebhookURL string
}

// TelegramEnabled сообщает, что канал Telegram включён в окружении.
func (c *Config) TelegramEnabled() bool {
	return slices.Contains(c.EnabledChannels, domain.ChannelTelegram)
}

// EnabledChannelSet возвращает набор включённых каналов.
func (c *Config) EnabledChannelSet() domain.ChannelSet {
	return domain.NewChannelSet(c.EnabledChannels...)
}

// channels читает список включённых каналов и настройки Telegram.
func (r *reader) channels() ([]domain.Channel, TelegramConfig) {
	enabled := r.channelsList(EnvEnabledChannels, defaultEnabledChannels)

	telegram := TelegramConfig{
		BotToken:      strings.TrimSpace(r.raw(EnvTelegramBotToken)),
		BotUsername:   strings.TrimSpace(r.raw(EnvTelegramBotUsername)),
		APIURL:        r.brokerName(EnvTelegramAPIURL, defaultTelegramAPIURL),
		Client:        strings.ToLower(strings.TrimSpace(r.raw(EnvTelegramClient))),
		Timeout:       r.duration(EnvTelegramTimeout, defaultTelegramTimeout),
		Retries:       r.intAtLeast(EnvTelegramRetries, defaultFCMRetries, 0),
		MessageLimit:  r.intAtLeast(EnvTelegramMessageLimit, defaultTelegramMessage, 1),
		RetryAfter:    r.duration(EnvTelegramRetryAfter, defaultTelegramRetryAfter),
		LinkTokenTTL:  r.duration(EnvTelegramLinkTTL, defaultTelegramLinkTTL),
		UpdatesMode:   strings.ToLower(strings.TrimSpace(r.raw(EnvTelegramUpdatesMode))),
		PollTimeout:   r.duration(EnvTelegramPollTimeout, defaultTelegramPollTmout),
		PollBatchSize: r.intAtLeast(EnvTelegramPollBatch, defaultTelegramPollBatch, 1),
		PollInterval:  r.duration(EnvTelegramPollInterval, defaultTelegramPollPause),
		WebhookSecret: strings.TrimSpace(r.raw(EnvTelegramWebhookSecret)),
		WebhookURL:    strings.TrimSpace(r.raw(EnvTelegramWebhookURL)),
	}

	if telegram.Client == "" {
		telegram.Client = defaultTelegramClient
	}
	if telegram.UpdatesMode == "" {
		telegram.UpdatesMode = defaultTelegramUpdates
	}

	return enabled, telegram
}

// channelsList читает список каналов через запятую.
func (r *reader) channelsList(name, fallback string) []domain.Channel {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		raw = fallback
	}

	values := make([]domain.Channel, 0)

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		channel, err := domain.ParseChannel(item)
		if err != nil {
			r.problem(name, "ожидается список каналов email, push и telegram через запятую")
			continue
		}
		if !slices.Contains(values, channel) {
			values = append(values, channel)
		}
	}

	if len(values) == 0 {
		r.problem(name, "список включённых каналов не может быть пустым")
	}

	return values
}

// validateChannels проверяет комбинации каналов, Telegram и push.
//
// Секреты в сообщения не попадают: указывается только имя переменной
// и причина.
func (r *reader) validateChannels(cfg *Config) {
	if len(cfg.EnabledChannels) == 0 {
		return
	}

	telegramEnabled := cfg.TelegramEnabled()

	if !slices.Contains([]string{TelegramClientHTTP, TelegramClientFake}, cfg.Telegram.Client) {
		r.problem(EnvTelegramClient, "клиент Bot API должен быть http или fake")
	}
	if !slices.Contains([]string{TelegramUpdatesPolling, TelegramUpdatesWebhook}, cfg.Telegram.UpdatesMode) {
		r.problem(EnvTelegramUpdatesMode, "режим получения апдейтов должен быть polling или webhook")
	}
	if !hasScheme(cfg.Telegram.APIURL, "http", "https") {
		r.problem(EnvTelegramAPIURL, "ожидается адрес вида https://…")
	}

	if telegramEnabled {
		if cfg.Telegram.BotToken == "" && cfg.Telegram.Client == TelegramClientHTTP {
			r.problem(EnvTelegramBotToken, "канал Telegram включён без токена бота")
		}
		if cfg.Telegram.BotUsername == "" {
			r.problem(EnvTelegramBotUsername, "канал Telegram включён без имени бота")
		}
		if cfg.Telegram.UpdatesMode == TelegramUpdatesWebhook && cfg.Telegram.WebhookSecret == "" {
			r.problem(EnvTelegramWebhookSecret, "режим вебхука требует секрета")
		}
	}

	if !slices.Contains([]string{PushProviderFake, PushProviderFCM}, cfg.Push.Provider) {
		r.problem(EnvPushProvider, "провайдер push должен быть fake или fcm")
	}

	if cfg.Push.Provider == PushProviderFCM {
		if cfg.Push.ProjectID == "" {
			r.problem(EnvFCMProjectID, "провайдер fcm требует идентификатор проекта")
		}
		if cfg.Push.CredentialsPath == "" {
			r.problem(EnvFCMCredentials, "провайдер fcm требует путь к service account JSON")
		}
	}
}
