package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/printform"
	"github.com/ivantit66/onebase/internal/processor"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/widget"
)

// Дата документа — местная полночь, то есть в UTC восточной зоны это
// предыдущий день. Список показывал 29.12.2026, а печатная форма, подпись оси
// графика, «Мои последние документы», выгрузка списка в Excel и история
// изменений — 28.12: они печатали момент в зоне драйвера.
//
// Западная зона проверяет обратную ошибку: дата, записанная строкой без зоны,
// и дата-константа — стенные часы, и сдвигать их на день назад нельзя.
func TestDocumentDate_SameDayInEveryView(t *testing.T) {
	for _, zone := range []string{"Asia/Almaty", "UTC", "America/New_York"} {
		t.Run(zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			// Зона фиксируется: на UTC-раннере проверять было бы нечего.
			saved := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = saved })

			for name, date := range map[string]any{
				"момент":          time.Date(2026, 12, 29, 0, 0, 0, 0, loc),
				"строка без зоны": "2026-12-29",
			} {
				t.Run(name, func(t *testing.T) {
					dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
						checkDocumentDateViews(t, db, date)
					})
				})
			}
		})
	}
}

func checkDocumentDateViews(t *testing.T, db *storage.DB, date any) {
	t.Helper()
	const day, previousDay = "29.12.2026", "28.12"
	ctx := context.Background()
	doc := &metadata.Entity{
		Name: "РасходДата", Kind: metadata.KindDocument,
		Fields: []metadata.Field{
			{Name: "Номер", Type: metadata.FieldTypeString},
			{Name: "Дата", Type: metadata.FieldTypeDate},
			{Name: "Сумма", Type: metadata.FieldTypeNumber},
		},
	}
	s := newSubmitTestServerOn(t, db, []*metadata.Entity{doc})
	s.widgetCache = widget.NewCache(time.Minute)
	if err := db.EnsureAuditSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateConstants(ctx, []*metadata.Constant{{Name: "ДатаДоговора", Type: metadata.FieldTypeDate}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetConstant(ctx, "ДатаДоговора", "2026-12-29"); err != nil {
		t.Fatal(err)
	}
	s.reg.LoadWidgets([]*metadata.Widget{
		{Name: "Последние", Type: metadata.WidgetTypeRecent, Title: "Последние", Scope: "all"},
		{Name: "Продажи", Type: metadata.WidgetTypeChart, Title: "Продажи", ChartKind: "bar",
			Query:  "ВЫБРАТЬ Дата, Сумма ИЗ Документ.РасходДата",
			XField: "Дата", YFields: []string{"Сумма"}},
	})
	s.reg.LoadLayoutForms([]*printform.LayoutForm{{
		Name: "Накладная", Document: doc.Name,
		Layout: &printform.LayoutTemplate{Areas: []*printform.LayoutArea{{
			Name: "Заголовок",
			Rows: []printform.LayoutRow{{Cells: []printform.LayoutCell{
				{Text: "Накладная от {{Дата | date}}"},
				{Text: "Договор от {{Константы.ДатаДоговора | date}}"},
				{Text: "Отгрузка {{Дата | datetime}}"},
			}}},
		}}},
	}})
	router := chi.NewRouter()
	s.Mount(router)

	id := uuid.New()
	if err := db.Upsert(ctx, doc.Name, id, map[string]any{"Номер": "РН-1", "Дата": date, "Сумма": 100}, doc); err != nil {
		t.Fatal(err)
	}
	get := func(path string) []byte {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	check := func(view, body, want string) {
		t.Helper()
		if !strings.Contains(body, want) || strings.Contains(body, previousDay) {
			t.Errorf("%s: нет %q или показан предыдущий день:\n%s", view, want, excerptAround(body, "12.2026", "28.12"))
		}
	}
	list := "/ui/document/" + url.PathEscape(doc.Name)
	record := list + "/" + id.String()

	// Список был верным и раньше: с ним сверяются остальные представления.
	check("список", string(get(list)), day)

	page := string(get(record + "/print/" + url.PathEscape("Накладная")))
	check("печатная форма", page, "Накладная от "+day)
	check("дата-константа в печатной форме", page, "Договор от "+day)
	check("печатная форма, дата и время", page, "Отгрузка "+day+" 00:00")

	var recent struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(get("/ui/_widget/"+url.PathEscape("Последние")), &recent); err != nil {
		t.Fatal(err)
	}
	check("последние документы", recent.HTML, "РН-1 от "+day)

	check("ось графика", string(get("/ui/_widget/"+url.PathEscape("Продажи"))), "29.12")

	book, err := excelize.OpenReader(bytes.NewReader(get(list + "/excel")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = book.Close() })
	cell, err := book.GetCellValue("Лист1", "B2")
	if err != nil {
		t.Fatal(err)
	}
	check("выгрузка списка в Excel", cell, day)

	if err := db.Upsert(ctx, doc.Name, id, map[string]any{"Номер": "РН-1",
		"Дата": time.Date(2026, 12, 30, 0, 0, 0, 0, time.Local), "Сумма": 100}, doc); err != nil {
		t.Fatal(err)
	}
	history := string(get(record + "/history"))
	check("история, было", history, day)
	check("история, стало", history, "30.12.2026")
}

// excerptAround оставляет в сообщении об ошибке строки с датами, а не страницу целиком.
func excerptAround(body string, marks ...string) string {
	var out []string
	for line := range strings.Lines(body) {
		for _, mark := range marks {
			if strings.Contains(line, mark) {
				out = append(out, strings.TrimSpace(line))
				break
			}
		}
	}
	return strings.Join(out, "\n")
}

// Дата из запроса на SQLite приходит в UTC, и СкачатьCSV выгружал её днём раньше.
func TestProcessorFormCSVDownload_DateInLocalTime(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("UTC+5", 5*60*60)
	t.Cleanup(func() { time.Local = saved })

	form := processorExecutionForm(&metadata.FormElement{
		Kind: metadata.FormElementButton, Name: "Выгрузить",
		Handlers: map[metadata.FormEventType]string{metadata.FormEventOnClick: "ВыгрузитьНажатие"},
	})
	form.ProgramAST = mustParse(t, `
Процедура ВыгрузитьНажатие()
    Запрос = Новый Запрос;
    Запрос.Текст = "ВЫБРАТЬ Дата ИЗ Документ.РасходДата";
    Шапка = Новый Массив;
    Шапка.Добавить("Дата");
    Строка = Новый Массив;
    Строка.Добавить(Запрос.Выполнить()[0].Дата);
    Строки = Новый Массив;
    Строки.Добавить(Шапка);
    Строки.Добавить(Строка);
    СкачатьCSV("Тест.csv", Строки);
КонецПроцедуры
`)
	proc := &processor.Processor{Name: "Выгрузка", Forms: []*metadata.FormModule{form}}
	srv, db := newProcessorFormEventExecutionServer(t, proc, nil)
	doc := &metadata.Entity{Name: "РасходДата", Kind: metadata.KindDocument,
		Fields: []metadata.Field{{Name: "Дата", Type: metadata.FieldTypeDate}}}
	srv.reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{doc}})
	ctx := context.Background()
	if err := db.Migrate(ctx, []*metadata.Entity{doc}); err != nil {
		t.Fatal(err)
	}
	if err := db.Upsert(ctx, doc.Name, uuid.New(), map[string]any{
		"Дата": time.Date(2026, 12, 29, 0, 0, 0, 0, time.Local)}, doc); err != nil {
		t.Fatal(err)
	}

	rec := postProcessorFormEventExecution(t, srv, proc.Name,
		"application/x-www-form-urlencoded; charset=utf-8", strings.NewReader(processorClickBody("Выгрузить").Encode()))
	resp := decodeFormEventResponse(t, rec.Body.Bytes())
	if !resp.OK || resp.CSV == nil {
		t.Fatalf("CSV result: %+v", resp)
	}
	if got := string(resp.CSV.Content); got != "\uFEFFДата\r\n29.12.2026 00:00:00\r\n" {
		t.Fatalf("CSV = %q, ждали дату 29.12.2026 00:00:00", got)
	}
}
