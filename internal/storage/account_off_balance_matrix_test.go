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
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Start with the released schema, including an existing movement and an index.
// Upgrading must retain both, also when migrate runs again after a one-sided post.
func TestOffBalanceAccountMovementUpgrade_Matrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		ar := &metadata.AccountRegister{
			Name: "Ledger", Accounts: "Chart",
			Resources: []metadata.Field{{Name: "Amount", Type: metadata.FieldTypeNumber}},
		}
		table := metadata.AccountRegTableName(ar.Name)
		d := db.Dialect()
		_, err := db.Exec(ctx, `CREATE TABLE _accounts (
			plan TEXT NOT NULL, code TEXT NOT NULL, name TEXT, kind TEXT NOT NULL,
			parent TEXT, PRIMARY KEY (plan, code))`)
		require.NoError(t, err)
		_, err = db.Exec(ctx, "INSERT INTO _accounts (plan, code, name, kind) VALUES ('Chart','51','Bank','active'),('Chart','60','Supplier','passive')")
		require.NoError(t, err)
		_, err = db.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s (id %s PRIMARY KEY, period %s NOT NULL,
			регистратор %s NOT NULL, регистратор_тип TEXT NOT NULL,
			счётдт TEXT NOT NULL, счёткт TEXT NOT NULL, amount %s)`,
			table, d.TypeUUID(), d.TypeTimestamp(), d.TypeUUID(), d.TypeNumber(15, 2)))
		require.NoError(t, err)
		_, err = db.Exec(ctx, "CREATE INDEX legacy_index ON "+table+" (amount)")
		require.NoError(t, err)
		day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		_, err = db.Exec(ctx, "INSERT INTO "+table+" (id, period, регистратор, регистратор_тип, счётдт, счёткт, amount) VALUES ($1,$2,$3,'Input','51','60',$4)", uuid.NewString(), day, uuid.NewString(), "105.10")
		require.NoError(t, err)

		require.NoError(t, db.EnsureAccountsTable(ctx))
		require.NoError(t, db.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{ar}))
		require.NoError(t, db.SyncAccounts(ctx, []*metadata.ChartOfAccounts{
			{Name: ar.Accounts, Accounts: []metadata.Account{{Code: "004.01", Name: "Commission", Kind: "active", OffBalance: true}}},
			{Name: "Other", Accounts: []metadata.Account{{Code: "51", Name: "Off", Kind: "active", OffBalance: true}}},
		}))
		chart, err := db.GetAccounts(ctx, ar.Accounts)
		require.NoError(t, err)
		require.Len(t, chart, 3)
		require.Equal(t, true, chart[0]["off_balance"])
		require.Equal(t, false, chart[1]["off_balance"])
		doc := uuid.New()
		post := func(ctx context.Context, rows ...map[string]any) error {
			return db.WriteAccountMovements(ctx, ar.Name, "Input", doc, rows, ar, &day)
		}
		require.NoError(t, post(ctx, map[string]any{"СчетКт": "004.01", "Amount": "60.25"}))

		for _, invalid := range []map[string]any{
			{}, {"СчётДт": "51"}, {"СчетКт": "60"},
			{"СчетДт": "004.01", "СчетКт": "51"}, {"СчетДт": "51", "СчетКт": "004.01"},
			{"СчётДт": "004.01", "СчётКт": "004.01"}, {"СчётДт": "004.02"},
			{"СчётДт": "004.01", "СчетДт": "51"},
		} {
			require.NoError(t, db.WithTx(ctx, func(ctx context.Context) error {
				// A caller can handle a refused repost and commit its own transaction.
				err := post(ctx, map[string]any{"СчётДт": "004.01", "Amount": 100}, invalid)
				require.Error(t, err)
				return nil
			}))
		}
		require.NoError(t, db.EnsureAccountsTable(ctx))
		require.NoError(t, db.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{ar}))
		movements, err := db.GetAccountMovements(ctx, ar.Name, ar)
		require.NoError(t, err)
		require.Len(t, movements, 2)
		var creditOnly bool
		for _, r := range movements {
			if r["счёткт"] == "004.01" {
				require.Nil(t, r["счётдт"])
				creditOnly = true
			}
		}
		require.True(t, creditOnly)
		turnovers, err := db.AccountTurnovers(ctx, ar.Name, ar.Accounts, day, day, ar.Resources)
		require.NoError(t, err)
		require.Len(t, turnovers, 3)
		require.Equal(t, "004.01", turnovers[0]["code"])
		require.True(t, turnovers[0]["amount_кт"].(decimal.Decimal).Equal(decimal.RequireFromString("60.25")))
		require.True(t, turnovers[0]["amount_дт"].(decimal.Decimal).IsZero())
		balances, err := db.AccountBalances(ctx, ar.Name, ar.Accounts, day, ar.Resources, nil)
		require.NoError(t, err)
		require.True(t, balances[0]["amount"].(decimal.Decimal).Equal(decimal.RequireFromString("-60.25")))
		require.True(t, balances[1]["amount"].(decimal.Decimal).Equal(decimal.RequireFromString("105.10")))
		_, err = db.Exec(ctx, "DROP INDEX legacy_index")
		require.NoError(t, err)
	})
}
