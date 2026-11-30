package ui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/i18n"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/xuri/excelize/v2"
)

var russianReportTotalLabels = reportTotalLabels{subtotal: "Итого", grand: "ВСЕГО"}

func TestReportLanguageHTTP(t *testing.T) {
	bundle, err := i18n.Load(i18n.EmbeddedLocales, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"group", "cross"} {
		t.Run(kind, func(t *testing.T) {
			spec := &report.Composition{Groupings: []string{"Branch"}, Measures: []report.Measure{{Field: "Amount", Agg: "sum"}}, Totals: report.Totals{Grand: true, Subtotals: true}}
			if kind == "cross" {
				spec.Columns = []string{"Category"}
			}
			s := newReportExportTestServer(t, &report.Report{Name: "Localized", Query: `ВЫБРАТЬ "North" КАК Branch, "Goods" КАК Category, 10 КАК Amount`, Composition: spec})
			s.cfg.Bundle = bundle
			router := chi.NewRouter()
			s.Mount(router)
			for _, tc := range []struct{ lang, grand, subtotal string }{{"en", "TOTAL", "Subtotal"}, {"ru", "ВСЕГО", "Итого"}} {
				s.cfg.Lang = tc.lang
				get := func(path string) *httptest.ResponseRecorder {
					t.Helper()
					w := httptest.NewRecorder()
					router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
					if w.Code != 200 {
						t.Fatalf("GET %s: %d", path, w.Code)
					}
					return w
				}
				page := get("/ui/report/Localized?__run=1").Body.String()
				if !strings.Contains(page, `<html lang="`+tc.lang+`">`) || !strings.Contains(page, "<td>"+tc.grand+"</td>") {
					t.Fatalf("missing %s document language or %s grand total", tc.lang, tc.grand)
				}
				if kind == "group" && !strings.Contains(page, tc.subtotal+": North") {
					t.Fatalf("missing %s in HTML", tc.subtotal)
				}
				book, err := excelize.OpenReader(bytes.NewReader(get("/ui/report/Localized/excel").Body.Bytes()))
				if err != nil {
					t.Fatal(err)
				}
				rows, err := book.GetRows(book.GetSheetName(0))
				if closeErr := book.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) < 2 || len(rows[len(rows)-1]) == 0 || rows[len(rows)-1][0] != tc.grand {
					t.Fatalf("expected %s, rows %v", tc.grand, rows)
				}
				if kind == "group" && !strings.Contains(rows[len(rows)-2][0], tc.subtotal+": North") {
					t.Fatalf("missing %s in XLSX: %v", tc.subtotal, rows)
				}
			}
		})
	}
}
