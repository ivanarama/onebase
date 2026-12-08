package interpreter

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// ValueTable — in-memory таблица значений (ТаблицаЗначений), аналог типа 1С.
// Строки хранятся как map[ключ_в_нижнем_регистре]значение; наружу строка
// отдаётся как *MapThis, поэтому Стр.Колонка читается/пишется и edits
// отражаются в таблице (общая ссылка на map).
type ValueTable struct {
	columns []string // отображаемые имена колонок; поиск без учёта регистра
	rows    []map[string]any
}

// NewValueTable создаёт пустую ТаблицуЗначений (Новый ТаблицаЗначений).
func NewValueTable(_ []any) *ValueTable { return &ValueTable{} }

func (t *ValueTable) TypeName() string { return "ТаблицаЗначений" }
func (t *ValueTable) String() string {
	return fmt.Sprintf("ТаблицаЗначений[%d]", len(t.rows))
}

func (t *ValueTable) Get(name string) any {
	switch strings.ToLower(name) {
	case "колонки", "columns":
		return &vtColumns{vt: t}
	}
	return nil
}

func (t *ValueTable) Set(_ string, _ any) {}

// IterateRows реализует контракт цикла «Для Каждого» (см. ForEachStmt):
// каждая строка оборачивается в *MapThis.
func (t *ValueTable) IterateRows() []map[string]any { return t.rows }

func (t *ValueTable) colIndex(name string) int {
	low := strings.ToLower(name)
	for i, c := range t.columns {
		if strings.ToLower(c) == low {
			return i
		}
	}
	return -1
}

func (t *ValueTable) addColumn(name string) {
	if name == "" || t.colIndex(name) >= 0 {
		return
	}
	t.columns = append(t.columns, name)
	low := strings.ToLower(name)
	for _, r := range t.rows {
		if _, ok := r[low]; !ok {
			r[low] = nil
		}
	}
}

func (t *ValueTable) addRow() map[string]any {
	r := make(map[string]any, len(t.columns))
	for _, c := range t.columns {
		r[strings.ToLower(c)] = nil
	}
	t.rows = append(t.rows, r)
	return r
}

func (t *ValueTable) CallMethod(name string, args []any) any {
	switch strings.ToLower(name) {
	case "колонки", "columns":
		return &vtColumns{vt: t}
	case "добавить", "add":
		return &MapThis{M: t.addRow()}
	case "количество", "count":
		return float64(len(t.rows))
	case "получить", "get":
		idx := int(floatArg(args, 0))
		if idx >= 0 && idx < len(t.rows) {
			return &MapThis{M: t.rows[idx]}
		}
		return nil
	case "удалить", "delete":
		idx := int(floatArg(args, 0))
		if idx >= 0 && idx < len(t.rows) {
			t.rows = append(t.rows[:idx], t.rows[idx+1:]...)
		}
	case "очистить", "clear":
		t.rows = nil
	case "итог", "total":
		col := strings.ToLower(strArg(args, 0))
		sum := decimal.Zero
		for _, r := range t.rows {
			sum = addTableNumber(sum, r[col])
		}
		return tableNumberResult(sum)
	case "выгрузитьколонку", "unloadcolumn":
		col := strings.ToLower(strArg(args, 0))
		arr := &Array{}
		for _, r := range t.rows {
			arr.items = append(arr.items, r[col])
		}
		return arr
	case "загрузитьколонку", "loadcolumn":
		return t.loadColumn(args)
	case "найти", "find":
		return t.find(args)
	case "найтистроки", "findrows":
		return t.findRows(args)
	case "сортировать", "sort":
		t.sortRows(strArg(args, 0))
	case "свернуть", "collapse":
		t.collapse(strArg(args, 0), strArg(args, 1))
	default:
		unknownMethod("ТаблицаЗначений", name, valueTableMethods)
	}
	return nil
}

