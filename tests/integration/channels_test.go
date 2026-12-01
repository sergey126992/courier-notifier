package integration_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/infra/push"
	"github.com/sergey126992/courier-notifier/internal/infra/telegram"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/templates"
)

// linkFixture — собранный сценарий привязки Telegram.
type linkFixture struct {
	links   *channels.LinkService
	bot     *telegram.Fake
	handler *telegram.UpdateHandler
}

// newLinkFixture собирает привязку на фейковом боте без сети.
func newLinkFixture(t *testing.T, enabled bool) *linkFixture {
	t.Helper()

	pool := requirePool(t)
	bot := telegram.NewFake(ports.BotInfo{Username: "kargo_test_bot"})
	links := channels.NewLinkService(channels.LinkOptions{
		Transactions: pool,
		Queries:      pool,
		Tokens:       postgres.NewTelegramLinkRepository(),
		Bindings:     postgres.NewChannelBindingRepository(),
		Clock:        clock.New(),
		Enabled:      enabled,
		BotUsername:  "kargo_test_bot",
		TokenTTL:     15 * time.Minute,
	})

	return &linkFixture{
		links: links,
		bot:   bot,
		handler: telegram.NewUpdateHandler(telegram.UpdateOptions{
			Links:  links,
			Bot:    bot,
			Logger: eventLogger(),
		}),
	}
}

// startToken выпускает ссылку привязки и возвращает одноразовый токен.
func startToken(t *testing.T, links *channels.LinkService, userID int64) string {
	t.Helper()

	start, err := links.Start(testContext(t), domain.RecipientID(userID))
	if err != nil {
		t.Fatalf("выпуск ссылки привязки: %v", err)
	}

	const marker = "?start="
	position := strings.Index(start.DeepLink, marker)
	if position < 0 {
		t.Fatalf("ссылка без одноразового токена: %q", start.DeepLink)
	}
	if !start.ExpiresAt.After(time.Now()) {
		t.Fatalf("срок действия ссылки в прошлом: %s", start.ExpiresAt)
	}

	return start.DeepLink[position+len(marker):]
}

// telegramScenario собирает сценарий отправки с каналом Telegram.
func telegramScenario(t *testing.T, bot ports.TelegramBot, fallbackCodes []domain.ErrorCode) *sending.Scenario {
	t.Helper()

	pool := requirePool(t)
	backoff, err := domain.NewBackoff([]time.Duration{time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}
	clockSource := clock.New()

	return sending.NewScenario(sending.Options{
		Queries:       pool,
		Transactions:  pool,
		Notifications: postgres.NewNotificationRepository(pool),
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelTelegram: telegram.NewSender(telegram.ChannelOptions{
				Bot:               bot,
				Bindings:          postgres.NewChannelBindingRepository(),
				Queries:           pool,
				Clock:             clockSource,
				Logger:            eventLogger(),
				MessageLimit:      domain.DefaultTelegramMessageLimit,
				DefaultRetryAfter: 30 * time.Second,
			}),
		},
		Texts:        sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:      backoff,
		Clock:        clockSource,
		MessageLimit: 200,
		Hooks:        finalizeHooks(),
		Fallback: sending.FallbackOptions{
			DepthLimit: 3,
			Codes:      fallbackCodes,
			Planner:    newPreferenceResolver(t),
			Dedup:      postgres.NewDedupRepository(),
		},
	})
}

