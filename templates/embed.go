// Package templates содержит тексты сообщений, встроенные в бинарник.
//
// Каталог notifications/<локаль>/ — шаблоны пар «тип события — канал»:
// письмо собирается из subject (текст), body (текст и HTML), push — из body.
// Персональных данных в текстах нет: только номер заказа, статус и ссылка.
package templates

import "embed"

// FS — встроенные тексты сообщений.
//
//go:embed README.md notifications
var FS embed.FS
