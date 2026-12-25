package ui

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dsl/ast"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
)

// These regressions execute the same form-event and DSL calls as a user button.
// The OnFill hook must load the saved source, never the pending form/writer data.
func TestDSLFill_ObjectSourcesThroughFormEvent(t *testing.T) {
	for _, mode := range []string{"form", "writer", "reference", "catalog", "catalog-reference", "invalid"} {
		for _, state := range []string{"saved", "new", "deleted", "based-on", "row-access", "transaction"} {
			if (mode == "reference" || mode == "catalog-reference" || mode == "invalid") && state != "saved" {
				continue
			}
			t.Run(mode+"/"+state, func(t *testing.T) {
				source := &metadata.Entity{Name: "FillSource", Kind: metadata.KindDocument,
					Fields:     []metadata.Field{{Name: "Номер", Type: metadata.FieldTypeString}, {Name: "Текст", Type: metadata.FieldTypeString}, {Name: "Owner", Type: metadata.FieldTypeString}},
					TableParts: []metadata.TablePart{{Name: "Строки", Fields: []metadata.Field{{Name: "Текст", Type: metadata.FieldTypeString}}}},
				}
				catalog := mode == "catalog" || mode == "catalog-reference"
				if catalog {
					source.Kind = metadata.KindCatalog
					source.Fields[0].Name = "Наименование"
				}
				receiver := &metadata.Entity{Name: "FillReceiver", Kind: metadata.KindDocument, BasedOn: []string{source.Name},
					Fields: []metadata.Field{{Name: "Текст", Type: metadata.FieldTypeString}}, TableParts: source.TableParts,
				}
				if state == "based-on" {
					receiver.BasedOn = []string{"OtherSource"}
				}
				srv, ctx := newSubmitTestServer(t, []*metadata.Entity{source, receiver})
				sourceID := uuid.New()
				if state != "new" && !catalog {
					if err := srv.store.Upsert(ctx, source.Name, sourceID, map[string]any{"Номер": "SRC-1", "Текст": "saved header", "Owner": "u"}, source); err != nil {
						t.Fatal(err)
					}
					if err := srv.store.UpsertTablePartRows(ctx, source.Name, "Строки", sourceID, []map[string]any{{"Текст": "saved row"}}, source.TableParts[0]); err != nil {
						t.Fatal(err)
					}
				}
				onFill := mustParse(t, `Процедура ОбработкаЗаполнения(Основание)
     ЭтотОбъект.Текст = Основание.Текст;
     Для Каждого Стр Из Основание.Строки Цикл
      Нов = ЭтотОбъект.Строки.Добавить();
      Нов.Текст = Стр.Текст;
     КонецЦикла;
    КонецПроцедуры`)
				before := ""
				arg := "Объект"
				switch mode {
				case "writer", "catalog", "catalog-reference":
					manager := "Документы"
					if catalog {
						manager = "Справочники"
					}
					arg = "Осн"
					before = fmt.Sprintf("Осн = %s.FillSource.Создать();", manager)
					if state != "new" {
						before += fmt.Sprintf(`
       Осн.%s = "DSL-1";
       Осн.Текст = "saved header";
       Осн.Owner = "u";
       Стр = Осн.Строки.Добавить(); Стр.Текст = "saved row";
       Осн.Записать();`, source.Fields[0].Name)
					}
				}
				if state == "transaction" {
					before = "НачатьТранзакцию();\n" + before
				}
				switch state {
				case "deleted":
					if mode == "writer" || catalog {
						before += "\nОсн.Ссылка.Удалить();"
					} else {
						before += fmt.Sprintf("\nДокументы.FillSource.НайтиПоИдентификатору(\"%s\").Удалить();", sourceID)
					}
				case "row-access":
					// HTTP admitted an owned form. Change the persisted owner afterwards;
					// pending form fields still say u and must not authorize reading the row.
					if mode == "writer" || catalog {
						before += "\nОсн.Owner = \"other\"; Осн.Записать();"
					} else {
						before += fmt.Sprintf("\nДругой = Документы.FillSource.НайтиПоИдентификатору(\"%s\").ПолучитьОбъект(); Другой.Owner = \"other\"; Другой.Записать();", sourceID)
					}
				}
				fillArg := arg
				switch mode {
				case "reference":
					fillArg = "Объект.Ссылка"
				case "catalog-reference":
					fillArg = "Осн.Ссылка"
				case "invalid":
					fillArg = "42"
				}
				module := fmt.Sprintf(`Процедура ЗаполнитьНажатие()
     %s
     Приемник = Документы.FillReceiver.Создать();
     %s.Текст = "unsaved header";
     %s.Строки.Очистить();
     Приемник.Заполнить(%s);
     Сообщить(Приемник.Текст);
     Для Каждого Копия Из Приемник.Строки Цикл
 Сообщить(Копия.Текст);
 КонецЦикла;
     %s
    КонецПроцедуры`, before, arg, arg, fillArg, map[bool]string{true: "ОтменитьТранзакцию();"}[state == "transaction"])
				host := source
				if catalog {
					host = receiver
				}
				host.Forms = []*metadata.FormModule{{Name: "ФормаОбъекта", Kind: "object", EntityName: host.Name, LayoutKind: metadata.FormLayoutManaged,
					Elements: []*metadata.FormElement{{Kind: metadata.FormElementButton, Name: "Заполнить", Handlers: map[metadata.FormEventType]string{metadata.FormEventOnClick: "ЗаполнитьНажатие"}}}, ProgramAST: mustParse(t, module)}}
				srv.reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{source, receiver}, Programs: map[string]*ast.Program{receiver.Name: onFill}})
				srv.entitySvc = srv.newEntityService(nil)
				body := url.Values{"_element": {"Заполнить"}, "_event": {string(metadata.FormEventOnClick)}, "_kind": {"object"}, "Текст": {"pending form"}, "Owner": {"u"}}
				if state != "new" && !catalog {
					body.Set("_id", sourceID.String())
				}
				req := httptest.NewRequest("POST", "/ui/document/"+host.Name+"/form-event", strings.NewReader(body.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
				rctx := chi.NewRouteContext()
				rctx.URLParams.Add("kind", "document")
				rctx.URLParams.Add("entity", host.Name)
				req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
				if state == "row-access" {
					user := &auth.User{Login: "u", Roles: []*auth.Role{{Permissions: auth.Permission{
						Documents: map[string][]string{source.Name: {"read", "write", "create", "delete"}, receiver.Name: {"read", "write", "create"}},
						RowAccess: auth.RowAccess{Documents: map[string]auth.RowPolicies{source.Name: {"read": {Field: "Owner", Op: "eq", Value: auth.RowValue{User: "login"}}}}}}}}}
					if catalog {
						perm := &user.Roles[0].Permissions
						perm.Catalogs = map[string][]string{source.Name: perm.Documents[source.Name]}
						perm.RowAccess.Catalogs = map[string]auth.RowPolicies{source.Name: perm.RowAccess.Documents[source.Name]}
						delete(perm.Documents, source.Name)
						delete(perm.RowAccess.Documents, source.Name)
					}
					req = req.WithContext(auth.ContextWithUser(req.Context(), user))
				}
				rec := httptest.NewRecorder()
				srv.handleManagedFormEvent(rec, req)
				if rec.Code != 200 {
					t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
				}
				resp := decodeFormEventResponse(t, rec.Body.Bytes())
				if mode == "invalid" {
					if resp.OK || !strings.Contains(resp.Error, "получено Число") {
						t.Fatalf("expected DSL type: %+v", resp)
					}
					return
				}
				switch state {
				case "saved", "transaction":
					if !resp.OK {
						t.Fatalf("fill failed: %s", resp.Error)
					}
					if len(resp.Messages) != 2 || resp.Messages[0] != "saved header" || resp.Messages[1] != "saved row" {
						t.Fatalf("saved source not copied: %v", resp.Messages)
					}
				case "new", "deleted":
					if resp.OK || !strings.Contains(resp.Error, "основание не записано") || strings.Contains(resp.Error, "*ui.") {
						t.Fatalf("expected unsaved source diagnostic: %+v", resp)
					}
				case "based-on":
					if resp.OK || !strings.Contains(resp.Error, "не вводится на основании") {
						t.Fatalf("based_on bypassed: %+v", resp)
					}
				case "row-access":
					if resp.OK || !strings.Contains(resp.Error, "доступ") || len(resp.Messages) != 0 {
						t.Fatalf("source read access bypassed: %+v", resp)
					}
				}
			})
		}
	}
}
