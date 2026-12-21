package ui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/xuri/excelize/v2"
)

func TestRepeatedReportMeasuresHTTP(t *testing.T) {
	rep := &report.Report{Name: "Totals", Query: `ВЫБРАТЬ "North" КАК Branch, "Goods" КАК Category, 10 КАК Amount ОБЪЕДИНИТЬ ВСЕ ВЫБРАТЬ "North" КАК Branch, "Goods" КАК Category, 30 КАК Amount`, Composition: &report.Composition{
		Groupings: []string{"Branch", "Category"}, Measures: []report.Measure{{Field: "Amount", Agg: "sum", Title: "Sum"}, {Field: "Amount", Agg: "avg", Title: "Average"}}, Totals: report.Totals{Grand: true, Subtotals: true},
	}}
	s := newReportExportTestServer(t, rep)
	router := chi.NewRouter()
	s.Mount(router)
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", path, w.Code, w.Body.String())
		}
		return w
	}
	page := get("/ui/report/Totals?__run=1").Body.String()
	// Two group headers, two subtotals, and a grand total each have both measures.
	row := regexp.MustCompile(`<td class="num"[^>]*>40</td><td class="num"[^>]*>20</td>`)
	if n := len(row.FindAllStringIndex(page, -1)); n != 5 {
		t.Fatalf("HTML rows showing sum 40 and average 20: %d, want 5", n)
	}
	book, err := excelize.OpenReader(bytes.NewReader(get("/ui/report/Totals/excel").Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := book.Close(); err != nil {
			t.Error(err)
		}
	}()
	rows, err := book.GetRows(book.GetSheetName(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 {
		t.Fatalf("XLSX rows: %v", rows)
	}
	for _, r := range rows[1:] {
		if len(r) != 3 || strings.Join(r[1:], ",") != "40,20" {
			t.Fatalf("wrong sum and average: %v", r)
		}
	}
}
