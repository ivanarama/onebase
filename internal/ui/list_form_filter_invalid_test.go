package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestInvalidListFormFilterRouter(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		write := func(name, body string) {
			t.Helper()
			if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
				t.Fatal(err)
			}
			if err := root.WriteFile(name, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write("catalogs/tasks.yaml", `name: Tasks
hierarchical: true
fields:
  - {name: Наименование, type: string}
  - {name: Done, type: bool}
`)
		reg := runtime.NewRegistry()
		load := func(value string) {
			write("forms/tasks/list.form.yaml", `schema: onebase.form/v1
form:
  name: TaskList
  kind: list
  entity: Tasks
  filter:
    - field: Done
      value: "`+value+`"
      removable: true
`)
			proj, err := project.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { proj.Close() })
			reg.Load(runtime.LoadOptions{Entities: proj.Entities})
		}
		load("private-invalid-literal")
		if err := db.Migrate(t.Context(), reg.Entities()); err != nil {
			t.Fatal(err)
		}
		ent := reg.GetEntity("Tasks")
		for _, folder := range []bool{false, true} {
			if err := db.Upsert(t.Context(), ent.Name, uuid.New(), map[string]any{"Наименование": "private-record", "Done": true, "is_folder": folder}, ent); err != nil {
				t.Fatal(err)
			}
		}
		server := New(reg, db, interpreter.New(), nil, Config{}, nil)
		router := chi.NewRouter()
		server.Mount(router)
		user := &auth.User{ID: "op", Login: "op", Roles: []*auth.Role{{Name: "Operator", Permissions: auth.Permission{Catalogs: map[string][]string{"Tasks": {"read"}}}}}}
		get := func(path string, status int) string {
			t.Helper()
			req := httptest.NewRequest(http.MethodGet, "/ui/"+path, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req.WithContext(auth.ContextWithUser(req.Context(), user)))
			body := rec.Body.String()
			if rec.Code != status || strings.Contains(body, "private-invalid-literal") || strings.HasPrefix(body, "PK") {
				t.Fatalf("%s: HTTP %d %.250s", path, rec.Code, body)
			}
			return body
		}
		for _, admin := range []bool{false, true} {
			user.IsAdmin = admin
			for _, view := range []string{"list", "tree", "tiles"} {
				body := get("catalog/Tasks?view="+view, 200)
				if strings.Contains(body, "private-record") || !strings.Contains(body, "Отбор списка настроен некорректно") {
					t.Fatalf("invalid %s response, admin=%v", view, admin)
				}
			}
			if strings.Contains(get("_tree-children/Tasks", 200), "private-record") {
				t.Fatal("tree leaked rows")
			}
			if strings.TrimSpace(get("catalog/Tasks/excel", 400)) != "Отбор списка настроен некорректно" {
				t.Fatal("unsafe export error")
			}
			if !strings.Contains(get("catalog/Tasks?lf_off=0", 200), "private-record") {
				t.Fatal("removable filter still active")
			}
		}
		load("true")
		if !strings.Contains(get("catalog/Tasks", 200), "private-record") {
			t.Fatal("stale filter after reload")
		}
	})
}
