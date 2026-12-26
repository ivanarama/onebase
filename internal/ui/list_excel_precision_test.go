package ui

import (
	"bytes"
	"context"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/xuri/excelize/v2"
	"net/http/httptest"
	"testing"
)

func TestListExcelStoredNumbers(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		entity := &metadata.Entity{Name: "Prices", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Code", Type: metadata.FieldTypeString},
			{Name: "Price", Type: metadata.FieldTypeNumber, Length: 20, Scale: 2},
			{Name: "Precise", Type: metadata.FieldTypeNumber, Length: 20, Scale: 2},
		}}
		if err := db.Migrate(ctx, []*metadata.Entity{entity}); err != nil {
			t.Fatal(err)
		}
		if err := db.Upsert(ctx, entity.Name, uuid.New(), map[string]any{"Code": "001250", "Price": "12.50", "Precise": "9007199254740993.25"}, entity); err != nil {
			t.Fatal(err)
		}
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{entity}})
		s := New(reg, db, interpreter.New(), nil, Config{}, nil)
		t.Cleanup(s.Close)
		router := chi.NewRouter()
		s.Mount(router)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/ui/catalog/prices/excel", nil))
		if w.Code != 200 {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		book, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = book.Close() }()
		sheet := book.GetSheetName(0)
		for _, tc := range []struct {
			cell, want string
			numeric    bool
		}{
			{"A2", "001250", false}, {"B2", "12.5", true}, {"C2", "9007199254740993.25", false},
		} {
			text, err := book.GetCellValue(sheet, tc.cell, excelize.Options{RawCellValue: true})
			if err != nil || text != tc.want {
				t.Fatalf("%s = %q, want %s (%v)", tc.cell, text, tc.want, err)
			}
			typ, err := book.GetCellType(sheet, tc.cell)
			if err != nil {
				t.Fatal(err)
			}
			if (typ == excelize.CellTypeNumber || typ == excelize.CellTypeUnset) != tc.numeric {
				t.Fatalf("%s has type %v", tc.cell, typ)
			}
		}
	})
}
