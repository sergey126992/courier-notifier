package sending

import (
	htmltemplate "html/template"
	"io/fs"
	"net/url"
	"path"
	"strings"
	texttemplate "text/template"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// TemplateDir — каталог шаблонов внутри встроенного набора.
const TemplateDir = "notifications"

// trackingPlaceholder — подстановка кода в ссылке трекинга.
const trackingPlaceholder = "{tracking_code}"

// Суффиксы файлов шаблонов.
const (
	kindSubject = "subject.txt.tmpl"
	kindText    = "body.txt.tmpl"
	kindHTML    = "body.html.tmpl"
)

// Texts собирает тексты сообщений из шаблонов.
//
// Тексты не содержат персональных данных: только номер заказа, статус и
// ссылка трекинга. HTML экранируется шаблонизатором, отсутствующий ключ —
// ошибка, отсутствующий шаблон — бизнес-причина без повтора.
type Texts struct {
	files       fs.FS
	trackingURL string
}

// NewTexts создаёт сборщик текстов.
func NewTexts(files fs.FS, trackingURL string) *Texts {
	return &Texts{files: files, trackingURL: trackingURL}
}

// TrackingURL подставляет код трекинга в адрес из конфигурации.
func (t *Texts) TrackingURL(code domain.TrackingCode) string {
	return strings.ReplaceAll(t.trackingURL, trackingPlaceholder, url.PathEscape(string(code)))
}

// Render собирает текст сообщения для шаблона домена и локали получателя.
//
// Неподдерживаемая локаль заменяется языком по умолчанию.
func (t *Texts) Render(templateName domain.Template, locale domain.Locale, orderID domain.OrderID, trackingCode domain.TrackingCode, eventType domain.EventType) (ports.ChannelText, error) {
	values := map[string]string{
		"Number":      string(orderID),
		"Status":      eventStatus(eventType),
		"TrackingURL": t.TrackingURL(trackingCode),
	}

	directory := path.Join(TemplateDir, localeDirectory(locale))

	body, err := t.render(path.Join(directory, string(templateName)+"."+kindText), values, false)
	if err != nil {
		return ports.ChannelText{}, err
	}

	text := ports.ChannelText{Body: body}

	switch templateName.Channel() {
	case domain.ChannelEmail:
		subject, err := t.render(path.Join(directory, string(templateName)+"."+kindSubject), values, false)
		if err != nil {
			return ports.ChannelText{}, err
		}
		html, err := t.render(path.Join(directory, string(templateName)+"."+kindHTML), values, true)
		if err != nil {
			return ports.ChannelText{}, err
		}
		text.Subject = subject
		text.HTML = html
	case domain.ChannelPush, domain.ChannelTelegram:
	default:
		// У канала пока нет шаблонов: это бизнес-причина, а не сбой.
		return ports.ChannelText{}, domain.ErrTemplateNotFound
	}

	return text, nil
}

// render выполняет один файл шаблона.
func (t *Texts) render(name string, values map[string]string, isHTML bool) (string, error) {
	content, err := fs.ReadFile(t.files, name)
	if err != nil {
		return "", domain.ErrTemplateNotFound
	}

	var builder strings.Builder

	if isHTML {
		parsed, parseErr := htmltemplate.New(name).Option("missingkey=error").Parse(string(content))
		if parseErr != nil {
			return "", domain.ErrTemplateNotFound
		}
		if executeErr := parsed.Execute(&builder, values); executeErr != nil {
			return "", domain.ErrTemplateNotFound
		}
		return strings.TrimSpace(builder.String()), nil
	}

	parsed, parseErr := texttemplate.New(name).Option("missingkey=error").Parse(string(content))
	if parseErr != nil {
		return "", domain.ErrTemplateNotFound
	}
	if executeErr := parsed.Execute(&builder, values); executeErr != nil {
		return "", domain.ErrTemplateNotFound
	}

	return strings.TrimSpace(builder.String()), nil
}

// localeDirectory выбирает каталог языка: неподдерживаемая локаль — язык по умолчанию.
func localeDirectory(locale domain.Locale) string {
	if locale.Valid() {
		return locale.String()
	}
	return domain.DefaultLocale().String()
}

// eventStatus возвращает часть типа события после точки.
func eventStatus(eventType domain.EventType) string {
	value := eventType.String()
	if position := strings.LastIndex(value, "."); position >= 0 {
		return value[position+1:]
	}
	return value
}
