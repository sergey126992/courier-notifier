package http_test

import (
	"encoding/json"
	nethttp "net/http"
	"sort"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	apispec "github.com/sergey126992/courier-notifier/docs/api"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

// loadSpec загружает и проверяет спецификацию служебного интерфейса.
func loadSpec(t *testing.T) *openapi3.T {
	t.Helper()

	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData(apispec.OpenAPISpec)
	if err != nil {
		t.Fatalf("спецификация не разобрана: %v", err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		t.Fatalf("спецификация недействительна: %v", err)
	}

	return doc
}

// specRoutes перечисляет операции спецификации в виде «МЕТОД /путь».
func specRoutes(doc *openapi3.T) []string {
	routes := make([]string, 0, len(doc.Paths.Map()))
	for path, item := range doc.Paths.Map() {
		for method := range item.Operations() {
			routes = append(routes, strings.ToUpper(method)+" "+path)
		}
	}
	sort.Strings(routes)

	return routes
}

// normalizePath приводит путь спецификации к виду маршрутизатора.
func normalizePath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			segments[i] = ":" + strings.Trim(segment, "{}")
		}
	}

	return strings.Join(segments, "/")
}

// routerRoutes перечисляет зарегистрированные маршруты в виде «МЕТОД /путь».
func routerRoutes(t *testing.T) []string {
	t.Helper()

	router := newAPIRouter(t, nil)
	routes := make([]string, 0, len(router.Routes()))
	for _, route := range router.Routes() {
		routes = append(routes, route.Method+" "+route.Path)
	}
	sort.Strings(routes)

	return routes
}

func TestSpecAndRouterAgree(t *testing.T) {
	t.Parallel()

	doc := loadSpec(t)
	documented := make([]string, 0, len(doc.Paths.Map()))
	for _, route := range specRoutes(doc) {
		parts := strings.SplitN(route, " ", 2)
		documented = append(documented, parts[0]+" "+normalizePath(parts[1]))
	}
	sort.Strings(documented)

	registered := routerRoutes(t)

	if strings.Join(documented, ",") != strings.Join(registered, ",") {
		t.Fatalf("маршруты расходятся со спецификацией:\nдокумент: %v\nроутер: %v", documented, registered)
	}
}

func TestSpecDefinesRequiredResponses(t *testing.T) {
	t.Parallel()

	doc := loadSpec(t)

	for path, item := range doc.Paths.Map() {
		for method, operation := range item.Operations() {
			if operation.Responses == nil || operation.Responses.Len() == 0 {
				t.Fatalf("%s %s: не описаны ответы", strings.ToUpper(method), path)
			}
			if operation.Summary == "" {
				t.Errorf("%s %s: нет краткого описания", strings.ToUpper(method), path)
			}
			described := false
			for code, response := range operation.Responses.Map() {
				if response.Value == nil || response.Value.Description == nil || *response.Value.Description == "" {
					t.Errorf("%s %s %s: нет описания ответа", strings.ToUpper(method), path, code)
				}
				if strings.HasPrefix(code, "2") {
					described = true
				}
			}
			if !described {
				t.Errorf("%s %s: нет успешного ответа", strings.ToUpper(method), path)
			}
		}
	}
}

// validateBody проверяет тело ответа по схеме спецификации.
func validateBody(t *testing.T, doc *openapi3.T, path, method string, status int, body []byte) {
	t.Helper()

	item := doc.Paths.Value(path)
	if item == nil {
		t.Fatalf("в спецификации нет пути %q", path)
	}
	operation := item.GetOperation(strings.ToUpper(method))
	if operation == nil {
		t.Fatalf("в спецификации нет операции %s %s", method, path)
	}
	response := operation.Responses.Status(status)
	if response == nil || response.Value == nil {
		t.Fatalf("%s %s: нет ответа %d", method, path, status)
	}
	content := response.Value.Content["application/json"]
	if content == nil || content.Schema == nil {
		t.Fatalf("%s %s: нет схемы JSON для ответа %d", method, path, status)
	}

	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("%s %s: тело не является JSON: %v", method, path, err)
	}
	if err := content.Schema.Value.VisitJSON(value); err != nil {
		t.Fatalf("%s %s: ответ не соответствует схеме: %v", method, path, err)
	}
}

func TestActualResponsesMatchSchemas(t *testing.T) {
	t.Parallel()

	doc := loadSpec(t)
	router := newAPIRouter(t, func(options *transport.Options) {
		options.Notifications = &fakeJournal{rows: []domain.Notification{sampleNotification()}}
		options.PushMessages = &fakePush{rows: []ports.PushRecord{samplePushRecord()}}
		options.Dlq = &fakeDlq{rows: []ports.DlqRecord{sampleDlqRecord()}}
	})

	cases := []struct {
		method string
		path   string
		call   string
		status int
	}{
		{nethttp.MethodGet, "/api/v1/notifications", "/api/v1/notifications", nethttp.StatusOK},
		{nethttp.MethodGet, "/api/v1/push-messages", "/api/v1/push-messages", nethttp.StatusOK},
		{nethttp.MethodGet, "/api/v1/dlq", "/api/v1/dlq", nethttp.StatusOK},
		{nethttp.MethodGet, "/api/v1/preferences", "/api/v1/preferences?user_id=55", nethttp.StatusOK},
		{
			nethttp.MethodPost,
			"/api/v1/channel-bindings/telegram/start",
			"/api/v1/channel-bindings/telegram/start",
			nethttp.StatusCreated,
		},
	}

	for _, testCase := range cases {
		body := "{}"
		if testCase.method == nethttp.MethodPost {
			body = `{"user_id":55}`
		}

		recorder := doCall(router, testCase.method, testCase.call, body, testToken)
		if recorder.Code != testCase.status {
			t.Fatalf("%s %s: код = %d, тело: %s", testCase.method, testCase.call, recorder.Code, recorder.Body.String())
		}
		validateBody(t, doc, testCase.path, testCase.method, recorder.Code, recorder.Body.Bytes())
	}
}

func TestProblemBodyMatchesSchema(t *testing.T) {
	t.Parallel()

	doc := loadSpec(t)
	schema := doc.Components.Schemas["Problem"]
	if schema == nil || schema.Value == nil {
		t.Fatal("в спецификации нет схемы Problem")
	}

	router := newAPIRouter(t, nil)
	recorder := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", "")
	if recorder.Code != nethttp.StatusUnauthorized {
		t.Fatalf("код = %d", recorder.Code)
	}

	var value any
	if err := json.Unmarshal(recorder.Body.Bytes(), &value); err != nil {
		t.Fatalf("тело не является JSON: %v", err)
	}
	if err := schema.Value.VisitJSON(value); err != nil {
		t.Fatalf("ошибка не соответствует схеме Problem: %v", err)
	}
}

// samplePushRecord собирает сообщение журнала push для ответов.
func samplePushRecord() ports.PushRecord {
	return ports.PushRecord{
		ID:       5,
		Template: domain.Template("order_created_push"),
		Body:     "Заказ 101 создан",
	}
}
