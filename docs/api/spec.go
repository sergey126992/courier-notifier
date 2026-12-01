// Package api содержит спецификацию служебного интерфейса сервиса.
//
// Спецификация пишется вручную и сверяется с роутером контрактным тестом:
// расхождение маршрутов ловится проверкой, а не обнаруживается потребителем.
package api

import _ "embed"

// OpenAPISpec — содержимое docs/api/openapi.yaml.
//
//go:embed openapi.yaml
var OpenAPISpec []byte
