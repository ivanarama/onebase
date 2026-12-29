package interpreter_test

import (
	"bytes"
	"encoding/base64"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// Дата из запроса на SQLite приходит в UTC. Строка() переводит её в местное
// время (#2268), а строковые функции, «дата» в ШаблонHTML и ВыгрузитьВExcel
// печатали день по UTC: восточнее UTC местная полночь становилась вчерашней.
func TestQueryDateAsText_LocalDay(t *testing.T) {
	const query = `
		Запрос = Новый Запрос;
		Запрос.Текст = "ВЫБРАТЬ Момент ИЗ Справочник.СтроковыеДаты";
		Д = Запрос.Выполнить()[0].Момент;`
	for _, zone := range []string{"Asia/Almaty", "UTC", "America/New_York"} {
		t.Run(zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			require.NoError(t, err)
			previous := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = previous })

			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				entity := stringDateEntity(t, db, time.Date(2026, 12, 29, 0, 0, 0, 0, loc))
				run := func(body string) any {
					return runOnDBEntities(t, db, []*metadata.Entity{entity}, "Процедура Тест()"+query+body+"\nКонецПроцедуры")
				}
				assert.Equal(t, "29.12.2026|29.12", run(`
					Возврат СокрЛП(Д) + "|" + Лев(Д, 5);`))
				assert.Equal(t, "29.12.2026", run(`
					Данные = Новый Структура;
					Данные.Вставить("Дата", Д);
					Возврат Новый ШаблонHTML("{{дата .Дата ""02.01.2006""}}").Заполнить(Данные);`))

				encoded, ok := run(`
					Шапка = Новый Массив; Шапка.Добавить("Дата");
					Строка1 = Новый Массив; Строка1.Добавить(Д);
					Строки = Новый Массив; Строки.Добавить(Шапка); Строки.Добавить(Строка1);
					Возврат ВыгрузитьВExcel(Строки);`).(string)
				require.True(t, ok)
				data, err := base64.StdEncoding.DecodeString(encoded)
				require.NoError(t, err)
				book, err := excelize.OpenReader(bytes.NewReader(data))
				require.NoError(t, err)
				defer func() { require.NoError(t, book.Close()) }()
				cell, err := book.GetCellValue("Лист1", "A2")
				require.NoError(t, err)
				assert.Equal(t, "29.12.2026", cell)
			})

			// Строка без зоны — стенные часы: западнее UTC день не меняется.
			assert.Equal(t, "29.12.2026 00:00", evalTemplateIn(t, `"2026-12-29"`))
			assert.Equal(t, "29.12.2026 23:30", evalTemplateIn(t, `"2026-12-29 23:30:00"`))
		})
	}
}

func evalTemplateIn(t *testing.T, dateExpr string) any {
	t.Helper()
	return runStringConversion(t, `Функция Тест()
		Данные = Новый Структура;
		Данные.Вставить("Дата", `+dateExpr+`);
		Возврат Новый ШаблонHTML("{{дата .Дата ""02.01.2006 15:04""}}").Заполнить(Данные);
	КонецФункции`, nil)
}
