package launcher

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestRoleProcessorEditorHTTP(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		for _, source := range []string{"file", "database"} {
			t.Run(source, func(t *testing.T) {
				h, _ := roleEditorBase(t, "")
				b, err := h.store.Get("roles-editor")
				if err != nil {
					t.Fatal(err)
				}
				b.ConfigSource = source
				if db.IsPostgres() {
					var schema string
					if err := db.QueryRow(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
						t.Fatal(err)
					}
					u, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
					if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
						t.Fatal("expected PostgreSQL URL")
					}
					q := u.Query()
					q.Set("search_path", schema+",public")
					u.RawQuery = q.Encode()
					b.DBType, b.DB, b.DBPath = "postgres", u.String(), ""
				}
				if err := h.store.save([]*Base{b}); err != nil {
					t.Fatal(err)
				}
				const path = "roles/оператор.yaml"
				read := func() []byte {
					files, _, err := h.roleConfigSnapshot(ctx, b)
					if err != nil {
						t.Fatal(err)
					}
					return files[path]
				}
				save := func(mode string, selected bool) *httptest.ResponseRecorder {
					form := url.Values{"name": {"Оператор"}, "orig_name": {"Оператор"}, "perm": {"catalog|Client|write"}}
					if mode != "" {
						form.Set("processor_mode", mode)
					}
					if selected {
						form.Add("perm", "processor|Import|run")
					}
					req := httptest.NewRequest("POST", "/bases/roles-editor/configurator/admin/roles/save", strings.NewReader(form.Encode()))
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					rec := httptest.NewRecorder()
					h.cfgAdminRoleSave(rec, requestWithBaseID(req, b.ID))
					return rec
				}
				t.Run("ambiguous YAML", func(t *testing.T) {
					invalid := []byte("name: Оператор\npermissions: {processors: {}, processors_default: allow}\n")
					if err := h.saveRoleConfigFile(ctx, b, path, invalid, nil, "test", "Оператор"); err != nil {
						t.Fatal(err)
					}
					if rec := save("deny", false); rec.Code < 400 {
						t.Fatal("ambiguous YAML accepted")
					}
					var got []byte
					if source == "file" {
						got, err = os.ReadFile(filepath.Join(b.Path, path))
					} else {
						conn, e := OpenDB(ctx, b)
						if e != nil {
							t.Fatal(e)
						}
						defer conn.Close()
						got, _, err = configdb.New(conn).ReadFile(ctx, path)
					}
					if err != nil || !bytes.Equal(invalid, got) {
						t.Fatalf("source changed: %s %v", got, err)
					}
				})
				for _, tc := range []struct{ section, mode string }{
					{"", "implicit-deny"},
					{"  processors: null # old\n", "implicit-deny"},
					{"  processors: {}\n", "deny"},
					{"  processors: *list\n", "map"},
					{"  processors_default: allow\n", "explicit-allow-all"},
				} {
					t.Run(strings.TrimSpace(tc.section), func(t *testing.T) {
						original := "name: Оператор\nlist: &list {Import: [run]} # keep\npermissions:\n  catalogs: {Client: [read]}\n" + tc.section
						if err := h.saveRoleConfigFile(ctx, b, path, []byte(original), nil, "test", "Оператор"); err != nil {
							t.Fatal(err)
						}
						mode := tc.mode
						if mode == "implicit-deny" {
							mode = ""
						}
						var first []byte
						for range 2 {
							rec := save(mode, mode == "map")
							if rec.Code != 200 {
								t.Fatalf("%d %s", rec.Code, rec.Body.String())
							}
							data := read()
							if !bytes.Contains(data, []byte("# keep")) || !bytes.Contains(data, []byte(tc.section)) || first != nil && !bytes.Equal(data, first) {
								t.Fatalf("round trip: %s => %s", first, data)
							}
							first = data
							role, err := auth.ParseRole(data)
							if err != nil {
								t.Fatal(err)
							}
							live := liveRole(t, h, "Оператор")
							for _, p := range []auth.Permission{role.Permissions, live.Permissions} {
								all := mode == "explicit-allow-all"
								if processorEditorMode(p) != tc.mode ||
									!auth.PermissionHas(p, "catalog", "Client", "write") ||
									auth.PermissionHas(p, "processor", "Import", "run") != (mode == "map" || all) ||
									auth.PermissionHas(p, "processor", "Future", "run") != all {
									t.Fatalf("permissions: %+v", p)
								}
							}
						}
						page := httptest.NewRecorder()
						h.cfgAdminRoles(page, requestWithBaseID(httptest.NewRequest("GET", "/bases/roles-editor/configurator/admin/roles", nil), b.ID))
						if !strings.Contains(page.Body.String(), `"Оператор":"`+tc.mode+`"`) || !strings.Contains(page.Body.String(), `name="processor_mode"`) {
							t.Fatalf("missing mode %s", tc.mode)
						}
						if mode == "map" && !strings.Contains(page.Body.String(), `value="processor|Import|run"`) {
							t.Fatal("missing processor checkbox")
						}
						if rec := save("map", false); rec.Code != 400 || !bytes.Equal(first, read()) {
							t.Fatal("empty selection accepted")
						}
						for _, bad := range []string{"deny", "explicit-allow-all", "unknown", ""} {
							if rec := save(bad, true); rec.Code != 400 || !bytes.Equal(first, read()) {
								t.Fatalf("accepted ambiguous %s: %s", bad, rec.Body.String())
							}
						}
						for _, next := range []string{"deny", "map", "explicit-allow-all", "deny"} {
							rec := save(next, next == "map")
							if rec.Code != 200 || processorEditorMode(liveRole(t, h, "Оператор").Permissions) != next {
								t.Fatalf("switch to %s: %d %s\n%s", next, rec.Code, rec.Body.String(), read())
							}
						}
					})
				}
			})
		}
	})
}
