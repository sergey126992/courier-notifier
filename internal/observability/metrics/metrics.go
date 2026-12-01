// Package metrics считает и отдаёт показатели сервиса.
//
// Лёгкие показатели (счётчики и гистограммы) обновляются в момент события.
// Тяжёлые показатели (глубина очередей, отставание, возраст Outbox) считает
// отдельная задача по расписанию: маршрут метрик только отдаёт готовые
// значения и никогда не обращается к базе или брокеру.
//
// Метки закрыты белым списком: в них попадают только канал, состояние,
// очередь, результат, платформа, провайдер, шаблон маршрута, метод и код
// ответа. Идентификаторов в метках нет.
package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Имена показателей: контракт с внешним сборщиком.
const (
	NameSentTotal       = "notifications_sent_total"
	NameFailedTotal     = "notifications_failed_total"
	NameRetriedTotal    = "notifications_retried_total"
	NameSendDuration    = "notifications_send_duration_seconds"
	NameHTTPRequests    = "notifications_http_requests_total"
	NameHTTPDuration    = "notifications_http_request_duration_seconds"
	NameDlqDepth        = "notifications_dlq_depth"
	NameConsumerPending = "notifications_consumer_pending"
	NameConsumerLag     = "notifications_consumer_lag_seconds"
	NameOutboxOldest    = "notifications_outbox_oldest_unpublished_seconds"
)

// Имена меток из белого списка.
const (
	LabelChannel = "channel"
	LabelState   = "state"
	LabelQueue   = "queue"
	LabelRoute   = "route"
	LabelMethod  = "method"
	LabelStatus  = "status"
)

// unknownLabel подставляет неизвестное значение вместо идентификатора.
const unknownLabel = "unknown"

// Registry собирает показатели процесса в одном реестре.
type Registry struct {
	registry *prometheus.Registry

	sent      *prometheus.CounterVec
	failed    *prometheus.CounterVec
	retried   *prometheus.CounterVec
	sendTime  *prometheus.HistogramVec
	httpTotal *prometheus.CounterVec
	httpTime  *prometheus.HistogramVec
	dlqDepth  *prometheus.GaugeVec
	pending   *prometheus.GaugeVec
	lag       *prometheus.GaugeVec
	outboxAge prometheus.Gauge

	mu sync.Mutex
}

// Options — настройки реестра показателей.
type Options struct {
	// SendBuckets — границы гистограммы длительности отправки.
	SendBuckets []float64
}

// New создаёт реестр с полным набором показателей сервиса.
func New(options Options) *Registry {
	buckets := options.SendBuckets
	if len(buckets) == 0 {
		buckets = prometheus.DefBuckets
	}

	registry := prometheus.NewRegistry()
	handler := &Registry{registry: registry}

	handler.sent = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: NameSentTotal,
		Help: "Отправленные уведомления по каналам.",
	}, []string{LabelChannel})

	handler.failed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: NameFailedTotal,
		Help: "Окончательно отказавшие уведомления по каналам.",
	}, []string{LabelChannel})

	handler.retried = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: NameRetriedTotal,
		Help: "Уведомления, отложенные на повтор, по каналам.",
	}, []string{LabelChannel})

	handler.sendTime = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    NameSendDuration,
		Help:    "Длительность попытки отправки по каналам.",
		Buckets: buckets,
	}, []string{LabelChannel})

	handler.httpTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: NameHTTPRequests,
		Help: "Обращения к служебному интерфейсу.",
	}, []string{LabelRoute, LabelMethod, LabelStatus})

	handler.httpTime = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    NameHTTPDuration,
		Help:    "Длительность обработки обращения к служебному интерфейсу.",
		Buckets: prometheus.DefBuckets,
	}, []string{LabelRoute, LabelMethod})

	handler.dlqDepth = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: NameDlqDepth,
		Help: "Глубина очереди необработанных отправок по каналу и состоянию.",
	}, []string{LabelChannel, LabelState})

	handler.pending = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: NameConsumerPending,
		Help: "Число сообщений в очереди потребителя.",
	}, []string{LabelQueue})

	handler.lag = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: NameConsumerLag,
		Help: "Возраст самого старого сообщения в очереди, секунды.",
	}, []string{LabelQueue})

	handler.outboxAge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: NameOutboxOldest,
		Help: "Возраст самого старого неопубликованного обратного события, секунды.",
	})

	registry.MustRegister(
		handler.sent,
		handler.failed,
		handler.retried,
		handler.sendTime,
		handler.httpTotal,
		handler.httpTime,
		handler.dlqDepth,
		handler.pending,
		handler.lag,
		handler.outboxAge,
	)

	return handler
}

// Registry возвращает реестр для экспорта.
func (r *Registry) Registry() *prometheus.Registry {
	return r.registry
}

// ObserveSend учитывает итог попытки отправки: канал, состояние и длительность.
//
// Состояние переводится в один из счётчиков: «отправлено», «отказ» или
// «отложено на повтор»; прочие состояния счётчики не меняют.
func (r *Registry) ObserveSend(channel domain.Channel, status domain.NotificationStatus, duration time.Duration) {
	label := ChannelLabel(channel)

	switch status {
	case domain.NotificationStatusSent:
		r.sent.WithLabelValues(label).Inc()
	case domain.NotificationStatusFailed:
		r.failed.WithLabelValues(label).Inc()
	case domain.NotificationStatusError:
		r.retried.WithLabelValues(label).Inc()
	}

	r.sendTime.WithLabelValues(label).Observe(duration.Seconds())
}

// ObserveHTTP учитывает обращение к служебному интерфейсу.
//
// Шаблон маршрута и метод проходят очистку: сырой путь с идентификатором
// в метки не попадает.
func (r *Registry) ObserveHTTP(route, method string, status int, duration time.Duration) {
	routeLabel := RouteLabel(route)
	methodLabel := MethodLabel(method)

	r.httpTotal.WithLabelValues(routeLabel, methodLabel, StatusLabel(status)).Inc()
	r.httpTime.WithLabelValues(routeLabel, methodLabel).Observe(duration.Seconds())
}

// Apply переносит тяжёлые показатели снимка в реестр.
func (r *Registry) Apply(snapshot Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.dlqDepth.Reset()
	for _, item := range snapshot.DlqDepth {
		r.dlqDepth.WithLabelValues(ChannelLabel(item.Channel), StateLabel(item.State)).Set(item.Value)
	}

	r.pending.Reset()
	r.lag.Reset()
	for _, item := range snapshot.Queues {
		queue := QueueLabel(item.Queue)
		r.pending.WithLabelValues(queue).Set(float64(item.Pending))
		r.lag.WithLabelValues(queue).Set(seconds(item.Lag))
	}

	r.outboxAge.Set(seconds(snapshot.OutboxOldest))
}

// seconds переводит длительность в неотрицательные секунды.
func seconds(value time.Duration) float64 {
	result := value.Seconds()
	if result < 0 {
		return 0
	}

	return result
}
