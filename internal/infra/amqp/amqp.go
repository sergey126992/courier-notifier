// Package amqp содержит клиент брокера: объявление топологии, публикатор
// с подтверждением и приём сообщений с переподключением.
package amqp

import (
	"context"
	"errors"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
)

// defaultConnectTimeout ограничивает установку соединения, если настройка
// не задана (например, в проверке по одному адресу).
const defaultConnectTimeout = 5 * time.Second

// errNotConnected — брокер не отвечает. Текст ошибки клиента не
// пробрасывается: он может содержать адрес и параметры подключения.
var errNotConnected = errors.New("не удалось подключиться к брокеру")

// dial открывает соединение с таймаутом и heartbeat из настроек брокера.
func dial(ctx context.Context, cfg config.BrokerConfig) (*amqp091.Connection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	timeout := cfg.ConnectTimeout
	if timeout <= 0 {
		timeout = defaultConnectTimeout
	}
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, context.DeadlineExceeded
		}
		if remaining < timeout {
			timeout = remaining
		}
	}

	conn, err := amqp091.DialConfig(cfg.URL, amqp091.Config{
		Heartbeat: cfg.Heartbeat,
		Dial:      amqp091.DefaultDial(timeout),
	})
	if err != nil {
		return nil, errNotConnected
	}

	return conn, nil
}

// Dial открывает соединение по адресу брокера с настройками по умолчанию.
func Dial(ctx context.Context, url string) (*amqp091.Connection, error) {
	return dial(ctx, config.BrokerConfig{URL: url, ConnectTimeout: defaultConnectTimeout})
}

// Check — короткая проверка доступности брокера без объявления топологии.
type Check struct {
	url string
}

// NewCheck создаёт проверку для указанного адреса брокера.
func NewCheck(url string) *Check {
	return &Check{url: url}
}

// Name возвращает техническое имя проверки.
func (c *Check) Name() string {
	return "broker"
}

// Check открывает и сразу закрывает соединение.
func (c *Check) Check(ctx context.Context) error {
	conn, err := Dial(ctx, c.url)
	if err != nil {
		return err
	}
	defer func() {
		_ = conn.Close()
	}()

	return nil
}
