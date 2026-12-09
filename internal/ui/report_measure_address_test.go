package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

// Отчёт с двумя показателями по одному полю (сумма и среднее «Количество»).
// Основная компоновка — ровно та, что в заявке: сортировка, оформление и
// диаграмма адресуют показатель именем поля. Вариант «ПоСреднему» адресует
// показатели заголовками (title).
const measureAddressRegisterYAML = `name: Склад
dimensions:
  - name: Товар
    type: string
resources:
  - name: Количество
    type: number
`

const measureAddressReportYAML = `name: ДваПоказателя
query: |
  ВЫБРАТЬ Товар, Количество
  ИЗ РегистрНакопления.Склад
composition:
  groupings: [Товар]
  measures:
    - field: Количество
      agg: sum
      title: СуммаКол
    - field: Количество
      agg: avg
      title: СреднееКол
  totals:
    grand: true
  sort:
    - field: Количество
      dir: desc
  conditional:
    - when: "Количество > 30"
      field: Количество
      style:
        background: "#ffff00"
  chart:
    type: bar
    category: Товар
    series: [Количество]
variants:
  - name: ПоСреднему
    composition:
      groupings: [Товар]
      detail: true
      measures:
        - field: Количество
          agg: sum
          title: СуммаКол
        - field: Количество
          agg: avg
          title: СреднееКол
      totals:
        grand: true
      sort:
        - field: СреднееКол
          dir: desc
      conditional:
        - when: "СреднееКол > 22"
          field: СреднееКол
          style:
            background: "#00ff00"
      chart:
        type: bar
        category: Товар
        series: [СуммаКол, СреднееКол]
`

type composedRow struct {
	class string
	label string
	cells []composedCellView
}

type composedCellView struct {
	style string
	text  string
}

var (
	composedRowRe  = regexp.MustCompile(`<tr class="(grp|det|grand|subtotal)"[^>]*><td[^>]*>(.*?)</td>(.*?)</tr>`)
	composedCellRe = regexp.MustCompile(`<td class="num" style="([^"]*)">([^<]*)</td>`)
	reportChartRe  = regexp.MustCompile(`(?s)<script type="application/json" id="ob-report-chart">(.*?)</script>`)
)

func parseComposedRows(page string) []composedRow {
	var rows []composedRow
	for _, m := range composedRowRe.FindAllStringSubmatch(page, -1) {
		r := composedRow{class: m[1], label: strings.TrimSpace(strings.TrimLeft(m[2], "▼▶ "))}
		for _, c := range composedCellRe.FindAllStringSubmatch(m[3], -1) {
			r.cells = append(r.cells, composedCellView{style: c[1], text: c[2]})
		}
		rows = append(rows, r)
	}
	return rows
}

type reportChartSeries struct {
	Name string    `json:"name"`
	Data []float64 `json:"data"`
}

func parseReportChart(t *testing.T, page string) []reportChartSeries {
	t.Helper()
	m := reportChartRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("на странице нет диаграммы отчёта")
	}
	var opt struct {
		Series []reportChartSeries `json:"series"`
	}
	if err := json.Unmarshal([]byte(m[1]), &opt); err != nil {
		t.Fatalf("диаграмма отчёта не JSON: %v\n%s", err, m[1])
	}
	return opt.Series
}

