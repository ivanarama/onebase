package exchange_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/exchange"
	"github.com/stretchr/testify/require"
)

func TestPackageByteLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("пакеты по 64 МиБ")
	}
	ent := catalogTovar()
	res := fakeResolver{"Товар": ent}
	plan := planTovar()
	db, ctx := newBase(t, ent)
	require.NoError(t, db.SaveExchangeThisNode(ctx, plan.Name, "center"))
	const node = "fil01"
	const count = 129
	ids := make([]string, count)
	payload := strings.Repeat("x", 512<<10)
	for i := range ids {
		id := uuid.New()
		ids[i] = id.String()
		registerObj(t, db, ctx, ent, id, map[string]any{"Наименование": payload}, node, int64(i+1))
	}
	for batch := 1; batch <= 2; batch++ {
		data, err := exchange.BuildPackage(ctx, db, res, plan, node)
		require.NoError(t, err)
		require.LessOrEqual(t, len(data), exchange.MaxPackageBytes)
		pkg, err := exchange.ParsePackage(data)
		require.NoError(t, err)
		require.EqualValues(t, batch, pkg.MessageNo)
		require.NotEmpty(t, pkg.Objects)
		require.LessOrEqual(t, len(pkg.Objects), len(ids))
		for i, obj := range pkg.Objects {
			require.Equal(t, ids[i], obj.ID)
		}
		n, err := db.AckExchangeChanges(ctx, plan.Name, node, pkg.MessageNo)
		require.NoError(t, err)
		require.EqualValues(t, len(pkg.Objects), n)
		ids = ids[len(pkg.Objects):]
		pending, err := db.PendingExchangeChanges(ctx, plan.Name, node)
		require.NoError(t, err)
		require.Len(t, pending, len(ids))
		for i, ch := range pending {
			require.Equal(t, ids[i], ch.ObjectID)
			require.Zero(t, ch.SentNo)
		}
	}
	require.Empty(t, ids)
	// Символ < при кодировании JSON занимает шесть байт.
	registerObj(t, db, ctx, ent, uuid.New(), map[string]any{"Наименование": strings.Repeat("<", exchange.MaxPackageBytes/6+1)}, node, 200)
	_, err := exchange.BuildPackage(ctx, db, res, plan, node)
	require.ErrorContains(t, err, "уменьшите размер объекта")
	peer, err := db.GetExchangePeer(ctx, plan.Name, node)
	require.NoError(t, err)
	require.EqualValues(t, 2, peer.SentNo)
	pending, err := db.PendingExchangeChanges(ctx, plan.Name, node)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Zero(t, pending[0].SentNo)
}
