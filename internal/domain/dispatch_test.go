package domain

import (
	"errors"
	"slices"
	"testing"
)

func TestNewDispatchRules(t *testing.T) {
	t.Parallel()

	rules, err := NewDispatchRules([]EventType{EventTypeOrderDelivered}, []Channel{ChannelPush})
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !rules.IsCritical(EventTypeOrderDelivered) || rules.IsCritical(EventTypeOrderCreated) {
		t.Error("критичность события определена неверно")
	}
	if !rules.DefersQuietHours(ChannelPush) {
		t.Error("push должен откладываться окном")
	}
	if rules.DefersQuietHours(ChannelEmail) || rules.DefersQuietHours(ChannelTelegram) {
		t.Error("email не откладывается, а telegram не задан в правилах")
	}

	cases := []struct {
		name     string
		critical []EventType
		quiet    []Channel
	}{
		{name: "неизвестное событие", critical: []EventType{"order.unknown"}},
		{name: "неизвестный канал", quiet: []Channel{"sms"}},
		{name: "email в окне", quiet: []Channel{ChannelEmail}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, buildErr := NewDispatchRules(testCase.critical, testCase.quiet); !errors.Is(buildErr, ErrInvalidValue) {
				t.Errorf("ожидалась ошибка значения, получено %v", buildErr)
			}
		})
	}

	duplicated, err := NewDispatchRules(nil, []Channel{ChannelPush, ChannelPush})
	if err != nil || !slices.Equal(duplicated.quiet, []Channel{ChannelPush}) {
		t.Errorf("каналы окна не дедуплицированы: %v", err)
	}
}
