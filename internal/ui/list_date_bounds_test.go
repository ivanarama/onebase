package ui

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// Отбор «с/по» по дате задаёт местные сутки. На SQLite граница «2026-12-29»
// сравнивалась как текст с моментом в UTC («2026-12-28T19:00:00Z»): восточнее
// UTC «с 29.12» терял документы за 29.12, а журнал в UTC и западнее не находил
// их и по «по 29.12».
//
// Список, журнал и их выгрузки в Excel обязаны найти одни и те же документы,
// поэтому тест спрашивает все четыре страницы через HTTP.
func TestListDateBounds_LocalDay(t *testing.T) {
	for _, tc := range []struct {
		zone string
		day  string
	}{
		{"Asia/Almaty", "2026-12-29"},
		{"UTC", "2026-12-29"},
		// Сутки перехода на зимнее и на летнее время: 25 и 23 часа.
		{"America/New_York", "2026-11-01"},
		{"Europe/Berlin", "2026-03-29"},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			saved := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = saved })
			day, err := time.ParseInLocation("2006-01-02", tc.day, loc)
			if err != nil {
				t.Fatal(err)
			}
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) { checkListDateBounds(t, db, day) })
		})
	}
}

func checkListDateBounds(t *testing.T, db *storage.DB, day time.Time) {
	doc := &metadata.Entity{Name: "ЗаказСП", Kind: metadata.KindDocument, Fields: []metadata.Field{
		{Name: "Номер", Type: metadata.FieldTypeString}, {Name: "Дата", Type: metadata.FieldTypeDate}}}
	s := newSubmitTestServerOn(t, db, []*metadata.Entity{doc})
	s.reg.LoadJournals([]*metadata.Journal{{
		Name: "ЗаказыСП", Documents: []string{doc.Name},
		Columns: []metadata.JournalColumn{{Field: "Номер"}, {Field: "Дата"}},
		Filters: []metadata.JournalFilter{{Field: "Дата", Type: "date_range"}},
	}})

	at := func(days, hour, minute, sec int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day()+days, hour, minute, sec, 0, time.Local)
	}
	date := func(days int) string { return at(days, 0, 0, 0).Format("2006-01-02") }

	type document struct {
		number string
		date   any
	}
	docs := []document{
		{"накануне-вечером", at(-1, 23, 59, 59)},
		{"в-полночь", at(0, 0, 0, 0)},
		{"днём", at(0, 15, 0, 0)},
		{"поздно-вечером", at(0, 23, 59, 59)},
		{"назавтра", at(1, 0, 0, 0)},
		{"без-даты", nil},
	}
	if db.Dialect().Name() == "sqlite" {
		// Старые базы SQLite хранят и дату без зоны — это местные стенные часы.
		docs = append(docs,
			document{"старый-накануне", date(-1)},
			document{"старый-день", date(0)},
			document{"старый-18ч", date(0) + " 18:00:00"},
			document{"старый-назавтра", date(1)},
		)
	}
	var saved []string
	for _, d := range docs {
		saved = append(saved, d.number)
		values := map[string]any{"Номер": d.number, "Дата": d.date}
		if err := db.Upsert(context.Background(), doc.Name, uuid.New(), values, doc); err != nil {
			t.Fatal(err)
		}
	}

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

	const clock = "2006-01-02T15:04"
	for _, tc := range []struct {
		name, from, to string
		want           []string
	}{
		{"без отбора", "", "", saved},
		{"с дня", date(0), "", []string{"в-полночь", "днём", "поздно-вечером", "назавтра",
			"старый-день", "старый-18ч", "старый-назавтра"}},
		{"по день", "", date(0), []string{"накануне-вечером", "в-полночь", "днём", "поздно-вечером",
			"старый-накануне", "старый-день", "старый-18ч"}},
		{"один день", date(0), date(0), []string{"в-полночь", "днём", "поздно-вечером",
			"старый-день", "старый-18ч"}},
		{"со временем", at(0, 15, 0, 0).Format(clock), at(0, 18, 0, 0).Format(clock),
			[]string{"днём", "старый-18ч"}},
		{"со временем и зоной", at(0, 15, 0, 0).UTC().Format(time.RFC3339), at(0, 23, 59, 59).UTC().Format(time.RFC3339),
			[]string{"днём", "поздно-вечером", "старый-18ч"}},
		{"без верхнего предела", date(0), "9999-12-31", []string{"в-полночь", "днём", "поздно-вечером", "назавтра",
			"старый-день", "старый-18ч", "старый-назавтра"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			for _, number := range tc.want {
				for _, have := range saved {
					if number == have {
						want = append(want, number)
					}
				}
			}
			q := url.Values{}
			if tc.from != "" {
				q.Set("f.Дата.from", tc.from)
			}
			if tc.to != "" {
				q.Set("f.Дата.to", tc.to)
			}
			query := "?" + q.Encode()
			for _, page := range []struct {
				name, path string
				excel      bool
			}{
				{"список", "/ui/document/заказсп", false},
				{"список в Excel", "/ui/document/заказсп/excel", true},
				{"журнал", "/ui/journal/заказысп", false},
				{"журнал в Excel", "/ui/journal/заказысп/excel", true},
			} {
				text := string(get(page.path + query))
				if page.excel {
					text = dateBoundsBookText(t, []byte(text))
				}
				var got []string
				for _, number := range saved {
					if strings.Contains(text, number) {
						got = append(got, number)
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s:\n got %q\nwant %q", page.name, got, want)
				}
			}
		})
	}
}

func dateBoundsBookText(t *testing.T, data []byte) string {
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
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(strings.Join(row, "\t") + "\n")
	}
	return b.String()
}
