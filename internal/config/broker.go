package config

import (
	"net/url"
	"strings"
	"time"
)

// Имена переменных окружения брокера событий.
const (
	EnvBrokerVhost          = "NOTIFIER_RABBITMQ_VHOST"
	EnvBrokerHeartbeat      = "NOTIFIER_RABBITMQ_HEARTBEAT"
	EnvBrokerConnectTimeout = "NOTIFIER_RABBITMQ_CONNECT_TIMEOUT"
	EnvBrokerPublishTimeout = "NOTIFIER_RABBITMQ_PUBLISH_TIMEOUT"
	EnvBrokerPrefetch       = "NOTIFIER_RABBITMQ_PREFETCH"
	EnvBrokerMessageTTL     = "NOTIFIER_RABBITMQ_MESSAGE_TTL"
	EnvBrokerMaxAttempts    = "NOTIFIER_RABBITMQ_MAX_ATTEMPTS"
	EnvBrokerExchange       = "NOTIFIER_RABBITMQ_EXCHANGE"
	EnvBrokerDLXExchange    = "NOTIFIER_RABBITMQ_DLX_EXCHANGE"
	EnvBrokerDLQQueue       = "NOTIFIER_RABBITMQ_DLQ_QUEUE"
	EnvBrokerOrdersStream   = "NOTIFIER_RABBITMQ_ORDERS_STREAM"
	EnvBrokerContactsStream = "NOTIFIER_RABBITMQ_CONTACTS_STREAM"
	EnvBrokerOrdersGroup    = "NOTIFIER_RABBITMQ_ORDERS_GROUP"
	EnvBrokerContactsGroup  = "NOTIFIER_RABBITMQ_CONTACTS_GROUP"
	EnvBrokerRouting        = "NOTIFIER_RABBITMQ_ROUTING"
	EnvBrokerReconnectMin   = "NOTIFIER_RABBITMQ_RECONNECT_MIN"
	EnvBrokerReconnectMax   = "NOTIFIER_RABBITMQ_RECONNECT_MAX"
)

// Значения по умолчанию безопасны для разработки: имена совпадают с
// топологией монолита, но переопределяются переменными окружения.
const (
	defaultBrokerHeartbeat      = 30 * time.Second
	defaultBrokerConnectTimeout = 5 * time.Second
	defaultBrokerPublishTimeout = 10 * time.Second
	defaultBrokerPrefetch       = 50
	defaultBrokerMessageTTL     = 300 * time.Second
	defaultBrokerMaxAttempts    = 5
	defaultBrokerExchange       = "events"
	defaultBrokerDLXExchange    = "events.dlx"
	defaultBrokerDLQQueue       = "notifications.dlq"
	defaultBrokerOrdersStream   = "events.orders"
	defaultBrokerContactsStream = "events.contacts"
	defaultBrokerOrdersGroup    = "notifier"
	defaultBrokerContactsGroup  = "notifier-contacts"
	defaultBrokerRouting        = "order=orders,courier=orders,user=contacts,notification=notifications"
	defaultBrokerReconnectStart = 500 * time.Millisecond
	defaultBrokerReconnectMax   = 30 * time.Second
	defaultBrokerVhost          = "/"
)

// bindingSuffix — шаблон привязки очереди по домену потока (синтаксис AMQP,
// а не имя): «домен и всё подряд».
const bindingSuffix = ".#"

// allRoutingKey — шаблон привязки очереди отказов: всё подряд.
const allRoutingKey = "#"