func TestTelegramLinkAndSend(t *testing.T) {
	requirePool(t)
	fixture := newLinkFixture(t, true)
	pool := requirePool(t)
	userID := nextOrderID()

	plain := startToken(t, fixture.links, userID)

	// В базе только хеш: открытого значения нет.
	var hash string
	if err := pool.QueryRow(testContext(t),
		`SELECT token_hash FROM telegram_link_tokens WHERE user_id = $1`, userID).Scan(&hash); err != nil {
		t.Fatalf("чтение хеша токена: %v", err)
	}
	if hash != domain.HashTelegramLinkToken(plain) {
		t.Error("в базе не хеш одноразового токена")
	}

	result, err := fixture.handler.Handle(testContext(t), ports.BotUpdate{ChatID: "777", Text: "/start " + plain})
	if err != nil || result != telegram.UpdateLinked {
		t.Fatalf("подтверждение привязки: %s, %v", result, err)
	}

	binding, err := fixture.links.Binding(testContext(t), domain.RecipientID(userID))
	if err != nil {
		t.Fatalf("активная привязка: %v", err)
	}
	if binding.Address != "777" || binding.VerifiedAt == nil {
		t.Fatalf("привязка = %+v", binding)
	}

	// Повторный /start тем же токеном отклоняется и второй привязки не даёт.
	if result, _ := fixture.handler.Handle(testContext(t), ports.BotUpdate{ChatID: "777", Text: "/start " + plain}); result != telegram.UpdateRejected {
		t.Errorf("повтор токена = %s, ожидался rejected", result)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM channel_bindings WHERE user_id = $1`, userID); got != 1 {
		t.Fatalf("привязок %d, ожидалась 1", got)
	}

	// Отправка в канал идёт в чат привязки.
	scenario := telegramScenario(t, fixture.bot, nil)
	notification := insertNotification(t, pool, newUUID(t), domain.RecipientID(userID),
		domain.ChannelTelegram, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledTelegram)

	status, err := scenario.Send(testContext(t), notification.ID)
	if err != nil || status != domain.NotificationStatusSent {
		t.Fatalf("отправка Telegram: %s, %v", status, err)
	}

	sent := fixture.bot.Sent()
	var delivered *telegram.SentMessage
	for index := range sent {
		if strings.Contains(sent[index].Text, "Отследить") {
			delivered = &sent[index]
		}
	}
	if delivered == nil {
		t.Fatalf("сообщение уведомления не отправлено: %+v", sent)
	}
	if delivered.ChatID != "777" || !strings.Contains(delivered.Text, "TRK-101") {
		t.Errorf("сообщение уведомления = %+v", delivered)
	}

	// Отвязка сохраняет историю и делает канал недоступным.
	if opErr := fixture.links.Revoke(testContext(t), domain.RecipientID(userID)); opErr != nil {
		t.Fatalf("отвязка: %v", opErr)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM channel_bindings WHERE user_id = $1 AND revoked_at IS NOT NULL`, userID); got != 1 {
		t.Fatalf("история привязки не сохранена: %d", got)
	}

	eventID := newUUID(t)
	failed := insertNotification(t, pool, eventID, domain.RecipientID(userID),
		domain.ChannelTelegram, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledTelegram)

	status, err = scenario.Send(testContext(t), failed.ID)
	if err != nil || status != domain.NotificationStatusFailed {
		t.Fatalf("отправка без привязки: %s, %v", status, err)
	}
	journal := journalRows(t, eventID)
	if len(journal) != 1 || journal[0].lastError != domain.ErrorCodeChannelUnavailable.String() {
		t.Fatalf("строка без привязки = %+v", journal)
	}

	// Повторная привязка после отвязки разрешена: история не мешает.
	again := startToken(t, fixture.links, userID)
	if result, opErr := fixture.handler.Handle(testContext(t), ports.BotUpdate{ChatID: "778", Text: "/start " + again}); opErr != nil || result != telegram.UpdateLinked {
		t.Fatalf("повторная привязка: %s, %v", result, opErr)
	}
	rebound, err := fixture.links.Binding(testContext(t), domain.RecipientID(userID))
	if err != nil || rebound.Address != "778" {
		t.Fatalf("привязка после отвязки: %+v, %v", rebound, err)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM channel_bindings WHERE user_id = $1`, userID); got != 2 {
		t.Fatalf("история привязок %d, ожидалось 2", got)
	}
}

func TestTelegramLinkTokenRules(t *testing.T) {
	requirePool(t)
	fixture := newLinkFixture(t, true)
	userID := nextOrderID()

	// Повторный выпуск аннулирует прежнюю ссылку.
	first := startToken(t, fixture.links, userID)
	second := startToken(t, fixture.links, userID)

	if _, err := fixture.links.Confirm(testContext(t), first, "900"); !errors.Is(err, domain.ErrTelegramLinkInvalid) {
		t.Fatalf("старый токен должен отклоняться: %v", err)
	}
	if _, err := fixture.links.Confirm(testContext(t), second, "900"); err != nil {
		t.Fatalf("действующий токен должен подтверждаться: %v", err)
	}

	// Истёкший токен — отдельная причина.
	expired := "expired-token-value"
	token, err := domain.NewTelegramLinkToken(domain.RecipientID(nextOrderID()), domain.HashTelegramLinkToken(expired), time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("токен не создан: %v", err)
	}
	if _, err := postgres.NewTelegramLinkRepository().Insert(testContext(t), requirePool(t), token); err != nil {
		t.Fatalf("вставка истёкшего токена: %v", err)
	}
	if _, err := fixture.links.Confirm(testContext(t), expired, "901"); !errors.Is(err, domain.ErrTelegramLinkExpired) {
		t.Fatalf("истёкший токен должен отклоняться: %v", err)
	}

	// Отвязка без привязки — понятная причина.
	if err := fixture.links.Revoke(testContext(t), domain.RecipientID(nextOrderID())); !errors.Is(err, domain.ErrTelegramBindingAbsent) {
		t.Fatalf("отвязка без привязки: %v", err)
	}

	// Выключенный канал не выпускает ссылку.
	disabled := newLinkFixture(t, false)
	if _, err := disabled.links.Start(testContext(t), domain.RecipientID(userID)); !errors.Is(err, domain.ErrTelegramChannelDisabled) {
		t.Fatalf("выключенный канал должен отклонять выпуск: %v", err)
	}
}

func TestTelegramWebhook(t *testing.T) {
	requirePool(t)
	fixture := newLinkFixture(t, true)
	webhook := telegram.NewWebhook(telegram.WebhookOptions{
		Handler: fixture.handler,
		Secret:  "s3cret-value",
		Logger:  eventLogger(),
	})

	result := webhook.Serve(testContext(t), "wrong", []byte(`{}`))
	if result.Status != telegram.WebhookForbidden || result.Code != domain.ErrorCodeTelegramWebhookSecret {
		t.Fatalf("неверный секрет = %+v", result)
	}

	userID := nextOrderID()
	plain := startToken(t, fixture.links, userID)
	body := fmt.Sprintf(`{"update_id":1,"message":{"text":"/start %s","chat":{"id":778}}}`, plain)

	if result := webhook.Serve(testContext(t), "s3cret-value", []byte(body)); result.Status != telegram.WebhookOK {
		t.Fatalf("вебхук не принял апдейт: %+v", result)
	}

	binding, err := fixture.links.Binding(testContext(t), domain.RecipientID(userID))
	if err != nil || binding.Address != "778" {
		t.Fatalf("привязка через вебхук: %+v, %v", binding, err)
	}

	// Нечитаемое тело не превращается в повтор.
	if result := webhook.Serve(testContext(t), "s3cret-value", []byte("не json")); result.Status != telegram.WebhookOK {
		t.Fatalf("нечитаемое тело = %+v", result)
	}
}

func TestDeviceTokenLifecycle(t *testing.T) {
	requirePool(t)
	pool := requirePool(t)
	service := channels.NewDeviceService(channels.DeviceOptions{
		Transactions: pool,
		Tokens:       postgres.NewDeviceTokenRepository(),
		Clock:        clock.New(),
	})
	userID := nextOrderID()
	token := fmt.Sprintf("device-token-lifecycle-%d", userID)

	first, created, err := service.Register(testContext(t), channels.DeviceInput{
		UserID: domain.RecipientID(userID), Token: token, Platform: domain.DevicePlatformAndroid, Locale: "ru", AppVersion: "1.0",
	})
	if err != nil || !created {
		t.Fatalf("регистрация токена: %v, создана %v", err, created)
	}
	if first.Fingerprint == "" || strings.Contains(first.Fingerprint, token) {
		t.Fatalf("отпечаток токена = %q", first.Fingerprint)
	}

	// Повторная регистрация обновляет строку, а не создаёт вторую.
	if _, created, opErr := service.Register(testContext(t), channels.DeviceInput{
		UserID: domain.RecipientID(userID), Token: token, Platform: domain.DevicePlatformIOS, Locale: "ru", AppVersion: "2.0",
	}); opErr != nil || created {
		t.Fatalf("повторная регистрация: %v, создана %v", opErr, created)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM device_tokens WHERE user_id = $1`, userID); got != 1 {
		t.Fatalf("строк токена %d, ожидалась 1", got)
	}

	active, err := postgres.NewDeviceTokenRepository().ListActive(testContext(t), pool, domain.RecipientID(userID))
	if err != nil || len(active) != 1 || active[0].Platform != domain.DevicePlatformIOS {
		t.Fatalf("действующие токены = %+v, %v", active, err)
	}

	if _, already, opErr := service.Revoke(testContext(t), token); opErr != nil || already {
		t.Fatalf("отзыв токена: %v, уже отозван %v", opErr, already)
	}
	if _, already, opErr := service.Revoke(testContext(t), token); opErr != nil || !already {
		t.Fatalf("повторный отзыв: %v, уже отозван %v", opErr, already)
	}

	active, err = postgres.NewDeviceTokenRepository().ListActive(testContext(t), pool, domain.RecipientID(userID))
	if err != nil || len(active) != 0 {
		t.Fatalf("после отзыва токенов %d, %v", len(active), err)
	}

	if _, _, err := service.Revoke(testContext(t), "unknown-device-token-abcdef"); !errors.Is(err, domain.ErrDeviceTokenUnknown) {
		t.Fatalf("неизвестный токен: %v", err)
	}
	if _, _, err := service.Register(testContext(t), channels.DeviceInput{
		UserID: domain.RecipientID(userID), Token: "short", Platform: domain.DevicePlatformWeb,
	}); !errors.Is(err, domain.ErrDeviceTokenInvalid) {
		t.Fatalf("неверный токен: %v", err)
	}
}

