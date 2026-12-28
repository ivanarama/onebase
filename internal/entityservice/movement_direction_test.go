package entityservice

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/ast"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dslvars"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestMovementDirectionPosting(t *testing.T) {
	for _, totals := range []bool{false, true} {
		t.Run(fmt.Sprintf("totals=%t", totals), func(t *testing.T) {
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				ctx := context.Background()
				doc := &metadata.Entity{Name: "Отгрузка", Kind: metadata.KindDocument, Posting: true, Fields: []metadata.Field{{Name: "Дата", Type: metadata.FieldTypeDate}, {Name: "Вид", Type: metadata.FieldTypeString}}}
				reg := &metadata.Register{Name: "Запасы", Dimensions: []metadata.Field{{Name: "Товар", Type: metadata.FieldTypeString}}, Resources: []metadata.Field{{Name: "Количество", Type: metadata.FieldTypeNumber}}, Totals: metadata.RegisterTotals{Enabled: totals}}
				entities := []*metadata.Entity{doc}
				regs := []*metadata.Register{reg}
				if err := db.Migrate(ctx, entities); err != nil {
					t.Fatal(err)
				}
				if err := db.MigrateRegisters(ctx, regs); err != nil {
					t.Fatal(err)
				}
				program := mustParseProgramT(t, `Процедура OnPost()
 Дв = Движения.Запасы.Добавить();
 Дв.Товар = "Чай";
 Дв.Количество = 1;
 Если this.Вид = "Прихот" Тогда
   Дв = Движения.Запасы.Добавить();
   Дв.Товар = "Чай";
   Дв.Количество = 3;
 КонецЕсли;
 Если this.Вид <> "" Тогда
   Дв.ВидДвижения = this.Вид;
 КонецЕсли;
КонецПроцедуры`)
				registry := runtime.NewRegistry()
				registry.Load(runtime.LoadOptions{Entities: entities, Registers: regs, Programs: map[string]*ast.Program{doc.Name: program}})
				interp := interpreter.New()
				interp.LookupProc = registry.GetModuleProc
				svc := &Service{Store: db, Reg: registry, Interp: interp, BuildVars: func(c context.Context, mc *runtime.MovementsCollector, _ *[]string) (map[string]any, *interpreter.TxState) {
					return dslvars.Common{Ctx: c, Reg: registry, Store: db, Movements: mc}.Build(), nil
				}}
				id := uuid.New()
				post := func(kind string, fresh bool) string {
					res, err := svc.Save(ctx, SaveRequest{Entity: doc, ID: id, IsNew: fresh, Action: "post", Fields: map[string]any{"Дата": time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), "Вид": kind}})
					if err != nil {
						return err.Error()
					}
					return res.DSLError
				}
				check := func(want int) {
					t.Helper()
					balances, err := db.GetBalances(ctx, reg.Name, reg, storage.RegFilter{})
					if err != nil || len(balances) != 1 || fmt.Sprint(balances[0]["Количество"]) != fmt.Sprint(want) {
						t.Fatalf("остаток %v, ожидался %d: %v", balances, want, err)
					}
					if totals {
						var got int
						if err := db.QueryRow(ctx, "SELECT CAST(SUM(количество) AS INTEGER) FROM "+metadata.RegisterTotalsTableName(reg.Name)).Scan(&got); err != nil || got != want {
							t.Fatalf("итог %d, ожидался %d: %v", got, want, err)
						}
					}
				}
				for i, kind := range []string{"Приход", "", "Расход"} {
					if msg := post(kind, i == 0); msg != "" {
						t.Fatal(msg)
					}
					if kind == "Расход" {
						check(-1)
					} else {
						check(1)
					}
				}
				msg := post("Прихот", false)
				for _, part := range []string{"Запасы", "строка 2", "Прихот"} {
					if !strings.Contains(msg, part) {
						t.Fatalf("ожидали %q в ошибке %q", part, msg)
					}
				}
				check(-1)
				var n int
				if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM "+metadata.RegisterTableName(reg.Name)+" WHERE вид_движения='Расход' AND line_number=1").Scan(&n); err != nil || n != 1 {
					t.Fatalf("прежнее движение потеряно: %d, %v", n, err)
				}
				var saved string
				if err := db.QueryRow(ctx, "SELECT вид FROM "+metadata.TableName(doc.Name)).Scan(&saved); err != nil || saved != "Расход" {
					t.Fatalf("шапка после отказа: %s, %v", saved, err)
				}
			})
		})
	}
}