// BrokerConfig — настройки брокера событий.
//
// Имена обмена, обмена отказов, очереди отказов, потоков и групп потребителей
// живут только здесь: в коде нет литералов этих имён.
type BrokerConfig struct {
	// URL — адрес брокера с доступом; в журнал и ошибки не попадает.
	URL string
	// Vhost — виртуальный хост брокера.
	Vhost string
	// Heartbeat — интервал проверки живости соединения.
	Heartbeat time.Duration
	// ConnectTimeout ограничивает установку соединения.
	ConnectTimeout time.Duration
	// PublishTimeout ограничивает ожидание подтверждения публикации.
	PublishTimeout time.Duration
	// Prefetch ограничивает число одновременно неподтверждённых сообщений.
	Prefetch int
	// MessageTTL — срок жизни сообщения в рабочей очереди.
	MessageTTL time.Duration
	// MaxAttempts — предел попыток обработки до отправки в обмен отказов.
	MaxAttempts int
	// Exchange — имя обмена событий.
	Exchange string
	// DeadLetterExchange — имя обмена отказов.
	DeadLetterExchange string
	// DeadLetterQueue — имя очереди отказов.
	DeadLetterQueue string
	// OrdersStream — поток событий заказов.
	OrdersStream string
	// ContactsStream — поток событий контактов.
	ContactsStream string
	// OrdersGroup — группа потребителя потока заказов.
	OrdersGroup string
	// ContactsGroup — группа потребителя потока контактов.
	ContactsGroup string
	// Routing — соответствие «префикс типа события → домен маршрутизации».
	Routing map[string]string
	// ReconnectMin — первая пауза перед переподключением.
	ReconnectMin time.Duration
	// ReconnectMax — предел нарастающей паузы перед переподключением.
	ReconnectMax time.Duration
}

// Stream — поток событий и группа его потребителя.
type Stream struct {
	// Name — имя потока; из него строится имя очереди.
	Name string
	// Group — имя группы потребителя.
	Group string
}

// Streams возвращает потоки, которые обслуживает сервис.
func (b BrokerConfig) Streams() []Stream {
	return []Stream{
		{Name: b.OrdersStream, Group: b.OrdersGroup},
		{Name: b.ContactsStream, Group: b.ContactsGroup},
	}
}

// QueueName строит имя очереди потребителя из потока и группы.
func (b BrokerConfig) QueueName(stream, group string) string {
	return stream + "." + group
}

// OrdersQueue возвращает имя очереди потока заказов.
func (b BrokerConfig) OrdersQueue() string {
	return b.QueueName(b.OrdersStream, b.OrdersGroup)
}

// ContactsQueue возвращает имя очереди потока контактов.
func (b BrokerConfig) ContactsQueue() string {
	return b.QueueName(b.ContactsStream, b.ContactsGroup)
}

// RoutingKey строит ключ публикации «домен и полный тип события».
//
// Неизвестный префикс типа события — ошибка конфигурации маршрутизации,
// а не повод публиковать событие наугад.
func (b BrokerConfig) RoutingKey(eventType string) (string, bool) {
	eventType = strings.TrimSpace(eventType)
	prefix, _, found := strings.Cut(eventType, ".")
	if !found {
		return "", false
	}
	domain, ok := b.Routing[prefix]
	if !ok || domain == "" {
		return "", false
	}
	return domain + "." + eventType, true
}

// BindingPattern строит шаблон привязки очереди по домену потока.
//
// Домен — последний сегмент имени потока: `events.orders` → `orders.#`.
func (b BrokerConfig) BindingPattern(stream string) (string, bool) {
	domain, ok := streamDomain(stream)
	if !ok {
		return "", false
	}
	return domain + bindingSuffix, true
}

// DeadLetterBinding возвращает шаблон привязки очереди отказов: всё подряд.
func (b BrokerConfig) DeadLetterBinding() string {
	return allRoutingKey
}

// QueueArguments возвращает аргументы рабочей очереди.
//
// Истёкшее сообщение и сообщение, исчерпавшее попытки, уходит в обмен отказов
// с ключом возврата, равным имени очереди.
func (b BrokerConfig) QueueArguments(queue string) map[string]any {
	return map[string]any{
		"x-dead-letter-exchange":    b.DeadLetterExchange,
		"x-dead-letter-routing-key": queue,
		"x-message-ttl":             b.MessageTTLMilliseconds(),
	}
}