func (t *ValueTable) loadColumn(args []any) any {
	var vals []any
	switch a := args[0].(type) {
	case *Array:
		vals = a.items
	case []any:
		vals = a
	}
	colName := strArg(args, 1)
	t.addColumn(colName)
	low := strings.ToLower(colName)
	for i, r := range t.rows {
		if i < len(vals) {
			r[low] = vals[i]
		}
	}
	return nil
}

// find — Найти(Значение[, Колонка]). Возвращает первую подходящую строку
// (*MapThis) или Неопределено (nil). Без указания колонки ищет по всем.
func (t *ValueTable) find(args []any) any {
	if len(args) == 0 {
		return nil
	}
	val := args[0]
	var cols []string
	if c := strings.ToLower(strArg(args, 1)); len(args) >= 2 && c != "" {
		cols = []string{c}
	} else {
		for _, c := range t.columns {
			cols = append(cols, strings.ToLower(c))
		}
	}
	for _, r := range t.rows {
		for _, c := range cols {
			if compareAny(r[c], val) == 0 {
				return &MapThis{M: r}
			}
		}
	}
	return nil
}

// findRows — НайтиСтроки(ОтборСтруктура). Возвращает Массив строк (*MapThis),
// у которых все поля отбора совпадают.
func (t *ValueTable) findRows(args []any) any {
	out := &Array{}
	filt, ok := args[0].(*Struct)
	if !ok {
		return out
	}
	for _, r := range t.rows {
		match := true
		for _, k := range filt.keys {
			if compareAny(r[k], filt.vals[k]) != 0 {
				match = false
				break
			}
		}
		if match {
			out.items = append(out.items, &MapThis{M: r})
		}
	}
	return out
}

// sortKey — одна ступень спецификации сортировки: имя поля и направление.
type sortKey struct {
	col  string
	desc bool
}

// parseSortKeys разбирает "Колонка1 Убыв, Колонка2" в список ступеней.
//
// Общий на ТаблицаЗначений.Сортировать и Массив.СортироватьПоПолю намеренно:
// разойдись разбор направления — и одни и те же данные сортировались бы в
// массиве и в таблице значений по-разному (#1438).
func parseSortKeys(spec string) []sortKey {
	var keys []sortKey
	for _, part := range splitComma(spec) {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		k := sortKey{col: strings.ToLower(fields[0])}
		if len(fields) >= 2 {
			d := strings.ToLower(fields[1])
			k.desc = d == "убыв" || d == "desc"
		}
		keys = append(keys, k)
	}
	return keys
}

// sortRows — Сортировать("Колонка1 Убыв, Колонка2"). Стабильная многоключевая
// сортировка; направление по умолчанию — по возрастанию.
func (t *ValueTable) sortRows(spec string) {
	keys := parseSortKeys(spec)
	sort.SliceStable(t.rows, func(i, j int) bool {
		for _, k := range keys {
			c := compareAny(t.rows[i][k.col], t.rows[j][k.col])
			if c == 0 {
				continue
			}
			if k.desc {
				return c > 0
			}
			return c < 0
		}
		return false
	})
}

// addTableNumber сохраняет прежнее правило пропуска нечисловых ячеек.
func addTableNumber(sum decimal.Decimal, value any) decimal.Decimal {
	d, ok := toDecimal(value)
	if !ok {
		return sum
	}
	requireSafeBuiltinDecimal("ТаблицаЗначений", d, maxDecimalQuotientExponent, 0)
	return sum.Add(d)
}

// A whole total fits the same JSON number contract as other DSL int64 values.
func tableNumberResult(sum decimal.Decimal) any {
	if sum.IsInteger() {
		n := sum.BigInt()
		if n.IsInt64() {
			return n.Int64()
		}
	}
	return sum
}

