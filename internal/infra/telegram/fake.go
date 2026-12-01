package telegram

import (
	"context"
	"sync"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// SentMessage — отправленное фейковым ботом сообщение.
type SentMessage struct {
	// ChatID — чат доставки.
	ChatID string
	// Text — текст сообщения.
	Text string
}

// Fake — фейковый клиент Bot API для тестов и демонстрации без сети.
type Fake struct {
	mu       sync.Mutex
	updates  []ports.BotUpdate
	sent     []SentMessage
	failures map[string]error
	me       ports.BotInfo
	nextID   int64
}

var _ ports.TelegramBot = (*Fake)(nil)

// NewFake создаёт фейковый клиент.
func NewFake(me ports.BotInfo) *Fake {
	return &Fake{me: me, failures: make(map[string]error)}
}

// Queue добавляет апдейт в очередь выдачи.
func (f *Fake) Queue(chatID, text string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nextID++
	f.updates = append(f.updates, ports.BotUpdate{UpdateID: f.nextID, ChatID: chatID, Text: text})

	return f.nextID
}

// FailSend задаёт детерминированный отказ отправки в чат.
func (f *Fake) FailSend(chatID string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failures[chatID] = err
}

// Sent возвращает копию отправленных сообщений.
func (f *Fake) Sent() []SentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]SentMessage(nil), f.sent...)
}

// Updates возвращает копию необработанных апдейтов.
func (f *Fake) Updates() []ports.BotUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]ports.BotUpdate(nil), f.updates...)
}

// GetUpdates выдаёт накопленные апдейты начиная со смещения.
func (f *Fake) GetUpdates(_ context.Context, offset *int64, _ int, _ int) ([]ports.BotUpdate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var result []ports.BotUpdate
	for _, update := range f.updates {
		if offset != nil && update.UpdateID < *offset {
			continue
		}
		result = append(result, update)
	}
	f.updates = nil

	return result, nil
}

// SendMessage записывает сообщение или возвращает заданный отказ.
func (f *Fake) SendMessage(_ context.Context, chatID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err, ok := f.failures[chatID]; ok {
		return err
	}

	f.sent = append(f.sent, SentMessage{ChatID: chatID, Text: text})

	return nil
}

// GetMe возвращает заданные сведения о боте.
func (f *Fake) GetMe(context.Context) (ports.BotInfo, error) {
	return f.me, nil
}
