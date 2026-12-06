package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/processor"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

func TestManagedConditionalTableProcessorHTTP(t *testing.T) {
	form := processorExecutionForm(
		&metadata.FormElement{
			Kind: metadata.FormElementTablePart, Name: "Table", DataPath: "Объект.Rows",
			HiddenWhen: "НЕ Gate",
		},
		&metadata.FormElement{
			Kind: metadata.FormElementButton, Name: "Reveal",
			Handlers: map[metadata.FormEventType]string{metadata.FormEventOnClick: "Reveal"},
		},
	)
	form.ProgramAST = mustParse(t, `
Процедура Reveal()
	Строка = Объект.Rows.Добавить();
	Строка.Text = "server row";
	Объект.Gate = Истина;
КонецПроцедуры
`)
	proc, err := processor.ParseBytes([]byte(`
name: ConditionalTable
params:
  - {name: Gate, type: bool, default: false}
table_parts:
  - name: Rows
    fields:
      - {name: Text, type: string}
`))
	require.NoError(t, err)
	proc.Forms = []*metadata.FormModule{form}
	srv, _ := newProcessorFormEventExecutionServer(t, proc, nil)
	router := chi.NewRouter()
	srv.Mount(router)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/processor/"+proc.Name, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	table := conditionalTableWrapper(t, rec.Body.String())
	_, disabled := keyboardHTMLAttr(table, "disabled")
	require.True(t, disabled)
	style, _ := keyboardHTMLAttr(table, "style")
	require.Contains(t, style, "display:none")
	require.NotNil(t, keyboardFindHTML(table, func(node *html.Node) bool {
		name, _ := keyboardHTMLAttr(node, "data-sg-tp")
		return name == "Rows"
	}))
	path, _ := keyboardHTMLAttr(table, "data-ob-el-path")
	require.NotEmpty(t, path)

	body := processorClickBody("Reveal")
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/ui/processor/"+proc.Name+"/form-event", strings.NewReader(body.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	response := decodeFormEventResponse(t, rec.Body.Bytes())
	require.True(t, response.OK, response.Error)
	require.NotNil(t, response.ElementStates)
	require.Contains(t, response.ElementStates.Hidden, path)
	require.False(t, response.ElementStates.Hidden[path])
	require.Len(t, response.TableParts["Rows"], 1)
	require.Equal(t, "server row", response.TableParts["Rows"][0]["Text"])
}

func TestManagedConditionalTableInitialHTMLHidesExistingRows(t *testing.T) {
	for _, layout := range []struct {
		name   string
		noGrid bool
	}{
		{"slick", false},
		{"no_grid", true},
	} {
		t.Run(layout.name, func(t *testing.T) {
			part := metadata.TablePart{Name: "Rows", Fields: []metadata.Field{{Name: "Text", Type: metadata.FieldTypeString}}}
			table := &metadata.FormElement{
				Kind: metadata.FormElementTablePart, Name: "Table", DataPath: "Объект.Rows",
				HiddenWhen: "НЕ Gate", NoGrid: layout.noGrid,
			}
			entity := &metadata.Entity{Name: "ConditionalRecord", Kind: metadata.KindCatalog,
				Fields:     []metadata.Field{{Name: "Gate", Type: metadata.FieldTypeBool}},
				TableParts: []metadata.TablePart{part}, Forms: []*metadata.FormModule{managedObjectForm(table)},
			}
			srv, ctx := newSubmitTestServer(t, []*metadata.Entity{entity})
			router := chi.NewRouter()
			srv.Mount(router)
			id := uuid.New()
			const text = "initial row sentinel"
			require.NoError(t, srv.store.Upsert(ctx, entity.Name, id, map[string]any{"Gate": false}, entity))
			require.NoError(t, srv.store.UpsertTablePartRows(ctx, entity.Name, part.Name, id, []map[string]any{{"Text": text}}, part))
			target := "/ui/catalog/" + entity.Name + "/" + id.String()
			get := func() string {
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
				require.Equal(t, http.StatusOK, rec.Code)
				return rec.Body.String()
			}

			initial := get()
			require.NotContains(t, initial, text)
			wrapper := conditionalTableWrapper(t, initial)
			_, disabled := keyboardHTMLAttr(wrapper, "disabled")
			require.True(t, disabled)

			require.NoError(t, srv.store.Upsert(ctx, entity.Name, id, map[string]any{"Gate": true}, entity))
			shown := get()
			require.Contains(t, shown, text)
			wrapper = conditionalTableWrapper(t, shown)
			_, disabled = keyboardHTMLAttr(wrapper, "disabled")
			require.False(t, disabled)
		})
	}
}

func conditionalTableWrapper(t *testing.T, body string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	require.NoError(t, err)
	wrapper := keyboardFindHTML(doc, func(node *html.Node) bool {
		value, _ := keyboardHTMLAttr(node, "data-ob-hidden-table")
		return node.Type == html.ElementNode && node.Data == "fieldset" && value == "1"
	})
	require.NotNil(t, wrapper, "conditional table missing from HTML")
	return wrapper
}
