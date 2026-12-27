package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestInfoRegFractionalRangeMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		ir := revisionRegister("FractionalRange")
		ir.Periodic = true
		require.NoError(t, db.MigrateInfoRegisters(ctx, []*metadata.InfoRegister{ir}))
		key := map[string]any{"Key": "X"}
		start := time.Date(2026, 12, 1, 11, 22, 33, 0, time.UTC)
		mid, end := start.Add(500*time.Millisecond), start.Add(750*time.Millisecond)
		values := map[time.Time]string{start: "first", mid: "middle", end: "last"}
		for p, v := range values {
			require.NoError(t, db.InfoRegSet(ctx, ir, key, map[string]any{"Value": v}, &p))
		}
		check := func(deleted bool) {
			t.Helper()
			for p, v := range values {
				row, err := db.InfoRegGetExact(ctx, ir, key, &p)
				require.NoError(t, err)
				if deleted && p.Equal(mid) {
					require.Nil(t, row)
				} else {
					require.Equal(t, v, row["Value"], p.String())
				}
			}
		}
		list := func(f storage.RegFilter, want ...string) {
			t.Helper()
			rows, err := db.InfoRegList(ctx, ir, f)
			require.NoError(t, err)
			var got []string
			for _, row := range rows {
				got = append(got, row["Value"].(string))
			}
			require.ElementsMatch(t, want, got)
		}
		check(false)
		exact := storage.RegFilter{DimValues: key, From: &mid, To: &mid}
		list(exact, "middle")
		list(storage.RegFilter{From: &mid}, "middle", "last")
		list(storage.RegFilter{To: &mid}, "first", "middle")
		span := storage.RegFilter{From: &mid, To: &end}
		list(span, "middle", "last")
		denied := errors.New("отказ после удаления")
		err := db.WithTx(ctx, func(tx context.Context) error {
			rows, err := db.InfoRegDeleteByFilterReturning(tx, ir, span)
			if err != nil {
				return err
			}
			if len(rows) != 2 {
				return errors.New("ожидалось удаление двух записей")
			}
			return denied
		})
		require.ErrorIs(t, err, denied)
		check(false)
		span.RowFilter = &storage.Predicate{Field: "Value", Op: "ne", Value: "last"}
		list(span, "middle")
		rows, err := db.InfoRegDeleteByFilterReturning(ctx, ir, span)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "middle", rows[0]["Value"])
		check(true)
		rows, err = db.InfoRegDeleteByFilterReturning(ctx, ir, span)
		require.NoError(t, err)
		require.Empty(t, rows)
		check(true)
		require.NoError(t, db.InfoRegSet(ctx, ir, key, map[string]any{"Value": values[mid]}, &mid))
		rows, err = db.InfoRegDeleteByFilterReturning(ctx, ir, exact)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "middle", rows[0]["Value"])
		check(true)
	})
}
