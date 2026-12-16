package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestUIReferenceListOperators(t *testing.T) {
	person := &metadata.Entity{Name: "RefPeople", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{{Name: "Наименование", Type: metadata.FieldTypeString}}}
	task := &metadata.Entity{Name: "RefTasks", Kind: metadata.KindCatalog, Fields: []metadata.Field{
		{Name: "Наименование", Type: metadata.FieldTypeString},
		{Name: "Person", Type: metadata.FieldType("reference:RefPeople"), RefEntity: person.Name},
	}}
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{person, task})
	alice, boris := uuid.New(), uuid.New()
	for id, name := range map[uuid.UUID]string{alice: "Alice", boris: "Boris"} {
		if err := s.store.Upsert(ctx, person.Name, id, map[string]any{"Наименование": name}, person); err != nil {
			t.Fatal(err)
		}
	}
	for name, assignee := range map[string]any{"alice-task": alice, "boris-task": boris, "unassigned-task": nil} {
		if err := s.store.Upsert(ctx, task.Name, uuid.New(), map[string]any{"Наименование": name, "Person": assignee}, task); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ mode, apply, control string }{
		{"", "", "hidden disabled"},
		{"auto", "manual", "hidden disabled"},
		{"advanced", "instant", `name="f.Person.op"`},
	} {
		task.ListFilterMode, task.ListFilterApply = tc.mode, tc.apply
		req := reqWithChi(http.MethodGet, "/ui/catalog/RefTasks", nil,
			map[string]string{"kind": "catalog", "entity": task.Name})
		req = req.WithContext(auth.ContextWithUser(req.Context(), &auth.User{ID: "root", Login: "admin", IsAdmin: true}))
		rec := httptest.NewRecorder()
		s.list(rec, req)
		page := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(page, `data-ob-filters="admin" data-mode="`+tc.mode+`" data-apply="`+tc.apply+`"`) ||
			!strings.Contains(page, `<select `+tc.control+` data-ob-list-ref-op="flt-Person"`) {
			t.Errorf("filter controls for %+v: %s", tc, filterPanelFragment(page, "f.Person"))
		}
	}
	task.ListFilterMode, task.ListFilterApply = "", ""
	query := url.Values{
		"f.Person.op": {"not_in"},
		"f.Person":    {alice.String(), storage.EmptyListReference},
	}
	req := reqWithChi(http.MethodGet, "/ui/catalog/RefTasks?"+query.Encode(), nil,
		map[string]string{"kind": "catalog", "entity": task.Name})
	req = req.WithContext(auth.ContextWithUser(req.Context(), &auth.User{ID: "root", Login: "admin", IsAdmin: true}))
	rec := httptest.NewRecorder()
	s.list(rec, req)
	page := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, "boris-task") ||
		strings.Contains(page, "alice-task") || strings.Contains(page, "unassigned-task") {
		t.Fatalf("unexpected rows for NOT IN: status=%d", rec.Code)
	}
	for _, token := range []string{
		`value="not_in" selected`, `value="` + alice.String() + `" selected`,
		`value="` + storage.EmptyListReference + `" selected`, `multiple size="5"`,
	} {
		if !strings.Contains(page, token) {
			t.Errorf("missing %q in filter panel: %s", token, filterPanelFragment(page, "f.Person"))
		}
	}
}