// MessageTTLMilliseconds переводит срок жизни сообщения в миллисекунды:
// брокер принимает значение только в них.
func (b BrokerConfig) MessageTTLMilliseconds() int64 {
	return b.MessageTTL.Milliseconds()
}

// streamDomain выделяет домен из имени потока.
func streamDomain(stream string) (string, bool) {
	position := strings.LastIndex(stream, ".")
	if position < 0 || position == len(stream)-1 {
		return "", false
	}
	return stream[position+1:], true
}

// broker читает настройки брокера и проверяет их целиком.
func (r *reader) broker(rawURL string) BrokerConfig {
	cfg := BrokerConfig{
		URL:                rawURL,
		Heartbeat:          r.duration(EnvBrokerHeartbeat, defaultBrokerHeartbeat),
		ConnectTimeout:     r.duration(EnvBrokerConnectTimeout, defaultBrokerConnectTimeout),
		PublishTimeout:     r.duration(EnvBrokerPublishTimeout, defaultBrokerPublishTimeout),
		Prefetch:           r.intAtLeast(EnvBrokerPrefetch, defaultBrokerPrefetch, 1),
		MessageTTL:         r.duration(EnvBrokerMessageTTL, defaultBrokerMessageTTL),
		MaxAttempts:        r.intAtLeast(EnvBrokerMaxAttempts, defaultBrokerMaxAttempts, 1),
		Exchange:           r.brokerName(EnvBrokerExchange, defaultBrokerExchange),
		DeadLetterExchange: r.brokerName(EnvBrokerDLXExchange, defaultBrokerDLXExchange),
		DeadLetterQueue:    r.brokerName(EnvBrokerDLQQueue, defaultBrokerDLQQueue),
		OrdersStream:       r.brokerName(EnvBrokerOrdersStream, defaultBrokerOrdersStream),
		ContactsStream:     r.brokerName(EnvBrokerContactsStream, defaultBrokerContactsStream),
		OrdersGroup:        r.brokerName(EnvBrokerOrdersGroup, defaultBrokerOrdersGroup),
		ContactsGroup:      r.brokerName(EnvBrokerContactsGroup, defaultBrokerContactsGroup),
		Routing:            r.routing(),
		ReconnectMin:       r.duration(EnvBrokerReconnectMin, defaultBrokerReconnectStart),
		ReconnectMax:       r.duration(EnvBrokerReconnectMax, defaultBrokerReconnectMax),
	}

	cfg.Vhost = r.vhost(rawURL)
	if explicit := strings.TrimSpace(r.raw(EnvBrokerVhost)); explicit != "" {
		cfg.Vhost = explicit
		if rewritten, err := withVhost(rawURL, explicit); err == nil {
			cfg.URL = rewritten
		}
	}

	if cfg.ReconnectMax < cfg.ReconnectMin {
		r.problem(EnvBrokerReconnectMax, "предел паузы не может быть меньше первой паузы")
		cfg.ReconnectMax = cfg.ReconnectMin
	}

	for _, stream := range cfg.Streams() {
		if _, ok := streamDomain(stream.Name); !ok {
			r.problem(EnvBrokerOrdersStream, "имя потока должно содержать домен: например events.orders")
			break
		}
	}

	return cfg
}

// optional возвращает заданное значение и признак наличия переменной:
// пустое значение при наличии переменной — ошибка, а не «значение по умолчанию».
func (r *reader) optional(name string) (string, bool) {
	if r.lookup == nil {
		return "", false
	}
	value, ok := r.lookup(name)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(value), true
}

// brokerName читает имя элемента топологии.
func (r *reader) brokerName(name, fallback string) string {
	value, ok := r.optional(name)
	if !ok {
		return fallback
	}
	if value == "" {
		r.problem(name, "имя не может быть пустым")
		return fallback
	}
	if strings.ContainsAny(value, " \t\r\n") {
		r.problem(name, "имя не должно содержать пробелов")
		return fallback
	}
	return value
}

