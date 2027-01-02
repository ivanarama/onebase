package ui

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"
	"golang.org/x/net/html"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// На SQLite дата журнала уходила в Excel необработанной строкой в UTC: на экране
// 29.12.2026, в файле — 2026-12-28T23:00:00Z. Экран и выгрузка одного журнала
// обязаны показывать одну таблицу, поэтому тест читает обе через HTTP и сверяет
// с общим ожиданием.
//
// Восточная зона ловит сдвиг дня при печати момента в UTC, западная — обратную
// ошибку: разбор даты без зоны как UTC.
func TestJournalDate_ExcelMatchesScreen(t *testing.T) {
	for _, zone := range []string{"Asia/Almaty", "UTC", "America/New_York"} {
		t.Run(zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			saved := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = saved })
			dbtest.ForEachDialect(t, checkJournalDates)
		})
	}
}

func checkJournalDates(t *testing.T, db *storage.DB) {
	field := func(name string, typ metadata.FieldType) metadata.Field {
		return metadata.Field{Name: name, Type: typ}
	}
	sale := &metadata.Entity{Name: "РеализацияЖД", Kind: metadata.KindDocument, Fields: []metadata.Field{
		field("Номер", metadata.FieldTypeString), field("Дата", metadata.FieldTypeDate),
		field("Отгружено", metadata.FieldTypeDate)}}
	refund := &metadata.Entity{Name: "ВозвратЖД", Kind: metadata.KindDocument, Fields: []metadata.Field{
		field("Номер", metadata.FieldTypeString), field("ДатаВозврата", metadata.FieldTypeDate),
		field("Принято", metadata.FieldTypeDate)}}
	s := newSubmitTestServerOn(t, db, []*metadata.Entity{sale, refund})
	s.reg.LoadJournals([]*metadata.Journal{{
		Name: "ДокументыЖД", Documents: []string{sale.Name, refund.Name},
		// Все три способа связать колонку с реквизитом: имя, fallback и map.
		Columns: []metadata.JournalColumn{
			{Field: "Номер"},
			{Field: "Дата", Fallback: []string{"ДатаВозврата"}},
			{Field: "Срок", Map: map[string]string{sale.Name: "Отгружено", refund.Name: "Принято"}},
		},
		Filters: []metadata.JournalFilter{{Field: "Дата", Type: "date_range"}},
	}})

	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.Local) }
	add := func(doc *metadata.Entity, values map[string]any) {
		t.Helper()
		if err := db.Upsert(context.Background(), doc.Name, uuid.New(), values, doc); err != nil {
			t.Fatal(err)
		}
	}
	add(sale, map[string]any{"Номер": "Р-1", "Дата": day(12, 29), "Отгружено": day(12, 30)})
	add(sale, map[string]any{"Номер": "Р-2", "Дата": day(6, 15), "Отгружено": nil})
	add(refund, map[string]any{"Номер": "В-1", "ДатаВозврата": day(12, 30), "Принято": day(12, 31)})

	summer := [][]string{{sale.Name, "Р-2", "15.06.2026", ""}}
	if db.Dialect().Name() == "sqlite" {
		// Старые базы SQLite хранят и дату без зоны — это местные стенные часы.
		add(sale, map[string]any{"Номер": "Р-3", "Дата": "2026-03-01", "Отгружено": "2026-03-02"})
		summer = append(summer, []string{sale.Name, "Р-3", "01.03.2026", "02.03.2026"})
	}
	all := append([][]string{
		{refund.Name, "В-1", "30.12.2026", "31.12.2026"},
		{sale.Name, "Р-1", "29.12.2026", "30.12.2026"},
	}, summer...)

	router := chi.NewRouter()
	s.Mount(router)
	get := func(target string) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d: %s", target, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	for _, tc := range []struct {
		name, query string
		want        [][]string
	}{
		{"без отбора", "", all},
		{"отбор по дате", "?f.Дата.to=2026-07-01", summer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := get("/ui/journal/документыжд" + tc.query)
			if got := journalScreenRows(t, page); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("экран:\n got %q\nwant %q", got, tc.want)
			}
			if got := journalExcelRows(t, get("/ui/journal/документыжд/excel"+tc.query)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Excel:\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

// Пустая дата — не момент: перевод в зону западнее UTC дал бы 31.12.0000.
func TestJournalDate_EmptyDateNotShiftedInExcel(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("UTC-5", -5*3600)
	t.Cleanup(func() { time.Local = saved })
	doc := &metadata.Entity{Name: "ПустаяЖД", Kind: metadata.KindDocument,
		Fields: []metadata.Field{{Name: "Дата", Type: metadata.FieldTypeDate}}}
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{doc})
	s.reg.LoadJournals([]*metadata.Journal{{Name: "ПустыеЖД", Documents: []string{doc.Name},
		Columns: []metadata.JournalColumn{{Field: "Дата"}}}})
	if err := s.store.Upsert(ctx, doc.Name, uuid.New(), map[string]any{"Дата": time.Time{}}, doc); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	s.Mount(router)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/journal/пустыежд/excel", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("выгрузка: %d: %s", w.Code, w.Body.String())
	}
	want := [][]string{{doc.Name, "01.01.0001"}}
	if got := journalExcelRows(t, w.Body.Bytes()); !reflect.DeepEqual(got, want) {
		t.Errorf("Excel: got %q, want %q", got, want)
	}
}

// journalScreenRows читает строки таблицы журнала без последней колонки с кнопкой.
func journalScreenRows(t *testing.T, page []byte) [][]string {
	t.Helper()
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	var text func(*html.Node) string
	text = func(n *html.Node) string {
		if n.Type == html.TextNode {
			return n.Data
		}
		var b strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			b.WriteString(text(c))
		}
		return b.String()
	}
	var rows [][]string
	for n := range root.Descendants() {
		if n.Type != html.ElementNode || n.Data != "tr" {
			continue
		}
		if _, ok := keyboardHTMLAttr(n, "data-ob-list-row"); !ok {
			continue
		}
		var cells []string
		for c := range n.ChildNodes() {
			if c.Type == html.ElementNode && c.Data == "td" {
				cells = append(cells, strings.TrimSpace(text(c)))
			}
		}
		if len(cells) == 0 {
			t.Fatal("строка журнала без ячеек")
		}
		rows = append(rows, cells[:len(cells)-1])
	}
	return rows
}

func journalExcelRows(t *testing.T, data []byte) [][]string {
	t.Helper()
	book, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := book.Close(); err != nil {
			t.Error(err)
		}
	}()
	rows, err := book.GetRows(book.GetSheetName(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("в книге нет шапки")
	}
	// GetRows отбрасывает пустой хвост строки — возвращаем его по ширине шапки.
	for i := range rows {
		for len(rows[i]) < len(rows[0]) {
			rows[i] = append(rows[i], "")
		}
	}
	return rows[1:]
}
