package http

import spec "github.com/sergey126992/courier-notifier/docs/api"

// openAPISpec возвращает спецификацию служебного интерфейса.
func openAPISpec() []byte { return spec.OpenAPISpec }
