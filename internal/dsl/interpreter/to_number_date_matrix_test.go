package interpreter_test

import (
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// Запись -> настоящий DSL-запрос -> Число/Number и обратно через Дата().
// SQLite отдаёт момент в UTC, поэтому без перевода в местную зону число
// содержало чужие часы, а восточнее UTC — предыдущий день. time.Local меняется
// только последовательно, без t.Parallel.
func TestToNumber_QueryDateLocalTimeMatrix(t *testing.T) {
	cases := []struct {
		name, zone, instant, number, text string
	}{
		{"east_midnight", "Asia/Almaty", "2026-12-28T19:00:00Z", "20261229000000", "29.12.2026 00:00:00"},
		{"utc_midnight", "UTC", "2026-12-29T00:00:00Z", "20261229000000", "29.12.2026 00:00:00"},
		{"west_midnight", "America/New_York", "2026-12-29T05:00:00Z", "20261229000000", "29.12.2026 00:00:00"},
		{"west_summer_evening", "America/New_York", "2026-07-02T03:05:06Z", "20260701230506", "01.07.2026 23:05:06"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			require.NoError(t, err)
			setLocalZone(t, loc)
			instant, err := time.Parse(time.RFC3339, tc.instant)
			require.NoError(t, err)
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				entity := stringDateEntity(t, db, instant.In(loc))
				const query = `Процедура Тест()
					Запрос = Новый Запрос;
					Запрос.Текст = "ВЫБРАТЬ Момент ИЗ Справочник.СтроковыеДаты";
					Д = Запрос.Выполнить()[0].Момент;
					`
				entities := []*metadata.Entity{entity}
				assert.Equal(t, tc.number+"|"+tc.number+"|"+tc.text, runOnDBEntities(t, db, entities, query+
					`Возврат Строка(Число(Д)) + "|" + Строка(Number(Д)) + "|" + Строка(Дата(Число(Д)));
				КонецПроцедуры`))
				back, ok := runOnDBEntities(t, db, entities, query+`Возврат Дата(Число(Д));
				КонецПроцедуры`).(time.Time)
				require.True(t, ok)
				assert.True(t, back.Equal(instant), "Дата(Число(Д)) = %v, записано %v", back, instant)
			})
		})
	}
}

// Пустая дата — не момент: перевод в местную зону не должен превращать её
// в ненулевое число.
func TestToNumber_QueryEmptyDateIsZero(t *testing.T) {
	for _, zone := range []string{"Asia/Almaty", "UTC", "America/New_York"} {
		t.Run(zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			require.NoError(t, err)
			setLocalZone(t, loc)
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				entity := stringDateEntity(t, db, time.Time{})
				got := runOnDBEntities(t, db, []*metadata.Entity{entity}, `Процедура Тест()
					Запрос = Новый Запрос;
					Запрос.Текст = "ВЫБРАТЬ Момент ИЗ Справочник.СтроковыеДаты";
					Возврат Число(Запрос.Выполнить()[0].Момент);
				КонецПроцедуры`)
				number, ok := got.(decimal.Decimal)
				require.True(t, ok, "Число(пустая дата) = %T(%v)", got, got)
				assert.True(t, number.IsZero(), "Число(пустая дата) = %v", number)
			})
		})
	}
}

// Границы 0001–9999 относятся к местному году: именно он попадает в число.
func TestToNumber_YearBoundsUseLocalYear(t *testing.T) {
	setLocalZone(t, time.FixedZone("UTC+5", 5*60*60))
	for _, tc := range []struct {
		name, instant, want string
	}{
		{"local_year_1", "0000-12-31T20:00:00Z", "10101010000"},
		{"local_year_10000", "9999-12-31T19:00:00Z", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instant, err := time.Parse(time.RFC3339, tc.instant)
			require.NoError(t, err)
			got := runStringConversion(t, "Функция Тест()\nВозврат Строка(Число(Вход));\nКонецФункции",
				map[string]any{"Вход": instant})
			assert.Equal(t, tc.want, got)
		})
	}
}

func setLocalZone(t *testing.T, loc *time.Location) {
	t.Helper()
	previous := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = previous })
}
