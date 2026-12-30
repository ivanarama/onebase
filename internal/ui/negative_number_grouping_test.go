package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/widget"
)

// Отрицательные целые от −1 до −999999 и одно семизначное. Опасны случаи, где
// число цифр кратно трём (−123, −400, −123456, −999999): минус там оказывался
// отдельной «группой» разрядов и печатался через пробел — «- 400».
var negativeGroupingCases = []struct {
	n    int64
	want string
}{
	{-1, "-1"},
	{-12, "-12"},
	{-123, "-123"},
	{-400, "-400"},
	{-1234, "-1 234"},
	{-12345, "-12 345"},
	{-123456, "-123 456"},
	{-400000, "-400 000"},
	{-999999, "-999 999"},
	{-1234567, "-1 234 567"},
}

// negativeGroupingQuery — одна строка, по две колонки на случай: целый литерал
// (SQLite отдаёт int64) и литерал с «.0» (SQLite отдаёт float64). Так одной
// выборкой проходят обе ветки показа целого значения в ячейке.
func negativeGroupingQuery() string {
	parts := make([]string, 0, 2*len(negativeGroupingCases))
	for i, c := range negativeGroupingCases {
		parts = append(parts, fmt.Sprintf("%d КАК Ц%d", c.n, i), fmt.Sprintf("%d.0 КАК Д%d", c.n, i))
	}
	return "ВЫБРАТЬ " + strings.Join(parts, ", ")
}

var (
	tdTextRe         = regexp.MustCompile(`<td[^>]*>([^<]*)</td>`)
	dataTableStartRe = regexp.MustCompile(`(?i)<table><thead><tr><th>ц0</th>`)
)

// Знак отрицательного числа в ячейке отчёта не отрывается от цифр: −400
// печатается «-400», а не «- 400». Проверка идёт HTML-страницей отчёта — тем
// же путём, каким человек видит кредитовое сальдо в ОСВ.
func TestReportNegativeIntegerKeepsSignWithDigits(t *testing.T) {
	rep := &report.Report{Name: "Отрицательные", Query: negativeGroupingQuery()}
	s := newReportExportTestServer(t, rep)
	router := chi.NewRouter()
	s.Mount(router)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/report/"+urlEscape(rep.Name)+"?__run=1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET отчёта: %d: %s", w.Code, w.Body.String())
	}
	page := w.Body.String()
	// На странице есть и таблица настроек со своими <td>, поэтому берём именно
	// таблицу данных — её шапка начинается с первой колонки выборки. Имена
	// колонок компилятор запроса отдаёт в нижнем регистре.
	loc := dataTableStartRe.FindStringIndex(page)
	if loc == nil {
		t.Fatalf("таблица данных отчёта не найдена:\n%s", page)
	}
	table := page[loc[0]:]
	table = table[:strings.Index(table, "</table>")]
	var cells []string
	for _, m := range tdTextRe.FindAllStringSubmatch(table, -1) {
		cells = append(cells, m[1])
	}
	if len(cells) != 2*len(negativeGroupingCases) {
		t.Fatalf("ячеек %d, ждали %d: %q", len(cells), 2*len(negativeGroupingCases), cells)
	}
	for i, c := range negativeGroupingCases {
		if got := cells[2*i]; got != c.want {
			t.Errorf("целое %d в отчёте показано %q, ждали %q", c.n, got, c.want)
		}
		if got := cells[2*i+1]; got != c.want {
			t.Errorf("целое значение %d.0 в отчёте показано %q, ждали %q", c.n, got, c.want)
		}
	}
}

// Колонки list-виджета с format: number и money идут через ту же разбивку на
// разряды, что и отчёт. Раньше они отделяли знак сами; теперь знак отделяет
// общая разбивка, и проверка закрепляет, что виджет от этого не пострадал.
// Последняя колонка — граница округления: −0,4 рубля показываются «0 ₽», без
// «минус нуля».
func TestWidgetListNegativeNumberAndMoneyKeepSignWithDigits(t *testing.T) {
	cols := make([]metadata.WidgetColumn, 0, 2*len(negativeGroupingCases)+1)
	for i := range negativeGroupingCases {
		cols = append(cols,
			metadata.WidgetColumn{Field: fmt.Sprintf("Ц%d", i), Format: "number"},
			metadata.WidgetColumn{Field: fmt.Sprintf("Д%d", i), Format: "money"})
	}
	cols = append(cols, metadata.WidgetColumn{Field: "Копейки", Format: "money"})
	s := newReportExportTestServer(t, &report.Report{Name: "Пусто", Query: "ВЫБРАТЬ 1 КАК Н"})
	s.reg.LoadWidgets([]*metadata.Widget{{
		Name: "ОтрицательныеСуммы", Type: metadata.WidgetTypeList, Title: "Суммы",
		Query:   negativeGroupingQuery() + ", -0.4 КАК Копейки",
		Columns: cols,
	}})
	s.widgetCache = widget.NewCache(time.Minute)
	s.messages = NewMessageStore()
	router := chi.NewRouter()
	s.Mount(router)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/_widget/"+urlEscape("ОтрицательныеСуммы"), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("ответ виджета не JSON: %v\n%s", err, rec.Body.String())
	}
	var cells []string
	for _, m := range tdTextRe.FindAllStringSubmatch(payload.HTML, -1) {
		cells = append(cells, m[1])
	}
	if len(cells) != len(cols) {
		t.Fatalf("ячеек %d, ждали %d: %q", len(cells), len(cols), cells)
	}
	for i, c := range negativeGroupingCases {
		if got := cells[2*i]; got != c.want {
			t.Errorf("format: number, %d показано %q, ждали %q", c.n, got, c.want)
		}
		if got, want := cells[2*i+1], c.want+" ₽"; got != want {
			t.Errorf("format: money, %d показано %q, ждали %q", c.n, got, want)
		}
	}
	if got := cells[len(cells)-1]; got != "0 ₽" {
		t.Errorf("format: money, −0,4 показано %q, ждали «0 ₽»", got)
	}
}
