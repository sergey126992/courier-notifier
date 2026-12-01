package metrics

import (
	nethttp "net/http"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Handler отдаёт показатели в текстовом формате Prometheus 0.0.4.
//
// Обработчик не обращается к базе и брокеру: он сериализует уже посчитанные
// значения реестра.
func (r *Registry) Handler() nethttp.Handler {
	return promhttp.HandlerFor(r.registry, promhttp.HandlerOpts{
		DisableCompression: true,
		EnableOpenMetrics:  false,
		ErrorHandling:      promhttp.HTTPErrorOnError,
		ErrorLog:           nil,
	})
}
