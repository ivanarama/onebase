package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestReferencePickerTreeUsesReadScope(t *testing.T) {
	fields := []metadata.Field{
		{Name: "Наименование", Type: metadata.FieldTypeString},
		{Name: "Допущен", Type: metadata.FieldTypeBool},
	}
	tree := &metadata.Entity{Name: "Masters", Kind: metadata.KindCatalog, Hierarchical: true, Fields: fields}
	flat := &metadata.Entity{Name: "Branches", Kind: metadata.KindCatalog, Fields: fields}
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{tree, flat})
	s.cfg.UIExceptRoles = []string{"ОператорКЦ"}
	root, branch, leaf, hidden, hiddenChild, privateChild := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, row := range []struct {
		id, parent     uuid.UUID
		name           string
		group, visible bool
	}{
		{root, uuid.Nil, "Направление А", true, true},
		{branch, root, "Бригада Б", true, true},
		{leaf, branch, "Мастер Лист", false, true},
		{hidden, uuid.Nil, "Закрытая группа", true, false},
		{hiddenChild, hidden, "Мастер Открытый", false, true},
		{privateChild, branch, "Мастер Закрытый", false, false},
	} {
		values := map[string]any{"Наименование": row.name, "Допущен": row.visible, "is_folder": row.group}
		if row.parent != uuid.Nil {
			values["parent_id"] = row.parent.String()
		}
		if err := s.store.Upsert(ctx, tree.Name, row.id, values, tree); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	s.Mount(router)
	user := func(role string) *auth.User {
		return &auth.User{Login: role, Roles: []*auth.Role{{
			Name: role, Permissions: auth.Permission{
				Catalogs: map[string][]string{tree.Name: {"read"}, flat.Name: {"read"}},
				RowAccess: auth.RowAccess{Catalogs: map[string]auth.RowPolicies{
					tree.Name: {"read": {Field: "Допущен", Op: "eq", Value: auth.RowValue{Literal: true}}},
				}},
			},
		}}}
	}
	type result struct {
		Items     []map[string]any             `json:"items"`
		Tree      map[string]refPickerTreeItem `json:"picker_tree"`
		Available bool                         `json:"picker_hierarchy"`
		Total     int                          `json:"total"`
	}
	get := func(catalog, role string, query url.Values, want int) result {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/ui/_ref-options/"+catalog+"?"+query.Encode(), nil)
		req = req.WithContext(auth.ContextWithUser(req.Context(), user(role)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("GET %s %s: %d / %s", catalog, query.Encode(), rec.Code, rec.Body.String())
		}
		out := result{}
		if want == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(rec.Body.String(), "Закрытая группа") || strings.Contains(rec.Body.String(), "Мастер Закрытый") {
				t.Fatal("picker revealed a row outside its read scope")
			}
		}
		return out
	}
	treeValues := url.Values{"picker_view": {"tree"}}
	out := get(tree.Name, "Менеджер", treeValues, http.StatusOK)
	if item := out.Tree[root.String()]; !out.Available || out.Total != 1 || !item.Folder || item.Pick {
		t.Fatalf("root choices: %+v", out)
	}
	for _, tc := range []struct {
		parent, child uuid.UUID
		group         bool
	}{{root, branch, true}, {branch, leaf, false}} {
		treeValues.Set("picker_parent", tc.parent.String())
		out := get(tree.Name, "Менеджер", treeValues, http.StatusOK)
		if item := out.Tree[tc.child.String()]; out.Total != 1 || item.Folder != tc.group || item.Pick == tc.group {
			t.Fatalf("children of %s: %+v", tc.parent, out)
		}
	}
	treeValues.Set("q", "Мастер")
	out = get(tree.Name, "Менеджер", treeValues, http.StatusOK)
	if out.Total != 2 || strings.Join(out.Tree[leaf.String()].Path, "/") != "Направление А/Бригада Б" ||
		len(out.Tree[hiddenChild.String()].Path) != 0 {
		t.Fatalf("search and readable breadcrumbs: %+v", out)
	}
	treeValues.Del("q")
	treeValues.Set("picker_parent", "wrong")
	get(tree.Name, "Менеджер", treeValues, http.StatusBadRequest)
	out = get(tree.Name, "ОператорКЦ", treeValues, http.StatusOK)
	if out.Available || out.Tree != nil || out.Total != 2 {
		t.Fatalf("operator picker changed: %+v", out)
	}
	out = get(flat.Name, "Менеджер", treeValues, http.StatusOK)
	if out.Available || out.Tree != nil {
		t.Fatalf("flat catalog supports hierarchy: %+v", out)
	}
	out = get(tree.Name, "Менеджер", url.Values{"picker_view": {"list"}}, http.StatusOK)
	if !out.Available || out.Tree != nil || out.Total != 2 {
		t.Fatalf("flat view: %+v", out)
	}
}

func TestReferencePickerTreeKeepsFolderSelectionRule(t *testing.T) {
	for _, allow := range []bool{false, true} {
		tree := refPickerTree{active: true}
		params := storage.ListParams{ChoicePredicates: []storage.ChoicePredicate{
			{Field: "is_folder", Op: metadata.FormChoiceOpEqual, Value: allow},
		}}
		if err := tree.prepare(&params, ""); err != nil {
			t.Fatal(err)
		}
		if tree.chooseGroup != allow || !params.IncludeFolders || (len(params.ChoicePredicates) != 0) != allow {
			t.Fatalf("allow=%t, tree=%+v, predicates=%+v", allow, tree, params.ChoicePredicates)
		}
		meta, err := (&Server{}).refPickerTreeResponse(context.Background(), nil, tree, "", []map[string]any{
			{"id": "group", "is_folder": true},
		})
		if err != nil || meta["group"].Pick != allow {
			t.Fatalf("allow=%t, folder=%+v, err=%v", allow, meta["group"], err)
		}
	}
}
