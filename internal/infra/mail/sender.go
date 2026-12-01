// Package mail реализует канал email поверх SMTP.
//
// Адрес и локаль читаются из контакта получателя в момент отправки: смена
// почты в потоке контактов применяется к ещё не отправленным уведомлениям.
// Адрес и тело письма не попадают ни в журнал, ни в текст ошибки.
package mail

import (
	"context"
	"errors"
	"net/textproto"
	"strings"

	gomail "github.com/wneessen/go-mail"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Sender отправляет письма через SMTP.
type Sender struct {
	cfg      config.SMTPConfig
	contacts ports.ContactRepository
	queries  ports.Querier
}

// NewSender создаёт канал email.
func NewSender(cfg config.SMTPConfig, contacts ports.ContactRepository, queries ports.Querier) *Sender {
	return &Sender{cfg: cfg, contacts: contacts, queries: queries}
}

// Send доставляет письмо получателю.
//
// Нет контакта — бизнес-причина без повтора; таймаут или недоступность
// сервера — инфраструктурная причина; постоянный отказ сервера по адресу —
// бизнес-причина.
func (s *Sender) Send(ctx context.Context, message ports.ChannelMessage, text ports.TextProvider) error {
	contact, err := s.contacts.Find(ctx, s.queries, message.RecipientID.Int64())
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return domain.ErrRecipientUnknown
		}
		return domain.WrapError(domain.ErrSendFailed, err)
	}

	address := strings.TrimSpace(contact.Email)
	if address == "" {
		return domain.ErrRecipientUnknown
	}

	content, err := text(domain.Locale(contact.Locale))
	if err != nil {
		return err
	}

	return s.deliver(ctx, address, content)
}

// deliver выполняет SMTP-вызов с ограничением времени.
func (s *Sender) deliver(ctx context.Context, address string, content ports.ChannelText) error {
	options := []gomail.Option{
		gomail.WithPort(s.cfg.Port),
		gomail.WithTimeout(s.cfg.Timeout),
	}

	switch s.cfg.TLS {
	case config.SMTPTLSStartTLS:
		options = append(options, gomail.WithTLSPolicy(gomail.TLSOpportunistic))
	case config.SMTPTLSTLS:
		options = append(options, gomail.WithSSL())
	default:
		options = append(options, gomail.WithTLSPolicy(gomail.NoTLS))
	}

	client, err := gomail.NewClient(s.cfg.Host, options...)
	if err != nil {
		return domain.WrapError(domain.ErrSendFailed, err)
	}

	message := gomail.NewMsg()
	if err := message.From(s.cfg.From); err != nil {
		return domain.WrapError(domain.ErrProgram, err)
	}
	if err := message.To(address); err != nil {
		return domain.WrapError(domain.ErrProviderRejected, err)
	}

	message.Subject(content.Subject)
	message.SetBodyString(gomail.TypeTextPlain, content.Body)
	if content.HTML != "" {
		message.AddAlternativeString(gomail.TypeTextHTML, content.HTML)
	}

	if err := client.DialAndSendWithContext(ctx, message); err != nil {
		return classifyDelivery(err)
	}

	return nil
}

// classifyDelivery переводит ошибку SMTP в причину домена.
func classifyDelivery(err error) error {
	var sendErr *gomail.SendError
	if errors.As(err, &sendErr) {
		if sendErr.IsTemp() {
			return domain.WrapError(domain.ErrSendFailed, err)
		}
		switch sendErr.Reason {
		case gomail.ErrSMTPMailFrom, gomail.ErrSMTPRcptTo, gomail.ErrSMTPData:
			return domain.WrapError(domain.ErrProviderRejected, err)
		}
	}

	var protocolErr *textproto.Error
	if errors.As(err, &protocolErr) && protocolErr.Code >= 500 && protocolErr.Code < 600 {
		return domain.WrapError(domain.ErrProviderRejected, err)
	}

	return domain.WrapError(domain.ErrSendFailed, err)
}
