package domain

import (
	"fmt"
	"testing"
)

func TestNewFallbackChain(t *testing.T) {
	t.Parallel()

	root, err := NewFallbackChain(nil, 0, 3)
	if err != nil || root.Parent() != nil || root.Depth() != 0 || root.Limit() != 3 {
		t.Fatalf("корневое звено создано неверно: %v", err)
	}

	parent := NotificationID(10)
	child, err := NewFallbackChain(&parent, 1, 3)
	if err != nil || child.Parent() == nil || *child.Parent() != parent || child.Depth() != 1 {
		t.Fatalf("звено цепочки создано неверно: %v", err)
	}

	cases := []struct {
		name   string
		parent *NotificationID
		depth  int
		limit  int
	}{
		{"отрицательная глубина", nil, -1, 3},
		{"нулевой предел", nil, 0, 0},
		{"глубина без ссылки", nil, 1, 3},
		{"ссылка без глубины", &parent, 0, 3},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := NewFallbackChain(testCase.parent, testCase.depth, testCase.limit); err == nil {
				t.Error("некорректная цепочка должна отклоняться")
			}
		})
	}
}

func TestFallbackChainAllows(t *testing.T) {
	t.Parallel()

	root, err := NewFallbackChain(nil, 0, 3)
	if err != nil {
		t.Fatalf("не удалось создать цепочку: %v", err)
	}

	if !root.Allows(ErrChannelUnavailable) {
		t.Error("детерминированный отказ канала должен разрешать замещение")
	}
	if !root.Allows(ErrProviderRejected) {
		t.Error("отказ провайдера должен разрешать замещение")
	}
	if root.Allows(ErrSendFailed) {
		t.Error("инфраструктурный сбой не должен разрешать замещение")
	}
	if root.Allows(fmt.Errorf("неизвестная ошибка")) {
		t.Error("неизвестная ошибка не должна разрешать замещение")
	}
	if root.Allows(nil) {
		t.Error("nil не должен разрешать замещение")
	}

	parent := NotificationID(10)
	nearLimit, err := NewFallbackChain(&parent, 2, 3)
	if err != nil {
		t.Fatalf("не удалось создать цепочку: %v", err)
	}
	if nearLimit.Allows(ErrChannelUnavailable) {
		t.Error("предел глубины должен останавливать замещение")
	}

	belowLimit, err := NewFallbackChain(&parent, 1, 3)
	if err != nil {
		t.Fatalf("не удалось создать цепочку: %v", err)
	}
	if !belowLimit.Allows(ErrChannelUnavailable) {
		t.Error("до предела глубины замещение разрешено")
	}

	single, err := NewFallbackChain(nil, 0, 1)
	if err != nil {
		t.Fatalf("не удалось создать цепочку: %v", err)
	}
	if single.Allows(ErrChannelUnavailable) {
		t.Error("предел 1 должен запрещать замещение")
	}
}
