package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestConfiguratorFormTitleStylesHTTP(t *testing.T) {
	const source = `schema: onebase.form/v1
form: {name: ФормаОбъекта, kind: object, entity: Заявка}
elements:
  - kind: СтраницыФормы
    name: Закладки
    tab_titles_bold: true
    children:
      - kind: Страница
        name: Срочно
        title_color: "#a123bc"
        children:
          - {kind: ПолеВвода, name: Поле, data_path: Объект.Поле, label_color: "#c01ade"}
  - kind: СтраницыФормы
    name: Вторые
    children:
      - {kind: Страница, name: Важно, title_bold: true}
      - {kind: Страница, name: Обычно, title_color: "red;bad"}
`
	s := &Store{path: filepath.Join(t.TempDir(), "ibases.yaml")}
	b := &Base{Path: t.TempDir(), ConfigSource: "file"}
	if err := s.Add(b); err != nil {
		t.Fatal(err)
	}
	h := &handler{store: s}
	router := chi.NewRouter()
	router.Post("/bases/{id}/configurator/forms/edit-op", h.configuratorFormsEditOp)
	router.Post("/bases/{id}/configurator/forms/preview", h.configuratorFormsPreview)
	for _, endpoint := range []string{"edit-op", "preview"} {
		t.Run(endpoint, func(t *testing.T) {
			values := url.Values{"yaml": {source}, "entity": {"Заявка"}, "op": {"render"}}
			req := httptest.NewRequest(http.MethodPost, "/bases/"+b.ID+"/configurator/forms/"+endpoint, strings.NewReader(values.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
			}
			html := rr.Body.String()
			if endpoint == "edit-op" {
				var edited editOpResponse
				if err := json.Unmarshal(rr.Body.Bytes(), &edited); err != nil {
					t.Fatal(err)
				}
				if !edited.OK {
					t.Fatal(edited.Errors)
				}
				html = edited.CanvasHTML
			}
			for _, fragment := range []string{
				`style="--ob-tab-color:#a123bc;color:#a123bc;font-weight:700;font-size:15px;">Срочно<`,
				`style="font-weight:700;">Важно<`,
				`<label style="color:#c01ade;">Поле</label>`,
				`>Обычно<`,
			} {
				if !strings.Contains(html, fragment) {
					t.Errorf("missing %s", fragment)
				}
			}
			if strings.Contains(html, "red;bad") {
				t.Error("invalid tab color was emitted")
			}
			if endpoint == "preview" && !strings.Contains(html, "border-bottom-color:var(--ob-tab-color,") {
				t.Error("active underline ignores the tab color")
			}
		})
	}
}
