package ui

import (
	"bytes"
	"context"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/printform"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/xlsxtemplate"
	"github.com/shopspring/decimal"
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

func TestExcelRangeListAndTemplate(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		entity := &metadata.Entity{Name: "Amounts", Kind: metadata.KindCatalog}
		doc := map[string]any{}
		input := excelize.NewFile()
		defer func() { _ = input.Close() }()
		type cell struct {
			column, want string
			numeric      bool
		}
		var cells []cell
		for _, sign := range []string{"", "-"} {
			for _, tc := range []struct {
				literal string
				numeric bool
			}{
				{"0.00", true}, {"12.50", true}, {"1250e-2", true},
				{"1e-308", false}, {"2.22509e-308", false}, {"2.2251e-308", true}, {"2225100e-314", true}, {"2.22511e-308", true},
				{"9.99999999999998e307", true}, {"9.99999999999999e307", true}, {"1e308", false}, {"10e307", false},
			} {
				column, err := excelize.ColumnNumberToName(len(cells) + 1)
				if err != nil {
					t.Fatal(err)
				}
				field := "Amount" + column
				entity.Fields = append(entity.Fields, metadata.Field{Name: field, Type: metadata.FieldTypeNumber, Length: 640, Scale: 325})
				value := decimal.RequireFromString(sign + tc.literal)
				doc[field] = value
				cells = append(cells, cell{column, value.String(), tc.numeric})
				if err := input.SetCellStr("Sheet1", column+"1", "{{"+field+"}}"); err != nil {
					t.Fatal(err)
				}
			}
		}
		template, err := input.WriteToBuffer()
		if err != nil {
			t.Fatal(err)
		}
		rendered, err := xlsxtemplate.RenderBytes(template.Bytes(), &printform.RenderContext{Document: doc})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, []*metadata.Entity{entity}); err != nil {
			t.Fatal(err)
		}
		if err := db.Upsert(ctx, entity.Name, uuid.New(), doc, entity); err != nil {
			t.Fatal(err)
		}
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{entity}})
		server := New(reg, db, interpreter.New(), nil, Config{}, nil)
		t.Cleanup(server.Close)
		router := chi.NewRouter()
		server.Mount(router)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/ui/catalog/amounts/excel", nil))
		if w.Code != 200 {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		for _, path := range []struct {
			name, row string
			data      []byte
		}{{"template", "1", rendered}, {"list", "2", w.Body.Bytes()}} {
			t.Run(path.name, func(t *testing.T) {
				book, err := excelize.OpenReader(bytes.NewReader(path.data))
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = book.Close() }()
				sheet := book.GetSheetName(0)
				for _, c := range cells {
					axis := c.column + path.row
					typ, err := book.GetCellType(sheet, axis)
					if err != nil {
						t.Fatal(err)
					}
					numeric := typ == excelize.CellTypeNumber || typ == excelize.CellTypeUnset
					text := typ == excelize.CellTypeSharedString || typ == excelize.CellTypeInlineString
					got, err := book.GetCellValue(sheet, axis, excelize.Options{RawCellValue: true})
					if err != nil || got != c.want || numeric != c.numeric || text == c.numeric {
						t.Errorf("%s type=%v raw=%q err=%v, want numeric=%v raw=%q", axis, typ, got, err, c.numeric, c.want)
					}
				}
			})
		}
	})
}
