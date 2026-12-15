package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/processor"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/runtime"
)

func TestInitialReferenceOptionsRetainReadableFields(t *testing.T) {
	proc := &processor.Processor{Name: "Finance"}
	rep := &report.Report{Name: "FinanceReport", Query: "ВЫБРАТЬ 1 КАК Число"}
	form := &metadata.FormModule{Name: "FinanceForm", Kind: "object", EntityName: proc.Name, LayoutKind: metadata.FormLayoutManaged}
	proc.Forms = []*metadata.FormModule{form}
	catalog := &metadata.Entity{Name: "FinanceCatalog", Kind: metadata.KindCatalog}
	doc := &metadata.Entity{Name: "FinanceDocument", Kind: metadata.KindDocument}
	entities := []*metadata.Entity{catalog, doc}
	type option struct {
		field, source, label string
		id                   uuid.UUID
	}
	options := []option{
		{"Branch", "Branches", "Allowed branch", uuid.New()},
		{"GroupType", "PrivateTypes", "Restricted type", uuid.New()},
		{"Master", "Masters", "Allowed master", uuid.New()},
	}
	for _, entry := range options {
		refType := "reference:" + entry.source
		proc.Params = append(proc.Params, processor.Param{Name: entry.field, Type: refType})
		rep.Params = append(rep.Params, report.Param{Name: entry.field, Type: refType})
		form.Elements = append(form.Elements, &metadata.FormElement{
			Kind: metadata.FormElementField, Name: entry.field, DataPath: "Объект." + entry.field,
		})
		field := metadata.Field{Name: entry.field, Type: metadata.FieldType(refType), RefEntity: entry.source}
		catalog.Fields = append(catalog.Fields, field)
		doc.Fields = append(doc.Fields, field)
		entities = append(entities, &metadata.Entity{
			Name: entry.source, Kind: metadata.KindCatalog,
			Fields: []metadata.Field{{Name: "Наименование", Type: metadata.FieldTypeString}},
		})
	}
	s, ctx := newSubmitTestServer(t, entities)
	s.reg.Load(runtime.LoadOptions{Entities: entities, Reports: []*report.Report{rep}})
	s.reg.LoadProcessors([]*processor.Processor{proc})
	for _, entry := range options {
		if err := s.store.Upsert(ctx, entry.source, entry.id, map[string]any{"Наименование": entry.label}, s.reg.GetEntity(entry.source)); err != nil {
			t.Fatal(err)
		}
	}
	user := &auth.User{Login: "finance", Roles: []*auth.Role{{
		Name: "Finance", Permissions: auth.Permission{
			Catalogs: map[string][]string{
				"Branches": {"read"}, "Masters": {"read"}, catalog.Name: {"read", "write", "create"},
			},
			Documents:  map[string][]string{doc.Name: {"read", "write", "create"}},
			Processors: map[string][]string{proc.Name: {"run"}},
			Reports:    map[string][]string{rep.Name: {"run"}},
		},
	}}}
	router := chi.NewRouter()
	s.Mount(router)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(auth.ContextWithUser(req.Context(), user))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{
		"/ui/processor/Finance", "/ui/catalog/FinanceCatalog", "/ui/catalog/FinanceCatalog/new",
		"/ui/document/FinanceDocument/new", "/ui/report/FinanceReport",
	} {
		t.Run(path, func(t *testing.T) {
			rec := get(path)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s: %d", path, rec.Code)
			}
			body := rec.Body.String()
			for _, entry := range options {
				if want := entry.source != "PrivateTypes"; strings.Contains(body, entry.label) != want {
					t.Errorf("option %q presence: want %t", entry.label, want)
				}
			}
		})
	}
	for _, entry := range options {
		rec := get("/ui/_ref-options/" + entry.source)
		if entry.source == "PrivateTypes" {
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), entry.label) {
				t.Fatalf("denied picker returned %d and %q", rec.Code, rec.Body.String())
			}
		} else if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), entry.label) {
			t.Fatalf("readable picker returned %d and %q", rec.Code, rec.Body.String())
		}
	}
}
