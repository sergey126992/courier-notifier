package telegram_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/telegram"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// fakeBindings — привязки каналов в памяти для проверок канала.
type fakeBindings struct {
	record  *ports.ChannelBindingRecord
	revoked []int64
}

func (f *fakeBindings) Insert(_ context.Context, _ ports.Querier, record ports.ChannelBindingRecord) (ports.ChannelBindingRecord, error) {
	f.record = &record
	return record, nil
}

func (f *fakeBindings) Verify(_ context.Context, _ ports.Querier, id int64, at time.Time) error {
	if f.record != nil {
		f.record.VerifiedAt = &at
	}
	return nil
}

func (f *fakeBindings) Revoke(_ context.Context, _ ports.Querier, id int64, _ time.Time) error {
	f.revoked = append(f.revoked, id)
	f.record = nil
	return nil
}

func (f *fakeBindings) ListByUser(context.Context, ports.Querier, int64) ([]ports.ChannelBindingRecord, error) {
	return nil, errors.New("операция не используется")
}

func (f *fakeBindings) FindActive(_ context.Context, _ ports.Querier, _ int64, _ domain.Channel) (ports.ChannelBindingRecord, error) {
	if f.record == nil {
		return ports.ChannelBindingRecord{}, fmt.Errorf("%w: привязка", ports.ErrNotFound)
	}
	return *f.record, nil
}

// fixedClock возвращает заданный момент времени.
type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

// activeBinding собирает подтверждённую привязку.
func activeBinding(chatID string) *ports.ChannelBindingRecord {
	verified := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	return &ports.ChannelBindingRecord{
		ID:         7,
		UserID:     10,
		Channel:    domain.ChannelTelegram,
		Address:    chatID,
		VerifiedAt: &verified,
	}
}

// textProvider возвращает заданный текст сообщения.
func textProvider(body string) ports.TextProvider {
	return func(domain.Locale) (ports.ChannelText, error) {
		return ports.ChannelText{Body: body}, nil
	}
}

func TestComposeText(t *testing.T) {
	t.Parallel()

	short := "Заказ №1 отменён.\n\nhttps://example.test/track/KRG-1"
	if got := telegram.ComposeText(short, 4096); got != short {
		t.Errorf("короткий текст изменён: %q", got)
	}

	head := strings.Repeat("очень длинный текст ", 20)
	link := "https://example.test/track/KRG-1"

	long := telegram.ComposeText(head+"\n\n"+link, 120)
	if len([]rune(long)) > 120 {
		t.Errorf("текст длиннее лимита: %d", len([]rune(long)))
	}
	if !strings.HasSuffix(long, link) {
		t.Errorf("ссылка трекинга не сохранена: %q", long)
	}

	onlyLink := telegram.ComposeText(link, 10)
	if onlyLink != link {
		t.Errorf("ссылка длиннее лимита должна остаться целой: %q", onlyLink)
	}

	if got := telegram.ComposeText("   ", 100); got != "" {
		t.Errorf("пустой текст = %q", got)
	}
}

func TestMapError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		err     error
		code    domain.ErrorCode
		retryAt bool
	}{
		{
			name: "лимит частоты",
			err:  &telegram.APIError{Status: 429, RetryAfter: 30 * time.Second, Description: "Too Many Requests"},
			code: domain.ErrorCodeTelegramRateLimited, retryAt: true,
		},
		{
			name: "чат не найден",
			err:  &telegram.APIError{Status: 400, Description: "Bad Request: chat not found"},
			code: domain.ErrorCodeTelegramChatNotFound,
		},
		{
			name: "бот заблокирован",
			err:  &telegram.APIError{Status: 403, Description: "Forbidden: bot was blocked by the user"},
			code: domain.ErrorCodeTelegramChatNotFound,
		},
		{
			name: "неверный токен бота",
			err:  &telegram.APIError{Status: 401, Description: "Unauthorized"},
			code: domain.ErrorCodeTelegramAPIFailed,
		},
		{
			name: "сбой сервиса",
			err:  &telegram.APIError{Status: 502},
			code: domain.ErrorCodeTelegramAPIFailed,
		},
		{
			name: "прочий отказ",
			err:  &telegram.APIError{Status: 400, Description: "Bad Request: message is too long"},
			code: domain.ErrorCodeTelegramRequestRejected,
		},
		{
			name: "нет ответа",
			err:  errors.New("сеть"),
			code: domain.ErrorCodeTelegramAPIFailed,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			mapped := telegram.MapError(testCase.err, now, 45*time.Second)
			class, code, _ := domain.Classify(mapped)
			if code != testCase.code {
				t.Fatalf("код = %s, ожидался %s", code, testCase.code)
			}

			var retry interface{ RetryAfter() time.Time }
			if testCase.retryAt {
				if !errors.As(mapped, &retry) || retry.RetryAfter() != now.Add(30*time.Second) {
					t.Errorf("пауза лимита не передана: %v", mapped)
				}
				if class != domain.AttemptClassInfrastructure {
					t.Errorf("класс = %s", class)
				}
			}
		})
	}
}

func TestSenderWithoutBinding(t *testing.T) {
	t.Parallel()

	bindings := &fakeBindings{}
	bot := telegram.NewFake(ports.BotInfo{})
	sender := telegram.NewSender(telegram.ChannelOptions{
		Bot:      bot,
		Bindings: bindings,
		Clock:    fixedClock{at: time.Now().UTC()},
	})

	err := sender.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider("текст"))
	if !errors.Is(err, domain.ErrChannelUnavailable) {
		t.Fatalf("ожидалась недоступность канала, получено %v", err)
	}
	if len(bot.Sent()) != 0 {
		t.Error("сообщение не должно отправляться без привязки")
	}
}

func TestSenderDeliversAndRevokesChat(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	bindings := &fakeBindings{record: activeBinding("555")}
	bot := telegram.NewFake(ports.BotInfo{})
	sender := telegram.NewSender(telegram.ChannelOptions{
		Bot:          bot,
		Bindings:     bindings,
		Clock:        fixedClock{at: now},
		MessageLimit: 4096,
	})

	if err := sender.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider("Заказ №1")); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	sent := bot.Sent()
	if len(sent) != 1 || sent[0].ChatID != "555" || sent[0].Text != "Заказ №1" {
		t.Fatalf("отправленные сообщения = %+v", sent)
	}

	// Недоступный чат: бизнес-отказ и отзыв привязки.
	bot.FailSend("555", &telegram.APIError{Status: 400, Description: "Bad Request: chat not found"})

	err := sender.Send(context.Background(), ports.ChannelMessage{RecipientID: domain.RecipientID(10)}, textProvider("Заказ №2"))
	_, code, decision := domain.Classify(err)
	if code != domain.ErrorCodeTelegramChatNotFound || decision != domain.DecisionFallback {
		t.Fatalf("код и решение = %s/%s", code, decision)
	}
	if len(bindings.revoked) != 1 || bindings.revoked[0] != 7 {
		t.Errorf("привязка не отозвана: %+v", bindings.revoked)
	}
}
