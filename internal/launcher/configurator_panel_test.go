package launcher

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/auth"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func renderEntityPanels(t *testing.T, data *configuratorData) string {
	t.Helper()
	var buf bytes.Buffer
	for kind, items := range [][]cfgEntity{data.Catalogs, data.Docs} {
		for _, item := range items {
			if err := cfgTmpl.ExecuteTemplate(&buf, "entity-panel", entityPanel{data, item, kind == 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return buf.String()
}

func TestConfiguratorLazyPanels(t *testing.T) {
	dir := t.TempDir()
	b := &Base{ID: "lazy", Name: "lazy", ConfigSource: "file", Path: dir, DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "lazy.db")}
	store := &Store{path: filepath.Join(t.TempDir(), "bases.yaml")}
	if err := store.save([]*Base{b}); err != nil {
		t.Fatal(err)
	}
	writeCfgFile(t, dir, "config", "app.yaml", "name: Lazy\n")
	var ids []string
	for i := range 148 {
		sub := "catalogs"
		if i >= 118 {
			sub = "documents"
		}
		name := fmt.Sprintf("Объект%d", i)
		ids = append(ids, "e-"+name)
		writeCfgFile(t, dir, sub, name+".yaml", "name: "+name+"\nfields:\n  - name: Цена\n    type: number\n")
	}
	old := launcherBundle
	t.Cleanup(func() { launcherBundle = old })
	srv, err := NewServer(store, NewRunner())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	defer func() {
		srv.Close()
		if err := <-done; err != nil && err != http.ErrServerClosed {
			t.Error(err)
		}
	}()
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	get := func(path string, code int) string {
		t.Helper()
		res, err := client.Get(srv.URL() + "/bases/lazy/configurator" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := res.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != code {
			t.Fatalf("%s: %d %.300s", path, res.StatusCode, raw)
		}
		if strings.HasPrefix(path, "/panel") && res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: cache", path)
		}
		if code == 200 && res.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Error(res.Header)
		}
		if code == 302 && res.Header.Get("Location") != "/bases/lazy/configurator/login" {
			t.Error(res.Header)
		}
		return string(raw)
	}
	shell := get("?tab=tree", 200)
	for _, id := range ids {
		if !strings.Contains(shell, `data-id="`+id+`"`) {
			t.Fatalf("missing %s", id)
		}
	}
	if strings.Contains(shell, `class="obj-editor"`) || strings.Contains(shell, `name="field.0.type"`) || strings.Count(shell, "<option") > 5000 {
		t.Fatal("eager editor in shell")
	}
	for _, id := range []string{ids[0], ids[147]} {
		body := strings.TrimSpace(get("/panel?node="+url.QueryEscape(id), 200))
		roots, err := html.ParseFragment(strings.NewReader(body), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
		if err != nil || len(roots) != 1 {
			t.Fatalf("%s: roots=%d, err=%v", id, len(roots), err)
		}
		gotID, _ := attr(roots[0], "id")
		class, _ := attr(roots[0], "class")
		if gotID != id || class != "cfg-panel" || strings.Count(body, `class="cfg-panel"`) != 1 || strings.Contains(body, "<script") {
			t.Fatalf("invalid panel %.500s", body)
		}
		form := findForm(roots[0], "/bases/lazy/configurator/fields")
		if form == nil {
			t.Fatal("missing fields form")
		}
		method, _ := attr(form, "method")
		if method != "POST" || browserSubmit(t, body, "/configurator/fields").Get("field.0.type") != "number" {
			t.Fatal("invalid fields form")
		}
	}
	for _, node := range []string{"", "e-", "r-X", "e-../x", "e-<script>"} {
		get("/panel?node="+url.QueryEscape(node), 400)
	}
	get("/panel?node=e-Missing", 404)
	db, err := getAuthDB(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.NewRepo(db).Create(t.Context(), "admin", "secret123", "Admin", true); err != nil {
		t.Fatal(err)
	}
	get("/panel?node="+url.QueryEscape(ids[0]), 302)
}

func TestConfiguratorLazyPanelsNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node unavailable")
	}
	if out, err := exec.CommandContext(t.Context(), "node", "testdata/configurator_panel_test.js").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
