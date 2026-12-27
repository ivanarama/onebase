package query_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestVirtualAutoJoinOwner(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		cat := &metadata.Entity{Name: "Товары2396", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Наименование", Type: "string"},
			{Name: "Цена", Type: "number"},
			{Name: "КоличествоОстаток", Type: "number"},
			{Name: "КоличествоОборот", Type: "number"},
		}}
		dims := []metadata.Field{{Name: "Товар", Type: "ref", RefEntity: cat.Name}}
		ir := &metadata.InfoRegister{Name: "Цены2396", Periodic: true, Dimensions: dims, Resources: []metadata.Field{{Name: "Цена", Type: "number"},
			{Name: "Скидка", Type: "number"}}}
		reg := &metadata.Register{Name: "Склад2396", Dimensions: dims, Resources: []metadata.Field{{Name: "Количество", Type: "number"}}}
		opts := query.CompileOpts{Dialect: db.Dialect(), Entities: []*metadata.Entity{cat}, InfoRegs: []*metadata.InfoRegister{ir}, Registers: []*metadata.Register{reg}}
		require.NoError(t, db.Migrate(ctx, opts.Entities))
		require.NoError(t, db.MigrateInfoRegisters(ctx, opts.InfoRegs))
		require.NoError(t, db.MigrateRegisters(ctx, opts.Registers))
		id := uuid.New()
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		require.NoError(t, db.Upsert(ctx, cat.Name, id, map[string]any{"Наименование": "Чай", "Цена": 1, "КоличествоОстаток": 2, "КоличествоОборот": 3}, cat))
		require.NoError(t, db.InfoRegSet(ctx, ir, map[string]any{"Товар": id}, map[string]any{"Цена": 20, "Скидка": 20}, &at))
		require.NoError(t, db.WriteMovements(ctx, reg.Name, "Док", uuid.New(), []map[string]any{{"ВидДвижения": "Приход", "Товар": id, "Количество": 20}}, reg, &at))
		check := func(t *testing.T, text string, n int) {
			t.Helper()
			r, err := query.Compile(text, opts)
			require.NoError(t, err, text)
			rows, cols, err := db.RunQuery(ctx, r.SQL, r.Args)
			require.NoError(t, err, r.SQL)
			require.Len(t, rows, n, r.SQL)
			for _, row := range rows {
				require.Equal(t, "Чай", row[cols[0]])
				require.Equal(t, "20", fmt.Sprint(row[cols[1]]))
			}
		}
		const last = "РегистрСведений.Цены2396.СрезПоследних()"
		const first = "РегистрСведений.Цены2396.СрезПервых()"
		for _, tc := range []struct{ source, col string }{
			{last, "Цена"},
			{first, "Цена"},
			{"РегистрНакопления.Склад2396.Остатки()", "КоличествоОстаток"},
			{"РегистрНакопления.Склад2396.Обороты()", "КоличествоОборот"},
			{last, "Скидка"},
		} {
			t.Run(tc.source+"/"+tc.col, func(t *testing.T) {
				check(t, fmt.Sprintf("ВЫБРАТЬ Товар, %[1]s ИЗ %[2]s ГДЕ %[1]s > 10 УПОРЯДОЧИТЬ ПО %[1]s", tc.col, tc.source), 1)
				check(t, fmt.Sprintf("ВЫБРАТЬ Товар, Ц.%s КАК Итог ИЗ %s КАК Ц УПОРЯДОЧИТЬ ПО Итог", tc.col, tc.source), 1)
			})
		}
		check(t, "ВЫБРАТЬ Товар, Цена КАК Итог ИЗ "+last+" ОБЪЕДИНИТЬ ВСЕ ВЫБРАТЬ Товар, Цена ИЗ "+first+" УПОРЯДОЧИТЬ ПО Итог", 2)
	})
}
