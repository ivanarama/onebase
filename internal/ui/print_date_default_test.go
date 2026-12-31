package ui

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/printform"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/xuri/excelize/v2"
)

// Тег {{Дата}} без «| date» печатал значение Go как есть:
// «2026-12-28 19:00:00 +0000 UTC». Теперь дата без формата выглядит так же, как
// в Строка(): местные дата и время. Печать идёт через HTTP, как у пользователя.
func TestPrintDocument_DateWithoutFormat(t *testing.T) {
	for _, zone := range []struct {
		name   string
		offset int
	}{{"UTC+5", 5 * 60 * 60}, {"UTC", 0}, {"UTC-5", -5 * 60 * 60}} {
		t.Run(zone.name, func(t *testing.T) {
			// Зона фиксируется: на UTC-раннере сдвиг дня проверить нельзя.
			saved := time.Local
			time.Local = time.FixedZone(zone.name, zone.offset)
			t.Cleanup(func() { time.Local = saved })

			dbtest.ForEachDialect(t, checkPrintedDateWithoutFormat)
		})
	}
}

func checkPrintedDateWithoutFormat(t *testing.T, db *storage.DB) {
	const (
		midnight = "29.12.2026 00:00:00"
		moment   = "30.12.2026 14:05:33"
		empty    = "01.01.0001 00:00:00"
	)
	ctx := context.Background()
	dateField := func(name string) metadata.Field {
		return metadata.Field{Name: name, Type: metadata.FieldTypeDate}
	}
	goods := metadata.TablePart{Name: "Товары", Fields: []metadata.Field{dateField("Срок")}}
	doc := &metadata.Entity{
		Name: "РасходПечать", Kind: metadata.KindDocument,
		Fields:     []metadata.Field{dateField("Дата"), dateField("Отгрузка"), dateField("Пустая"), dateField("Незаполненная")},
		TableParts: []metadata.TablePart{goods},
	}
	s := newSubmitTestServerOn(t, db, []*metadata.Entity{doc})

	book := excelize.NewFile()
	if err := book.SetCellStr("Sheet1", "A1", "Накладная от {{Дата}}"); err != nil {
		t.Fatal(err)
	}
	var template bytes.Buffer
	if err := book.Write(&template); err != nil {
		t.Fatal(err)
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}
	s.reg.LoadLayoutForms([]*printform.LayoutForm{{
		Name: "Накладная", Document: doc.Name, XLSXTemplate: template.Bytes(),
		Layout: &printform.LayoutTemplate{
			Areas: []*printform.LayoutArea{
				{Name: "Заголовок", Rows: []printform.LayoutRow{{Cells: []printform.LayoutCell{
					{Text: "тег={{Дата}}"},
					{Text: "время={{Отгрузка}}"},
					{Text: "upper={{Дата | upper}}"},
					{Text: "lower={{Дата | lower}}"},
					{Text: "default={{Дата | default:нет}}"},
					{Text: "пустая={{Пустая}}"},
					{Text: "null={{Незаполненная}}."},
					{Text: "null-default={{Незаполненная | default:нет}}"},
					{Parameter: "Отгрузка"},
				}}}},
				{Name: "Строка", Rows: []printform.LayoutRow{{Cells: []printform.LayoutCell{
					{Text: "строка={{Срок}}"},
				}}}},
			},
			Binding: &printform.Binding{Repeat: []printform.RepeatBinding{{Area: "Строка", Source: goods.Name}}},
		},
	}})
	router := chi.NewRouter()
	s.Mount(router)

	id := uuid.New()
	date := time.Date(2026, 12, 29, 0, 0, 0, 0, time.Local)
	if err := db.Upsert(ctx, doc.Name, id, map[string]any{
		"Дата": date, "Отгрузка": time.Date(2026, 12, 30, 14, 5, 33, 0, time.Local), "Пустая": time.Time{},
	}, doc); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertTablePartRows(ctx, doc.Name, goods.Name, id, []map[string]any{{"Срок": date}}, goods); err != nil {
		t.Fatal(err)
	}
	get := func(suffix string) []byte {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
			"/ui/document/"+url.PathEscape(doc.Name)+"/"+id.String()+"/print/"+url.PathEscape("Накладная")+suffix, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("печать%s: status=%d body=%s", suffix, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}

	cells := printedCells(string(get("")))
	for _, want := range []string{
		"тег=" + midnight, "время=" + moment,
		"upper=" + midnight, "lower=" + midnight, "default=" + midnight,
		"пустая=" + empty, "null=.", "null-default=нет",
		moment, // ячейка-параметр с автопривязкой по имени поля
		"строка=" + midnight,
	} {
		if !slices.Contains(cells, want) {
			t.Errorf("в печатной форме нет ячейки %q", want)
		}
	}
	if t.Failed() {
		t.Logf("напечатано:\n%s", strings.Join(cells, "\n"))
	}

	out, err := excelize.OpenReader(bytes.NewReader(get("/xlsx")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = out.Close() })
	if got, err := out.GetCellValue("Sheet1", "A1"); err != nil || got != "Накладная от "+midnight {
		t.Errorf("Excel-бланк: A1 = %q, %v; ждали дату %s", got, err, midnight)
	}

	// Вид по умолчанию — тот же, что у Строка(): правило одно на печать и DSL.
	for want, value := range map[string]time.Time{midnight: date, empty: {}} {
		program := mustParse(t, "Функция Вид() Экспорт\n\tВозврат Строка(Значение);\nКонецФункции\n")
		var got any
		if err := s.interp.RunWithResult(program.Procedures[0], nil, &got, map[string]any{"Значение": value.UTC()}); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("Строка(%v) = %v, а печать без формата — %s", value, got, want)
		}
	}
}

var printedCellRe = regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`)

// printedCells возвращает тексты ячеек печатной формы.
func printedCells(page string) []string {
	var cells []string
	for _, m := range printedCellRe.FindAllStringSubmatch(page, -1) {
		cells = append(cells, strings.TrimSpace(m[1]))
	}
	return cells
}