func TestPushUnregisteredTokenTriggersFallback(t *testing.T) {
	requirePool(t)
	pool := requirePool(t)

	recipient := nextOrderID()
	insertContact(t, postgres.NewContactRepository(), recipient, "push-fallback@example.test")

	token := fmt.Sprintf("unregistered-device-token-%d", recipient)
	if _, _, err := postgres.NewDeviceTokenRepository().Upsert(testContext(t), pool, domain.DeviceToken{
		UserID:     domain.RecipientID(recipient),
		Token:      token,
		Platform:   domain.DevicePlatformAndroid,
		Locale:     domain.LocaleRU,
		LastSeenAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("регистрация токена: %v", err)
	}

	clockSource := clock.New()
	backoff, err := domain.NewBackoff([]time.Duration{time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	scenario := sending.NewScenario(sending.Options{
		Queries:       pool,
		Transactions:  pool,
		Notifications: postgres.NewNotificationRepository(pool),
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelPush: push.NewChannel(push.ChannelOptions{
				Tokens:  postgres.NewDeviceTokenRepository(),
				Queries: pool,
				Provider: push.NewFakeProvider(push.FakeOptions{
					Transactions:       pool,
					Messages:           postgres.NewPushRepository(),
					Clock:              clockSource,
					UnregisteredTokens: []string{token},
				}),
				Clock:  clockSource,
				Logger: eventLogger(),
			}),
		},
		Texts:        sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:      backoff,
		Clock:        clockSource,
		MessageLimit: 200,
		Hooks:        finalizeHooks(),
		Fallback: sending.FallbackOptions{
			DepthLimit: 3,
			Codes:      []domain.ErrorCode{domain.ErrorCodeDeviceUnregistered},
			Planner:    newPreferenceResolver(t),
			Dedup:      postgres.NewDedupRepository(),
		},
	})

	eventID := newUUID(t)
	notification := insertNotification(t, pool, eventID, domain.RecipientID(recipient),
		domain.ChannelPush, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledPush)

	status, err := scenario.Send(testContext(t), notification.ID)
	if err != nil || status != domain.NotificationStatusFailed {
		t.Fatalf("отправка push: %s, %v", status, err)
	}

	journal := journalRows(t, eventID)
	if len(journal) != 2 {
		t.Fatalf("строк журнала %d, ожидалось 2: %+v", len(journal), journal)
	}
	if journal[0].channel != "push" || journal[0].lastError != domain.ErrorCodeDeviceUnregistered.String() {
		t.Fatalf("строка push = %+v", journal[0])
	}
	if journal[1].channel != "email" || journal[1].status != "created" || journal[1].fallbackFrom == nil {
		t.Fatalf("строка замещения = %+v", journal[1])
	}

	// Токен отозван провайдером и больше не действует.
	if active, opErr := postgres.NewDeviceTokenRepository().ListActive(testContext(t), pool, domain.RecipientID(recipient)); opErr != nil || len(active) != 0 {
		t.Fatalf("действующие токены после отзыва = %d, %v", len(active), opErr)
	}

	// Доступность push изменилась: канал выпал из набора получателя.
	resolver := newPreferenceResolver(t)
	resolved, err := resolver.Resolve(context.Background(), pool, domain.RecipientID(recipient), domain.EventTypeOrderAssigned, domain.RecipientRoleSender, false)
	if err != nil {
		t.Fatalf("подбор каналов: %v", err)
	}
	if channel, ok := resolved.UnavailableChannel(); !resolved.Empty() || !ok || channel != domain.ChannelPush {
		t.Fatalf("push должен быть недоступен: %+v", resolved.Channels())
	}
}