// routing читает таблицу «префикс типа события → домен».
func (r *reader) routing() map[string]string {
	raw, present := r.optional(EnvBrokerRouting)
	if !present {
		raw = defaultBrokerRouting
	}
	if raw == "" {
		r.problem(EnvBrokerRouting, "таблица маршрутизации не может быть пустой")
		return map[string]string{}
	}

	routing := make(map[string]string)

	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}

		prefix, domain, ok := strings.Cut(pair, "=")
		prefix = strings.TrimSpace(prefix)
		domain = strings.TrimSpace(domain)
		if !ok || prefix == "" || domain == "" {
			r.problem(EnvBrokerRouting, "ожидается список вида order=orders,user=contacts")
			continue
		}
		if strings.ContainsAny(prefix+domain, " \t\r\n.") {
			r.problem(EnvBrokerRouting, "префикс и домен не должны содержать пробелов и точек")
			continue
		}
		routing[prefix] = domain
	}

	if len(routing) == 0 {
		r.problem(EnvBrokerRouting, "таблица маршрутизации не может быть пустой")
	}

	return routing
}

// vhost определяет виртуальный хост по адресу брокера.
func (r *reader) vhost(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return defaultBrokerVhost
	}

	vhost := strings.TrimPrefix(parsed.Path, "/")
	if vhost == "" {
		return defaultBrokerVhost
	}

	decoded, err := url.PathUnescape(vhost)
	if err != nil {
		r.problem(EnvBrokerURL, "виртуальный хост в адресе брокера закодирован неверно")
		return defaultBrokerVhost
	}

	return decoded
}

// withVhost подставляет виртуальный хост в адрес брокера, сохраняя доступ.
func withVhost(rawURL, vhost string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}

	if vhost == defaultBrokerVhost {
		parsed.Path = defaultBrokerVhost
	} else {
		parsed.Path = "/" + vhost
	}

	return parsed.String(), nil
}

// DefaultBrokerConfig возвращает настройки брокера по умолчанию.
//
// Имена обменов, очередей и групп совпадают с раскладкой прежнего сервиса:
// функция нужна инструментам и проверкам совместимости, которым не нужна
// остальная конфигурация сервиса.
func DefaultBrokerConfig() BrokerConfig {
	return BrokerConfig{
		Vhost:              defaultBrokerVhost,
		Heartbeat:          defaultBrokerHeartbeat,
		ConnectTimeout:     defaultBrokerConnectTimeout,
		PublishTimeout:     defaultBrokerPublishTimeout,
		Prefetch:           defaultBrokerPrefetch,
		MessageTTL:         defaultBrokerMessageTTL,
		MaxAttempts:        defaultBrokerMaxAttempts,
		Exchange:           defaultBrokerExchange,
		DeadLetterExchange: defaultBrokerDLXExchange,
		DeadLetterQueue:    defaultBrokerDLQQueue,
		OrdersStream:       defaultBrokerOrdersStream,
		ContactsStream:     defaultBrokerContactsStream,
		OrdersGroup:        defaultBrokerOrdersGroup,
		ContactsGroup:      defaultBrokerContactsGroup,
		Routing:            defaultRoutingTable(),
		ReconnectMin:       defaultBrokerReconnectStart,
		ReconnectMax:       defaultBrokerReconnectMax,
	}
}

// defaultRoutingTable разбирает таблицу маршрутизации по умолчанию.
func defaultRoutingTable() map[string]string {
	routing := make(map[string]string)

	for _, pair := range strings.Split(defaultBrokerRouting, ",") {
		prefix, domain, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok {
			continue
		}

		routing[strings.TrimSpace(prefix)] = strings.TrimSpace(domain)
	}

	return routing
}
