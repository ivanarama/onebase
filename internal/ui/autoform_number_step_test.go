package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
	"golang.org/x/net/html"
)

func TestAutoFormNumberSteps(t *testing.T) {
	tp := metadata.TablePart{Name: "Fees", Fields: []metadata.Field{
		{Name: "Amount", Type: metadata.FieldTypeNumber, Length: 10, Scale: 2},
		{Name: "Units", Type: metadata.FieldTypeNumber, Length: 8},
		{Name: "Rate", Type: metadata.FieldTypeNumber},
	}}
	doc := &metadata.Entity{Name: "Invoice", Kind: metadata.KindDocument, Fields: []metadata.Field{{Name: "Title", Type: metadata.FieldTypeString}}, TableParts: []metadata.TablePart{tp}}
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{doc})
	id := uuid.New()
	if err := s.store.Upsert(ctx, doc.Name, id, map[string]any{"Title": "test"}, doc); err != nil {
		t.Fatal(err)
	}
	if err := s.store.UpsertTablePartRows(ctx, doc.Name, tp.Name, id, []map[string]any{{"Amount": "1", "Units": "2", "Rate": "3"}}, tp); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	s.Mount(router)
	path := "/ui/document/Invoice/" + id.String()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	root, err := html.Parse(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{}
	var newRowSteps map[string]string
	for n := range root.Descendants() {
		if id, _ := managedHTMLAttr(n, "id"); id == "tp-body-Fees" {
			raw, _ := managedHTMLAttr(n, "data-tp-number-steps")
			if err := json.Unmarshal([]byte(raw), &newRowSteps); err != nil {
				t.Fatal(err)
			}
		}
		if n.Data == "input" {
			name, _ := managedHTMLAttr(n, "name")
			step, _ := managedHTMLAttr(n, "step")
			steps[name] = step
		}
	}
	for field, want := range map[string]string{"Amount": "1e-2", "Units": "1", "Rate": "any"} {
		if got := newRowSteps[field]; got != want {
			t.Errorf("new %s step=%q, want %q", field, got, want)
		}
		if got := steps["tp.Fees.0."+field]; got != want {
			t.Errorf("%s step=%q, want %q", field, got, want)
		}
	}
	values := url.Values{"_version": {"1"}, "Title": {"test"}, "tp.Fees.0.Amount": {"1.25"}, "tp.Fees.1.Amount": {"2.75"}}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code >= 400 {
		t.Fatalf("save: %d", w.Code)
	}
	rows, err := s.store.GetTablePartRows(ctx, doc.Name, tp.Name, id, tp)
	if err != nil || len(rows) != 2 || fmt.Sprint(rows[0]["Amount"]) != "1.25" || fmt.Sprint(rows[1]["Amount"]) != "2.75" {
		t.Fatalf("saved rows: %v, err: %v", rows, err)
	}
}
