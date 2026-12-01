package fcm_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/fcm"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// fixedClock возвращает заданный момент времени.
type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

// newProvider собирает провайдер на тестовом сервере.
func newProvider(server *httptest.Server, clock fixedClock) *fcm.Provider {
	return fcm.NewProvider(fcm.ProviderOptions{
		ProjectID:  "kargo-test",
		Endpoint:   server.URL,
		HTTP:       server.Client(),
		Tokens:     fcm.StaticSource{Token: "access-token"},
		Retries:    0,
		RetrySleep: 0,
		Clock:      clock,
	})
}

func TestProviderSendsMessage(t *testing.T) {
	t.Parallel()

	var (
		authorization string
		body          map[string]any
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	clock := fixedClock{at: time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)}
	provider := newProvider(server, clock)

	err := provider.Send(context.Background(), ports.PushProviderMessage{
		NotificationID: domain.NotificationID(15),
		RecipientID:    domain.RecipientID(10),
		Token:          "device-token",
		Template:       domain.TemplateOrderAssignedPush,
		Body:           "Заказ №1",
	})
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if authorization != "Bearer access-token" {
		t.Errorf("заголовок авторизации = %q", authorization)
	}

	message, ok := body["message"].(map[string]any)
	if !ok || message["token"] != "device-token" {
		t.Fatalf("тело запроса = %+v", body)
	}
	data, ok := message["data"].(map[string]any)
	if !ok || data["notification_id"] != "15" || data["template"] != domain.TemplateOrderAssignedPush.String() {
		t.Errorf("данные сообщения = %+v", data)
	}
}

func TestProviderMapsResponses(t *testing.T) {
	t.Parallel()

	clock := fixedClock{at: time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)}

	cases := []struct {
		name    string
		status  int
		body    string
		header  map[string]string
		want    error
		retryAt bool
	}{
		{
			name:   "токен не зарегистрирован",
			status: http.StatusGone,
			body:   `{"error":{"details":[{"errorCode":"UNREGISTERED"}]}}`,
			want:   domain.ErrDeviceUnregistered,
		},
		{
			name:   "отказ без признака отзыва",
			status: http.StatusNotFound,
			body:   `{"error":{"details":[{"errorCode":"OTHER"}]}}`,
			want:   domain.ErrPushProviderRejected,
		},
		{
			name:    "лимит частоты",
			status:  http.StatusTooManyRequests,
			body:    `{}`,
			header:  map[string]string{"Retry-After": "12"},
			want:    domain.ErrPushProviderRateLimited,
			retryAt: true,
		},
		{
			name:   "сбой провайдера",
			status: http.StatusInternalServerError,
			body:   `{}`,
			want:   domain.ErrPushProviderUnavailable,
		},
		{
			name:   "бизнес-отказ",
			status: http.StatusBadRequest,
			body:   `{}`,
			want:   domain.ErrPushProviderRejected,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for name, value := range testCase.header {
					w.Header().Set(name, value)
				}
				w.WriteHeader(testCase.status)
				_, _ = w.Write([]byte(testCase.body))
			}))
			defer server.Close()

			provider := newProvider(server, clock)
			err := provider.Send(context.Background(), ports.PushProviderMessage{Token: "device-token"})
			if !errors.Is(err, testCase.want) {
				t.Fatalf("ошибка = %v, ожидалась %v", err, testCase.want)
			}

			if testCase.retryAt {
				var retry interface{ RetryAfter() time.Time }
				if !errors.As(err, &retry) || !retry.RetryAfter().Equal(clock.at.Add(12*time.Second)) {
					t.Errorf("пауза лимита не передана: %v", err)
				}
			}
		})
	}
}

func TestServiceAccountSourceRequiresCredentials(t *testing.T) {
	t.Parallel()

	source := fcm.NewServiceAccountSource("missing-credentials.json", time.Second)
	_, err := source.AccessToken(context.Background())
	if !errors.Is(err, fcm.ErrCredentials) {
		t.Fatalf("ожидалась ошибка кредитов, получено %v", err)
	}
	if strings.Contains(err.Error(), "missing-credentials") {
		t.Error("путь к файлу кредов попал в текст ошибки")
	}
}
