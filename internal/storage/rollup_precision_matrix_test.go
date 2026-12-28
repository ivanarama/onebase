package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestRollupExactOpeningBalances(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		reg := &metadata.Register{Name: "Запасы", Dimensions: []metadata.Field{{Name: "Товар", Type: "string"}}, Resources: []metadata.Field{{Name: "Масса", Type: "number", Length: 28, Scale: 10}}}
		regs := []*metadata.Register{reg}
		check(db.MigrateRegisters(ctx, regs))
		early := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
		cutoff := early.AddDate(0, 1, 0)
		write := func(dt time.Time, item, amount, kind string) {
			t.Helper()
			check(db.WriteMovements(ctx, reg.Name, "Поставка", uuid.New(), []map[string]any{{"Товар": item, "Масса": amount, "ВидДвижения": kind}}, reg, &dt))
		}
		write(early, "мало", "0.0000000007", "Приход")
		write(cutoff, "мало", "1", "Приход")
		write(early, "расход", "999999999999999.9999999999", "Расход")
		write(early, "ноль", "0.0000000007", "Приход")
		write(early, "ноль", "0.0000000007", "Расход")
		opts := storage.RollupOptions{Date: cutoff, Registers: []string{reg.Name}, AuxAccount: "41"}
		preview, err := db.RollupPreview(ctx, regs, nil, nil, nil, opts)
		check(err)
		if len(preview.Registers) != 1 || preview.Registers[0].OpeningRows != 2 || db.GetRollupAuxAccount(ctx) != "" {
			t.Fatalf("unexpected preview or saved account: %+v", preview)
		}
		rep, err := db.Rollup(ctx, regs, nil, nil, nil, opts)
		check(err)
		if len(rep.Registers) != 1 || rep.Registers[0].OpeningRows != 2 || rep.Registers[0].FoldedMovements != 4 || db.GetRollupAuxAccount(ctx) != "41" {
			t.Fatalf("unexpected rollup or saved account: %+v", rep)
		}
		// Read the persisted values as text, bypassing the SQLite SUM result's REAL representation.
		rows, _, err := db.RunQuery(ctx, "SELECT товар, CAST(масса AS TEXT) AS amount FROM "+metadata.RegisterTableName(reg.Name)+" WHERE recorder_type = "+db.Dialect().Placeholder(1), []any{storage.RollupRecorderType})
		check(err)
		want := map[string]string{"мало": "0.0000000007", "расход": "-999999999999999.9999999999"}
		if len(rows) != len(want) {
			t.Fatalf("opening movements: %v", rows)
		}
		for _, r := range rows {
			item := fmt.Sprint(r["товар"])
			if fmt.Sprint(r["amount"]) != want[item] {
				t.Errorf("%s: amount=%v, want %s", item, r["amount"], want[item])
			}
		}
	})
}
