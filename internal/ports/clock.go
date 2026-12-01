package ports

import "github.com/sergey126992/courier-notifier/internal/domain"

// Clock — порт текущего момента времени.
//
// Сценарии используют ports.Clock; домен объявляет сам интерфейс,
// чтобы не зависеть от слоя портов.
type Clock = domain.Clock
