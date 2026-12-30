package entityservice

import (
	"context"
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
	"github.com/shopspring/decimal"
)

// The document posts commission property in the same ledger as ordinary cash.
// A failed repost must retain the previous debit and credit in the ledger.
func TestOffBalanceDocumentLifecycle_Matrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		doc := &metadata.Entity{Name: "Операция", Kind: metadata.KindDocument, Posting: true,
			Fields: []metadata.Field{
				{Name: "Дата", Type: metadata.FieldTypeDate},
				{Name: "Дебет", Type: metadata.FieldTypeString},
				{Name: "Кредит", Type: metadata.FieldTypeString},
				{Name: "Сумма", Type: metadata.FieldTypeNumber},
			}}
		ar := &metadata.AccountRegister{Name: "Учёт", Accounts: "План",
			Resources: []metadata.Field{{Name: "Сумма", Type: metadata.FieldTypeNumber}}}
		charts := []*metadata.ChartOfAccounts{{Name: "План", Accounts: []metadata.Account{
			{Code: "004.01", Name: "Товары на комиссии", Kind: "active", OffBalance: true},
			{Code: "50", Name: "Касса", Kind: "active"},
			{Code: "51", Name: "Банк", Kind: "active"},
		}}}
		if err := db.Migrate(ctx, []*metadata.Entity{doc}); err != nil {
			t.Fatal(err)
		}
		if err := db.EnsureAccountsTable(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.SyncAccounts(ctx, charts); err != nil {
			t.Fatal(err)
		}
		if err := db.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{ar}); err != nil {
			t.Fatal(err)
		}
		module := mustParseProgramT(t, `Процедура OnPost()
            Дв = Движения.Учёт.Добавить();
            Если this.Дебет <> "" Тогда Дв.СчётДт = this.Дебет; КонецЕсли;
            Если this.Кредит <> "" Тогда Дв.СчётКт = this.Кредит; КонецЕсли;
            Дв.Сумма = this.Сумма;
        КонецПроцедуры`)
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{doc}, Programs: map[string]*ast.Program{doc.Name: module}})
		reg.LoadAccountRegisters([]*metadata.AccountRegister{ar}, charts)
		svc := &Service{Store: db, Reg: reg, Interp: interpreter.New(),
			BuildVars: func(c context.Context, mc *runtime.MovementsCollector, _ *[]string) (map[string]any, *interpreter.TxState) {
				return dslvars.Common{Ctx: c, Reg: reg, Store: db, Movements: mc}.Build(), nil
			}}
		date := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
		post := func(id uuid.UUID, fresh bool, dr, cr string, amount int) error {
			_, err := svc.Save(ctx, SaveRequest{Entity: doc, ID: id, IsNew: fresh, Action: "post",
				Fields: map[string]any{"Дата": date, "Дебет": dr, "Кредит": cr, "Сумма": amount}})
			return err
		}
		cash, receipt, issue := uuid.New(), uuid.New(), uuid.New()
		if err := post(cash, true, "50", "51", 100); err != nil {
			t.Fatal(err)
		}
		if err := post(receipt, true, "004.01", "", 960); err != nil {
			t.Fatal(err)
		}
		if err := post(issue, true, "", "004.01", 240); err != nil {
			t.Fatal(err)
		}
		assertLedger := func(wantRows, received, issued int) {
			t.Helper()
			rows, err := db.GetAccountMovements(ctx, ar.Name, ar)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != wantRows {
				t.Fatalf("journal has %d rows, want %d", len(rows), wantRows)
			}
			var dr, cr, cashRows int
			for _, r := range rows {
				switch {
				case r["счётдт"] == "004.01" && r["счёткт"] == nil:
					dr++
				case r["счёткт"] == "004.01" && r["счётдт"] == nil:
					cr++
				case r["счётдт"] == "50" && r["счёткт"] == "51":
					cashRows++
				default:
					t.Fatalf("unexpected correspondence: %v", r)
				}
			}
			if dr != 1 || cr != wantRows-2 || cashRows != 1 {
				t.Fatalf("unexpected movement sides: %v", rows)
			}
			balances, err := db.AccountBalances(ctx, ar.Name, ar.Accounts, date, ar.Resources, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range balances {
				if b["code"] == "004.01" {
					if !b["сумма_дт"].(decimal.Decimal).Equal(decimal.NewFromInt(int64(received))) ||
						!b["сумма_кт"].(decimal.Decimal).Equal(decimal.NewFromInt(int64(issued))) {
						t.Fatalf("commission account: got %v, want debit %d, credit %d", b, received, issued)
					}
					return
				}
			}
			t.Fatal("commission account absent from balances")
		}
		assertLedger(3, 960, 240)
		if err := post(issue, false, "", "004.01", 160); err != nil {
			t.Fatal(err)
		}
		if err := post(issue, false, "50", "004.01", 500); err == nil {
			t.Fatal("accepted mixed balance/off-balance entry")
		}
		assertLedger(3, 960, 160)
		if _, err := svc.Unpost(ctx, doc, issue); err != nil {
			t.Fatal(err)
		}
		assertLedger(2, 960, 0)
	})
}
