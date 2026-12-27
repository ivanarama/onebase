package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/xuri/excelize/v2"
)

// Подпись ссылки в отчёте и виджете подставляется ровно в те колонки, которые
// компилятор доказал ссылками, — во всех формах, которыми запрос выбирает
// ссылку: регистратор, субконто, ссылка присоединённого источника, ВЫБОР и
// ОБЪЕДИНИТЬ из ссылок, ссылочный реквизит через квалификатор. Строка, которая
// лишь выглядит как идентификатор чужого объекта, остаётся строкой (#2690) —
// и в отчёте, и на дашборде.
//
// Проект — настоящий YAML, данные — проведённый документ: обработка создаёт
// элементы и проводит приход тем же путём, что procrun, отчёты и виджеты
// читаются через HTTP-маршруты.
func TestReferenceLabelsFollowProvenReferenceColumns(t *testing.T) {
	dir := t.TempDir()
	for name, body := range referenceLabelProject {
		path := filepath.Join(dir, filepath.FromSlash(name))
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

	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		if err := db.Migrate(ctx, proj.Entities); err != nil {
			t.Fatal(err)
		}
		if err := db.MigrateRegisters(ctx, proj.Registers); err != nil {
			t.Fatal(err)
		}
		if err := db.EnsureAccountsTable(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.SyncAccounts(ctx, proj.ChartsOfAccounts); err != nil {
			t.Fatal(err)
		}
		if err := db.MigrateAccountRegisters(ctx, proj.AccountRegisters); err != nil {
			t.Fatal(err)
		}
		if msgs, runErr, err := RunProcessorOffline(ctx, proj, db, "Наполнить", nil, nil); err != nil || runErr != nil {
			t.Fatalf("наполнение: %v / %v; сообщения: %q", err, runErr, msgs)
		}
		ids := referenceLabelIDs(t, ctx, db, proj)

		s, reg, err := NewOfflineServer(proj, db)
		if err != nil {
			t.Fatal(err)
		}
		reg.LoadWidgets(proj.Widgets)
		router := chi.NewRouter()
		s.Mount(router)
		get := func(t *testing.T, path string) []byte {
			t.Helper()
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s: HTTP %d: %s", path, w.Code, w.Body.String())
			}
			return w.Body.Bytes()
		}
		excelRows := func(t *testing.T, report string) []map[string]string {
			t.Helper()
			book, err := excelize.OpenReader(bytes.NewReader(get(t, "/ui/report/"+report+"/excel")))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = book.Close() }()
			rows, err := book.GetRows(book.GetSheetName(0))
			if err != nil || len(rows) == 0 {
				t.Fatalf("лист отчёта %s: %v, %v", report, rows, err)
			}
			var out []map[string]string
			for _, cells := range rows[1:] {
				row := map[string]string{}
				for i, header := range rows[0] {
					if i < len(cells) {
						row[strings.ToLower(header)] = cells[i]
					}
				}
				out = append(out, row)
			}
			return out
		}
		single := func(t *testing.T, report string) map[string]string {
			t.Helper()
			rows := excelRows(t, report)
			if len(rows) != 1 {
				t.Fatalf("отчёт %s: строк %d, ожидалась одна: %v", report, len(rows), rows)
			}
			return rows[0]
		}
		expect := func(t *testing.T, report string, row map[string]string, col, want string) {
			t.Helper()
			if got := row[col]; got != want {
				t.Errorf("отчёт %s, колонка %s = %q, ожидалось %q (строка %v)", report, col, got, want, row)
			}
		}

		t.Run("регистратор", func(t *testing.T) {
			row := single(t, "Recorders")
			expect(t, "Recorders", row, "recorder", "П-0001")
			expect(t, "Recorders", row, "товар", "Стол")
			page := string(get(t, "/ui/report/Recorders?__run=1"))
			if !strings.Contains(page, "П-0001") || strings.Contains(page, ids.receipt) {
				t.Errorf("экран отчёта показывает идентификатор регистратора вместо номера")
			}
		})
		t.Run("субконто", func(t *testing.T) {
			row := single(t, "Subconto")
			expect(t, "Subconto", row, "субконто1", "Стол")
			// Строковое субконто с идентификатором чужого объекта — строка.
			expect(t, "Subconto", row, "субконто2", ids.supplier)
		})
		t.Run("ссылка присоединённого источника", func(t *testing.T) {
			row := single(t, "Joined")
			expect(t, "Joined", row, "товарссылка", "Стол")
			expect(t, "Joined", row, "товарчерезреквизит", "Стол")
		})
		t.Run("реквизит через квалификатор", func(t *testing.T) {
			row := single(t, "Qualified")
			expect(t, "Qualified", row, "товар", "Стол")
		})
		t.Run("ВЫБОР из ссылок разных типов", func(t *testing.T) {
			row := single(t, "CaseRefs")
			expect(t, "CaseRefs", row, "контрагент", "Поставщик Альфа")
		})
		t.Run("ОБЪЕДИНИТЬ из ссылок", func(t *testing.T) {
			got := map[string]bool{}
			for _, row := range excelRows(t, "UnionRefs") {
				got[row["id"]] = true
			}
			if len(got) != 2 || !got["Стол"] || !got["Поставщик Альфа"] {
				t.Errorf("ОБЪЕДИНИТЬ из ссылок: %v, ожидались подписи Стол и Поставщик Альфа", got)
			}
		})
		t.Run("строка с идентификатором чужого объекта", func(t *testing.T) {
			rows := excelRows(t, "Codes")
			if len(rows) != 2 || rows[0]["наименование"] != "Стол" {
				t.Fatalf("Codes: %v", rows)
			}
			expect(t, "Codes", rows[0], "внешнийкод", ids.supplier)
		})
		t.Run("строка с идентификатором в ОБЪЕДИНИТЬ", func(t *testing.T) {
			// Ветви ОБЪЕДИНИТЬ строковые: идентификатор чужого объекта в одной
			// из них остаётся строкой, как и в простом запросе.
			got := map[string]bool{}
			for _, row := range excelRows(t, "MixedUnion") {
				got[row["значение"]] = true
			}
			if len(got) != 2 || !got[ids.supplier] || !got["Стул"] {
				t.Errorf("строковое ОБЪЕДИНИТЬ: %v, ожидались исходные значения %s и Стул", got, ids.supplier)
			}
		})
		t.Run("виджет", func(t *testing.T) {
			html := func(t *testing.T, name string) string {
				t.Helper()
				var resp struct {
					HTML string `json:"html"`
				}
				if err := json.Unmarshal(get(t, "/ui/_widget/"+name), &resp); err != nil {
					t.Fatal(err)
				}
				return resp.HTML
			}
			codes := html(t, "Codes")
			if !strings.Contains(codes, ids.supplier) || strings.Contains(codes, "Поставщик Альфа") {
				t.Errorf("виджет подменил строковый код наименованием чужого объекта: %s", codes)
			}
			moves := html(t, "Moves")
			if !strings.Contains(moves, "П-0001") || strings.Contains(moves, ids.receipt) {
				t.Errorf("виджет показывает идентификатор регистратора вместо номера: %s", moves)
			}
			var chart struct {
				Chart struct {
					XAxis struct {
						Data []string `json:"data"`
					} `json:"xAxis"`
				} `json:"chart"`
			}
			if err := json.Unmarshal(get(t, "/ui/_widget/MovesChart"), &chart); err != nil {
				t.Fatal(err)
			}
			if got := chart.Chart.XAxis.Data; len(got) != 1 || got[0] != "П-0001" {
				t.Errorf("ось графика: %v, ожидалась подпись регистратора П-0001", got)
			}
		})
	})
}

