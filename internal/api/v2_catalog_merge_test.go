package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestCatalogMergePreviewV2Matrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		e := &metadata.Entity{Name: "Товары", Kind: metadata.KindCatalog, Fields: []metadata.Field{{Name: "Имя", Type: metadata.FieldTypeString}}}
		entities := []*metadata.Entity{e}
		if err := db.Migrate(ctx, entities); err != nil {
			t.Fatal(err)
		}
		a, b := uuid.New(), uuid.New()
		for _, id := range []uuid.UUID{a, b} {
			if err := db.Upsert(ctx, e.Name, id, map[string]any{"Имя": "secret"}, e); err != nil {
				t.Fatal(err)
			}
		}
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: entities})
		h := &handler{store: db, reg: reg}
		router := chi.NewRouter()
		h.mountV2(router)
		var rowAccess auth.RowAccess
		var fieldAccess auth.FieldAccess
		post := func(body string, status int, ops ...string) {
			t.Helper()
			user := apiUser("test", auth.Permission{RowAccess: rowAccess, FieldAccess: fieldAccess, Catalogs: map[string][]string{e.Name: ops}})
			req := httptest.NewRequest("POST", "/api/v2/catalog/Товары/merge/preview", strings.NewReader(body))
			w := httptest.NewRecorder()
			router.ServeHTTP(w, withUser(req, user))
			if w.Code != status || strings.Contains(w.Body.String(), "secret") || (status == 200 && !strings.Contains(w.Body.String(), `"preview_hash":"sha256:`)) {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
		}
		body := `{"target_id":"` + a.String() + `","duplicate_id":"` + b.String() + `","expected_target_version":1,"expected_duplicate_version":1}`
		post(body, 403, "read", "write", "delete")
		post(body, 200, "read", "merge")
		post(strings.Replace(body, "version\":1", "version\":2", 1), 409, "read", "merge")
		post(strings.Replace(body, b.String(), uuid.NewString(), 1), 404, "read", "merge")
		post(body+"{}", 400, "read", "merge")
		rowAccess = auth.RowAccess{Catalogs: map[string]auth.RowPolicies{e.Name: {"read": {Field: "Имя", Op: "eq", Value: auth.RowValue{User: "login"}}}}}
		post(body, 403, "read", "merge")
		rowAccess = auth.RowAccess{}
		fieldAccess = auth.FieldAccess{Catalogs: map[string]auth.FieldPolicies{e.Name: {"Имя": {Read: "hide"}}}}
		post(body[:len(body)-1]+`,"field_resolution":{"Имя":{"use":"take_duplicate"}}}`, 403, "read", "merge")
		plan := &metadata.ExchangePlan{Name: "Обмен", Content: []string{e.Name}}
		plan.Normalize()
		reg.LoadExchangePlans([]*metadata.ExchangePlan{plan})
		post(body, 409, "read", "merge")
	})
}
