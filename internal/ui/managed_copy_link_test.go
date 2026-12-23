package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dsl/loader"
	"github.com/ivantit66/onebase/internal/metadata"
)

const copyLinkForm = `schema: onebase.form/v1
form: {name: ФормаОбъекта, kind: object, entity: Заявка}
elements:
  - kind: ПолеВвода
    name: ПолеКода
    data_path: Объект.КодЗаявки
    readonly: true
  - kind: ПолеВвода
    name: Тема
    data_path: Объект.Тема
  - kind: Кнопка
    name: Поделиться
    title: {ru: Поделиться}
    copy_link: {path: /hs/requests/, field: КодЗаявки}
`

func loadCopyLinkForm(t *testing.T, source string) (*metadata.FormModule, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "объекта.form.yaml")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	return loader.NewManagedFormLoader().LoadFormFile(path, "Заявка")
}

func TestCopyLinkManagedForm(t *testing.T) {
	form, err := loadCopyLinkForm(t, copyLinkForm)
	if err != nil {
		t.Fatal(err)
	}
	entity := &metadata.Entity{Name: "Заявка", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{{Name: "КодЗаявки", Type: metadata.FieldTypeString}, {Name: "Тема", Type: metadata.FieldTypeString}},
		Forms:  []*metadata.FormModule{form}}
	server, ctx := newSubmitTestServer(t, []*metadata.Entity{entity})
	id := uuid.New()
	if err := server.store.Upsert(ctx, entity.Name, id, map[string]any{"КодЗаявки": "А 42", "Тема": "Тест"}, entity); err != nil {
		t.Fatal(err)
	}
	req := reqWithChi(http.MethodGet, "/ui/catalog/Заявка/"+id.String(), nil, map[string]string{"kind": "catalog", "entity": entity.Name, "id": id.String()})
	rec := httptest.NewRecorder()
	server.formEdit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET form: %d %s", rec.Code, rec.Body.String())
	}
	button := managedDescendantButton(managedAnchorNode(t, rec.Body.String(), "Поделиться"))
	if button == nil {
		t.Fatal("copy button missing")
	}
	for attr, want := range map[string]string{"data-ob-copy-path": "/hs/requests/", "data-ob-copy-field": "КодЗаявки", "type": "button"} {
		if got, _ := managedHTMLAttr(button, attr); got != want {
			t.Errorf("%s=%q, want %q", attr, got, want)
		}
	}
	if _, ok := managedHTMLAttr(button, "data-ob-fire-click"); ok {
		t.Error("copy must not fire a server event")
	}
}

func TestCopyLinkInvalidForms(t *testing.T) {
	for _, source := range []string{
		strings.Replace(copyLinkForm, "/hs/requests/", "//other.example/", 1),
		strings.Replace(copyLinkForm, "/hs/requests/", "/../", 1),
		strings.Replace(copyLinkForm, "readonly: true", "readonly: false", 1),
		strings.Replace(copyLinkForm, "field: КодЗаявки", "field: Нет", 1),
		copyLinkForm + "    events: {Нажатие: Отправить}\n",
	} {
		if _, err := loadCopyLinkForm(t, source); err == nil || !strings.Contains(err.Error(), "copy_link") {
			t.Errorf("expected copy_link error, got %v", err)
		}
	}
}

func TestCopyLinkBrowserAction(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node required for managed form browser behavior test")
	}
	cmd := exec.Command(node, "--test", "static/managed_copy_link_behavior_test.js") //nolint:gosec // test-only executable resolved by exec.LookPath
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
}