type referenceLabelIDValues struct {
	supplier, receipt string
}

func referenceLabelIDs(t *testing.T, ctx context.Context, db *storage.DB, proj *project.Project) referenceLabelIDValues {
	t.Helper()
	find := func(entity, field, value string) string {
		t.Helper()
		for _, e := range proj.Entities {
			if e.Name != entity {
				continue
			}
			rows, err := db.List(ctx, e.Name, e, storage.ListParams{})
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				if row[field] == value {
					return strings.TrimSpace(asString(row["id"]))
				}
			}
		}
		t.Fatalf("%s с %s = %s не найден", entity, field, value)
		return ""
	}
	return referenceLabelIDValues{
		supplier: find("Поставщик", "Наименование", "Поставщик Альфа"),
		receipt:  find("Приход", "Номер", "П-0001"),
	}
}

var referenceLabelProject = map[string]string{
	"catalogs/товар.yaml": `name: Товар
fields:
  - {name: Наименование, type: string}
  - {name: ВнешнийКод, type: string}
`,
	"catalogs/поставщик.yaml": `name: Поставщик
fields:
  - {name: Наименование, type: string}
`,
	"documents/приход.yaml": `name: Приход
posting: true
fields:
  - {name: Номер, type: string}
  - {name: Дата, type: date}
  - {name: Товар, type: reference:Товар}
  - {name: Поставщик, type: reference:Поставщик}
  - {name: Партия, type: string}
  - {name: Количество, type: number}
`,
	"registers/склад.yaml": `name: Склад
dimensions:
  - {name: Товар, type: reference:Товар}
resources:
  - {name: Количество, type: number}
`,
	"accounts/основной.yaml": `name: Основной
accounts:
  - {code: "41", name: Товары, kind: active}
  - {code: "60", name: Поставщики, kind: passive}
`,
	"accountregs/бух.yaml": `name: Бух
accounts: Основной
resources:
  - {name: Сумма, type: number}
subconto:
  - {name: Товар, type: reference:Товар}
  - {name: Партия, type: string}
`,
	"src/приход.posting.os": `Процедура ОбработкаПроведения()
  Дв = Движения.Склад.Добавить();
  Дв.Период = this.Дата;
  Дв.Товар = this.Товар;
  Дв.Количество = this.Количество;
  Пр = Движения.Бух.Добавить();
  Пр.Период = this.Дата;
  Пр.СчётДт = "41";
  Пр.СчётКт = "60";
  Пр.Сумма = this.Количество * 100;
  Пр.Субконто.Товар = this.Товар;
  Пр.Субконто.Партия = this.Партия;
КонецПроцедуры
`,
	"processors/наполнить.yaml": "name: Наполнить\n",
	"src/наполнить.proc.os": `Процедура Выполнить()
  Альфа = Справочники.Поставщик.Создать();
  Альфа.Наименование = "Поставщик Альфа";
  Альфа.Записать();
  КодАльфы = Строка(Альфа.Ссылка.УникальныйИдентификатор());
  Стол = Справочники.Товар.Создать();
  Стол.Наименование = "Стол";
  Стол.ВнешнийКод = КодАльфы;
  Стол.Записать();
  Стул = Справочники.Товар.Создать();
  Стул.Наименование = "Стул";
  Стул.Записать();
  Док = Документы.Приход.Создать();
  Док.Номер = "П-0001";
  Док.Дата = ТекущаяДата();
  Док.Товар = Стол.Ссылка;
  Док.Поставщик = Альфа.Ссылка;
  Док.Партия = КодАльфы;
  Док.Количество = 5;
  Док.Провести();
КонецПроцедуры
`,
	"reports/recorders.yaml": `name: Recorders
query: |
  ВЫБРАТЬ Регистратор, Товар, Количество
  ИЗ РегистрНакопления.Склад
`,
	"reports/subconto.yaml": `name: Subconto
query: |
  ВЫБРАТЬ Счёт, Субконто1, Субконто2, СуммаОстаток
  ИЗ РегистрБухгалтерии.Бух.Остатки()
  ГДЕ Счёт = "41"
`,
	"reports/joined.yaml": `name: Joined
query: |
  ВЫБРАТЬ П.Номер, Т.Ссылка КАК ТоварСсылка, П.Товар.Ссылка КАК ТоварЧерезРеквизит
  ИЗ Документ.Приход КАК П
  ЛЕВОЕ СОЕДИНЕНИЕ Справочник.Товар КАК Т ПО П.Товар = Т.Ссылка
`,
	"reports/qualified.yaml": `name: Qualified
query: |
  ВЫБРАТЬ П.Номер, П.Товар КАК Товар
  ИЗ Документ.Приход КАК П
`,
	"reports/caserefs.yaml": `name: CaseRefs
query: |
  ВЫБРАТЬ Номер,
    ВЫБОР КОГДА Номер = "нет такого" ТОГДА Товар.Ссылка ИНАЧЕ Поставщик.Ссылка КОНЕЦ КАК Контрагент
  ИЗ Документ.Приход
`,
	"reports/unionrefs.yaml": `name: UnionRefs
query: |
  ВЫБРАТЬ Ссылка ИЗ Справочник.Товар ГДЕ Наименование = "Стол"
  ОБЪЕДИНИТЬ ВСЕ
  ВЫБРАТЬ Ссылка ИЗ Справочник.Поставщик
`,
	"reports/codes.yaml": `name: Codes
query: |
  ВЫБРАТЬ Наименование, ВнешнийКод
  ИЗ Справочник.Товар
  УПОРЯДОЧИТЬ ПО Наименование
`,
	"reports/mixedunion.yaml": `name: MixedUnion
query: |
  ВЫБРАТЬ ВнешнийКод КАК Значение ИЗ Справочник.Товар ГДЕ Наименование = "Стол"
  ОБЪЕДИНИТЬ ВСЕ
  ВЫБРАТЬ Наименование ИЗ Справочник.Товар ГДЕ Наименование = "Стул"
`,
	"widgets/codes.yaml": `name: Codes
type: list
title: Внешние коды
query: |
  ВЫБРАТЬ Наименование, ВнешнийКод
  ИЗ Справочник.Товар
  УПОРЯДОЧИТЬ ПО Наименование
`,
	"widgets/moveschart.yaml": `name: MovesChart
type: chart
title: Движения по документам
x_field: Регистратор
y_fields: [Количество]
query: |
  ВЫБРАТЬ Регистратор, СУММА(Количество) КАК Количество
  ИЗ РегистрНакопления.Склад
  СГРУППИРОВАТЬ ПО Регистратор
`,
	"widgets/moves.yaml": `name: Moves
type: list
title: Движения
query: |
  ВЫБРАТЬ Регистратор, Товар, Количество
  ИЗ РегистрНакопления.Склад
`,
}
