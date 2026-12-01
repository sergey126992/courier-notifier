package config

// Имена переменных окружения режима перехода.
const (
	EnvSenderEnabled        = "NOTIFIER_SENDER_ENABLED"
	EnvPublishReverseEvents = "NOTIFIER_PUBLISH_REVERSE_EVENTS"
)

// ModeConfig — активный режим сервиса на время перехода.
//
// Оба флага по умолчанию выключены: сервис стартует в режиме наблюдения и
// ничего не отправляет и не публикует, пока оператор не включит режим явно.
type ModeConfig struct {
	// SenderEnabled разрешает вызовы каналов доставки.
	SenderEnabled bool
	// PublishReverseEvents разрешает запись и публикацию обратных событий.
	PublishReverseEvents bool
}

// Shadow сообщает, что сервис работает в режиме наблюдения.
func (m ModeConfig) Shadow() bool {
	return !m.SenderEnabled
}

// mode читает флаги режима и проверяет их совместимость.
//
// Публикация обратных событий при выключенной отправке запрещена: иначе
// статус отправки сообщал бы неактивный сервис.
func (r *reader) mode() ModeConfig {
	mode := ModeConfig{
		SenderEnabled:        r.boolean(EnvSenderEnabled, false),
		PublishReverseEvents: r.boolean(EnvPublishReverseEvents, false),
	}

	if mode.PublishReverseEvents && !mode.SenderEnabled {
		r.problem(EnvPublishReverseEvents,
			"публикация обратных событий требует включённой отправки: "+
				"статус должен сообщать только активный отправитель")
	}

	return mode
}
