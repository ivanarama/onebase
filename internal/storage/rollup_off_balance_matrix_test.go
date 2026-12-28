package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestRollupOffBalanceAux(t *testing.T) {
	for _, mode := range []string{"offBalance", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				ctx := context.Background()
				cutoff := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
				early := cutoff.AddDate(0, 0, -1)
				chart := &metadata.ChartOfAccounts{Name: "План", Accounts: []metadata.Account{{Code: "004", Kind: "active", OffBalance: true}}}
				ar := &metadata.AccountRegister{Name: "Учёт", Accounts: chart.Name, Resources: []metadata.Field{{Name: "Сумма", Type: metadata.FieldTypeNumber}}}
				regs := []*metadata.AccountRegister{ar}
				opts := storage.RollupOptions{Date: cutoff, AccountRegisters: []string{ar.Name}}
				rows := []map[string]any{{"счётдт": "004", "Сумма": 90}, {"счёткт": "004", "Сумма": 20}}
				if mode == "mixed" {
					for _, code := range []string{"000", "099", "50", "60"} {
						chart.Accounts = append(chart.Accounts, metadata.Account{Code: code, Kind: "active_passive"})
					}
					rows = append(rows, map[string]any{"счётдт": "50", "счёткт": "60", "Сумма": 100})
				}
				require.NoError(t, db.EnsureAccountsTable(ctx))
				require.NoError(t, db.SyncAccounts(ctx, []*metadata.ChartOfAccounts{chart}))
				require.NoError(t, db.MigrateAccountRegisters(ctx, regs))
				require.NoError(t, db.WriteAccountMovements(ctx, ar.Name, "Документ", uuid.New(), rows, ar, &early))
				require.NoError(t, db.WriteAccountMovements(ctx, ar.Name, "Документ", uuid.New(), []map[string]any{{"счётдт": "004", "Сумма": 5}}, ar, &cutoff))
				balances := func() map[string]string {
					b, err := db.AccountBalances(ctx, ar.Name, ar.Accounts, cutoff, ar.Resources, ar.Subconto)
					require.NoError(t, err)
					net := map[string]string{}
					for _, row := range b {
						v := row["сумма_дт"].(decimal.Decimal).Sub(row["сумма_кт"].(decimal.Decimal))
						if !v.IsZero() {
							net[row["code"].(string)] = v.String()
						}
					}
					return net
				}
				movements := func() []map[string]any {
					m, err := db.GetAccountMovements(ctx, ar.Name, ar)
					require.NoError(t, err)
					return m
				}
				before := balances()
				require.Equal(t, "75", before["004"])
				original := movements()
				if mode == "mixed" {
					for _, bad := range []string{"999", "004"} {
						opts.AuxAccount = bad
						_, err := db.RollupPreview(ctx, nil, nil, regs, nil, opts)
						require.ErrorContains(t, err, "вспомогательный счёт")
						_, err = db.Rollup(ctx, nil, nil, regs, nil, opts)
						require.ErrorContains(t, err, "вспомогательный счёт")
						require.Empty(t, db.GetRollupAuxAccount(ctx))
						require.ElementsMatch(t, original, movements())
						require.Equal(t, before, balances())
					}
					opts.AuxAccount = "099"
				}
				preview, err := db.RollupPreview(ctx, nil, nil, regs, nil, opts)
				require.NoError(t, err)
				require.Empty(t, db.GetRollupAuxAccount(ctx))
				result, err := db.Rollup(ctx, nil, nil, regs, nil, opts)
				require.NoError(t, err)
				require.Equal(t, preview.AccountRegisters, result.AccountRegisters)
				require.Len(t, result.AccountRegisters, 1)
				require.Empty(t, result.AccountRegisters[0].Note)
				require.Equal(t, opts.AuxAccount, db.GetRollupAuxAccount(ctx))
				require.Equal(t, before, balances())
				var pairs [][2]any
				for _, m := range movements() {
					pairs = append(pairs, [2]any{m["счётдт"], m["счёткт"]})
				}
				want := [][2]any{{"004", nil}, {"004", nil}}
				if mode == "mixed" {
					want = append(want, [2]any{"50", "099"}, [2]any{"099", "60"})
				}
				require.ElementsMatch(t, want, pairs)
			})
		})
	}
}