// collapse — Свернуть("КолонкиГруппировки", "КолонкиСуммирования"): группирует
// строки по группировочным колонкам, суммируя числовые колонки суммирования.
func (t *ValueTable) collapse(groupSpec, sumSpec string) {
	groupCols := splitComma(groupSpec)
	sumCols := splitComma(sumSpec)

	order := []string{}
	groups := map[string]map[string]any{}
	for _, r := range t.rows {
		var kb strings.Builder
		for _, gc := range groupCols {
			value := r[strings.ToLower(gc)]
			kind := byte('v')
			text := fmt.Sprint(value)
			switch v := unwrapReadOnly(value).(type) {
			case UUIDValue:
				kind = 'u'
			case time.Time:
				kind = 'd'
				text = v.UTC().Format(time.RFC3339Nano)
			}
			// UUID и его строковое представление — разные ключи. Длина
			// не даёт строке подделать тег или границу следующей колонки.
			fmt.Fprintf(&kb, "%c%d:%s", kind, len(text), text)
		}
		gk := kb.String()
		g, ok := groups[gk]
		if !ok {
			g = map[string]any{}
			for _, gc := range groupCols {
				g[strings.ToLower(gc)] = r[strings.ToLower(gc)]
			}
			for _, sc := range sumCols {
				g[strings.ToLower(sc)] = decimal.Zero
			}
			groups[gk] = g
			order = append(order, gk)
		}
		for _, sc := range sumCols {
			low := strings.ToLower(sc)
			g[low] = addTableNumber(g[low].(decimal.Decimal), r[low])
		}
	}

	t.rows = t.rows[:0]
	for _, gk := range order {
		row := groups[gk]
		for _, sc := range sumCols {
			key := strings.ToLower(sc)
			if total, ok := row[key].(decimal.Decimal); ok {
				row[key] = tableNumberResult(total)
			}
		}
		t.rows = append(t.rows, row)
	}
	t.columns = append(append([]string{}, groupCols...), sumCols...)
}

// ─── Колонки ────────────────────────────────────────────────────────────────

type vtColumns struct{ vt *ValueTable }

func (c *vtColumns) TypeName() string { return "КолонкиТаблицыЗначений" }

func (c *vtColumns) CallMethod(name string, args []any) any {
	switch strings.ToLower(name) {
	case "добавить", "add":
		// Добавить(Имя[, Тип]) — тип игнорируется (типизация динамическая).
		c.vt.addColumn(strArg(args, 0))
	case "количество", "count":
		return float64(len(c.vt.columns))
	case "получить", "get":
		idx := int(floatArg(args, 0))
		if idx >= 0 && idx < len(c.vt.columns) {
			return c.vt.columns[idx]
		}
		return nil
	case "найти", "find":
		// Найти(Имя) — без учёта регистра; колонка отдаётся тем же
		// представлением, что у Получить (имя строкой), иначе Неопределено.
		// На нём держится приём 1С «Если Т.Колонки.Найти(Имя) = Неопределено
		// Тогда Т.Колонки.Добавить(Имя)»: пока неизвестный метод молча давал
		// Неопределено, он работал случайно, и отказ (#2888) сломал бы его.
		if idx := c.vt.colIndex(strArg(args, 0)); idx >= 0 {
			return c.vt.columns[idx]
		}
		return nil
	case "удалить", "delete":
		if idx := c.vt.colIndex(strArg(args, 0)); idx >= 0 {
			key := strings.ToLower(c.vt.columns[idx])
			c.vt.columns = append(c.vt.columns[:idx], c.vt.columns[idx+1:]...)
			for _, row := range c.vt.rows {
				delete(row, key)
			}
		}
	default:
		unknownMethod("КолонкиТаблицыЗначений", name, valueTableColumnsMethods)
	}
	return nil
}

// compareAny сравнивает значения для сортировки/поиска: числа точно как
// decimal, даты по времени, UUID с учётом типа, остальное — как строки.
// Возвращает -1/0/1.
func compareAny(a, b any) int {
	// Используем тот же comparator, что у операторов <, >, <= и >=. Старый
	// путь через float64 склеивал разные Decimal за границей 2^53, и стабильная
	// сортировка оставляла их в исходном (в том числе неверном) порядке.
	return compare(a, b)
}
