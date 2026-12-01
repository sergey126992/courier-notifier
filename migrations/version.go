package migrations

import (
	"fmt"
	"strconv"
	"strings"
)

// versionDelimiter разделяет номер версии и имя файла миграции.
const versionDelimiter = "_"

// MaxVersion возвращает номер последней встроенной миграции.
//
// Готовность сервиса сравнивает его с применённой версией базы: неполная
// схема не пропускает трафик.
func MaxVersion() (int64, error) {
	entries, err := FS.ReadDir(".")
	if err != nil {
		return 0, fmt.Errorf("каталог миграций не прочитан: %w", err)
	}

	var max int64
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}

		version, parseErr := strconv.ParseInt(strings.SplitN(name, versionDelimiter, 2)[0], 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("номер миграции не разобран: %w", parseErr)
		}
		if version > max {
			max = version
		}
	}

	if max == 0 {
		return 0, fmt.Errorf("встроенные миграции отсутствуют")
	}

	return max, nil
}
