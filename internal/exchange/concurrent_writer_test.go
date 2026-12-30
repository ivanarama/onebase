package exchange_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/exchange"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestExchangeConcurrentWriter(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange.db")
	db, err := storage.ConnectSQLite(ctx, path)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.EnsureExchangeSchema(ctx))
	require.NoError(t, db.SaveExchangeThisNode(ctx, "Обмен", "center"))
	writer, err := storage.ConnectSQLite(ctx, path)
	require.NoError(t, err)
	defer writer.Close()
	_, err = writer.Exec(ctx, "CREATE TABLE activity (id INTEGER)")
	require.NoError(t, err)
	// Имитируем короткую транзакцию регламентного задания на другом соединении.
	withWriter := func(t *testing.T, fn func() error) {
		t.Helper()
		tx, wctx, err := writer.BeginTx(ctx)
		require.NoError(t, err)
		committed := false
		defer func() {
			if !committed {
				require.NoError(t, tx.Rollback(ctx))
			}
		}()
		_, err = writer.Exec(wctx, "INSERT INTO activity VALUES (1)")
		require.NoError(t, err)
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case err := <-done:
			t.Fatalf("обмен завершился при активном писателе: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
		require.NoError(t, tx.Commit(ctx))
		committed = true
		require.NoError(t, <-done)
	}
	plan := planTovar()
	res := fakeResolver{"Товар": catalogTovar()}
	t.Run("build", func(t *testing.T) {
		withWriter(t, func() error {
			_, err := exchange.BuildPackage(ctx, db, res, plan, "fil01")
			return err
		})
		peer, err := db.GetExchangePeer(ctx, plan.Name, "fil01")
		require.NoError(t, err)
		require.EqualValues(t, 1, peer.SentNo)
	})
	t.Run("apply", func(t *testing.T) {
		remote, rctx := newBase(t, catalogTovar())
		require.NoError(t, remote.SaveExchangeThisNode(rctx, plan.Name, "fil01"))
		data, err := exchange.BuildPackage(rctx, remote, res, plan, "center")
		require.NoError(t, err)
		withWriter(t, func() error {
			_, err := exchange.ApplyPackage(ctx, db, res, plan, data, exchange.ApplyOptions{})
			return err
		})
		peer, err := db.GetExchangePeer(ctx, plan.Name, "fil01")
		require.NoError(t, err)
		require.EqualValues(t, 1, peer.RecvNo)
	})
}