func newMeasureAddressReportRouter(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		filepath.Join("registers", "склад.yaml"):       measureAddressRegisterYAML,
		filepath.Join("reports", "двапоказателя.yaml"): measureAddressReportYAML,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proj, err := project.Load(dir)
	if err != nil {
		t.Fatalf("project.Load: %v", err)
	}
	t.Cleanup(proj.Close)

	ctx := context.Background()
	db, err := storage.ConnectSQLite(ctx, filepath.Join(t.TempDir(), "measures.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := db.Migrate(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureSettingsSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateRegisters(ctx, proj.Registers); err != nil {
		t.Fatal(err)
	}
	reg := proj.Registers[0]
	period := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	// Стол — 10 и 30 (сумма 40, среднее 20), Стул — 25 (сумма и среднее 25).
	for _, mv := range []struct {
		item string
		qty  int64
	}{{"Стол", 10}, {"Стол", 30}, {"Стул", 25}} {
		rows := []map[string]any{{"Товар": mv.item, "Количество": decimal.NewFromInt(mv.qty), "ВидДвижения": "Приход"}}
		if err := db.WriteMovements(ctx, reg.Name, "Док", uuid.New(), rows, reg, &period); err != nil {
			t.Fatalf("движение %s %d: %v", mv.item, mv.qty, err)
		}
	}

	registry := runtime.NewRegistry()
	registry.Load(runtime.LoadOptions{Registers: proj.Registers, Reports: proj.Reports})
	s := &Server{store: db, reg: registry}
	t.Cleanup(s.Close)
	router := chi.NewRouter()
	s.Mount(router)
	return router
}

func getReportPage(t *testing.T, router http.Handler, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d: %s", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func groupRows(rows []composedRow, class string) []composedRow {
	var out []composedRow
	for _, r := range rows {
		if r.class == class {
			out = append(out, r)
		}
	}
	return out
}

func describeRows(rows []composedRow) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(r.class + " " + r.label + ":")
		for _, c := range r.cells {
			b.WriteString(" " + c.text + "{" + c.style + "}")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Сортировка, условное оформление и диаграмма отчёта с двумя показателями по
// одному полю указывают на один и тот же показатель. Имя поля — первый
// объявленный (сумма), заголовок — свой показатель. Раньше все три шли по
// последнему объявленному (среднему), хотя столбец «сумма» стоял первым: отчёт
// ставил Стул (сумма 25) выше Стола (сумма 40), не подсвечивал Стол и рисовал
// средние.
func TestReportRepeatedFieldMeasuresAddressedByFieldAndTitle(t *testing.T) {
	router := newMeasureAddressReportRouter(t)

	t.Run("имя поля — первый объявленный показатель", func(t *testing.T) {
		page := getReportPage(t, router, "/ui/report/"+urlEscape("ДваПоказателя")+"?__run=1")
		rows := parseComposedRows(page)
		groups := groupRows(rows, "grp")
		if len(groups) != 2 || groups[0].label != "Стол" || groups[1].label != "Стул" {
			t.Fatalf("сортировка по «Количество» desc должна идти по сумме (Стол 40, Стул 25):\n%s", describeRows(rows))
		}
		for _, g := range groups {
			if len(g.cells) != 2 {
				t.Fatalf("у группы %s ждали 2 показателя:\n%s", g.label, describeRows(rows))
			}
		}
		стол, стул := groups[0], groups[1]
		if стол.cells[0].text != "40" || стол.cells[1].text != "20" || стул.cells[0].text != "25" || стул.cells[1].text != "25" {
			t.Fatalf("значения показателей:\n%s", describeRows(rows))
		}
		if !strings.Contains(стол.cells[0].style, "#ffff00") {
			t.Errorf("сумма Стола 40 > 30 должна быть подсвечена:\n%s", describeRows(rows))
		}
		if strings.Contains(стол.cells[1].style, "#ffff00") {
			t.Errorf("правило на «Количество» красит один показатель — первый, а не соседний столбец среднего:\n%s", describeRows(rows))
		}
		if strings.Contains(стул.cells[0].style, "#ffff00") || strings.Contains(стул.cells[1].style, "#ffff00") {
			t.Errorf("Стул (25) не больше 30 и не подсвечивается:\n%s", describeRows(rows))
		}
		series := parseReportChart(t, page)
		if len(series) != 1 || series[0].Name != "Количество" || !equalFloats(series[0].Data, []float64{40, 25}) {
			t.Errorf("ряд «Количество» диаграммы должен рисовать суммы [40 25] в порядке групп, получено %+v", series)
		}
	})

	t.Run("заголовок — свой показатель", func(t *testing.T) {
		page := getReportPage(t, router, "/ui/report/"+urlEscape("ДваПоказателя")+"?__run=1&__variant="+urlEscape("ПоСреднему"))
		if strings.Contains(page, "Предупреждения компоновки") {
			t.Fatalf("адрес по заголовку не должен давать предупреждений компоновки:\n%s", page)
		}
		rows := parseComposedRows(page)
		groups := groupRows(rows, "grp")
		if len(groups) != 2 || groups[0].label != "Стул" || groups[1].label != "Стол" {
			t.Fatalf("сортировка по «СреднееКол» desc должна идти по среднему (Стул 25, Стол 20):\n%s", describeRows(rows))
		}
		стул, стол := groups[0], groups[1]
		if !strings.Contains(стул.cells[1].style, "#00ff00") {
			t.Errorf("среднее Стула 25 > 22 должно быть подсвечено:\n%s", describeRows(rows))
		}
		if strings.Contains(стул.cells[0].style, "#00ff00") {
			t.Errorf("правило на «СреднееКол» не красит столбец суммы:\n%s", describeRows(rows))
		}
		if strings.Contains(стол.cells[1].style, "#00ff00") {
			t.Errorf("среднее Стола 20 не больше 22:\n%s", describeRows(rows))
		}
		// Детальная строка: показатель — сырое значение поля, заголовок в условии
		// означает то же поле. Стул — одно движение 25 > 22.
		var стулDetail *composedRow
		for i, r := range rows {
			if r.class == "grp" && r.label == "Стул" && i+1 < len(rows) && rows[i+1].class == "det" {
				стулDetail = &rows[i+1]
			}
		}
		if стулDetail == nil || len(стулDetail.cells) != 2 || !strings.Contains(стулDetail.cells[1].style, "#00ff00") || strings.Contains(стулDetail.cells[0].style, "#00ff00") {
			t.Errorf("детальная строка Стула: условие по заголовку красит только столбец среднего:\n%s", describeRows(rows))
		}
		series := parseReportChart(t, page)
		if len(series) != 2 ||
			series[0].Name != "СуммаКол" || !equalFloats(series[0].Data, []float64{25, 40}) ||
			series[1].Name != "СреднееКол" || !equalFloats(series[1].Data, []float64{25, 20}) {
			t.Errorf("ряды по заголовкам: ждали СуммаКол [25 40] и СреднееКол [25 20], получено %+v", series)
		}
	})
}

func equalFloats(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
