package metadata

import (
	"testing"
	"time"
)

// Документ без номера и строковых реквизитов представляется датой и числами.
// Дата из SQLite приходит в UTC, и в подборе ссылок стоял предыдущий день.
func TestRowLabel_ДатаДокументаВМестномВремени(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("UTC+5", 5*60*60)
	t.Cleanup(func() { time.Local = saved })

	doc := &Entity{Name: "Начисление", Kind: KindDocument, Fields: []Field{
		{Name: "Дата", Type: FieldTypeDate}, {Name: "Сумма", Type: FieldTypeNumber},
	}}
	row := map[string]any{"id": "x", "Дата": time.Date(2026, 12, 28, 19, 0, 0, 0, time.UTC), "Сумма": 100}
	if got := RowLabel(row, doc); got != "29.12.2026 · 100" {
		t.Fatalf("RowLabel = %q, ждали «29.12.2026 · 100»", got)
	}
}
