package interpreter_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestQueryQualifiedKeywordFields(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		ent := &metadata.Entity{
			Name: "Периоды", Kind: metadata.KindCatalog,
			Fields: []metadata.Field{
				{ID: "f_end", Name: "Конец", Type: metadata.FieldTypeString},
				{ID: "f_case", Name: "Выбор", Type: metadata.FieldTypeString},
				{ID: "f_all", Name: "Все", Type: metadata.FieldTypeString},
			},
		}
		require.NoError(t, db.Migrate(ctx, []*metadata.Entity{ent}))
		for _, end := range []string{"А", "Б", "В"} {
			require.NoError(t, db.Upsert(ctx, ent.Name, uuid.New(), map[string]any{
				"Конец": end, "Выбор": "вариант", "Все": "итог",
			}, ent))
		}

		const src = `Процедура Тест()
			Запрос = Новый Запрос;
			Запрос.Текст = "ВЫБРАТЬ П.Конец КАК К, П.Выбор КАК Вариант, П.Все КАК Итог,
			| ВЫБОР КОГДА П.Конец = &Граница ТОГДА 1 ИНАЧЕ 0 КОНЕЦ КАК Флаг
			| ИЗ Справочник.Периоды КАК П
			| ГДЕ П.Конец >= &Граница И П.Конец ПОДОБНО ""%""
			| СГРУППИРОВАТЬ ПО П.Конец, П.Выбор, П.Все
			| УПОРЯДОЧИТЬ ПО П.Конец УБЫВ";
			Запрос.УстановитьПараметр("Граница", "Б");
			Ответ = "";
			Для Каждого Стр Из Запрос.Выполнить() Цикл
				Ответ = Ответ + Стр.К + Стр.Вариант + Стр.Итог + Строка(Стр.Флаг) + ";";
			КонецЦикла;
			Возврат Ответ;
		КонецПроцедуры`
		require.Equal(t, "Ввариантитог0;Бвариантитог1;", runOnDB(t, db, ent, src))
	})
}
