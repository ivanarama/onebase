package widget

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

// Карточка дашборда подписывает ровно те колонки, которые компилятор доказал
// ссылками, — как отчёт. Строковый код со значением идентификатора чужого
// объекта остаётся кодом и в списке, и на оси графика (#2875): раньше любая
// строка вида UUID искалась по всем справочникам и подменялась наименованием.
func TestWidgetLabelsOnlyProvenReferenceColumns(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		supplier := &metadata.Entity{Name: "Поставщик", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Наименование", Type: metadata.FieldTypeString},
		}}
		product := &metadata.Entity{Name: "Товар", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Наименование", Type: metadata.FieldTypeString},
			{Name: "ВнешнийКод", Type: metadata.FieldTypeString},
			{Name: "Поставщик", Type: "reference:Поставщик", RefEntity: "Поставщик"},
		}}
		entities := []*metadata.Entity{supplier, product}
		if err := db.Migrate(ctx, entities); err != nil {
			t.Fatal(err)
		}
		alpha := uuid.New()
		if err := db.Upsert(ctx, supplier.Name, alpha, map[string]any{"Наименование": "Поставщик Альфа"}, supplier); err != nil {
			t.Fatal(err)
		}
		if err := db.Upsert(ctx, product.Name, uuid.New(), map[string]any{
			"Наименование": "Стол", "ВнешнийКод": alpha.String(), "Поставщик": alpha.String(),
		}, product); err != nil {
			t.Fatal(err)
		}
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: entities})
		runner := New(reg, db)

		list := runner.Run(ctx, &metadata.Widget{Name: "Коды", Type: metadata.WidgetTypeList,
			Query: "ВЫБРАТЬ Т.ВнешнийКод КАК Код, Т.Поставщик КАК Поставщик ИЗ Справочник.Товар КАК Т"})
		if list.Error != "" || len(list.Rows) != 1 {
			t.Fatalf("список: %q, строки %v", list.Error, list.Rows)
		}
		if got := list.Rows[0]["код"]; got != alpha.String() {
			t.Errorf("строковый код = %v, ожидался исходный %s", got, alpha)
		}
		if got := list.Rows[0]["поставщик"]; got != "Поставщик Альфа" {
			t.Errorf("ссылочный реквизит через алиас = %v, ожидалась подпись", got)
		}

		axis := func(query string) []string {
			t.Helper()
			res := runner.Run(ctx, &metadata.Widget{Name: "График", Type: metadata.WidgetTypeChart, Query: query})
			if res.Error != "" || res.Chart == nil {
				t.Fatalf("график: %q", res.Error)
			}
			return res.Chart.XAxis
		}
		if got := axis("ВЫБРАТЬ ВнешнийКод, КОЛИЧЕСТВО(Ссылка) КАК Число ИЗ Справочник.Товар СГРУППИРОВАТЬ ПО ВнешнийКод"); len(got) != 1 || got[0] != alpha.String() {
			t.Errorf("ось по строковому коду = %v, ожидался исходный %s", got, alpha)
		}
		if got := axis("ВЫБРАТЬ Поставщик.Ссылка КАК Поставщик, КОЛИЧЕСТВО(Ссылка) КАК Число ИЗ Справочник.Товар СГРУППИРОВАТЬ ПО Поставщик.Ссылка"); len(got) != 1 || got[0] != "Поставщик Альфа" {
			t.Errorf("ось по ссылке = %v, ожидалась подпись Поставщик Альфа", got)
		}
	})
}
