package query_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestExactClosingBalanceMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		reg := &metadata.Register{Name: "Закрытие", Dimensions: []metadata.Field{{Name: "Товар", Type: metadata.FieldTypeString}}, Resources: []metadata.Field{{Name: "Сумма", Type: metadata.FieldTypeNumber}}, Totals: metadata.RegisterTotals{Enabled: true}}
		require.NoError(t, db.MigrateRegisters(ctx, []*metadata.Register{reg}))
		start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		for i, qty := range []float64{0.1, 0.2, 0.3} {
			period := start.AddDate(0, 0, i-1)
			kind := "Приход"
			if i == 2 {
				kind = "Расход"
			}
			require.NoError(t, db.WriteMovements(ctx, reg.Name, "Д", uuid.New(), []map[string]any{{"ВидДвижения": kind, "Товар": "К1", "Сумма": qty}}, reg, &period))
		}
		for _, totals := range []bool{false, true} {
			t.Run(fmt.Sprintf("totals=%t", totals), func(t *testing.T) {
				schema := *reg
				schema.Totals.Enabled = totals
				run := func(filter string) []map[string]any {
					t.Helper()
					r, err := query.Compile("ВЫБРАТЬ СуммаКонечный ИЗ РегистрНакопления.Закрытие.ОстаткиИОбороты(&Н, &К)"+filter, query.CompileOpts{Registers: []*metadata.Register{&schema}, Params: map[string]any{"Н": start, "К": start.AddDate(0, 0, 2)}, Dialect: db.Dialect()})
					require.NoError(t, err)
					require.Equal(t, totals, strings.Contains(r.SQL, metadata.RegisterTotalsTableName(reg.Name)))
					rows, _, err := query.Run(ctx, db, &r)
					require.NoError(t, err)
					return rows
				}
				rows := run("")
				require.Len(t, rows, 1)
				v, err := strconv.ParseFloat(fmt.Sprint(rows[0]["суммаконечный"]), 64)
				require.NoError(t, err)
				require.Equal(t, 0.0, v)
				require.Empty(t, run(" ГДЕ СуммаКонечный <> 0"))
			})
		}
	})
}
