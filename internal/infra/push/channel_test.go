package push_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/push"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// fakeTokens — токены устройств в памяти.
type fakeTokens struct {
	tokens  map[int64][]domain.DeviceToken
	revoked []string
}

func (f *fakeTokens) Upsert(context.Context, ports.Querier, domain.DeviceToken) (domain.DeviceToken, bool, error) {
	return domain.DeviceToken{}, false, errors.New("операция не используется")
}

func (f *fakeTokens) RevokeByToken(_ context.Context, _ ports.Querier, token string, _ time.Time) (domain.DeviceToken, bool, error) {
	f.revoked = append(f.revoked, token)
	return domain.DeviceToken{Token: token}, false, nil
}

func (f *fakeTokens) RevokeByID(context.Context, ports.Querier, int64, time.Time) (domain.DeviceToken, bool, error) {
	return domain.DeviceToken{}, false, errors.New("операция не используется")
}

func (f *fakeTokens) ListActive(_ context.Context, _ ports.Querier, userID domain.RecipientID) ([]domain.DeviceToken, error) {
	return f.tokens[userID.Int64()], nil
}

// stubProvider возвращает заданные результаты по токенам.
type stubProvider struct {
	results map[string]error
	calls   []string
}

func (s *stubProvider) Send(_ context.Context, message ports.PushProviderMessage) error {
	s.calls = append(s.calls, message.Token)
	return s.results[message.Token]
}

// textProvider возвращает текст сообщения.
func textProvider() ports.TextProvider {
	return func(domain.Locale) (ports.ChannelText, error) {
		return ports.ChannelText{Body: "Заказ №1"}, nil
	}
}

func newChannel(tokens *fakeTokens, provider ports.PushProvider) *push.Channel {
	return push.NewChannel(push.ChannelOptions{Tokens: tokens, Provider: provider})
}

func TestChannelWithoutTokens(t *testing.T) {
	t.Parallel()

	channel := newChannel(&fakeTokens{}, &stubProvider{})
	err := channel.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider())
	if !errors.Is(err, domain.ErrPushTokenMissing) {
		t.Fatalf("ожидалась причина отсутствия токена, получено %v", err)
	}

	_, _, decision := domain.Classify(err)
	if decision != domain.DecisionFallback {
		t.Errorf("решение по причине = %s", decision)
	}
}

func TestChannelDeliversToActiveToken(t *testing.T) {
	t.Parallel()

	tokens := &fakeTokens{tokens: map[int64][]domain.DeviceToken{
		10: {{Token: "device-token-one"}, {Token: "device-token-two"}},
	}}
	provider := &stubProvider{results: map[string]error{}}
	channel := newChannel(tokens, provider)

	if err := channel.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider()); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(provider.calls) != 1 || provider.calls[0] != "device-token-one" {
		t.Errorf("вызовы провайдера = %v", provider.calls)
	}
}

func TestChannelRevokesUnregisteredTokenAndContinues(t *testing.T) {
	t.Parallel()

	tokens := &fakeTokens{tokens: map[int64][]domain.DeviceToken{
		10: {{Token: "device-token-old"}, {Token: "device-token-new"}},
	}}
	provider := &stubProvider{results: map[string]error{"device-token-old": domain.ErrDeviceUnregistered}}
	channel := newChannel(tokens, provider)

	if err := channel.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider()); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(tokens.revoked) != 1 || tokens.revoked[0] != "device-token-old" {
		t.Errorf("отозванные токены = %v", tokens.revoked)
	}
	if len(provider.calls) != 2 {
		t.Errorf("вызовы провайдера = %v", provider.calls)
	}
}

func TestChannelBusinessAndInfrastructureFailures(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		result error
		want   error
	}{
		{name: "все токены отозваны", result: domain.ErrDeviceUnregistered, want: domain.ErrDeviceUnregistered},
		{name: "провайдер отклонил", result: domain.ErrPushProviderRejected, want: domain.ErrPushProviderRejected},
		{name: "провайдер недоступен", result: domain.ErrPushProviderUnavailable, want: domain.ErrPushProviderUnavailable},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			tokens := &fakeTokens{tokens: map[int64][]domain.DeviceToken{
				10: {{Token: "device-token-one"}},
			}}
			provider := &stubProvider{results: map[string]error{"device-token-one": testCase.result}}
			channel := newChannel(tokens, provider)

			err := channel.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider())
			if !errors.Is(err, testCase.want) {
				t.Fatalf("ошибка = %v, ожидалась %v", err, testCase.want)
			}
		})
	}
}
