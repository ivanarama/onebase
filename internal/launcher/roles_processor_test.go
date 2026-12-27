package launcher

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
				submit := func(mode string, entities ...string) *httptest.ResponseRecorder {
					form := url.Values{"name": {"Оператор"}, "orig_name": {"Оператор"}, "perm": {"catalog|Client|write"}}
					if mode != "" {
						form.Set("processor_mode", mode)
					}
					for _, entity := range entities {
						if entity == "" {
							continue
						}
						form.Add("perm", "processor|"+entity+"|run")
					}
					req := httptest.NewRequest("POST", "/bases/roles-editor/configurator/admin/roles/save", strings.NewReader(form.Encode()))
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					rec := httptest.NewRecorder()
					h.cfgAdminRoleSave(rec, requestWithBaseID(req, b.ID))
					return rec
				}
				save := func(mode string, selected bool) *httptest.ResponseRecorder {
					if selected {
						return submit(mode, "Import")
					}
					return submit(mode, "")
				}
				for _, tc := range []struct{ rules, mode, entity string }{
					{"processors_default: allow", "deny", ""},
					{"processors: {Import: [run]}", "explicit-allow-all", ""},
					{"права: {обработки: {Import: [run]}}", "explicit-allow-all", ""},
					{"processors: {import: [run]}", "map", "import"},
				} {
					t.Run(tc.rules, func(t *testing.T) {
						original := "name: Оператор\npermissions:\n  policies: {reports: {Daily: [read]}, " + tc.rules + "} # keep\n"
						if err := h.saveRoleConfigFile(ctx, b, path, []byte(original), nil, "test", "Оператор"); err != nil {
							t.Fatal(err)
						}
						if tc.entity != "" && source == "file" {
							// GET читает действующие роли из БД. Синхронизируем роль без изменения прав обработок.
							if rec := saveRoleFromMatrix(t, h, "Оператор", "Оператор", "report|Daily|read"); rec.Code != 200 {
								t.Fatal(rec.Body.String())
							}
							writeCfgFileRv(t, b.Path, "processors", "import.yaml", "name: Import\n")
							page := httptest.NewRecorder()
							h.cfgAdminRoles(page, requestWithBaseID(httptest.NewRequest("GET", "/bases/roles-editor/configurator/admin/roles", nil), b.ID))
							for _, name := range []string{"Import", "import"} {
								if !strings.Contains(page.Body.String(), `value="processor|`+name+`|run"`) {
									t.Errorf("missing %s", name)
								}
							}
						}
						if rec := submit(tc.mode, tc.entity); rec.Code != 200 {
							t.Fatalf("%d %s", rec.Code, rec.Body.String())
						}
						data := read()
						role, err := auth.ParseRole(data)
						if err != nil || !bytes.Contains(data, []byte("# keep")) {
							t.Fatalf("%v: %s", err, data)
						}
						for _, p := range []auth.Permission{role.Permissions, liveRole(t, h, "Оператор").Permissions} {
							all := tc.mode == "explicit-allow-all"
							if processorEditorMode(p) != tc.mode || !auth.PermissionHas(p, "catalog", "Client", "write") || !auth.PermissionHas(p, "report", "Daily", "read") || auth.PermissionHas(p, "processor", "Import", "run") != all || auth.PermissionHas(p, "processor", "import", "run") != (all || tc.entity != "") {
								t.Fatalf("%+v: %s", p, data)
							}
						}
					})
				}
				t.Run("case-sensitive processor grants", func(t *testing.T) {
					original := []byte("name: Оператор\npermissions: {processors: {Import: [run], import: [run]}}\n")
					if err := h.saveRoleConfigFile(ctx, b, path, original, nil, "test", "Оператор"); err != nil {
						t.Fatal(err)
					}
					for _, step := range []struct {
						mode  string
						names []string
					}{
						{"map", []string{"Import", "import"}},
						{"map", []string{"import"}},
						{"map", []string{"Import", "import"}},
						{"deny", nil},
					} {
						if rec := submit(step.mode, step.names...); rec.Code != 200 {
							t.Fatalf("%s %v: %d %s", step.mode, step.names, rec.Code, rec.Body.String())
						}
						data := read()
						role, err := auth.ParseRole(data)
						if err != nil {
							t.Fatal(err)
						}
						for _, p := range []auth.Permission{role.Permissions, liveRole(t, h, "Оператор").Permissions} {
							if processorEditorMode(p) != step.mode || len(p.Processors) != len(step.names) ||
								auth.PermissionHas(p, "processor", "Import", "run") != slices.Contains(step.names, "Import") ||
								auth.PermissionHas(p, "processor", "import", "run") != slices.Contains(step.names, "import") {
								t.Fatalf("%s %v: %+v\n%s", step.mode, step.names, p, data)
							}
						}
					}
				})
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

func TestRoleProcessorMatrixLanguageHTTP(t *testing.T) {
	i18nBundleForTest(t)
	h, dir := roleEditorBase(t, "")
	writeCfgFileRv(t, dir, "processors", "import.yaml", "name: Import\n")
	writeCfgFileRv(t, dir, "reports", "daily.yaml", "name: Daily\n")
	for _, tc := range []struct{ lang, title, run string }{
		{"en", "Processors", "Run"},
		{"ru", "Обработки", "Запуск"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/bases/roles-editor/configurator/admin/roles", nil)
			req.Header.Set("Accept-Language", tc.lang)
			page := httptest.NewRecorder()
			h.cfgAdminRoles(page, requestWithBaseID(req, "roles-editor"))
			if page.Code != 200 {
				t.Fatal(page.Code)
			}
			for _, want := range []string{">" + tc.title + " (1)</summary>", ">" + tc.run + `<br><input type="checkbox" data-colsel="1" data-sec="processor"`, `value="processor|Import|run"`, `value="report|Daily|run"`} {
				if !strings.Contains(page.Body.String(), want) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
}
