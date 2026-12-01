package integration_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
)

var testPool *postgres.Pool

// TestMain один раз готовит тестовую базу: сбрасывает public и применяет миграции.
func TestMain(m *testing.M) {
	dsn := os.Getenv("NOTIFIER_TEST_DATABASE_DSN")
	if dsn != "" {
		if err := prepareTestDatabase(dsn); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	code := m.Run()
	if testPool != nil {
		testPool.Close()
	}
	os.Exit(code)
}

// prepareTestDatabase сбрасывает схему и применяет миграции тестовой базы.
func prepareTestDatabase(dsn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pool, err := postgres.NewPool(ctx, dsn, testDatabaseConfig())
	if err != nil {
		return fmt.Errorf("подготовка тестовой базы: %w", err)
	}
	testPool = pool

	if _, execErr := pool.Exec(ctx, `DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public`); execErr != nil {
		return fmt.Errorf("сброс тестовой схемы: %w", execErr)
	}

	migrator, err := postgres.NewMigrator(ctx, dsn)
	if err != nil {
		return fmt.Errorf("мигратор тестовой базы: %w", err)
	}
	if _, upErr := migrator.Up(ctx); upErr != nil {
		_ = migrator.Close()
		return fmt.Errorf("миграции тестовой базы: %w", upErr)
	}
	_ = migrator.Close()

	return nil
}

func testDatabaseConfig() config.DatabaseConfig {
	return config.DatabaseConfig{
		MaxConns:        10,
		MinConns:        0,
		MaxConnLifetime: time.Minute,
		MaxConnIdleTime: time.Minute,
		ConnectTimeout:  5 * time.Second,
		QueryTimeout:    30 * time.Second,
		ConnectAttempts: 3,
		RetryDelay:      100 * time.Millisecond,
		BatchSize:       50,
	}
}

func requirePool(t *testing.T) *postgres.Pool {
	t.Helper()
	if testPool == nil {
		t.Skip("нет NOTIFIER_TEST_DATABASE_DSN: интеграционные проверки базы пропущены")
	}
	return testPool
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func newUUID(t *testing.T) string {
	t.Helper()
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		t.Fatalf("не удалось получить UUID: %v", err)
	}
	buffer[6] = (buffer[6] & 0x0f) | 0x40
	buffer[8] = (buffer[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buffer[0:4], buffer[4:6], buffer[6:8], buffer[8:10], buffer[10:16])
}

func testNotification(t *testing.T, eventID string, recipient domain.RecipientID, channel domain.Channel, eventType domain.EventType, template domain.Template) domain.Notification {
	t.Helper()

	notification, err := domain.NewNotification(domain.NotificationInput{
		EventID:      domain.EventID(eventID),
		EventType:    eventType,
		OrderID:      domain.OrderID("101"),
		TrackingCode: domain.TrackingCode("TRK-101"),
		RecipientID:  recipient,
		Role:         domain.RecipientRoleSender,
		Channel:      channel,
		Template:     template,
	})
	if err != nil {
		t.Fatalf("не удалось собрать уведомление: %v", err)
	}
	return notification
}

func insertNotification(t *testing.T, pool *postgres.Pool, eventID string, recipient domain.RecipientID, channel domain.Channel, eventType domain.EventType, template domain.Template) domain.Notification {
	t.Helper()

	repository := postgres.NewNotificationRepository(nil)
	saved, err := repository.Insert(testContext(t), pool, testNotification(t, eventID, recipient, channel, eventType, template))
	if err != nil {
		t.Fatalf("вставка уведомления: %v", err)
	}
	return saved
}

// insertDeviceToken регистрирует действующий токен устройства.
func insertDeviceToken(t *testing.T, userID int64) {
	t.Helper()

	requirePool(t)

	token := fmt.Sprintf("test-device-token-%d-abcdef", userID)
	_, _, err := postgres.NewDeviceTokenRepository().Upsert(testContext(t), testPool, domain.DeviceToken{
		UserID:     domain.RecipientID(userID),
		Token:      token,
		Platform:   domain.DevicePlatformAndroid,
		Locale:     domain.LocaleRU,
		AppVersion: "1.0",
		LastSeenAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("регистрация токена устройства: %v", err)
	}
}

func countRows(t *testing.T, pool *postgres.Pool, query string, args ...any) int {
	t.Helper()

	var count int
	if err := pool.QueryRow(testContext(t), query, args...).Scan(&count); err != nil {
		t.Fatalf("подсчёт строк: %v", err)
	}
	return count
}
