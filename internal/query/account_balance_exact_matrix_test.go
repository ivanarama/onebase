package query_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
)

// Сальдо бухрегистра из помесячных итогов точное на обоих диалектах.
//
// На SQLite итоги лежат REAL-ом, а сальдо считалось как SUM(Дт − Кт): разность
// каждой строки месяца бралась в double ещё до суммирования. Счёт, закрытый
// копейками в другом месяце (0.30 − 0.10 в феврале, −0.20 в марте), давал
// ±2e-17 вместо нуля и проходил отбор «СуммаОстаток <> 0»; открытый счёт
// показывал 0.29999999999999993 вместо 0.3. Расчёт по проводкам (с отбором по
// счёту) и PostgreSQL отвечали точно — одни и те же данные расходились.
func TestAccountBalancesFromTotalsAreExact_Matrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		if err := db.EnsureAccountsTable(ctx); err != nil {
			t.Fatal(err)
		}
		chart := &metadata.ChartOfAccounts{Name: "Основной", Accounts: []metadata.Account{
			{Code: "41", Name: "Товары", Kind: "active"},
			{Code: "51", Name: "Расчётные счета", Kind: "active"},
			{Code: "60", Name: "Поставщики", Kind: "passive"},
			{Code: "62", Name: "Покупатели", Kind: "passive"},
		}}
		if err := db.SyncAccounts(ctx, []*metadata.ChartOfAccounts{chart}); err != nil {
			t.Fatal(err)
		}
		ar := &metadata.AccountRegister{
			Name:      "БухТочно",
			Accounts:  "Основной",
			Resources: []metadata.Field{{Name: "Сумма", Type: metadata.FieldTypeNumber}},
			Totals:    metadata.RegisterTotals{Enabled: true},
		}
		if err := db.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{ar}); err != nil {
			t.Fatal(err)
		}
		post := func(at time.Time, dt, kt, sum string) {
			t.Helper()
			if err := db.WriteAccountMovements(ctx, ar.Name, "Док", uuid.New(), []map[string]any{
				{"счётдт": dt, "счёткт": kt, "сумма": decimal.RequireFromString(sum)},
			}, ar, &at); err != nil {
				t.Fatalf("проводка Дт%s Кт%s %s: %v", dt, kt, sum, err)
			}
		}
		// 41/60: остаток февраля 0.20 переходит в март и там закрывается.
		// 51/62: Дт и Кт в одном месяце, остаток 0.30 остаётся открытым.
		post(time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC), "41", "60", "0.30")
		post(time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC), "51", "62", "0.70")
		post(time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC), "60", "41", "0.10")
		post(time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC), "62", "51", "0.40")
		post(time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC), "60", "41", "0.20")

		// column — колонка результата по счёту; wantTotals — запрос обязан идти
		// через итоги: расчёт по проводкам был точным и до исправления.
		column := func(src, col string, params map[string]any, wantTotals bool) map[string]string {
			t.Helper()
			res, err := query.Compile(src, query.CompileOpts{
				Dialect:     db.Dialect(),
				Params:      params,
				AccountRegs: []*metadata.AccountRegister{ar},
			})
			if err != nil {
				t.Fatalf("компиляция %q: %v", src, err)
			}
			if uses := strings.Contains(res.SQL, "итоги_акк_"); uses != wantTotals {
				t.Fatalf("%q: путь через итоги=%v, ждали %v\nSQL: %s", src, uses, wantTotals, res.SQL)
			}
			rows, _, err := query.Run(ctx, db, &res)
			if err != nil {
				t.Fatalf("исполнение %q: %v\nSQL: %s", src, err, res.SQL)
			}
			got := map[string]string{}
			for _, r := range rows {
				got[fmt.Sprint(acctRowValue(r, "Счёт"))] = acctDecimalString(t, acctRowValue(r, col))
			}
			return got
		}
		balances := func(src string, params map[string]any, wantTotals bool) map[string]string {
			t.Helper()
			return column(src, "СуммаОстаток", params, wantTotals)
		}
		expect := func(name string, got, want map[string]string) {
			t.Helper()
			if len(got) != len(want) {
				t.Errorf("%s: счета %v, ждали %v", name, sortedKeys(got), sortedKeys(want))
			}
			for acc, w := range want {
				if g, ok := got[acc]; !ok || g != w {
					t.Errorf("%s: счёт %s сальдо %q, ждали ровно %q (вся выборка %v)", name, acc, g, w, got)
				}
			}
		}

		const vt = "РегистрБухгалтерии.БухТочно.Остатки"
		closedAndOpen := map[string]string{"41": "0", "60": "0", "51": "0.3", "62": "-0.3"}
		onlyOpen := map[string]string{"51": "0.3", "62": "-0.3"}
		march := map[string]any{"НаДату": time.Date(2026, 3, 31, 23, 59, 59, 0, time.UTC)}

		expect("текущие остатки",
			balances("ВЫБРАТЬ Счёт, СуммаОстаток ИЗ "+vt+"()", nil, true), closedAndOpen)
		expect("отбор «<> 0» по текущим остаткам",
			balances("ВЫБРАТЬ Счёт, СуммаОстаток ИЗ "+vt+"() ГДЕ СуммаОстаток <> 0", nil, true), onlyOpen)
		// На дату в марте: февраль — из итогов, март — хвостом проводок.
		expect("остатки на дату с переносом из прошлого месяца",
			balances("ВЫБРАТЬ Счёт, СуммаОстаток ИЗ "+vt+"(&НаДату)", march, true), closedAndOpen)
		expect("отбор «<> 0» по остаткам на дату",
			balances("ВЫБРАТЬ Счёт, СуммаОстаток ИЗ "+vt+"(&НаДату) ГДЕ СуммаОстаток <> 0", march, true), onlyOpen)
		expect("остатки на конец февраля",
			balances("ВЫБРАТЬ Счёт, СуммаОстаток ИЗ "+vt+"(&НаДату)",
				map[string]any{"НаДату": time.Date(2026, 2, 28, 23, 59, 59, 0, time.UTC)}, true),
			map[string]string{"41": "0.2", "60": "-0.2", "51": "0.3", "62": "-0.3"})
		// Тот же остаток по проводкам (отбор по счёту выключает итоги) — эталон.
		expect("остаток по проводкам",
			balances(`ВЫБРАТЬ Счёт, СуммаОстаток ИЗ `+vt+`(, Счёт = "41")`, nil, false),
			map[string]string{"41": "0"})
		// Соседняя виртуальная таблица: обороты из итогов складывают Дт и Кт
		// раздельно, без разности, и должны оставаться точными.
		const turnovers = "ВЫБРАТЬ Счёт, Сумма_Дт, Сумма_Кт ИЗ РегистрБухгалтерии.БухТочно.Обороты()"
		expect("обороты Дт из итогов", column(turnovers, "Сумма_Дт", nil, true),
			map[string]string{"41": "0.3", "60": "0.3", "51": "0.7", "62": "0.4"})
		expect("обороты Кт из итогов", column(turnovers, "Сумма_Кт", nil, true),
			map[string]string{"41": "0.3", "60": "0.3", "51": "0.4", "62": "0.7"})
	})
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
