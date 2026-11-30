package query_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestRegisterDateGroupedParameters(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		reg := &metadata.InfoRegister{Name: "События", Dimensions: []metadata.Field{{Name: "Ключ", Type: metadata.FieldTypeString}}, Resources: []metadata.Field{{Name: "Момент", Type: metadata.FieldTypeDate}}}
		registers := []*metadata.InfoRegister{reg}
		require.NoError(t, db.MigrateInfoRegisters(ctx, registers))
		moment := time.Date(2026, 11, 23, 12, 13, 14, 0, time.FixedZone("MSK", 3*3600))
		next := moment.Add(time.Hour)
		for key, value := range map[string]any{"bound": moment, "offset": moment.Format(time.RFC3339), "later": next} {
			require.NoError(t, db.InfoRegSet(ctx, reg, map[string]any{"Ключ": key}, map[string]any{"Момент": value}, nil))
		}
		params := map[string]any{"Д": moment, "Конец": next, "Даты": []any{moment, next}, "Строка": moment.Format(time.RFC3339)}
		const mixedBounds = "Р.Момент МЕЖДУ (&Д) И (&Строка)"
		same, all, later := []string{"bound", "offset"}, []string{"bound", "later", "offset"}, []string{"later"}
		for _, tc := range []struct {
			condition string
			want      []string
		}{
			{"Р.Момент = &Д", same},
			{"((Р.Момент)) = (&Д)", same},
			{"((&Д)) = (Р.Момент)", same},
			{"(Р.Момент = &Д)", same},
			{"Момент > (&Д)", later},
			{"(Р.Момент) В (&Д)", same},
			{"Р.Момент НЕ В ((&Д))", later},
			{"Р.Момент В ((&Д), &Конец)", all},
			{"Р.Момент В (&Даты)", all},
			{"(Р.Момент) МЕЖДУ ((&Д)) И (&Д)", same},
			{"Р.Момент МЕЖДУ (&Д) И (&Конец)", all},
			{mixedBounds, same},
		} {
			t.Run(tc.condition, func(t *testing.T) {
				c, err := query.Compile("ВЫБРАТЬ Р.Ключ КАК Ключ ИЗ РегистрСведений.События КАК Р ГДЕ "+tc.condition,
					query.CompileOpts{InfoRegs: registers, Dialect: db.Dialect(), Params: params})
				require.NoError(t, err)
				rows, _, err := query.Run(ctx, db, &c)
				if tc.condition == mixedBounds && db.Dialect().Name() == "postgres" {
					// As in a direct BETWEEN, PostgreSQL rejects the text bound.
					require.ErrorContains(t, err, "SQLSTATE 42883", c.SQL)
					return
				}
				require.NoError(t, err, c.SQL)
				var got []string
				for _, r := range rows {
					got = append(got, fmt.Sprint(r["ключ"]))
				}
				require.ElementsMatch(t, tc.want, got, c.SQL)
			})
		}
	})
}

func TestRegisterDateGroupedExpressionsRemainUntouched(t *testing.T) {
	reg := &metadata.InfoRegister{Name: "События", Dimensions: []metadata.Field{{Name: "Момент", Type: metadata.FieldTypeDate}}}
	params := map[string]any{"Д": time.Now(), "Текст": "2026-11-23T09:13:14Z"}
	for _, cond := range []string{
		"Р.Момент В (&Текст)", "Р.Момент В (&Д, &Текст)",
		"(Р.Момент) = (&Д + 1)", "(Р.Момент) МЕЖДУ (&Д) И (&Д) + 1",
		"Р.Момент В (&Д + 1)", "МИНИМУМ(Р.Момент) = (&Д)",
	} {
		t.Run(cond, func(t *testing.T) {
			c, err := query.Compile("ВЫБРАТЬ Р.Момент ИЗ РегистрСведений.События КАК Р ГДЕ "+cond, query.CompileOpts{InfoRegs: []*metadata.InfoRegister{reg}, Dialect: storage.SQLiteDialect{}, Params: params})
			require.NoError(t, err)
			require.NotContains(t, c.SQL, "ob_utc_datetime")
		})
	}
}
