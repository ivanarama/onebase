package ui

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/exchange"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestInfoRegEditExchangeMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		ir := &metadata.InfoRegister{Name: "EditExchange", Dimensions: []metadata.Field{{Name: "Code", Type: "string"}}, Resources: []metadata.Field{{Name: "Value", Type: "string"}}}
		plan := &metadata.ExchangePlan{Name: "EditPlan", Content: []string{"РегистрСведений." + ir.Name}, Nodes: []metadata.ExchangeNode{{Code: "center"}, {Code: "branch"}}}
		plan.Normalize()
		require.NoError(t, db.MigrateInfoRegisters(ctx, []*metadata.InfoRegister{ir}))
		require.NoError(t, db.SaveExchangeThisNode(ctx, plan.Name, "center"))
		s := deleteMatrixServer(db, nil, []*metadata.InfoRegister{ir}, []*metadata.ExchangePlan{plan})
		a := storage.InfoRegEditKey{Dimensions: map[string]any{"Code": "A"}}
		b := storage.InfoRegEditKey{Dimensions: map[string]any{"Code": "B"}}
		seed := func() {
			t.Helper()
			require.NoError(t, db.InfoRegSet(ctx, ir, a.Dimensions, map[string]any{"Value": "old"}, nil))
		}
		seed()
		src, err := db.InfoRegReadForEdit(ctx, ir, a, nil)
		require.NoError(t, err)
		require.NotNil(t, src)
		e := storage.InfoRegEdit{Source: a, Target: b, CanRead: true, CanWrite: true, CanDelete: true, Revision: src.Revision, Resources: map[string]any{"Value": "new"}}
		// Submitted flags cannot grant rights absent from the session.
		for _, ops := range [][]string{{"read"}, {"read", "delete"}, {"read", "write"}, {"write", "delete"}} {
			user := &auth.User{ID: "editor", Roles: []*auth.Role{{Permissions: auth.Permission{InfoRegs: map[string][]string{ir.Name: ops}}}}}
			require.ErrorIs(t, s.EditInfoReg(auth.ContextWithUser(ctx, user), ir, e), storage.ErrInfoRegDenied)
		}
		// Fail the second outbox write after the tombstone has been registered.
		_, err = db.Exec(ctx, "CREATE UNIQUE INDEX edit_fail_second ON _exchange_changes(plan)")
		require.NoError(t, err)
		require.ErrorContains(t, s.EditInfoReg(ctx, ir, e), "register change")
		pending, err := db.PendingExchangeChanges(ctx, plan.Name, "branch")
		require.NoError(t, err)
		require.Empty(t, pending)
		unchanged, err := db.InfoRegReadForEdit(ctx, ir, a, nil)
		require.NoError(t, err)
		require.NotNil(t, unchanged)
		require.Equal(t, src.Revision, unchanged.Revision)
		_, err = db.Exec(ctx, "DROP INDEX edit_fail_second")
		require.NoError(t, err)
		require.NoError(t, s.EditInfoReg(ctx, ir, e))
		data, err := exchange.BuildPackage(ctx, db, s.reg, plan, "branch")
		require.NoError(t, err)
		require.NotContains(t, string(data), src.Revision)
		require.NoError(t, db.SaveExchangeThisNode(ctx, plan.Name, "branch"))
		require.NoError(t, db.InfoRegDelete(ctx, ir, b.Dimensions, nil))
		seed()
		result, err := exchange.ApplyPackage(ctx, db, s.reg, plan, data, exchange.ApplyOptions{})
		require.NoError(t, err)
		require.EqualValues(t, 1, result.Applied)
		require.EqualValues(t, 1, result.Deleted)
		old, err := db.InfoRegGetExact(ctx, ir, a.Dimensions, nil)
		require.NoError(t, err)
		require.Nil(t, old)
		row, err := db.InfoRegGetExact(ctx, ir, b.Dimensions, nil)
		require.NoError(t, err)
		require.Equal(t, "new", row["Value"])
	})
}

func TestInfoRegEditOrdinaryRoutes(t *testing.T) {
	ts, s, ir := newInfoRegRichTextServer(t)
	endpoint := infoRegSubmitURL(ts, ir.Name)
	key := url.Values{"Направление": {"X"}}
	for _, v := range []string{"first", "second"} {
		code, body := postForm(t, endpoint, url.Values{"Направление": {"X"}, "Примечание": {v}})
		require.Equal(t, http.StatusFound, code, body)
		row, err := s.store.InfoRegGetExact(t.Context(), ir, map[string]any{"Направление": "X"}, nil)
		require.NoError(t, err)
		require.Contains(t, row["Примечание"], v)
	}
	code, body := postForm(t, strings.TrimSuffix(endpoint, "/new")+"/delete", key)
	require.Equal(t, http.StatusFound, code, body)
	row, err := s.store.InfoRegGetExact(t.Context(), ir, map[string]any{"Направление": "X"}, nil)
	require.NoError(t, err)
	require.Nil(t, row)
}
