package query_test

import (
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
)

func BenchmarkCompileBoolProjection(b *testing.B) {
	doc := &metadata.Entity{Name: "Заказ", Kind: metadata.KindDocument, Fields: []metadata.Field{{Name: "Основание", Type: "reference:Заказ", RefEntity: "Заказ"}}}
	opts := query.CompileOpts{Entities: []*metadata.Entity{doc}}
	long := strings.Repeat("Имя", 14)
	const flags = "ВЫБРАТЬ Проведен, ПометкаУдаления ИЗ Документ.Заказ"
	for _, tc := range []struct{ name, src string }{
		{"System", flags},
		{"Reference", "ВЫБРАТЬ Основание.Проведен КАК Флаг ИЗ Документ.Заказ"},
		{"Derived", "ВЫБРАТЬ Выборка.Проведен ИЗ (" + flags + ") КАК Выборка"},
		{"Union", flags + " ОБЪЕДИНИТЬ ВСЕ " + flags},
		{"Collision", "ВЫБРАТЬ Проведен КАК " + long + ", Номер КАК " + metadata.SQLIdent(strings.ToLower(long)) + " ИЗ Документ.Заказ"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := query.Compile(tc.src, opts); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
