package query_test

import (
	"context"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbcheck"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
	"testing"
	"time"
)

func TestAccountSelfPostingBalancesAndDoctor(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		chart := &metadata.ChartOfAccounts{Name: "Главный", Accounts: []metadata.Account{{Code: "41", Name: "Товары", Kind: "active"}, {Code: "60", Name: "Поставщики", Kind: "passive"}}}
		long := metadata.Field{Name: "ДополнительнаяСуммаРасходовНаДоставку", Type: "number"}
		ar := &metadata.AccountRegister{Name: "Бух", Accounts: chart.Name, Resources: []metadata.Field{{Name: "Сумма", Type: "number"}, long}, Totals: metadata.RegisterTotals{Enabled: true}}
		check(db.EnsureAccountsTable(ctx))
		check(db.SyncAccounts(ctx, []*metadata.ChartOfAccounts{chart}))
		check(db.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{ar}))
		date := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
		check(db.WriteAccountMovements(ctx, ar.Name, "Операция", uuid.New(), []map[string]any{
			{"счётдт": "41", "счёткт": "60", "Сумма": 100, long.Name: 10},
			{"счётдт": "41", "счёткт": "41", "Сумма": 25, long.Name: 2},
		}, ar, &date))
		checks, unknown := dbcheck.Select([]string{"account-totals"})
		if len(unknown) > 0 {
			t.Fatal(unknown)
		}
		doctor := func() dbcheck.Report {
			return dbcheck.Run(ctx, &dbcheck.Env{DB: db, AccountRegisters: []*metadata.AccountRegister{ar}}, checks, nil)
		}
		assertBalances := func() {
			t.Helper()
			for _, tc := range []struct {
				label     string
				useTotals bool
				args      string
			}{{"movements", false, ""}, {"totals", true, ""}, {"same-account filter", true, ", Счёт = &Код"}} {
				reg := *ar
				reg.Totals.Enabled = tc.useTotals
				source := "ВЫБРАТЬ Счёт, Сумма_Дт, Сумма_Кт, СуммаОстаток ИЗ РегистрБухгалтерии.Бух.Остатки(" + tc.args + ")"
				compiled, err := query.Compile(source, query.CompileOpts{Dialect: db.Dialect(), AccountRegs: []*metadata.AccountRegister{&reg}, Params: map[string]any{"Код": "41"}})
				check(err)
				rows, _, err := db.RunQuery(ctx, compiled.SQL, compiled.Args)
				check(err)
				matches := 0
				for _, row := range rows {
					if acctRowValue(row, "Счёт") != "41" {
						continue
					}
					matches++
					for col, want := range map[string]string{"Сумма_Дт": "125", "Сумма_Кт": "25", "СуммаОстаток": "100"} {
						if got := acctDecimalString(t, acctRowValue(row, col)); got != want {
							t.Errorf("%s %s = %s; want %s", tc.label, col, got, want)
						}
					}
				}
				if matches != 1 {
					t.Errorf("%s: got %d rows for account 41: %v", tc.label, matches, rows)
				}
			}
		}
		assertBalances()
		if rep := doctor(); rep.Worst() != dbcheck.SeverityOK {
			t.Fatalf("healthy totals: %+v", rep)
		}
		_, err := db.Exec(ctx, "UPDATE "+metadata.AccountRegTotalsTableName(ar.Name)+" SET "+storage.AccountTotalsDebitCol(long)+" = 0")
		check(err)
		if rep := doctor(); rep.Worst() != dbcheck.SeverityError {
			t.Fatalf("corrupt totals: %+v", rep)
		}
		check(db.RecalcAccountRegisterTotals(ctx, ar))
		if rep := doctor(); rep.Worst() != dbcheck.SeverityOK {
			t.Fatalf("rebuilt totals: %+v", rep)
		}
		assertBalances()
	})
}
