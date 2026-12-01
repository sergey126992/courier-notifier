package sending_test

import (
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/templates"
)

// trackingURL — подстановка ссылки трекинга в проверках.
const trackingURL = "https://example.test/track/{tracking_code}"

// newTexts создаёт сборщик текстов на встроенном каталоге.
func newTexts() *sending.Texts {
	return sending.NewTexts(templates.FS, trackingURL)
}

// pairs — поддерживаемые пары «событие — канал».
var pairs = []struct {
	template domain.Template
	channel  domain.Channel
}{
	{domain.TemplateOrderCreatedEmail, domain.ChannelEmail},
	{domain.TemplateOrderPickedUpEmail, domain.ChannelEmail},
	{domain.TemplateOrderDeliveredEmail, domain.ChannelEmail},
	{domain.TemplateOrderFailedEmail, domain.ChannelEmail},
	{domain.TemplateOrderCancelledEmail, domain.ChannelEmail},
	{domain.TemplateOrderAssignedPush, domain.ChannelPush},
	{domain.TemplateOrderDeliveredPush, domain.ChannelPush},
	{domain.TemplateOrderCancelledPush, domain.ChannelPush},
	{domain.TemplateOrderCreatedTelegram, domain.ChannelTelegram},
	{domain.TemplateOrderAssignedTelegram, domain.ChannelTelegram},
	{domain.TemplateOrderPickedUpTelegram, domain.ChannelTelegram},
	{domain.TemplateOrderDeliveredTelegram, domain.ChannelTelegram},
	{domain.TemplateOrderFailedTelegram, domain.ChannelTelegram},
	{domain.TemplateOrderCancelledTelegram, domain.ChannelTelegram},
}

func TestRenderAllPairs(t *testing.T) {
	t.Parallel()

	texts := newTexts()

	for _, pair := range pairs {
		t.Run(string(pair.template), func(t *testing.T) {
			t.Parallel()

			text, err := texts.Render(pair.template, domain.LocaleRU, domain.OrderID("4242"), domain.TrackingCode("KRG-1"), pair.template.EventType())
			if err != nil {
				t.Fatalf("текст не собран: %v", err)
			}
			if !strings.Contains(text.Body, "4242") || !strings.Contains(text.Body, "KRG-1") {
				t.Errorf("в теле нет номера или ссылки: %q", text.Body)
			}
			if strings.Contains(text.Body, "@") {
				t.Errorf("в тексте похоже на адрес почты: %q", text.Body)
			}

			if pair.channel == domain.ChannelEmail {
				if text.Subject == "" || text.HTML == "" {
					t.Error("письмо без темы или HTML-варианта")
				}
				if !strings.Contains(text.Subject, "4242") {
					t.Errorf("в теме нет номера заказа: %q", text.Subject)
				}
			} else if text.Subject != "" || text.HTML != "" {
				t.Error("push не должен содержать тему и HTML")
			}
		})
	}
}

func TestRenderUnknownLocaleFallsBack(t *testing.T) {
	t.Parallel()

	text, err := newTexts().Render(domain.TemplateOrderCreatedEmail, domain.Locale("de"), domain.OrderID("7"), domain.TrackingCode("KRG-7"), domain.EventTypeOrderCreated)
	if err != nil {
		t.Fatalf("текст не собран: %v", err)
	}
	if !strings.Contains(text.Body, "Заказ") {
		t.Errorf("нет текста языка по умолчанию: %q", text.Body)
	}
}

func TestRenderMissingTemplateIsBusinessError(t *testing.T) {
	t.Parallel()

	// Пары без файла шаблона: канал push не предусмотрен для этих событий.
	cases := []domain.Template{
		domain.Template("order_picked_up_push"),
		domain.Template("order_created_push"),
	}

	for _, templateName := range cases {
		_, err := newTexts().Render(templateName, domain.LocaleRU, domain.OrderID("1"), domain.TrackingCode("K"), "")
		if !errors.Is(err, domain.ErrTemplateNotFound) {
			t.Errorf("%s: ожидалась бизнес-причина, получено: %v", templateName, err)
		}
	}
}

func TestRenderEscapesHTML(t *testing.T) {
	t.Parallel()

	texts := sending.NewTexts(templates.FS, "https://example.test/?c={tracking_code}")

	text, err := texts.Render(domain.TemplateOrderCreatedEmail, domain.LocaleRU, domain.OrderID("1"), domain.TrackingCode(`a<script>alert(1)</script>`), domain.EventTypeOrderCreated)
	if err != nil {
		t.Fatalf("текст не собран: %v", err)
	}
	if strings.Contains(text.HTML, "<script>") {
		t.Errorf("HTML не экранирован: %s", text.HTML)
	}
}

// TestTemplatesContainNoPersonalData — тест-страж каталога шаблонов.
func TestTemplatesContainNoPersonalData(t *testing.T) {
	t.Parallel()

	emailPattern := regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	phonePattern := regexp.MustCompile(`\+?\d[\d\s().\-]{7,}\d`)

	err := fs.WalkDir(templates.FS, sending.TemplateDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}

		content, readErr := fs.ReadFile(templates.FS, path)
		if readErr != nil {
			return readErr
		}

		if emailPattern.Match(content) {
			t.Errorf("%s: найден фрагмент адреса почты", path)
		}
		if phonePattern.Match(content) {
			t.Errorf("%s: найден фрагмент телефона", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("каталог шаблонов не прочитан: %v", err)
	}
}
