package ui

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/net/html"

	"github.com/ivantit66/onebase/internal/metadata"
)

// markdown: true у ПолеВвода строкового поля: отформатированный просмотр,
// исходник в скрытой textarea (она и отправляется формой) и кнопка «Изменить».
// Только чтение — без кнопки; пустое значение — сразу textarea.
func TestManagedMarkdownField_RendersViewAndSource(t *testing.T) {
	ent := &metadata.Entity{Name: "ЗадачаMarkdown", Kind: metadata.KindCatalog, Fields: []metadata.Field{
		{Name: "Стадия", Type: metadata.FieldTypeString},
		{Name: "Заметка", Type: metadata.FieldTypeString},
		{Name: "ХодРешения", Type: metadata.FieldTypeString},
		{Name: "Комментарий", Type: metadata.FieldTypeString},
		{Name: "Анализ", Type: metadata.FieldTypeString},
		{Name: "Черновик", Type: metadata.FieldTypeString},
	}}
	ent.Forms = []*metadata.FormModule{managedObjectForm(
		&metadata.FormElement{Kind: metadata.FormElementField, Name: "ПолеЗаметка", DataPath: "Объект.Заметка", Markdown: true, ReadOnlyWhen: `Стадия = "Закрыта"`},
		&metadata.FormElement{Kind: metadata.FormElementField, Name: "ПолеХодРешения", DataPath: "Объект.ХодРешения", Markdown: true},
		&metadata.FormElement{Kind: metadata.FormElementGroupBox, Name: "Подробности", ReadOnlyWhen: "Стадия = \"Закрыта\"",
			Children: []*metadata.FormElement{
				{Kind: metadata.FormElementField, Name: "ПолеКомментарий", DataPath: "Объект.Комментарий", Markdown: true,
					Handlers: map[metadata.FormEventType]string{metadata.FormEventOnChange: "КомментарийПриИзменении"}},
				{Kind: metadata.FormElementField, Name: "ПолеАнализ", DataPath: "Объект.Анализ", Markdown: true, ReadOnly: true},
			}},
		&metadata.FormElement{Kind: metadata.FormElementField, Name: "ПолеЧерновик", DataPath: "Объект.Черновик", Markdown: true},
	)}
	srv, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})
	id := uuid.New()
	solution := "\n### Итог\n**Сделано:** колонки\n<script>alert(1)</script>"
	if err := srv.store.Upsert(ctx, ent.Name, id, map[string]any{
		"Стадия":      "Закрыта",
		"Заметка":     "**текст**",
		"ХодРешения":  solution,
		"Комментарий": "**ответ**",
		"Анализ":      "- риск",
	}, ent); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.formEdit(rec, reqWithChi(http.MethodGet, "/ui/catalog/"+ent.Name+"/"+id.String(), nil,
		map[string]string{"kind": "catalog", "entity": ent.Name, "id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET формы: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	block := func(name string) string {
		start := strings.Index(body, `data-ob-el="`+name+`"`)
		if start < 0 {
			t.Fatalf("элемент %s не найден", name)
		}
		rest := body[start:]
		end := strings.Index(rest, "</textarea>")
		if end < 0 {
			t.Fatalf("у элемента %s нет textarea:\n%s", name, rest)
		}
		return rest[:end]
	}

	editable := block("ПолеХодРешения")
	for _, want := range []string{
		`data-ob-markdown-view`,
		`<h3>Итог</h3>`,
		`<strong>Сделано:</strong> колонки`,
		`data-ob-markdown-edit`,
		`data-ob-markdown-source hidden`,
		`&lt;script&gt;alert(1)&lt;/script&gt;`, // исходник в textarea экранирован
	} {
		if !strings.Contains(editable, want) {
			t.Errorf("редактируемое поле: нет %q в\n%s", want, editable)
		}
	}
	if !regexp.MustCompile(`<textarea name="ХодРешения"`).MatchString(editable) {
		t.Errorf("исходник должен отправляться под именем реквизита:\n%s", editable)
	}
	if strings.Contains(body, "<script>alert(1)") {
		t.Error("сырой script из Markdown попал в страницу")
	}

	locked := block("ПолеЗаметка")
	if !strings.Contains(locked, "data-ob-markdown-edit disabled") || !strings.Contains(locked, "data-ob-markdown-source hidden") {
		t.Errorf("readonly_when: нужна отключённая кнопка и скрытый исходник:\n%s", locked)
	}

	grouped := block("ПолеКомментарий")
	for _, want := range []string{"data-ob-markdown-edit disabled", "data-ob-markdown-source hidden", "data-ob-fire-change=\"ПолеКомментарий\""} {
		if !strings.Contains(grouped, want) {
			t.Errorf("после разблокировки группы понадобится %q в %s", want, grouped)
		}
	}

	// HTML-парсер поглощает первый LF после открывающего тега textarea.
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var source string
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "textarea" {
			continue
		}
		for _, attr := range n.Attr {
			if attr.Key == "name" && attr.Val == "ХодРешения" && n.FirstChild != nil {
				source = n.FirstChild.Data
			}
		}
	}
	if source != solution {
		t.Errorf("исходник после разбора HTML = %q, ожидали %q", source, solution)
	}

	readonly := block("ПолеАнализ")
	if !strings.Contains(readonly, "<li>риск</li>") || strings.Contains(readonly, "data-ob-markdown-edit") {
		t.Errorf("только чтение: ждали просмотр без кнопки «Изменить»:\n%s", readonly)
	}

	empty := block("ПолеЧерновик")
	if strings.Contains(empty, "data-ob-markdown-view") || strings.Contains(empty, "data-ob-markdown-source hidden") {
		t.Errorf("пустое значение должно сразу показывать textarea:\n%s", empty)
	}
	if !strings.Contains(body, ".ob-markdown-view{") {
		t.Error("нет CSS просмотра Markdown")
	}
}
