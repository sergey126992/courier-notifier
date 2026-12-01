package compare

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// WriteText пишет отчёт человеку: только идентификаторы и технические поля.
func WriteText(w io.Writer, report Report) error {
	var builder strings.Builder

	fmt.Fprintf(&builder, "сравнение журналов: %s\n", report.GeneratedAt.Format("2006-01-02T15:04:05Z07:00"))
	fmt.Fprintf(&builder, "строк прочитано: прежний %d, новый %d (предел %d)\n",
		report.PrimaryRows, report.SecondaryRows, report.Limit)

	if report.Matched() {
		builder.WriteString("расхождений нет\n")

		_, err := io.WriteString(w, builder.String())
		return err
	}

	fmt.Fprintf(&builder, "расхождений: %d\n", len(report.Differences))

	for _, class := range classes {
		if count := report.Summary[class]; count > 0 {
			fmt.Fprintf(&builder, "  %s: %d\n", class, count)
		}
	}

	for _, difference := range report.Differences {
		fmt.Fprintf(&builder, "- %s %s: %s\n", difference.Class, difference.Key, difference.Detail)

		if difference.PrimaryID > 0 || difference.SecondaryID > 0 {
			fmt.Fprintf(&builder, "    прежний #%d (%s), новый #%d (%s)\n",
				difference.PrimaryID, valueOrNone(difference.PrimaryStatus),
				difference.SecondaryID, valueOrNone(difference.SecondaryStatus))
		}
		if difference.PrimaryTemplate != "" || difference.SecondaryTemplate != "" {
			fmt.Fprintf(&builder, "    шаблон: %s / %s\n",
				valueOrNone(difference.PrimaryTemplate), valueOrNone(difference.SecondaryTemplate))
		}
	}

	_, err := io.WriteString(w, builder.String())

	return err
}

// WriteJSON пишет отчёт машинно-читаемым: те же поля без персональных данных.
func WriteJSON(w io.Writer, report Report) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")

	return encoder.Encode(struct {
		GeneratedAt   string            `json:"generated_at"`
		PrimaryRows   int               `json:"primary_rows"`
		SecondaryRows int               `json:"secondary_rows"`
		Limit         int               `json:"limit"`
		Matched       bool              `json:"matched"`
		Summary       map[Class]int     `json:"summary"`
		Differences   []differenceEntry `json:"differences"`
	}{
		GeneratedAt:   report.GeneratedAt.Format("2006-01-02T15:04:05Z07:00"),
		PrimaryRows:   report.PrimaryRows,
		SecondaryRows: report.SecondaryRows,
		Limit:         report.Limit,
		Matched:       report.Matched(),
		Summary:       report.Summary,
		Differences:   entries(report.Differences),
	})
}

// differenceEntry — расхождение в машинно-читаемом отчёте.
type differenceEntry struct {
	Class             Class  `json:"class"`
	EventID           string `json:"event_id"`
	RecipientID       int64  `json:"recipient_id"`
	Channel           string `json:"channel"`
	PrimaryID         int64  `json:"primary_id"`
	SecondaryID       int64  `json:"secondary_id"`
	PrimaryStatus     string `json:"primary_status,omitempty"`
	SecondaryStatus   string `json:"secondary_status,omitempty"`
	PrimaryTemplate   string `json:"primary_template,omitempty"`
	SecondaryTemplate string `json:"secondary_template,omitempty"`
	Detail            string `json:"detail"`
}

// entries переводит расхождения в машинно-читаемый вид.
func entries(differences []Difference) []differenceEntry {
	result := make([]differenceEntry, 0, len(differences))

	for _, difference := range differences {
		result = append(result, differenceEntry{
			Class:             difference.Class,
			EventID:           difference.Key.EventID,
			RecipientID:       difference.Key.RecipientID,
			Channel:           difference.Key.Channel,
			PrimaryID:         difference.PrimaryID,
			SecondaryID:       difference.SecondaryID,
			PrimaryStatus:     difference.PrimaryStatus,
			SecondaryStatus:   difference.SecondaryStatus,
			PrimaryTemplate:   difference.PrimaryTemplate,
			SecondaryTemplate: difference.SecondaryTemplate,
			Detail:            difference.Detail,
		})
	}

	return result
}

// valueOrNone подставляет прочерк вместо пустого значения.
func valueOrNone(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}

	return value
}
