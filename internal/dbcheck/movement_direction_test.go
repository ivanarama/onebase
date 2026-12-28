package dbcheck

import (
	"context"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestMovementDirectionDoctor(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		fx := newMatrixFixture(t, db)
		checks, unknown := Select([]string{"movement-direction", "totals"})
		if len(unknown) != 0 {
			t.Fatal(unknown)
		}
		// Сначала штатный расход с верными итогами, затем имитируем старую опечатку того же знака.
		reg := fx.register
		row := map[string]any{"ВидДвижения": "Расход", "Контрагент": fx.partner.String(), "Сумма": 500}
		if err := db.WriteMovements(ctx, reg.Name, fx.entity.Name, fx.docID, []map[string]any{row}, reg, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, "UPDATE "+metadata.RegisterTableName(reg.Name)+" SET вид_движения='Прихот'"); err != nil {
			t.Fatal(err)
		}
		turn := *reg
		turn.Name = "Продажи"
		turn.Kind = metadata.RegisterKindTurnover
		turn.Totals.Enabled = false
		if err := db.MigrateRegisters(ctx, []*metadata.Register{&turn}); err != nil {
			t.Fatal(err)
		}
		fx.env.Registers = append(fx.env.Registers, &turn)
		row["ВидДвижения"] = "мусор"
		if err := db.WriteMovements(ctx, turn.Name, fx.entity.Name, fx.docID, []map[string]any{row}, &turn, nil); err != nil {
			t.Fatal(err)
		}
		report := Run(ctx, fx.env, checks, nil)
		if r := findResult(t, report, "totals"); r.Severity != SeverityOK {
			t.Fatalf("сверка: %+v", r)
		}
		r := findResult(t, report, "movement-direction")
		if r.Severity != SeverityWarn || len(r.Findings) != 2 {
			t.Fatalf("диагностика: %+v", r)
		}
		for i, f := range r.Findings {
			if f.Count != 1 || len(f.Examples) != 1 {
				t.Fatalf("находка: %+v", f)
			}
			for _, part := range []string{fx.entity.Name, fx.docID.String(), "строка 1", []string{"Прихот", "мусор"}[i]} {
				if !strings.Contains(f.Examples[0], part) {
					t.Fatalf("нет %q в %v", part, f)
				}
			}
		}
	})
}
