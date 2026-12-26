package interpreter_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestQueryReferenceDateMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		order := &metadata.Entity{Name: "Заказ", Kind: metadata.KindDocument, Fields: []metadata.Field{
			{Name: "Дата", Type: metadata.FieldTypeDate},
			{Name: "Отгрузка", Type: metadata.FieldTypeDate},
			{Name: "Метка", Type: metadata.FieldTypeString},
		}}
		sale := &metadata.Entity{Name: "Реализация", Kind: metadata.KindDocument, Fields: []metadata.Field{
			{Name: "Номер", Type: metadata.FieldTypeString},
			{Name: "Дата", Type: metadata.FieldTypeDate},
			{Name: "Метка", Type: metadata.FieldTypeDate},
			{Name: "Основание", Type: "reference:Заказ", RefEntity: "Заказ"},
		}}
		ents := []*metadata.Entity{order, sale}
		require.NoError(t, db.Migrate(ctx, ents))
		moment := time.Date(2026, 3, 1, 9, 0, 0, 0, time.Local)
		id, empty := uuid.New(), uuid.New()
		require.NoError(t, db.Upsert(ctx, order.Name, id, map[string]any{"Дата": moment, "Отгрузка": moment.Add(time.Hour), "Метка": moment.Format(time.RFC3339)}, order))
		require.NoError(t, db.Upsert(ctx, order.Name, empty, map[string]any{"Дата": nil}, order))
		for num, ref := range map[string]any{"1": id.String(), "2": empty.String(), "3": nil} {
			require.NoError(t, db.Upsert(ctx, sale.Name, uuid.New(), map[string]any{"Номер": num, "Дата": moment.Add(99 * time.Hour), "Основание": ref}, sale))
		}
		for _, prefix := range []string{"", "Р."} {
			t.Run("prefix="+prefix, func(t *testing.T) {
				src := `Процедура Тест()
 З = Новый Запрос;
 З.Текст = "ВЫБРАТЬ Р.Дата КАК Д, ` + prefix + `Основание.Дата КАК Начало,
 | ` + prefix + `Основание.Отгрузка КАК КонецДоставки, ` + prefix + `Основание.Метка КАК Текст
 | ИЗ Документ.Реализация КАК Р УПОРЯДОЧИТЬ ПО Р.Номер";
 Строки = З.Выполнить();
 С = Строки[0];
 Возврат ТипЗнч(С.Начало) + "/" + ТипЗнч(С.КонецДоставки) + "/" + ТипЗнч(С.Текст)
 + "/" + Строка((С.Д - С.Начало) / 3600) + "/" + Строка((С.КонецДоставки - Дата(2026,3,1,9,0,0)) / 3600)
 + "/" + ТипЗнч(Строки[1].Начало) + "/" + ТипЗнч(Строки[2].Начало);
 КонецПроцедуры`
				require.Equal(t, "Дата/Дата/Строка/99/1/Неопределено/Неопределено", runOnDBEntities(t, db, ents, src))
			})
		}
	})
}
