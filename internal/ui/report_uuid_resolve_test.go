package ui

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/xuri/excelize/v2"
)

func TestReportExcelReferenceAndStringUUID(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		id := uuid.New()
		e := &metadata.Entity{Name: "Product", Kind: metadata.KindCatalog, Fields: []metadata.Field{{Name: "Наименование", Type: metadata.FieldTypeString}, {Name: "ExternalID", Type: metadata.FieldTypeString}}}
		if err := db.Migrate(ctx, []*metadata.Entity{e}); err != nil {
			t.Fatal(err)
		}
		if err := db.Upsert(ctx, e.Name, id, map[string]any{"Наименование": "Widget", "ExternalID": id.String()}, e); err != nil {
			t.Fatal(err)
		}
		rep := &reportpkg.Report{Name: "Identifiers", Query: "ВЫБРАТЬ ExternalID КАК ExternalCode, Ссылка КАК ProductRef ИЗ Справочник.Product"}
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{e}, Reports: []*reportpkg.Report{rep}})
		s := New(reg, db, interpreter.New(), nil, Config{}, nil)
		t.Cleanup(s.Close)
		router := chi.NewRouter()
		s.Mount(router)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/ui/report/Identifiers/excel", nil))
		if w.Code != 200 {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		book, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = book.Close() }()
		rows, err := book.GetRows(book.GetSheetName(0))
		if err != nil || len(rows) != 2 || len(rows[1]) != 2 || rows[1][0] != id.String() || rows[1][1] != "Widget" {
			t.Fatalf("export: %v, %v", rows, err)
		}

		// detail_link keeps the raw identifier, regardless of alias case.
		r := []map[string]any{{"Key": id.String(), "Other": id.String()}}
		s.resolveReportReferences(ctx, r, &query.Result{RefTargets: map[string][]string{"key": {e.Name}, "other": {e.Name}}}, "KEY")
		if r[0]["Key"] != id.String() || r[0]["Other"] != "Widget" {
			t.Fatalf("detail link or ordinary reference changed: %v", r)
		}
	})
}
