package push

import (
	"context"
	"fmt"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// FakeOptions — поведение фейкового провайдера.
type FakeOptions struct {
	// Transactions — транзакции журнала push.
	Transactions ports.TxBeginner
	// Messages — журнал отправленных сообщений.
	Messages ports.PushRepository
	// Clock — время отправки.
	Clock ports.Clock
	// FailRecipients — получатели с детерминированным отказом.
	FailRecipients []int64
	// UnregisteredTokens — токены, которые провайдер считает отозванными.
	UnregisteredTokens []string
}

// FakeProvider — провайдер push без сети: пишет сообщение в свой журнал.
//
// Детерминированный отказ по получателю и «отозванный» токен настраиваются
// списками, поэтому цепочка замещения проверяется без реального провайдера.
type FakeProvider struct {
	transactions ports.TxBeginner
	messages     ports.PushRepository
	clock        ports.Clock
	rejected     map[int64]struct{}
	unregistered map[string]struct{}
}

var _ ports.PushProvider = (*FakeProvider)(nil)

// NewFakeProvider создаёт фейковый провайдер.
func NewFakeProvider(options FakeOptions) *FakeProvider {
	rejected := make(map[int64]struct{}, len(options.FailRecipients))
	for _, recipient := range options.FailRecipients {
		rejected[recipient] = struct{}{}
	}

	unregistered := make(map[string]struct{}, len(options.UnregisteredTokens))
	for _, token := range options.UnregisteredTokens {
		unregistered[token] = struct{}{}
	}

	return &FakeProvider{
		transactions: options.Transactions,
		messages:     options.Messages,
		clock:        options.Clock,
		rejected:     rejected,
		unregistered: unregistered,
	}
}

// Send записывает сообщение в журнал push или возвращает настроенный отказ.
func (f *FakeProvider) Send(ctx context.Context, message ports.PushProviderMessage) error {
	if _, ok := f.unregistered[message.Token]; ok {
		return domain.ErrDeviceUnregistered
	}

	if _, ok := f.rejected[message.RecipientID.Int64()]; ok {
		return domain.ErrPushProviderRejected
	}

	now := f.clock.Now()
	notificationID := message.NotificationID

	record := ports.PushRecord{
		NotificationID: &notificationID,
		RecipientID:    message.RecipientID,
		Template:       message.Template,
		Body:           message.Body,
		SentAt:         &now,
	}

	if err := f.store(ctx, record); err != nil {
		return domain.ErrSendFailed
	}

	return nil
}

// store пишет сообщение в журнал в собственной транзакции.
func (f *FakeProvider) store(ctx context.Context, record ports.PushRecord) error {
	tx, err := f.transactions.BeginTx(ctx)
	if err != nil {
		return err
	}

	if _, err := f.messages.Insert(ctx, tx, record); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("фиксация журнала push: %w", err)
	}

	return nil
}
