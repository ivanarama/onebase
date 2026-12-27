package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/stretchr/testify/require"
)

func TestLocalDateRESTRefusesInput(t *testing.T) {
	e := &metadata.Entity{Name: "Calendar", Kind: metadata.KindCatalog, Fields: []metadata.Field{{Name: "Birthday", Type: metadata.FieldTypeLocalDate}}}
	h, ctx := newAPITestHandler(t, []*metadata.Entity{e}, nil)
	for _, handler := range []http.HandlerFunc{h.createObject(e.Kind), h.createObjectV2(e.Kind)} {
		r := reqWithEntity("POST", "/catalogs/Calendar", []byte(`{"Birthday":"1985-03-14"}`), map[string]string{"entity": e.Name, "name": e.Name}, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "localdate")
	}
	var count int
	require.NoError(t, h.store.QueryRow(ctx, "SELECT COUNT(*) FROM calendar").Scan(&count))
	require.Zero(t, count)
}
