package query

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/typedempty"
	"github.com/shopspring/decimal"
)

// CompileOpts holds options for query compilation including register metadata
// needed to resolve virtual table references (Остатки, Обороты, СрезПоследних, …).
type CompileOpts struct {
	Params      map[string]any
	Registers   []*metadata.Register
	InfoRegs    []*metadata.InfoRegister
	AccountRegs []*metadata.AccountRegister
	Entities    []*metadata.Entity
	// RowFilters are SQL-side read predicates keyed by source object. The
	// compiler qualifies each predicate against the actual table alias.
	RowFilters map[SourceRef]*storage.Predicate
	// Dialect selects the SQL flavour. nil = PgDialect (default).
	Dialect storage.Dialect

	// tablePartSources — табличные части, встреченные в запросе как
	// источники, по синтетическому имени источника (rewriteTablePartSources).
	tablePartSources map[string]tablePartSource
}

// tablePartSource — табличная часть объекта как источник запроса
// («ИЗ Справочник.Мастера.СписокНаправлений КАК С», как в 1С).
type tablePartSource struct {
	owner *metadata.Entity
	tp    *metadata.TablePart
}

func dialectOrDefault(d storage.Dialect) storage.Dialect {
	if d == nil {
		return storage.PgDialect{}
	}
	return d
}

// Result holds compiled PostgreSQL SQL and positional arguments.
type Result struct {
	SQL  string
	Args []any
	// Sources перечисляет объекты-источники запроса (для объектного RBAC, план 54).
	// Имя — исходное имя сущности/регистра; Kind — секция прав ("catalog"|
	// "document"|"register"|"inforeg"; "" — для неизвестных типов).
	Sources []SourceRef
	// SourceOccurrences сохраняет каждое вхождение FROM/JOIN до дедупликации
	// Sources, включая self-JOIN и авто-JOIN. Полевые маски используют кратность
	// для проверки неоднозначных физических имён в выдаче «*».
	SourceOccurrences []SourceOccurrence
	// ProjectionFields перечисляет логические поля, прочитанные выражениями
	// SELECT до применения SQL-алиасов. Поле используется security-gate отчётов,
	// AI и виджетов: сравнение с результирующими именами колонок позволяло
	// обойти masking через `Телефон КАК Контакт` или функцию над полем.
	// Значение "*" означает wildcard-проекцию.
	ProjectionFields []string
	// BoolColumns — имена колонок результата (в нижнем регистре), читающих
	// булево поле. Потребитель приводит их значения к булеву типу: из БД они
	// приходят по-разному (PostgreSQL — bool, SQLite — int64), см. #704.
	BoolColumns []string
	// DateColumns — то же для колонок, читающих поле-дату. На SQLite дата
	// хранится TEXT, и без приведения из запроса приходила строка RFC3339,
	// тогда как объектный путь (ПолучитьОбъект) отдаёт значение даты. Сравнение
	// такой строки уходило в текстовое: разделитель «T» больше пробела, и любой
	// материал с сегодняшней датой оказывался «в будущем» (#1013).
	DateColumns []string
	// RefColumns — колонки результата (имя в нижнем регистре), значение которых
	// является идентификатором ссылки, и имя сущности, на которую они
	// ссылаются. Заполняются только для `Ссылка` и `Реквизит.Ссылка`: именно они
	// доезжают до потребителя UUID'ом. Голый ссылочный реквизит (`Номенклатура`)
	// сюда НЕ попадает — в списке выборки он разворачивается в наименование
	// связанной сущности (см. refDimInfo.displayCol), то есть колонка несёт
	// представление, а не ссылку.
	//
	// Потребитель — DSL: без обёртки ссылочная колонка приезжала строкой, и
	// `ТипЗнч(Выборка.Ссылка)` отвечал «Строка» там, где руководство обещает
	// квалифицированное имя типа (#1150). Отчёты и REST читают тот же Result и
	// оборачивание не делают — им нужно печатное значение.
	//
	// Заполняется только для простой проекции (Projection.Simple): при
	// ОБЪЕДИНИТЬ и подзапросах соответствие «элемент выборки ↔ колонка
	// результата» неоднозначно, и молча приводить значения нельзя — то же
	// правило, что у BoolColumns/DateColumns.
	RefColumns map[string]string
	// TypedColumns is a fail-closed semantic descriptor for direct projections
	// of one declared source. It is consumed only by the DSL query boundary;
	// generic query runners keep SQL NULL unchanged.
	TypedColumns map[string]typedempty.Descriptor
	// DSLColumnAliases maps the field name requested by a DSL projection to the
	// actual key returned by the SQL driver when the compiler rewrites a system
	// register field (Период -> period, ВидДвижения -> вид_движения).
	DSLColumnAliases map[string]string
	// LongIdents — выбранные выходные колонки с длинными логическими именами:
	// физическая метка → полная логическая метка (#1946). По ней RestoreLongLabels
	// возвращает меткам результата полные имена. Пусто почти всегда.
	LongIdents map[string]string
	// Projection — поэлементный разбор списка выборки (план 88E). Позволяет
	// маскировать защищённые поля в колонках результата вместо отказа во всём
	// запросе; при Projection.Simple == false действует прежний отказ по
	// ProjectionFields.
	Projection ProjectionPlan
}

// SourceOccurrence — отдельный SQL-источник с его фактическим квалификатором.
// Для Л.* учитывается только Л; голая * включает все вхождения.
type SourceOccurrence struct {
	SourceRef
	Qualifier string
	// Virtual distinguishes a generated SQL source from a physical table.
	// OutputColumns preserves its actual projection, including derived names
	// and duplicates. nil means the output schema could not be proved; callers
	// must not substitute the register's predicate metadata in that case.
	Virtual       bool
	OutputColumns []string
}

// SourceRef — объект-источник запроса (для проверки прав доступа).
type SourceRef struct {
	Kind string
	Name string
	// TablePart — табличная часть объекта Name, если источник —
	// «Справочник.Name.ТЧ». Право чтения и строковая политика — владельца,
	// полевые политики — полей табличной части.
	TablePart string
}

// sourcePermKind переводит ключевое слово типа источника в секцию прав User.Has.
// Регистр бухгалтерии (РегистрБухгалтерии) проверяется по секции "register" — той
// же, что и регистры накопления; одноимённые регистр накопления и регбух делят
// одно право (на практике безопасно: обе — read-only регистры).
// Неизвестные типы → "" (проверяемой секции прав нет).
func sourcePermKind(typeUpper string) string {
	switch {
	case typeUpper == "СПРАВОЧНИК" || typeUpper == "CATALOG":
		return "catalog"
	case typeUpper == "ДОКУМЕНТ" || typeUpper == "DOCUMENT":
		return "document"
	case isAccumRegType(typeUpper):
		return "register"
	case isInfoRegType(typeUpper):
		return "inforeg"
	case isAccountRegType(typeUpper):
		return "register" // регбух проверяется как регистр (план 54, фикс зазора)
	}
	return ""
}

// Compile translates a 1C-style query to PostgreSQL SQL.
func Compile(src string, opts CompileOpts) (Result, error) {
	tokens, limit, hasLimit, err := extractFirstN(tokenize(src))
	if err != nil {
		return Result{}, err
	}
	tokens, opts = rewriteTablePartSources(tokens, opts)
	res, err := translate(tokens, opts)
	if err != nil {
		return res, err
	}
	res.SQL, _ = shortenLongIdents(res.SQL)
	if !hasLimit {
		return res, nil
	}
	// Для простого внешнего SELECT LIMIT можно безопасно дописать к готовому SQL:
	// он окажется после WHERE/GROUP/HAVING/ORDER BY. Составные запросы выше
	// отклоняются: ПЕРВЫЕ относится к отдельной ветви ОБЪЕДИНИТЬ, а глобальный
	// LIMIT молча изменил бы результат.
	res.SQL += " LIMIT " + strconv.FormatInt(limit, 10)
	return res, nil
}

// rewriteTablePartSources превращает «Справочник.Владелец.ТЧ» (и документ) в
// источник с синтетическим именем — физическим именем таблицы табличной части.
// Её метаданные (номер строки и реквизиты ТЧ) добавляются к сущностям
// компиляции, поэтому разбор полей, типов и авто-JOIN ссылок работает как у
// обычного источника; SQL источника — подзапрос tablePartSourceSQL.
//
// Тип.Имя.Имя(…) — виртуальная таблица регистра, не трогаем; ЗНАЧЕНИЕ(…) —
// предопределённое значение, тоже не источник.
func rewriteTablePartSources(tokens []tok, opts CompileOpts) ([]tok, CompileOpts) {
	var out []tok
	var found map[string]tablePartSource
	for i := 0; i < len(tokens); i++ {
		if tablePartPathAt(tokens, i) {
			if typeUpper := upperFast(tokens[i].val); isEntitySourceType(typeUpper) {
				if owner, tp := findTablePart(opts.Entities, tokens[i+2].val, tokens[i+4].val); tp != nil {
					name := metadata.TablePartTableName(owner.Name, tp.Name)
					if found == nil {
						found = map[string]tablePartSource{}
					}
					found[lowerFast(name)] = tablePartSource{owner: owner, tp: tp}
					if out == nil {
						out = append(out, tokens[:i]...)
					}
					out = append(out, tokens[i], tokens[i+1], tok{kind: tIdent, val: name})
					i += 4
					continue
				}
			}
		}
		if out != nil {
			out = append(out, tokens[i])
		}
	}
	if found == nil {
		return tokens, opts
	}
	entities := make([]*metadata.Entity, 0, len(opts.Entities)+len(found))
	entities = append(entities, opts.Entities...)
	for name, tps := range found {
		entities = append(entities, metadata.TablePartQueryEntity(tps.owner, tps.tp, name))
	}
	opts.Entities = entities
	opts.tablePartSources = found
	return out, opts
}

// tablePartPathAt — «Тип.Имя.Имя» с позиции i без продолжения «(» (виртуальная
// таблица), не после точки (поле через точку) и не аргумент ЗНАЧЕНИЕ(…).
func tablePartPathAt(tokens []tok, i int) bool {
	if i+4 >= len(tokens) {
		return false
	}
	for k, kind := range []tokKind{tIdent, tDot, tIdent, tDot, tIdent} {
		if tokens[i+k].kind != kind {
			return false
		}
	}
	switch {
	case i+5 < len(tokens) && tokens[i+5].kind == tLParen:
		return false
	case i > 0 && tokens[i-1].kind == tDot:
		return false
	case i > 1 && tokens[i-1].kind == tLParen && tokens[i-2].kind == tIdent && isValueKeyword(tokens[i-2].val):
		return false
	}
	return true
}

func isEntitySourceType(upper string) bool {
	return upper == "СПРАВОЧНИК" || upper == "CATALOG" || upper == "ДОКУМЕНТ" || upper == "DOCUMENT"
}

func isValueKeyword(val string) bool {
	u := upperFast(val)
	return u == "ЗНАЧЕНИЕ" || u == "VALUE"
}

func findTablePart(entities []*metadata.Entity, ownerName, tpName string) (*metadata.Entity, *metadata.TablePart) {
	for _, e := range entities {
		if e == nil || !strings.EqualFold(e.Name, ownerName) {
			continue
		}
		for i := range e.TableParts {
			if strings.EqualFold(e.TableParts[i].Name, tpName) {
				return e, &e.TableParts[i]
			}
		}
		return nil, nil
	}
	return nil, nil
}

// extractFirstN вырезает «ВЫБРАТЬ ПЕРВЫЕ N» (1С) / «SELECT TOP N» и возвращает N.
// Ограничение количества строк — часть языка запросов 1С, и переносимые оттуда
// модули пишут его постоянно; без разбора такой запрос доходил до СУБД как
// «SELECT ПЕРВЫЕ 10 …» и падал с синтаксической ошибкой SQL.
//
// РАЗЛИЧНЫЕ и ПЕРВЫЕ сочетаются в любом порядке — как и в 1С.
func extractFirstN(tokens []tok) ([]tok, int64, bool, error) {
	limitIndex := -1
	var limit int64
	depth := 0
	topLevelUnion := false

	for selectIndex := 0; selectIndex < len(tokens); selectIndex++ {
		t := tokens[selectIndex]
		switch t.kind {
		case tLParen:
			depth++
			continue
		case tRParen:
			if depth > 0 {
				depth--
			}
			continue
		}
		if t.kind != tIdent {
			continue
		}
		kw, isKeyword := sqlKW(t.val)
		if isKeyword && kw == "UNION" && depth == 0 {
			topLevelUnion = true
			continue
		}
		if !isKeyword || kw != "SELECT" {
			continue
		}

		wordIndex := firstModifierIndex(tokens, selectIndex)
		if wordIndex < 0 {
			continue
		}
		if wordIndex+1 >= len(tokens) || tokens[wordIndex+1].kind != tNum {
			if firstLooksLikeBareField(tokens, wordIndex) {
				continue
			}
			return nil, 0, false, i18nerr.Errorf(
				"%s требует неотрицательное целое число записей", tokens[wordIndex].val,
			)
		}

		// Ноль допустим: в 1С «ПЕРВЫЕ 0» — валидный запрос, возвращающий пустой
		// результат, и `LIMIT 0` так же понимают оба наших диалекта. Текст
		// запроса часто собирают конкатенацией с переменным размером порции, и
		// на нулевой порции перенесённый код падал бы ошибкой компиляции — в
		// проде и не сразу. Отрицательное по-прежнему ошибка, как и в 1С.
		n, parseErr := strconv.ParseInt(tokens[wordIndex+1].val, 10, 64)
		if parseErr != nil || n < 0 {
			return nil, 0, false, i18nerr.Errorf(
				"%s требует неотрицательное целое число записей, получено %q",
				tokens[wordIndex].val, tokens[wordIndex+1].val,
			)
		}
		if selectIndex != 0 || depth != 0 || limitIndex >= 0 {
			return nil, 0, false, i18nerr.Errorf(
				"%s во вложенных запросах и ветвях ОБЪЕДИНИТЬ пока не поддерживается",
				tokens[wordIndex].val,
			)
		}
		limitIndex = wordIndex
		limit = n
	}

	if limitIndex < 0 {
		return tokens, 0, false, nil
	}
	if topLevelUnion {
		return nil, 0, false, i18nerr.Errorf(
			"ПЕРВЫЕ/TOP в запросе с ОБЪЕДИНИТЬ пока не поддерживается: ограничение относится к отдельной ветви",
		)
	}
	out := make([]tok, 0, len(tokens)-2)
	out = append(out, tokens[:limitIndex]...)
	out = append(out, tokens[limitIndex+2:]...)
	return out, limit, true, nil
}

func firstModifierIndex(tokens []tok, selectIndex int) int {
	i := selectIndex + 1
	for i < len(tokens) && tokens[i].kind == tIdent {
		if kw, ok := sqlKW(tokens[i].val); ok && (kw == "DISTINCT" || kw == "ALL") {
			i++
			continue
		}
		break
	}
	if i >= len(tokens) || tokens[i].kind != tIdent {
		return -1
	}
	word := upperFast(tokens[i].val)
	if word != "ПЕРВЫЕ" && word != "TOP" {
		return -1
	}
	return i
}

// Первые/Top остаётся допустимым именем поля или функции. Ошибкой считаем
// только форму, похожую на модификатор с потерянным/неверным количеством.
func firstLooksLikeBareField(tokens []tok, wordIndex int) bool {
	if wordIndex+1 >= len(tokens) {
		return true
	}
	next := tokens[wordIndex+1]
	switch next.kind {
	case tEOF, tComma, tDot, tLParen, tRParen:
		return true
	case tIdent:
		kw, ok := sqlKW(next.val)
		return ok && (kw == "FROM" || kw == "AS")
	case tOp:
		// «ПЕРВЫЕ -1»/«TOP +1» — почти наверняка неверный лимит. Для поля
		// с таким именем арифметика остаётся доступна через квалификатор Т.Первые.
		return next.val != "+" && next.val != "-"
	default:
		return false
	}
}

// --- tokenizer ---

type tokKind int

const (
	tEOF tokKind = iota
	tIdent
	tDot
	tComma
	tLParen
	tRParen
	tParam
	tStr
	tNum
	tOp
	tStar
)

type tok struct {
	kind tokKind
	val  string
}

func tokenize(src string) []tok {
	var out []tok
	runes := []rune(src)
	n := len(runes)
	i := 0
	for i < n {
		ch := runes[i]
		if unicode.IsSpace(ch) {
			i++
			continue
		}
		switch {
		case ch == '&':
			i++
			j := i
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
				i++
			}
			out = append(out, tok{tParam, string(runes[j:i])})
		case ch == '"':
			i++
			j := i
			for i < n && runes[i] != '"' {
				i++
			}
			out = append(out, tok{tStr, string(runes[j:i])})
			if i < n {
				i++
			}
		case ch == '\'':
			i++
			j := i
			for i < n && runes[i] != '\'' {
				i++
			}
			out = append(out, tok{tStr, string(runes[j:i])})
			if i < n {
				i++
			}
		case ch == '.':
			out = append(out, tok{tDot, "."})
			i++
		case ch == ',':
			out = append(out, tok{tComma, ","})
			i++
		case ch == '(':
			out = append(out, tok{tLParen, "("})
			i++
		case ch == ')':
			out = append(out, tok{tRParen, ")"})
			i++
		case ch == '*':
			out = append(out, tok{tStar, "*"})
			i++
		case ch == '<':
			if i+1 < n && runes[i+1] == '>' {
				out = append(out, tok{tOp, "<>"})
				i += 2
			} else if i+1 < n && runes[i+1] == '=' {
				out = append(out, tok{tOp, "<="})
				i += 2
			} else {
				out = append(out, tok{tOp, "<"})
				i++
			}
		case ch == '>':
			if i+1 < n && runes[i+1] == '=' {
				out = append(out, tok{tOp, ">="})
				i += 2
			} else {
				out = append(out, tok{tOp, ">"})
				i++
			}
		case ch == '!' && i+1 < n && runes[i+1] == '=':
			out = append(out, tok{tOp, "<>"})
			i += 2
		case ch == '=' || ch == '+' || ch == '-' || ch == '/':
			out = append(out, tok{tOp, string(ch)})
			i++
		case unicode.IsLetter(ch) || ch == '_':
			j := i
			for i < n && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
				i++
			}
			out = append(out, tok{tIdent, string(runes[j:i])})
		case unicode.IsDigit(ch):
			j := i
			for i < n && (unicode.IsDigit(runes[i]) || runes[i] == '.') {
				i++
			}
			out = append(out, tok{tNum, string(runes[j:i])})
		default:
			i++
		}
	}
	out = append(out, tok{tEOF, ""})
	return out
}

// --- source type mapping ---

var sourcePrefix = map[string]string{
	"РЕГИСТРНАКОПЛЕНИЯ":    "рег_",
	"ACCUMULATIONREGISTER": "рег_",
	"РЕГИСТРСВЕДЕНИЙ":      "инфо_",
	"INFORMATIONREGISTER":  "инфо_",
	"РЕГИСТРБУХГАЛТЕРИИ":   "акк_",
	"ACCOUNTINGREGISTER":   "акк_",
	"СПРАВОЧНИК":           "",
	"CATALOG":              "",
	"ДОКУМЕНТ":             "",
	"DOCUMENT":             "",
}

func isSourceType(upper string) bool {
	_, ok := sourcePrefix[upper]
	return ok
}

func isAccumRegType(upper string) bool {
	return upper == "РЕГИСТРНАКОПЛЕНИЯ" || upper == "ACCUMULATIONREGISTER"
}

func isInfoRegType(upper string) bool {
	return upper == "РЕГИСТРСВЕДЕНИЙ" || upper == "INFORMATIONREGISTER"
}

func isAccountRegType(upper string) bool {
	return upper == "РЕГИСТРБУХГАЛТЕРИИ" || upper == "ACCOUNTINGREGISTER"
}

func sourceToTable(typeUpper, entityName string) string {
	return sourcePrefix[typeUpper] + lowerFast(entityName)
}

// --- virtual table kind maps ---

var accumVTKinds = map[string]string{
	"ОСТАТКИ":              "balances",
	"BALANCES":             "balances",
	"ОБОРОТЫ":              "turnovers",
	"TURNOVERS":            "turnovers",
	"ОСТАТКИИОБОРОТЫ":      "balances_turnovers",
	"BALANCESANDTURNOVERS": "balances_turnovers",
}

// periodicityLevels maps RU/EN periodicity keywords (for Обороты third argument)
// to an internal granularity key used by periodTruncSQL.
var periodicityLevels = map[string]string{
	"ДЕНЬ":    "day",
	"DAY":     "day",
	"НЕДЕЛЯ":  "week",
	"WEEK":    "week",
	"МЕСЯЦ":   "month",
	"MONTH":   "month",
	"КВАРТАЛ": "quarter",
	"QUARTER": "quarter",
	"ГОД":     "year",
	"YEAR":    "year",
	"ЗАПИСЬ":  "record",
	"RECORD":  "record",
}

// periodTruncSQL returns a SQL expression that truncates the period column
// to the given granularity, using dialect-appropriate functions.
func periodTruncSQL(level string, d storage.Dialect) string {
	switch d.Name() {
	case "sqlite":
		// p — местные стенные часы period для функций дат SQLite. Хранится
		// period в UTC (storage.sqliteTimeLayout), и без перевода движение в
		// 01:30 по Москве 1 октября попадало в сентябрьскую корзину, хотя
		// Месяц(Период) того же запроса (#1409) и PostgreSQL (зона сессии —
		// зона приложения) относят его к октябрю. Перевод — та же
		// ob_local_datetime, что у календарных функций.
		//
		// Запасной путь — первые 19 символов (`YYYY-MM-DD HH:MM:SS`): старые
		// базы могли хранить Go-строку с хвостом ` +0300 MSK`, которую
		// ob_local_datetime не разбирает; её стенные часы и так местные, а без
		// среза strftime/date вернули бы NULL и группировка молча схлопнулась бы.
		p := "COALESCE(ob_local_datetime(period), substr(period,1,19))"
		switch level {
		case "day":
			return "date(" + p + ")"
		case "week":
			return "strftime('%Y-W%W', " + p + ")"
		case "month":
			return "strftime('%Y-%m', " + p + ")"
		case "quarter":
			return "(strftime('%Y', " + p + ") || '-Q' || CAST((CAST(strftime('%m', " + p + ") AS INTEGER)-1)/3+1 AS TEXT))"
		case "year":
			return "strftime('%Y', " + p + ")"
		case "record":
			return "period"
		}
	default: // postgres
		switch level {
		case "day":
			return "date_trunc('day', period)"
		case "week":
			return "date_trunc('week', period)"
		case "month":
			return "date_trunc('month', period)"
		case "quarter":
			return "date_trunc('quarter', period)"
		case "year":
			return "date_trunc('year', period)"
		case "record":
			return "period"
		}
	}
	return "period"
}

// detectPeriodicity checks whether tokens represent a single periodicity keyword.
// Returns the internal level key and true if so; ("", false) otherwise — in which
// case the caller should treat the tokens as a filter condition (backward compat).
func detectPeriodicity(tokens []tok) (string, bool) {
	if len(tokens) != 1 {
		return "", false
	}
	if tokens[0].kind != tIdent {
		return "", false
	}
	level, ok := periodicityLevels[upperFast(tokens[0].val)]
	return level, ok
}

var infoVTKinds = map[string]string{
	"СРЕЗПОСЛЕДНИХ": "last_slice",
	"LASTSLICE":     "last_slice",
	"СРЕЗПЕРВЫХ":    "first_slice",
	"FIRSTSLICE":    "first_slice",
}

// --- keyword mapping ---

var kwMap = map[string]string{
	// Russian structural keywords
	"ВЫБРАТЬ":       "SELECT",
	"РАЗЛИЧНЫЕ":     "DISTINCT",
	"ИЗ":            "FROM",
	"ГДЕ":           "WHERE",
	"СГРУППИРОВАТЬ": "GROUP",
	"УПОРЯДОЧИТЬ":   "ORDER",
	"ПО":            "ON", // standalone ПО without СГРУППИРОВАТЬ/УПОРЯДОЧИТЬ is always JOIN ON
	"ИМЕЯ":          "HAVING",
	"ИМЕЮЩИЕ":       "HAVING", // синоним 1С — конфигурации оттуда пишут именно так
	"КАК":           "AS",
	"И":             "AND",
	"ИЛИ":           "OR",
	"НЕ":            "NOT",
	"ВЫБОР":         "CASE",
	"КОГДА":         "WHEN",
	"ТОГДА":         "THEN",
	"ИНАЧЕ":         "ELSE",
	"КОНЕЦ":         "END",
	"УБЫВ":          "DESC",
	"ВОЗР":          "ASC",
	"ЕСТЬ":          "IS",
	"ПУСТО":         "NULL",
	"В":             "IN",
	"МЕЖДУ":         "BETWEEN",
	"ОБЪЕДИНИТЬ":    "UNION",
	"ВСЕ":           "ALL",
	// JOIN keywords (Russian)
	"ВНУТРЕННЕЕ": "INNER",
	"ЛЕВОЕ":      "LEFT",
	"ПРАВОЕ":     "RIGHT",
	"ПОЛНОЕ":     "FULL",
	"СОЕДИНЕНИЕ": "JOIN",
	// English pass-through
	"SELECT":   "SELECT",
	"DISTINCT": "DISTINCT",
	"FROM":     "FROM",
	"WHERE":    "WHERE",
	"GROUP":    "GROUP",
	"ORDER":    "ORDER",
	"BY":       "BY",
	"ON":       "ON",
	"HAVING":   "HAVING",
	"AS":       "AS",
	"AND":      "AND",
	"OR":       "OR",
	"NOT":      "NOT",
	"CASE":     "CASE",
	"WHEN":     "WHEN",
	"THEN":     "THEN",
	"ELSE":     "ELSE",
	"END":      "END",
	"DESC":     "DESC",
	"ASC":      "ASC",
	"IS":       "IS",
	"NULL":     "NULL",
	"IN":       "IN",
	"BETWEEN":  "BETWEEN",
	"UNION":    "UNION",
	"ALL":      "ALL",
	// JOIN keywords (English pass-through)
	"INNER": "INNER",
	"LEFT":  "LEFT",
	"RIGHT": "RIGHT",
	"FULL":  "FULL",
	"OUTER": "OUTER",
	"JOIN":  "JOIN",
	"CROSS": "CROSS",
}

var aggFuncs = map[string]string{
	"СУММА":      "SUM",
	"КОЛИЧЕСТВО": "COUNT",
	"МИНИМУМ":    "MIN",
	"МАКСИМУМ":   "MAX",
	// Короткие формы 1С: МАКС/МИН пишут чаще полных, и отсутствие синонима
	// выглядело как «функция не поддерживается» (#1436).
	"МИН":     "MIN",
	"МАКС":    "MAX",
	"СРЕДНЕЕ": "AVG",
	"SUM":     "SUM",
	"COUNT":   "COUNT",
	"MIN":     "MIN",
	"MAX":     "MAX",
	"AVG":     "AVG",
}

func sqlKW(ident string) (string, bool) {
	return upperLookup(kwMap, ident)
}

func sqlAgg(ident string) (string, bool) {
	return upperLookup(aggFuncs, ident)
}

// --- translator ---

type querySection int

const (
	sectionSelect querySection = iota
	sectionFrom
	sectionWhere
	sectionGroupBy
	sectionOrderBy
	sectionHaving
	sectionOther
)

type refDimInfo struct {
	fieldName  string // lowercase dim name: "номенклатура"
	idCol      string // DB column: "номенклатура_id"
	joinAlias  string // SQL alias for auto-JOIN: "ref_номенклатура"
	joinTable  string // referenced catalog table: "номенклатура"
	isVT       bool   // true: VT outer query, JOIN ON uses fieldName instead of idCol
	refIsDoc   bool   // true: referenced entity is a document → display "номер", not "наименование"
	refEntity  string // original-case referenced entity name (для SourceRef.Name, RBAC план 54/#14)
	refSrcType string // тип-ключевое слово источника для sourcePermKind: "ДОКУМЕНТ"/"СПРАВОЧНИК"
}

func (rd refDimInfo) displayCol() string {
	// Системная таблица учётных записей: колонки «наименование» у неё нет.
	// Представление учётки — ПолноеИмя, а при пустом — логин (#1646).
	if metadata.IsSystemRefTarget(rd.refEntity) {
		return fmt.Sprintf("COALESCE(NULLIF(%s.full_name, ''), %s.login)", rd.joinAlias, rd.joinAlias)
	}
	if rd.refIsDoc {
		return rd.joinAlias + ".номер"
	}
	return rd.joinAlias + ".наименование"
}

// joinSource — то, что стоит в авто-JOIN ссылочного поля после LEFT JOIN.
// Учётные записи присоединяются не таблицей, а проекцией из колонок, которые
// язык запросов и так читает (Ссылка, Логин, ПолноеИмя, представление).
// Звёздочка без квалификатора разворачивается во все колонки всех источников
// FROM, включая авто-JOIN, а он появляется, как только запрос упоминает
// ссылку: «ВЫБРАТЬ * ИЗ Документ.Заказ ГДЕ Автор.Логин <> ""» отдавал хеш
// пароля, секрет второго фактора и признак администратора (#1752). Проекция
// закрывает и этот путь, и любой другой, где колонки соединения читаются
// мимо проверки имён реквизитов.
func (rd refDimInfo) joinSource() string {
	if metadata.IsSystemRefTarget(rd.refEntity) {
		return "(SELECT id, login, full_name FROM " + rd.joinTable + ")"
	}
	return rd.joinTable
}

// systemRefQualifierAt возвращает ссылочный реквизит на системную таблицу
// учётных записей, если токен pos — его имя и вместо него уже выпущен
// псевдоним авто-JOIN с точкой («ref_автор .»). Иначе nil: одноимённый алиас
// источника или обычная колонка сюда не попадают.
func (tr *translator) systemRefQualifierAt(pos int) *refDimInfo {
	if pos < 0 || pos >= len(tr.tokens) || tr.tokens[pos].kind != tIdent {
		return nil
	}
	name := lowerFast(tr.tokens[pos].val)
	// A qualified joined field belongs to that SELECT's source, even when
	// the main source has a field with the same name.
	_, rd := tr.findJoinedSource(pos-2, name)
	if rd == nil {
		rd = tr.findRefDimAt(pos, name)
	}
	if rd == nil || !metadata.IsSystemRefTarget(rd.refEntity) {
		return nil
	}
	n := len(tr.parts)
	if n < 2 || tr.parts[n-1] != "." || tr.parts[n-2] != rd.joinAlias {
		return nil
	}
	return rd
}

// systemRefAttributeSQL сопоставляет имя реквизита учётной записи выражению
// над псевдонимом авто-JOIN. Наименование совпадает с представлением ссылки
// (displayCol); Логин и ПолноеИмя — то, что и так показывает подбор учёток.
// Колонки аутентификации (хеш пароля, секрет второго фактора, признак
// администратора, привязка к внешнему провайдеру) не читаются никогда.
func systemRefAttributeSQL(rd *refDimInfo, name string) (string, bool) {
	switch lowerFast(name) {
	case "наименование", "description", "представление", "presentation":
		return rd.displayCol(), true
	case "логин", "login":
		return rd.joinAlias + ".login", true
	case "полноеимя", "fullname":
		return rd.joinAlias + ".full_name", true
	}
	return "", false
}

// emitSystemRefAttribute заменяет выпущенное «ref_x .» выражением реквизита
// учётной записи; qpos — позиция токена ссылочного реквизита. Самостоятельный
// элемент списка выборки без явного КАК получает имя реквизита, как оно
// написано в запросе: иначе колонка результата называлась бы login или
// coalesce, и Выборка.Логин её не находила. Внутри выражения имени не нужно,
// а в аргументе функции оно недопустимо: «MAX(x AS логин)» не разбирается.
func (tr *translator) emitSystemRefAttribute(rd *refDimInfo, qpos int, name string) error {
	expr, ok := systemRefAttributeSQL(rd, name)
	if !ok {
		// Ключ — одним литералом: i18ncheck собирает ключи из исходника.
		return i18nerr.Errorf(
			"у ссылки на учётную запись в запросе доступны только Ссылка, Наименование, Логин и ПолноеИмя: «%s.%s» недоступно",
			tr.tokens[qpos].val, name)
	}
	tr.parts = tr.parts[:len(tr.parts)-2]
	tr.emit(expr)
	if tr.section == sectionSelect && tr.standaloneSelectItem(tr.systemRefPathStart(qpos), qpos+3) {
		if p := upperFast(tr.peek(0).val); p != "КАК" && p != "AS" {
			alias := lowerFast(name)
			tr.emit("AS")
			tr.emit(alias)
			tr.aliases[alias] = struct{}{}
		}
	}
	return nil
}

// systemRefPathStart — первый токен пути к реквизиту учётной записи: сам
// ссылочный реквизит либо квалификатор источника перед ним. Квалификатор
// («З» в «З.Автор.Логин») к этому моменту уже срезан из вывода
// (dropSourceQualifier): реквизит берётся из псевдонима авто-JOIN. В токенах
// он остался, и без него границы самостоятельного элемента выборки считались
// от «Автор»: перед ним стояла точка, элемент признавался частью выражения и
// терял неявное имя колонки — «ВЫБРАТЬ З.Автор.Логин» отдавал login,
// ПолноеИмя — full_name, Наименование — целое выражение COALESCE, а
// «УПОРЯДОЧИТЬ ПО Логин» падало на no such column. Дотянуться до
// квалификатора безопасно: без него путь не доходит сюда с точкой перед
// реквизитом, а глубже одного перехода навигация отклоняется
// (assertSingleHopNavigation).
func (tr *translator) systemRefPathStart(qpos int) int {
	if qpos >= 2 && tr.tokens[qpos-1].kind == tDot && tr.tokens[qpos-2].kind == tIdent {
		return qpos - 2
	}
	return qpos
}

// systemRefByJoinAlias — ссылочный реквизит на учётные записи, чей псевдоним
// авто-JOIN совпал с именем из текста запроса. Псевдоним — служебное имя
// транслятора: через «ref_автор.<колонка>» читалась бы вся строка _users,
// включая хеш пароля, мимо проверки объявленных реквизитов.
func (tr *translator) systemRefByJoinAlias(name string) *refDimInfo {
	for scopeID, ok := tr.sourceCtx.scopeIDAt(tr.pos - 1); ok && scopeID >= 0; scopeID = tr.sourceCtx.scopes[scopeID].parent {
		for i := range tr.joinedRefs {
			src := &tr.joinedRefs[i]
			if src.scopeID != scopeID {
				continue
			}
			for j := range src.dims {
				rd := &src.dims[j]
				if rd.joinAlias == name && metadata.IsSystemRefTarget(rd.refEntity) {
					return rd
				}
			}
		}
	}
	for i := range tr.refDims {
		rd := &tr.refDims[i]
		if rd.joinAlias == name && metadata.IsSystemRefTarget(rd.refEntity) {
			return rd
		}
	}
	return nil
}

// assignRefJoinAliases binds each reference path once, before SQL emission.
// Reserve sources from every SELECT: a child source must not shadow an outer
// auto-JOIN used by a correlated expression. The same namespace also prevents
// collisions between main-source and joined-source reference paths.
func (tr *translator) assignRefJoinAliases() {
	occupied := map[string]bool{}
	reserve := func(name string) {
		occupied[name] = true
		if len(name) > 63 {
			occupied[strings.ToValidUTF8(name[:63], "")] = true
		}
	}
	for _, scope := range tr.sourceCtx.scopes {
		for name := range scope.qualifiers {
			reserve(name)
		}
		for name := range scope.derivedAliases {
			reserve(name)
		}
	}
	next := 0
	assign := func(rd *refDimInfo) {
		name := rd.joinAlias
		// PostgreSQL truncates identifiers to 63 bytes. Short fallback names
		// also keep long Unicode source/field names distinct on both dialects.
		if occupied[name] || len(name) > 63 {
			for {
				next++
				name = fmt.Sprintf("ref_join_%d", next)
				if !occupied[name] {
					break
				}
			}
		}
		occupied[name] = true
		rd.joinAlias = name
	}
	for id := range tr.selectStates {
		for i := range tr.selectStates[id].refDims {
			assign(&tr.selectStates[id].refDims[i])
		}
	}
	for i := range tr.joinedRefs {
		for j := range tr.joinedRefs[i].dims {
			assign(&tr.joinedRefs[i].dims[j])
		}
	}
}

// standaloneSelectItem — токены [from, to) составляют целый элемент списка
// выборки: стоят на глубине его SELECT, перед ними начало списка (ВЫБРАТЬ,
// РАЗЛИЧНЫЕ) или запятая списка, после — запятая, КАК, ИЗ или конец
// вложенного запроса. «ПЕРВЫЕ N» сюда не доходит: extractFirstN вырезает его
// из токенов до трансляции.
func (tr *translator) standaloneSelectItem(from, to int) bool {
	ctx, toks := tr.sourceCtx, tr.tokens
	if from < 1 || to >= len(toks) || from >= len(ctx.tokenDepth) || to >= len(ctx.tokenDepth) {
		return false
	}
	depth := ctx.selectDepthAt(toks, from)
	if depth < 0 || ctx.tokenDepth[from] != depth {
		return false
	}
	prev := toks[from-1]
	switch prev.kind {
	case tComma:
		if ctx.tokenDepth[from-1] != depth {
			return false
		}
	case tIdent:
		kw, ok := sqlKW(prev.val)
		if !ok || (kw != "SELECT" && kw != "DISTINCT" && kw != "ALL") {
			return false
		}
	default:
		return false
	}
	next := toks[to]
	switch next.kind {
	case tComma:
		return ctx.tokenDepth[to] == depth
	case tRParen, tEOF:
		return true
	case tIdent:
		kw, ok := sqlKW(next.val)
		return ok && (kw == "AS" || kw == "FROM" || kw == "UNION")
	}
	return false
}

// emitGroupingPresentation дописывает к группировке по ссылке основного
// источника («СГРУППИРОВАТЬ ПО Д.Склад» → «д.склад_id») её представление.
// В списке выборки и в «УПОРЯДОЧИТЬ ПО Склад» та же ссылка читается
// наименованием из авто-JOIN, и SQLite это прощал, а PostgreSQL отвергал
// весь запрос: «column "ref_склад.наименование" must appear in the GROUP BY
// clause». Группы от этого не меняются: представление однозначно определено
// идентификатором, по которому присоединена строка.
func (tr *translator) emitGroupingPresentation(rd *refDimInfo) {
	from, to := tr.pos-3, tr.pos
	if tr.section != sectionGroupBy || from < 1 || !tr.standaloneGroupItem(from, to) {
		return
	}
	// Только авто-JOIN основного источника этой SELECT-области. Состояние
	// владельца сохраняется при входе во вложенный SELECT и не переносится
	// между соседними ветвями UNION.
	scopeID, ok := tr.sourceCtx.scopeIDAt(from)
	if !ok || scopeID != tr.activeSelect || !tr.selectStates[scopeID].refJoinsEmitted {
		return
	}
	if scope, ok := tr.sourceCtx.scopeAt(from); !ok || lowerFast(tr.tokens[from].val) != scope.mainTable {
		return
	}
	tr.emit(",")
	tr.emit(rd.displayCol())
}

// standaloneGroupItem — токены [from, to) составляют целый элемент списка
// СГРУППИРОВАТЬ ПО, а не аргумент функции или часть выражения: перед ними
// «ПО» или запятая списка на той же глубине скобок, после — запятая, конец
// вложенного запроса или следующее предложение.
func (tr *translator) standaloneGroupItem(from, to int) bool {
	toks := tr.tokens
	if from < 1 || to > len(toks) {
		return false
	}
	nesting := 0
	for i := from - 1; i >= 0; i-- {
		t := toks[i]
		switch t.kind {
		case tRParen:
			nesting++
			continue
		case tLParen:
			if nesting == 0 {
				return false
			}
			nesting--
			continue
		}
		if nesting > 0 {
			continue
		}
		groupBy := t.kind == tIdent && isGroupByWord(t.val)
		if i == from-1 && t.kind != tComma && !groupBy {
			return false
		}
		if groupBy {
			break
		}
		if i == 0 {
			return false
		}
	}
	next := tok{kind: tEOF}
	if to < len(toks) {
		next = toks[to]
	}
	switch next.kind {
	case tComma, tRParen, tEOF:
		return true
	case tIdent:
		kw, ok := sqlKW(next.val)
		return ok && (kw == "HAVING" || kw == "ORDER" || kw == "UNION")
	}
	return false
}

func isGroupByWord(s string) bool {
	u := upperFast(s)
	return u == "ПО" || u == "BY"
}

// transparentSelectItem расширяет простой путь до окружающих его скобок.
// Целый элемент SELECT нужен и при разрешении проекции, и при эмиссии AS:
// скобки функции или составного выражения не становятся частью простого пути.
func (tr *translator) transparentSelectItem(from, to int) (int, int, bool) {
	for from > 0 && to < len(tr.tokens) && tr.tokens[from-1].kind == tLParen && tr.tokens[to].kind == tRParen {
		from--
		to++
	}
	return from, to, tr.standaloneSelectItem(from, to)
}

type translator struct {
	tokens              []tok
	pos                 int
	args                []any
	params              map[string]int // param name → 1-based index in args (0 = NULL sentinel)
	paramValues         map[string]any
	opts                CompileOpts
	parts               []string
	prevWasDot          bool                          // true after emitting "." — used to resolve .Ссылка → .id
	colMap              map[string]string             // lowercase field name → actual column name (for reference dims)
	colTypes            map[string]metadata.FieldType // legacy-типы первого источника для проекции и ссылок
	refDims             []refDimInfo                  // reference dimensions with auto-JOIN info
	mainTable           string                        // main FROM table/alias (set when source is emitted)
	mainEmitted         bool                          // главный FROM текущей SELECT-области уже эмитирован
	section             querySection                  // current clause context
	aliases             map[string]struct{}           // имена алиасов вывода (КАК ...) — их не квалифицируем и не CAST'им
	sourceRefs          []SourceOccurrence            // каждое эмитированное вхождение источника
	sources             []SourceRef                   // объекты-источники запроса (для RBAC, план 54)
	rowFilters          []pendingRowFilter            // RLS-фильтры обычных источников, внедряемые в WHERE
	rowsScoped          bool                          // true после внедрения rowFilters в outer WHERE
	rowGroupOpen        bool                          // открыта скобка вокруг собственного условия ГДЕ после внедрённого фильтра
	rowApplied          []SourceRef                   // источники, к которым RLS-предикат реально внедрён (для финальной сверки)
	parenDepth          int                           // глубина незакрытых '(' в основном потоке (VT-аргументы считает parseVTArgs)
	sourceCtx           sourceContext                 // scoped-типы/классы источников для SELECT-кадров
	paramColTypes       map[int]map[string]metadata.FieldType
	paramQualifiedTypes map[int]map[string]map[string]metadata.FieldType
	selectStates        []selectTranslationState
	activeSelect        int
	textEqIndex         map[int]bool      // положительные сравнения ГДЕ с непустым литералом
	unionDepths         map[int]bool      // глубины SELECT с UNION для compound ORDER BY
	unionOrders         map[int]bool      // ORDER BY относится ко всему UNION, алиасы таблиц там недоступны
	refCols             map[string]string // колонка вывода (lower) → сущность, на которую она ссылается (#1150)
	derivedAs           map[int]string    // позиция закрывающей скобки → отложенный AS простой ссылки
	mainRef             mainRefSource     // главный источник запроса: чья ссылка стоит за голым «Ссылка»

	joinedRefs       []joinedRefSource // ссылочные поля присоединённых источников (#1385)
	pendingRefJoins  []pendingRefJoin  // авто-JOIN присоединённых источников ждут конца ПО
	onSourceAliases  map[int]string    // текущий источник ПО каждого SELECT
	columnSources    map[int][]columnSource
	textComparisons  map[int]bool
	mixedDateColumns map[int]bool // direct SQLite comparisons between object and register dates

	registerDateOperands map[int]int
}

// pendingRefJoin — отложенный авто-JOIN с глубиной скобок своего SELECT-scope:
// JOIN производной таблицы обязан выйти внутри её скобок и не может быть
// выведен на чужой границе внешнего запроса.
type pendingRefJoin struct {
	sql   string
	depth int
}

// mainRefSource — предсканированный главный источник запроса: имя сущности и
// квалификаторы, под которыми на неё ссылаются в тексте («Документ.Приход КАК р»
// → Entity=Приход, Qualifiers={приход, р}).
//
// Предсканирование нужно потому, что перевод идёт одним проходом слева направо:
// список выборки эмитится ДО того, как разобран ИЗ, а голое «Ссылка» в выборке
// уже обязано знать, чью ссылку оно вернёт.
type mainRefSource struct {
	Entity     string
	Qualifiers map[string]bool
}

type sourceClass uint8

const (
	sourceClassUnknown sourceClass = iota
	sourceClassEntity
	sourceClassRegister
)

// sourcePosition задаётся общим предсканом FROM/JOIN, включая производные
// таблицы. Роль источника не зависит от глубины скобок выражений.
type sourcePosition struct {
	scopeID int
	main    bool
	alias   string
}

type sourceContext struct {
	sources      map[int]sourcePosition // позиция первого токена источника → его роль
	scopes       []sourceScope
	tokenScope   []int
	tokenSection []querySection
	tokenDepth   []int
}

// sourceEntity — то, что о источнике-объекте нужно знать области, чтобы решить
// судьбу системного алиаса: документ ли это и есть ли у него СОБСТВЕННЫЙ
// реквизит с таким именем. Решать по классу источника нельзя — класс не
// отличает документ от справочника (#1436).
type sourceEntity struct {
	document bool
	fields   map[string]metadata.FieldType
}

type sourceScope struct {
	parent            int // ближайший внешний SELECT, -1 у верхнего уровня; UNION — сосед
	main              sourceClass
	mainTable         string
	mainSourcePos     int // token position of the first source, including an unaliased VT
	mainColTypes      map[string]metadata.FieldType
	entities          map[string]sourceEntity
	refEntities       map[string]sourceEntity // цели одного перехода от главного источника
	unionFirst        int                     // SELECT, задающий имена результата всего UNION
	sourceCount       int
	qualifiers        map[string]sourceClass
	derivedAliases    map[string]int
	derivedProjection bool                         // SELECT задаёт результат производной таблицы
	wildcardColumns   map[string]map[string]string // квалификатор → логическое имя → имя в SELECT *
	outputAliases     map[string]struct{}
	refAliases        map[string]struct{}
	// physicalCols — колонки обычных (не виртуальных) источников по
	// квалификатору: имя известного поля в нижнем регистре → колонка БД,
	// включая тождественное отображение. Обычное поле присоединённого
	// источника не должно заимствовать «_id» из colMap главного источника.
	physicalCols map[string]map[string]string
}

func (ctx sourceContext) scopeAt(tokenPos int) (sourceScope, bool) {
	scopeID, ok := ctx.scopeIDAt(tokenPos)
	if !ok {
		return sourceScope{}, false
	}
	return ctx.scopes[scopeID], true
}

func (ctx sourceContext) scopeIDAt(tokenPos int) (int, bool) {
	if tokenPos < 0 || tokenPos >= len(ctx.tokenScope) {
		return 0, false
	}
	scopeID := ctx.tokenScope[tokenPos]
	if scopeID < 0 || scopeID >= len(ctx.scopes) {
		return 0, false
	}
	return scopeID, true
}

// qualifierScopeAt ищет источник в текущем SELECT, затем во внешних.
// Само наличие локального квалификатора останавливает поиск, даже если у
// источника нет нужной системной колонки: внешняя таблица его не подменяет.
func (ctx sourceContext) qualifierScopeAt(tokenPos int, qualifier string) (sourceScope, bool) {
	scopeID, ok := ctx.qualifierScopeIDAt(tokenPos, qualifier)
	if !ok {
		return sourceScope{}, false
	}
	return ctx.scopes[scopeID], true
}

func (ctx sourceContext) localQualifierAt(tokenPos int, qualifier string) bool {
	scope, ok := ctx.scopeAt(tokenPos)
	if !ok {
		return false
	}
	_, known := scope.qualifiers[qualifier]
	return known
}

// SQLite can resolve a missing column against an outer alias even when an
// identically named local alias exists. Reject that proven shadowing case
// before emission; neither physical metadata nor derived output may borrow it.
func (tr *translator) shadowedSourceColumn(pos int, name string) bool {
	if pos < 2 || tr.tokens[pos-1].kind != tDot || (pos >= 3 && tr.tokens[pos-3].kind == tDot) {
		return false
	}
	qualifier := lowerFast(tr.tokens[pos-2].val)
	id, ok := tr.sourceCtx.qualifierScopeIDAt(pos, qualifier)
	if !ok {
		return false
	}
	scope := tr.sourceCtx.scopes[id]
	missing := false
	if child, derived := scope.derivedAliases[qualifier]; derived {
		missing = tr.derivedProjectionColumnPresence(child, name, map[int]bool{}) != projectionColumnPresent
	} else if cols := scope.physicalCols[qualifier]; cols != nil {
		_, known := cols[name]
		for _, physical := range cols {
			known = known || physical == name
		}
		missing = !known
	}
	if !missing {
		return false
	}
	for id = scope.parent; id >= 0; id = tr.sourceCtx.scopes[id].parent {
		outer := tr.sourceCtx.scopes[id]
		if child, derived := outer.derivedAliases[qualifier]; derived {
			if tr.derivedProjectionShadows(child, name, map[int]bool{}) {
				return true
			}
			continue
		}
		if _, declared := outer.qualifiers[qualifier]; !declared {
			continue
		}
		cols := outer.physicalCols[qualifier]
		if cols == nil {
			return true // Generated or unknown output cannot prove absence.
		}
		for _, physical := range cols {
			if physical == name {
				return true
			}
		}
		if physical, system := outer.entitySystemColumn(qualifier, name); system && physical == name {
			return true
		}
	}
	return false
}

func (ctx sourceContext) qualifierScopeIDAt(tokenPos int, qualifier string) (int, bool) {
	scopeID, ok := ctx.scopeIDAt(tokenPos)
	if !ok {
		return 0, false
	}
	for scopeID >= 0 {
		scope := ctx.scopes[scopeID]
		_, source := scope.qualifiers[qualifier]
		_, derived := scope.derivedAliases[qualifier]
		if source || derived {
			return scopeID, true
		}
		scopeID = scope.parent
	}
	return 0, false
}

// sectionInScopeAt возвращает секцию владельца квалификатора, даже когда
// использование находится внутри коррелированного SELECT. Его собственное ПО
// ещё не завершено при обработке дочернего подзапроса.
func (ctx sourceContext) sectionInScopeAt(tokenPos, scopeID int) querySection {
	for i := tokenPos; i >= 0; i-- {
		if id, ok := ctx.scopeIDAt(i); ok && id == scopeID {
			return ctx.sectionAt(i)
		}
	}
	return sectionOther
}

// isDerivedQualifierAt учитывает область SELECT и локальное затенение алиаса.
// Производная таблица экспортирует свою проекцию, независимо от внешнего источника.
func (ctx sourceContext) isDerivedQualifierAt(tokenPos int, qualifier string) bool {
	scope, ok := ctx.qualifierScopeAt(tokenPos, qualifier)
	if !ok {
		return false
	}
	_, derived := scope.derivedAliases[qualifier]
	return derived
}

func (tr *translator) isDerivedColumnAt(pos int) bool {
	if pos < 2 || tr.tokens[pos-1].kind != tDot || tr.tokens[pos-2].kind != tIdent {
		return false
	}
	// В пути Источник.Ссылка.Реквизит среднее имя — ссылка, не алиас таблицы.
	if pos >= 3 && tr.tokens[pos-3].kind == tDot {
		return false
	}
	return tr.sourceCtx.isDerivedQualifierAt(pos, lowerFast(tr.tokens[pos-2].val))
}

// derivedColumnAt разрешает имя по реальной проекции подзапроса, включая
// физические колонки звёздочки и их перенос через вложенные SELECT.
func (tr *translator) derivedColumnAt(pos int, name string) string {
	qualifier := lowerFast(tr.tokens[pos-2].val)
	scope, _ := tr.sourceCtx.qualifierScopeAt(pos, qualifier)
	childID := scope.derivedAliases[qualifier]
	return tr.sourceCtx.derivedOutputColumn(tr.tokens, childID, name, map[int]bool{})
}

func (ctx sourceContext) derivedOutputColumn(tokens []tok, scopeID int, name string, seen map[int]bool) string {
	scopeID = ctx.scopes[scopeID].unionFirst
	if seen[scopeID] {
		return name
	}
	seen[scopeID] = true
	defer delete(seen, scopeID)
	scope := ctx.scopes[scopeID]
	if _, explicit := scope.outputAliases[name]; explicit {
		return name
	}
	// Перечисленное поле получает логическое имя (emitDerivedReferenceAlias)
	// и имеет приоритет над физической колонкой того же поля из звёздочки.
	wildcards := []string{}
	projection := translator{tokens: tokens, sourceCtx: ctx}
	for i, token := range tokens {
		id, ok := ctx.scopeIDAt(i)
		if !ok || id != scopeID || ctx.sectionAt(i) != sectionSelect {
			continue
		}
		if token.kind == tIdent && strings.EqualFold(token.val, name) {
			start := i
			for start >= 2 && tokens[start-1].kind == tDot && tokens[start-2].kind == tIdent {
				start -= 2
			}
			// При КАК экспортируется алиас, уже учтённый в outputAliases,
			// а не исходное имя поля. Его может экспортировать звёздочка.
			_, end, whole := projection.transparentSelectItem(start, i+1)
			if whole {
				kw, _ := sqlKW(tokens[end].val)
				if kw != "AS" {
					return name
				}
			}
		}
		if ctx.tokenDepth[i] != ctx.selectDepthAt(tokens, i) {
			continue
		}
		if token.kind == tStar {
			if i >= 2 && tokens[i-1].kind == tDot && tokens[i-2].kind == tIdent {
				if projection.standaloneSelectItem(i-2, i+1) {
					wildcards = append(wildcards, lowerFast(tokens[i-2].val))
				}
			} else if projection.standaloneSelectItem(i, i+1) {
				// Bare * expands every local source, including JOIN sources.
				for qualifier := range scope.wildcardColumns {
					wildcards = append(wildcards, qualifier)
				}
				for qualifier := range scope.derivedAliases {
					wildcards = append(wildcards, qualifier)
				}
			}
		}
	}
	column := ""
	for _, qualifier := range wildcards {
		col := scope.wildcardColumns[qualifier][name]
		if childID, derived := scope.derivedAliases[qualifier]; derived {
			col = ctx.derivedOutputColumn(tokens, childID, name, seen)
		}
		if col == "" {
			continue
		}
		if column != "" && column != col {
			return name // Не угадываем источник неоднозначной проекции.
		}
		column = col
	}
	if column != "" {
		return column
	}
	return name
}

func sourceWildcardColumns(typeUpper, name string, virtual bool, opts CompileOpts) map[string]string {
	columns := map[string]string{}
	add := func(fields []metadata.Field) {
		for _, field := range fields {
			logical := lowerFast(field.Name)
			column := metadata.ColumnName(field)
			if virtual {
				column = logical
			}
			columns[logical] = column
		}
	}
	switch {
	case isAccumRegType(typeUpper):
		for _, reg := range opts.Registers {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Dimensions)
				add(reg.Resources)
				add(reg.Attributes)
			}
		}
	case isInfoRegType(typeUpper):
		for _, reg := range opts.InfoRegs {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Dimensions)
				add(reg.Resources)
			}
		}
	case isAccountRegType(typeUpper):
		for _, reg := range opts.AccountRegs {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Resources)
			}
		}
	default:
		for _, entity := range opts.Entities {
			if strings.EqualFold(entity.Name, name) {
				add(entity.Fields)
			}
		}
	}
	return columns
}

func (ctx sourceContext) sectionAt(tokenPos int) querySection {
	if tokenPos < 0 || tokenPos >= len(ctx.tokenSection) {
		return sectionOther
	}
	return ctx.tokenSection[tokenPos]
}

// selectDepthAt — глубина скобок ключевого слова SELECT той области, в списке
// выборки которой стоит токен pos; -1, если pos не в списке выборки.
func (ctx sourceContext) selectDepthAt(tokens []tok, pos int) int {
	scopeID, ok := ctx.scopeIDAt(pos)
	if !ok || ctx.sectionAt(pos) != sectionSelect {
		return -1
	}
	for i := pos; i >= 0; i-- {
		if id, ok := ctx.scopeIDAt(i); !ok || id != scopeID || tokens[i].kind != tIdent {
			continue
		}
		if kw, ok := sqlKW(tokens[i].val); ok && kw == "SELECT" {
			return ctx.tokenDepth[i]
		}
	}
	return -1
}

func (ctx sourceContext) isReferenceAliasAt(tokenPos int, lower string) bool {
	section := ctx.sectionAt(tokenPos)
	if section != sectionGroupBy && section != sectionOrderBy && section != sectionHaving {
		return false
	}
	scope, ok := ctx.scopeAt(tokenPos)
	if !ok {
		return false
	}
	_, ok = scope.refAliases[lower]
	return ok
}

// isOutputAliasAt reports an actual reference to an alias of the current
// SELECT projection. An alias is visible only in the alias-aware clauses of
// the same SELECT scope. In particular, WHERE resolves an identically named
// identifier as an input column, and an alias from a nested or sibling SELECT
// must not affect it.
func (ctx sourceContext) isOutputAliasAt(tokenPos int, lower string) bool {
	section := ctx.sectionAt(tokenPos)
	if section != sectionGroupBy && section != sectionOrderBy && section != sectionHaving {
		return false
	}
	scope, ok := ctx.scopeAt(tokenPos)
	if !ok {
		return false
	}
	_, ok = scope.outputAliases[lower]
	return ok
}

type pendingRowFilter struct {
	source SourceRef
	alias  string
	meta   *metadata.Entity
	filter *storage.Predicate
}

// addSource фиксирует объект-источник запроса для последующей проверки прав.
func (tr *translator) addSource(typeUpper, name string) {
	kind := sourcePermKind(typeUpper)
	tr.sourceRefs = append(tr.sourceRefs, SourceOccurrence{SourceRef: SourceRef{Kind: kind, Name: name}, Qualifier: sourceToTable(typeUpper, name)})
	for _, s := range tr.sources {
		if s.Kind == kind && s.Name == name && s.TablePart == "" {
			return // уже зафиксирован (напр. та же сущность и в FROM, и через ссылку)
		}
	}
	tr.sources = append(tr.sources, SourceRef{Kind: kind, Name: name})
}

// addTablePartSource фиксирует табличную часть как источник: RBAC проверяет
// чтение владельца, полевые маски — поля табличной части.
func (tr *translator) addTablePartSource(typeUpper, name string, tps tablePartSource) {
	kind := sourcePermKind(typeUpper)
	ref := SourceRef{Kind: kind, Name: tps.owner.Name, TablePart: tps.tp.Name}
	tr.sourceRefs = append(tr.sourceRefs, SourceOccurrence{
		SourceRef: ref, Qualifier: sourceToTable(typeUpper, name),
		Virtual: true, OutputColumns: tablePartSourceColumns(tps),
	})
	for _, s := range tr.sources {
		if s == ref {
			return
		}
	}
	tr.sources = append(tr.sources, ref)
}

// tablePartSourceColumns — колонки подзапроса табличной части.
func tablePartSourceColumns(tps tablePartSource) []string {
	cols := []string{"id", metadata.ColumnName(metadata.Field{Name: metadata.TablePartRowNumberField})}
	for _, f := range tps.tp.Fields {
		cols = append(cols, metadata.ColumnName(f))
	}
	return cols
}

// tablePartSourceSQL — подзапрос табличной части: id строки — ссылка на
// владельца (parent_id), как «ТЧ.Ссылка» в 1С; «строка» — НомерСтроки. Строковая
// политика владельца отбирает строки ТЧ через родителя — в том числе у
// присоединяемой и вложенной табличной части.
func (tr *translator) tablePartSourceSQL(typeUpper string, tps tablePartSource, alias string) (string, error) {
	cols := []string{"parent_id AS id", "строка AS " + metadata.ColumnName(metadata.Field{Name: metadata.TablePartRowNumberField})}
	for _, f := range tps.tp.Fields {
		cols = append(cols, metadata.ColumnName(f))
	}
	where := ""
	kind := sourcePermKind(typeUpper)
	if pred := tr.sourceRowFilter(kind, tps.owner.Name); pred != nil {
		cond, args, _, err := storage.PredicateSQLQualified(dialectOrDefault(tr.opts.Dialect), tps.owner, pred, len(tr.args)+1, "")
		if err != nil {
			return "", fmt.Errorf("row filter %s.%s: %w", kind, tps.owner.Name, err)
		}
		tr.args = append(tr.args, args...)
		tr.markRowApplied(kind, tps.owner.Name)
		if cond != "" {
			where = " WHERE parent_id IN (SELECT id FROM " + metadata.TableName(tps.owner.Name) + " WHERE " + cond + ")"
		}
	}
	return fmt.Sprintf("(SELECT %s FROM %s%s) AS %s", strings.Join(cols, ", "),
		metadata.TablePartTableName(tps.owner.Name, tps.tp.Name), where, alias), nil
}

// addRefSource регистрирует связанную сущность авто-JOIN ссылочного поля как
// источник запроса (#14): её наименование/номер попадает в результат, поэтому
// RBAC должен проверить право чтения на неё, а не только на главную таблицу.
func (tr *translator) addRefSource(rd refDimInfo) {
	if rd.refEntity == "" {
		return
	}
	// Системная таблица учётных записей — не сущность конфигурации: прав на неё
	// в ролях не существует, и регистрировать источник для RBAC/масок нечего.
	// Ложная регистрация дала бы не-администратору denial по несуществующему
	// объекту прав (#1646).
	if metadata.IsSystemRefTarget(rd.refEntity) {
		return
	}
	tr.addSource(rd.refSrcType, rd.refEntity)
	tr.sourceRefs[len(tr.sourceRefs)-1].Qualifier = rd.joinAlias
}

func (tr *translator) sourceRowFilter(kind, name string) *storage.Predicate {
	for src, pred := range tr.opts.RowFilters {
		if src.Kind == kind && strings.EqualFold(src.Name, name) {
			return pred
		}
	}
	return nil
}

// markRowApplied фиксирует, что RLS-предикат источника реально внедрён в SQL.
// Матчинг по kind+EqualFold(name) — как в sourceRowFilter, чтобы регистр имени
// источника (токен запроса vs metadata) не расходился со сверкой.
func (tr *translator) markRowApplied(kind, name string) {
	if tr.rowFilterApplied(kind, name) {
		return
	}
	tr.rowApplied = append(tr.rowApplied, SourceRef{Kind: kind, Name: name})
}

func (tr *translator) rowFilterApplied(kind, name string) bool {
	for _, s := range tr.rowApplied {
		if s.Kind == kind && strings.EqualFold(s.Name, name) {
			return true
		}
	}
	return false
}

// assertRowFiltersApplied — финальная защита: если у источника запроса есть
// активная строковая политика, но предикат не был внедрён ни одним из путей
// (главная таблица / скоуп-подзапрос джойна / условие авто-JOIN), запрос
// отклоняется. Так неучтённая форма запроса даёт fail-closed отказ, а не тихую
// утечку чужих строк в отчётах/AI, где object-gate ограниченный источник
// пропускает (право read у пользователя есть). См. план 79, этап 79E.
func (tr *translator) assertRowFiltersApplied() error {
	if len(tr.opts.RowFilters) == 0 {
		return nil
	}
	for _, src := range tr.sources {
		if tr.sourceRowFilter(src.Kind, src.Name) == nil {
			continue
		}
		if !tr.rowFilterApplied(src.Kind, src.Name) {
			return fmt.Errorf("строковая политика источника %s.%s не внедрена в запрос", src.Kind, src.Name)
		}
	}
	return nil
}

func (tr *translator) predicateEntityForSource(typeUpper, name string) *metadata.Entity {
	switch {
	case isAccumRegType(typeUpper):
		if reg := tr.findRegister(name); reg != nil {
			return storage.RegisterPredicateEntity(reg)
		}
	case isInfoRegType(typeUpper):
		if ir := tr.findInfoRegister(name); ir != nil {
			return storage.InfoRegisterPredicateEntity(ir)
		}
	case isAccountRegType(typeUpper):
		if ar := tr.findAccountRegister(name); ar != nil {
			return storage.AccountRegisterPredicateEntity(ar)
		}
	default:
		for _, e := range tr.opts.Entities {
			if strings.EqualFold(e.Name, name) {
				return e
			}
		}
	}
	return nil
}

func (tr *translator) addPendingRowFilter(typeUpper, name, alias string) error {
	kind := sourcePermKind(typeUpper)
	pred := tr.sourceRowFilter(kind, name)
	if pred == nil {
		return nil
	}
	// Отложенный фильтр главной таблицы внедряется в outer WHERE. Источники,
	// встреченные внутри скобок, должны идти через rowFilteredSourceSQL: внешний
	// WHERE ссылался бы на таблицу вне области видимости.
	if tr.parenDepth > 0 {
		return fmt.Errorf("строковая политика источника %s.%s: фильтрация вложенного источника не была скоупирована", kind, name)
	}
	meta := tr.predicateEntityForSource(typeUpper, name)
	if meta == nil {
		return fmt.Errorf("row filter source %s.%s metadata not found", kind, name)
	}
	tr.rowFilters = append(tr.rowFilters, pendingRowFilter{
		source: SourceRef{Kind: kind, Name: name},
		alias:  alias,
		meta:   meta,
		filter: pred,
	})
	tr.markRowApplied(kind, name)
	return nil
}

func (tr *translator) rowFilterCondition(kind, name string, meta *metadata.Entity, alias string) (string, error) {
	pred := tr.sourceRowFilter(kind, name)
	if pred == nil {
		return "", nil
	}
	if meta == nil {
		return "", fmt.Errorf("row filter source %s.%s metadata not found", kind, name)
	}
	sql, args, _, err := storage.PredicateSQLQualified(dialectOrDefault(tr.opts.Dialect), meta, pred, len(tr.args)+1, alias)
	if err != nil {
		return "", err
	}
	tr.args = append(tr.args, args...)
	tr.markRowApplied(kind, name)
	if sql == "" {
		return "", nil
	}
	// Скобки ставим ЗДЕСЬ, а не у потребителей (issue #625). Предикат политики
	// с несколькими вариантами (`any:`) содержит верхнеуровневое OR, а все
	// потребители склеивают условия через AND — без обрамления получалось
	// «period <= ? AND (склад='A') OR (склад='B')», то есть
	// «(period<=? AND склад='A') OR склад='B'»: для второй ветви граница
	// периода и прочие условия отваливались, и строки возвращались мимо
	// политики. Потребителей несколько (виртуальные таблицы регистров и
	// регистров сведений, авто-JOIN ссылочного поля), и правило, которое
	// каждый обязан помнить, рано или поздно забудут — поэтому оно живёт в
	// точке, где предикат рождается. Ровно так же поступает
	// pendingRowFilterConditions для верхнего ГДЕ.
	return "(" + sql + ")", nil
}

// infoRegPublicColumns preserves the pre-revision physical projection even
// for SELECT * and joined/derived sources. Local edit state cannot enter DSL,
// reports or an outer wildcard through a raw table source.
func (tr *translator) infoRegPublicColumns(typeUpper, name string) string {
	if !isInfoRegType(typeUpper) {
		return "*"
	}
	ir := tr.findInfoRegister(name)
	if ir == nil {
		return "*"
	} // runtime callers supply register metadata
	var cols []string
	if ir.Periodic {
		cols = append(cols, "period")
	}
	for _, f := range ir.Dimensions {
		cols = append(cols, metadata.ColumnName(f))
	}
	for _, f := range ir.Resources {
		cols = append(cols, metadata.ColumnName(f))
	}
	cols = append(cols, "recorder", "recorder_type", "updated_at")
	return strings.Join(cols, ", ")
}

func (tr *translator) emitPublicSource(typeUpper, name, table, alias string, hasAlias bool) {
	if cols := tr.infoRegPublicColumns(typeUpper, name); cols != "*" {
		tr.emit("(SELECT " + cols + " FROM " + table + ") AS " + alias)
		return
	}
	tr.emit(table)
	if hasAlias {
		tr.emit("AS " + alias)
	}
}

func (tr *translator) rowFilteredSourceSQL(typeUpper, name, tableName, alias string) (string, bool, error) {
	kind := sourcePermKind(typeUpper)
	pred := tr.sourceRowFilter(kind, name)
	if pred == nil {
		return "", false, nil
	}
	meta := tr.predicateEntityForSource(typeUpper, name)
	if meta == nil {
		return "", false, fmt.Errorf("row filter source %s.%s metadata not found", kind, name)
	}
	sql, args, _, err := storage.PredicateSQLQualified(dialectOrDefault(tr.opts.Dialect), meta, pred, len(tr.args)+1, "")
	if err != nil {
		return "", false, fmt.Errorf("row filter %s.%s: %w", kind, name, err)
	}
	tr.args = append(tr.args, args...)
	tr.markRowApplied(kind, name)
	return fmt.Sprintf("(SELECT %s FROM %s WHERE %s) AS %s", tr.infoRegPublicColumns(typeUpper, name), tableName, sql, alias), true, nil
}

func (tr *translator) pendingRowFilterConditions() ([]string, error) {
	conds := make([]string, 0, len(tr.rowFilters))
	for _, rf := range tr.rowFilters {
		sql, args, _, err := storage.PredicateSQLQualified(dialectOrDefault(tr.opts.Dialect), rf.meta, rf.filter, len(tr.args)+1, rf.alias)
		if err != nil {
			return nil, fmt.Errorf("row filter %s.%s: %w", rf.source.Kind, rf.source.Name, err)
		}
		if sql == "" {
			continue
		}
		tr.args = append(tr.args, args...)
		conds = append(conds, "("+sql+")")
	}
	return conds, nil
}

func (tr *translator) emitPendingRowFiltersAsWhere() error {
	if tr.rowsScoped {
		return nil
	}
	tr.rowsScoped = true
	if len(tr.rowFilters) == 0 {
		return nil
	}
	conds, err := tr.pendingRowFilterConditions()
	if err != nil {
		return err
	}
	if len(conds) == 0 {
		return nil
	}
	tr.emit("WHERE")
	tr.emit(strings.Join(conds, " AND "))
	return nil
}

func (tr *translator) emitPendingRowFiltersAfterWhere() error {
	if tr.rowsScoped {
		return nil
	}
	tr.rowsScoped = true
	if len(tr.rowFilters) == 0 {
		return nil
	}
	conds, err := tr.pendingRowFilterConditions()
	if err != nil {
		return err
	}
	if len(conds) == 0 {
		return nil
	}
	tr.emit(strings.Join(conds, " AND "))
	// Собственное условие ГДЕ оборачиваем в скобки: без них верхнеуровневое
	// ИЛИ пользователя связывается сильнее внедрённого фильтра
	// («фильтр AND a ИЛИ b» → «(фильтр AND a) OR b»), и строки правой части
	// возвращаются мимо политики. Скобку закрывает closeRowFilterGroup в
	// точке, где секция ГДЕ заканчивается.
	tr.emit("AND (")
	tr.rowGroupOpen = true
	return nil
}

// closeRowFilterGroup закрывает скобку вокруг собственного условия ГДЕ.
// Вызывается там, где секция ГДЕ завершается: перед СГРУППИРОВАТЬ/ИМЕЯ/
// УПОРЯДОЧИТЬ, перед ОБЪЕДИНИТЬ и в конце запроса.
func (tr *translator) closeRowFilterGroup() {
	if !tr.rowGroupOpen {
		return
	}
	tr.emit(")")
	tr.rowGroupOpen = false
}

func (tr *translator) peek(offset int) tok {
	i := tr.pos + offset
	if i >= len(tr.tokens) {
		return tok{tEOF, ""}
	}
	return tr.tokens[i]
}

// nullCheckTripleAhead проверяет, что за уже пройденным «НЕ» (tr.pos-1) идут
// «ЕСТЬ ПУСТО» (или английские IS NULL) — составной оператор отрицания
// пустоты, а не префиксное отрицание выражения.
func (tr *translator) nullCheckTripleAhead() bool {
	p1, p2 := tr.peek(0), tr.peek(1)
	if p1.kind != tIdent || p2.kind != tIdent {
		return false
	}
	u1, u2 := upperFast(p1.val), upperFast(p2.val)
	return (u1 == "ЕСТЬ" || u1 == "IS") && (u2 == "ПУСТО" || u2 == "NULL")
}

// prevEndsOperand — предыдущий токен закончил операнд выражения: число,
// строка, параметр, закрывающая скобка или имя, не являющееся ключевым словом
// (ключевое слово после себя операнд начинает, а не продолжает).
func (tr *translator) prevEndsOperand() bool {
	if tr.pos < 2 {
		return false
	}
	prev := tr.tokens[tr.pos-2]
	switch prev.kind {
	case tNum, tStr, tRParen, tParam:
		return true
	case tIdent:
		_, isKW := sqlKW(prev.val)
		_, isAgg := sqlAgg(prev.val)
		return !isKW && !isAgg
	}
	return false
}

func (tr *translator) advance() tok {
	t := tr.tokens[tr.pos]
	tr.pos++
	return t
}

func (tr *translator) emit(s string) {
	tr.parts = append(tr.parts, s)
}

// dropSourceQualifier снимает последние «<источник> .» из вывода. Возвращает
// false, если картина иная, — тогда вызывающий не меняет поведение.
//
// Снимаем ТОЛЬКО настоящий квалификатор источника: имя или алиас из scope'а
// текущего или внешнего SELECT, и притом ушедший в SQL дословно. Без этой
// проверки под нож шёл любой идентификатор перед ссылочным полем — `Чужой.Профиль.Наименование`
// молча превращался бы в поле присоединённого справочника, то есть неверный
// запрос отвечал бы данными вместо отказа. Тихо подменённый результат хуже
// ошибки: ошибку видно сразу, подмену — на сверке отчётов через месяц.
func (tr *translator) dropSourceQualifier(rd *refDimInfo) bool {
	if tr.pos < 3 || tr.tokens[tr.pos-3].kind != tIdent {
		return false
	}
	qualifier := lowerFast(tr.tokens[tr.pos-3].val)
	scopeID, ok := tr.sourceCtx.qualifierScopeIDAt(tr.pos-1, qualifier)
	// Поиск останавливается на ближайшем alias, даже если у него нет нужной
	// ссылки. Авто-JOIN принадлежит одному источнику одного SELECT: одинаковые
	// имена полей во вложенной или присоединённой таблице его не заимствуют.
	if !ok {
		return false
	}
	if !tr.selectStates[scopeID].refSources[qualifier] {
		// Explicit JOIN references have their own owner in this SELECT.
		// They must not borrow the main source's auto-JOIN, or another scope's.
		src, joinedDim := tr.findJoinedSource(tr.pos-3, rd.fieldName)
		if src == nil || src.scopeID != scopeID || joinedDim != rd {
			return false
		}
	}
	// Даже верно найденный внешний источник нельзя читать через alias JOIN,
	// затенённый явным источником вложенного SELECT.
	for id, _ := tr.sourceCtx.scopeIDAt(tr.pos - 1); id != scopeID; id = tr.sourceCtx.scopes[id].parent {
		scope := tr.sourceCtx.scopes[id]
		_, source := scope.qualifiers[rd.joinAlias]
		_, derived := scope.derivedAliases[rd.joinAlias]
		if source || derived {
			return false
		}
	}
	// Сверяемся с уже эмитнутым: квалификатор мог уйти в SQL не дословно
	// (CAST у числовой колонки, префикс основной таблицы) — тогда две
	// последние части не «<источник> .», и срезать их нельзя.
	if len(tr.parts) < 2 || tr.parts[len(tr.parts)-1] != "." || tr.parts[len(tr.parts)-2] != qualifier {
		return false
	}
	tr.parts = tr.parts[:len(tr.parts)-2]
	return true
}

// assertSingleHopNavigation отклоняет путь глубже одного перехода по ссылке
// (`А.Б.В.Наименование`). Авто-JOIN строится только для ссылочных полей самого
// источника, поэтому второй переход уходит в SQL дословно и падает
// `no such column` — именем колонки, которой в схеме нет и быть не может.
// Ошибка уровня языка запросов честнее: она называет и предел, и обход (#705).
func (tr *translator) assertSingleHopNavigation(rd *refDimInfo) error {
	if tr.peek(1).kind != tIdent || tr.peek(2).kind != tDot {
		return nil
	}
	tail := "…"
	if t := tr.peek(3); t.kind == tIdent {
		tail = t.val
	}
	// Имя поля берём из исходного текста запроса, а не из метаданных: путь в
	// сообщении должен читаться так же, как написан.
	field := rd.fieldName
	if tr.pos >= 1 && tr.tokens[tr.pos-1].kind == tIdent {
		field = tr.tokens[tr.pos-1].val
	}
	// Ключ — одним литералом: i18ncheck собирает ключи из исходника и склейку
	// через + видит только первым куском.
	return i18nerr.Errorf(
		"навигация по ссылке разворачивается на один уровень: «%s.%s» — да, «%s.%s.%s» — нет; выбери ссылку целиком (%s) либо соедини %s явно через СОЕДИНЕНИЕ",
		field, tr.peek(1).val, field, tr.peek(1).val, tail, field, rd.refEntity)
}

func (tr *translator) build() string {
	var sb strings.Builder
	for i, p := range tr.parts {
		if i > 0 {
			prev := tr.parts[i-1]
			noBefore := p == "," || p == ")" || p == "." || p == "("
			noAfter := prev == "(" || prev == "."
			if !noBefore && !noAfter {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(p)
	}
	return sb.String()
}

// addParam registers a named parameter and returns its SQL placeholder.
// If the value is []any (DSL array converted by unwrapParams), it expands
// to a comma-joined list of placeholders suitable for IN (...) clauses.
func (tr *translator) addParam(name string) string {
	v := tr.paramValues[name]
	if v == nil {
		return "NULL"
	}
	d := dialectOrDefault(tr.opts.Dialect)

	// Expand array parameters for IN clauses: IN (&Param) → IN ($1, $2, $3)
	if items, ok := v.([]any); ok {
		if len(items) == 0 {
			return "NULL"
		}
		var placeholders []string
		for _, item := range items {
			// Skip nil and empty strings — they'd cause cast mismatch (uuid = text)
			if item == nil {
				continue
			}
			if s, ok := item.(string); ok && s == "" {
				continue
			}
			tr.args = append(tr.args, item)
			ph := d.Placeholder(len(tr.args))
			if d.Name() == "postgres" {
				ph += castSuffix(d, item)
			}
			placeholders = append(placeholders, ph)
		}
		if len(placeholders) == 0 {
			return "NULL"
		}
		return strings.Join(placeholders, ", ")
	}

	if d.Name() != "postgres" {
		// SQLite uses positional `?` — each occurrence consumes a separate arg slot.
		// Unlike PostgreSQL's $N, `?` cannot be reused for the same param.
		tr.args = append(tr.args, v)
		return d.Placeholder(len(tr.args))
	}
	// PostgreSQL: $N references can be shared — deduplicate by param name.
	if _, exists := tr.params[name]; !exists {
		tr.args = append(tr.args, v)
		tr.params[name] = len(tr.args)
	}
	return d.Placeholder(tr.params[name]) + castSuffix(d, v)
}

// emptyStringAgainstRef preserves the empty-reference contract only when the
// compared field is proven to be a reference in its own source and SELECT scope.
func emptyStringAgainstRef(d storage.Dialect, v any, fieldType metadata.FieldType) bool {
	if d.Name() != "postgres" || !metadata.IsReference(fieldType) {
		return false
	}
	s, ok := v.(string)
	return ok && s == ""
}

// castSuffix returns the explicit cast suffix for v on the active dialect.
// PG benefits from "::text"/"::numeric" hints; SQLite ignores types so we
// return "".
func castSuffix(d storage.Dialect, v any) string {
	if d.Name() != "postgres" {
		return ""
	}
	return pgCast(v)
}

// parseVTArgs collects argument groups from a virtual-table call.
// The opening "(" has already been consumed; this method consumes until the matching ")".
func (tr *translator) parseVTArgs() [][]tok {
	var groups [][]tok
	var current []tok
	depth := 0
	for {
		t := tr.advance()
		if t.kind == tEOF {
			break
		}
		switch {
		case t.kind == tLParen:
			depth++
			current = append(current, t)
		case t.kind == tRParen && depth > 0:
			depth--
			current = append(current, t)
		case t.kind == tRParen: // depth == 0, closing paren
			groups = append(groups, current)
			return groups
		case t.kind == tComma && depth == 0:
			groups = append(groups, current)
			current = nil
		default:
			current = append(current, t)
		}
	}
	return groups
}

// translateFilterTokens translates a token slice to a SQL expression fragment,
// resolving &params through the translator's shared state.
func (tr *translator) translateFilterTokens(tokens []tok) string {
	return tr.translateTypedFilterTokens(tokens, nil)
}

func (tr *translator) translateTypedFilterTokens(tokens []tok, fieldTypes map[string]metadata.FieldType) string {
	var parts []string
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch t.kind {
		case tParam:
			var typ metadata.FieldType
			if i >= 2 && tokens[i-2].kind == tIdent &&
				tokens[i-1].kind == tOp && (tokens[i-1].val == "=" || tokens[i-1].val == "<>" || tokens[i-1].val == "!=") {
				typ = fieldTypes[lowerFast(tokens[i-2].val)]
			}
			if emptyStringAgainstRef(dialectOrDefault(tr.opts.Dialect), tr.paramValues[t.val], typ) {
				parts = append(parts, "NULL")
			} else if dialectOrDefault(tr.opts.Dialect).Name() == "postgres" &&
				uuidLikeParam(tr.paramValues[t.val]) && filterParamComparedToString(tokens, i, fieldTypes) {
				parts = append(parts, tr.addTextParam(t.val))
			} else {
				parts = append(parts, tr.addParam(t.val))
			}
		case tIdent:
			upper := upperFast(t.val)
			if kw, ok := kwMap[upper]; ok {
				parts = append(parts, kw)
			} else if agg, ok := aggFuncs[upper]; ok && i+1 < len(tokens) && tokens[i+1].kind == tLParen {
				parts = append(parts, agg)
			} else {
				lower := lowerFast(t.val)
				if col, ok := tr.colMap[lower]; ok {
					parts = append(parts, col)
				} else if lit, ok := boolLiteralSQL(lower, dialectName(tr.opts.Dialect)); ok {
					parts = append(parts, lit)
				} else {
					parts = append(parts, lower)
				}
			}
		case tStr:
			parts = append(parts, "'"+strings.ReplaceAll(t.val, "'", "''")+"'")
		case tNum, tOp, tStar:
			parts = append(parts, t.val)
		case tComma:
			parts = append(parts, ",")
		case tLParen:
			parts = append(parts, "(")
		case tRParen:
			parts = append(parts, ")")
		case tDot:
			parts = append(parts, ".")
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// Internal VT filters use a local token slice and the register's own fields,
// not the outer SELECT's source context. Only direct field comparisons and
// IN operands establish a string position; unknown expressions keep addParam.
func filterParamComparedToString(tokens []tok, idx int, fieldTypes map[string]metadata.FieldType) bool {
	stringField := func(i int) bool {
		return i >= 0 && i < len(tokens) && tokens[i].kind == tIdent &&
			(i == 0 || tokens[i-1].kind != tDot) &&
			(i+1 == len(tokens) || tokens[i+1].kind != tDot) &&
			fieldTypes[lowerFast(tokens[i].val)] == metadata.FieldTypeString
	}
	comparison := func(i int) bool {
		if i < 0 || i >= len(tokens) || tokens[i].kind != tOp {
			return false
		}
		switch tokens[i].val {
		case "=", "<>", "!=", "<", ">", "<=", ">=":
			return true
		}
		return false
	}
	if comparison(idx-1) && stringField(idx-2) || comparison(idx+1) && stringField(idx+2) {
		return true
	}
	for i := idx - 1; i >= 0; i-- {
		switch tokens[i].kind {
		case tParam, tStr, tNum, tComma:
			// Every direct item of an IN list has the same field type.
			continue
		case tLParen:
			if i < 2 || tokens[i-1].kind != tIdent ||
				(upperFast(tokens[i-1].val) != "В" && upperFast(tokens[i-1].val) != "IN") {
				return false
			}
			field := i - 2
			if tokens[field].kind == tIdent && (upperFast(tokens[field].val) == "НЕ" || upperFast(tokens[field].val) == "NOT") {
				field--
			}
			return stringField(field)
		default:
			return false
		}
	}
	return false
}

func (tr *translator) findRegister(name string) *metadata.Register {
	nl := lowerFast(name)
	for _, r := range tr.opts.Registers {
		if lowerFast(r.Name) == nl {
			return r
		}
	}
	return nil
}

func (tr *translator) findInfoRegister(name string) *metadata.InfoRegister {
	nl := lowerFast(name)
	for _, r := range tr.opts.InfoRegs {
		if lowerFast(r.Name) == nl {
			return r
		}
	}
	return nil
}

func dimCols(dims []metadata.Field) []string {
	names := make([]string, len(dims))
	for i, d := range dims {
		names[i] = metadata.ColumnName(d)
	}
	return names
}

// dimSelCols returns SELECT list entries for dimension fields, aliasing
// reference columns (e.g. "номенклатура_id AS номенклатура") so that outer
// queries and DSL code can reference dimensions by their logical names.
func dimSelCols(dims []metadata.Field) []string {
	result := make([]string, len(dims))
	for i, d := range dims {
		col := metadata.ColumnName(d)
		name := lowerFast(d.Name)
		if col != name {
			result[i] = col + " AS " + name
		} else {
			result[i] = col
		}
	}
	return result
}

// buildAccumVT generates a SQL subquery for an accumulation register virtual table.
func (tr *translator) buildAccumVT(vtKind, regName string, args [][]tok) (subq, alias string, err error) {
	reg := tr.findRegister(regName)
	if reg == nil {
		return "", "", fmt.Errorf("accumulation register %q not found; pass Registers in CompileOpts", regName)
	}
	switch vtKind {
	case "balances":
		return tr.genBalances(reg, args)
	case "turnovers":
		return tr.genTurnovers(reg, args)
	case "balances_turnovers":
		return tr.genBalancesAndTurnovers(reg, args)
	}
	return "", "", fmt.Errorf("unknown accumulation virtual table: %s", vtKind)
}

// buildInfoVT generates a SQL subquery for an information register virtual table.
func (tr *translator) buildInfoVT(vtKind, regName string, args [][]tok) (subq, alias string, err error) {
	ir := tr.findInfoRegister(regName)
	if ir == nil {
		return "", "", fmt.Errorf("information register %q not found; pass InfoRegs in CompileOpts", regName)
	}
	switch vtKind {
	case "last_slice":
		return tr.genLastSlice(ir, args)
	case "first_slice":
		return tr.genFirstSlice(ir, args)
	}
	return "", "", fmt.Errorf("unknown information virtual table: %s", vtKind)
}

func (tr *translator) findAccountRegister(name string) *metadata.AccountRegister {
	nl := lowerFast(name)
	for _, r := range tr.opts.AccountRegs {
		if lowerFast(r.Name) == nl {
			return r
		}
	}
	return nil
}

// accountChartCond ограничивает счета _accounts планом счетов регистра. В
// _accounts лежат счета всех планов конфигурации, и коды в разных планах
// совпадают: без условия счёт «41» второго плана давал вторую строку остатков и
// оборотов с теми же суммами, а счета чужого плана попадали в выборку с нулём.
// storage.AccountBalances/AccountTurnovers фильтруют по плану так же.
//
// Аргумент добавляется в момент вызова, поэтому вызывать функцию нужно там, где
// условие встаёт в текст SQL: плейсхолдеры SQLite анонимные, и порядок
// аргументов обязан совпасть с порядком их появления.
func (tr *translator) accountChartCond(ar *metadata.AccountRegister, alias string) string {
	d := dialectOrDefault(tr.opts.Dialect)
	tr.args = append(tr.args, ar.Accounts)
	return alias + ".plan = " + d.Placeholder(len(tr.args))
}

// translateRegisterFilter переводит отбор виртуальной таблицы регистра
// накопления или сведений («Остатки(, Склад = &С)», «СрезПоследних(, ТипЦен =
// &Т)»). Отбор встаёт в WHERE подзапроса над таблицей регистра, где ссылочное
// измерение — физическая колонка «склад_id»: логическое «склад» — лишь
// псевдоним списка SELECT. SQLite видит псевдонимы в WHERE и прощал это,
// PostgreSQL — нет («column "склад" does not exist»). Имена полей регистра на
// время перевода разрешаются в колонки; изменения colMap откатываются.
func (tr *translator) translateRegisterFilter(fields []metadata.Field, tokens []tok) string {
	if tr.colMap == nil {
		tr.colMap = make(map[string]string)
	}
	saved := make(map[string]*string)
	for _, f := range fields {
		name := lowerFast(f.Name)
		col := metadata.ColumnName(f)
		if col == name {
			continue
		}
		if _, done := saved[name]; done {
			continue
		}
		if old, ok := tr.colMap[name]; ok {
			s := old
			saved[name] = &s
		} else {
			saved[name] = nil
		}
		tr.colMap[name] = col
	}
	types := make(map[string]metadata.FieldType, len(fields))
	for _, f := range fields {
		types[lowerFast(f.Name)] = f.Type
	}
	res := tr.translateTypedFilterTokens(tokens, types)
	for k, v := range saved {
		if v == nil {
			delete(tr.colMap, k)
		} else {
			tr.colMap[k] = *v
		}
	}
	return res
}

func registerFields(reg *metadata.Register) []metadata.Field {
	out := append([]metadata.Field{}, reg.Dimensions...)
	out = append(out, reg.Resources...)
	return append(out, reg.Attributes...)
}

func infoRegisterFields(ir *metadata.InfoRegister) []metadata.Field {
	out := append([]metadata.Field{}, ir.Dimensions...)
	return append(out, ir.Resources...)
}

// translateAccountFilter переводит токены фильтра виртуальной таблицы регистра
// бухгалтерии, временно регистрируя в colMap разрешение имён, специфичных для ВТ:
// «Счёт» → a.code и «СубконтоN» / «<ИмяСубконто>» → r.субконтоN. Изменения
// откатываются после перевода, чтобы не повлиять на внешний запрос.
func (tr *translator) translateAccountFilter(ar *metadata.AccountRegister, tokens []tok) string {
	if tr.colMap == nil {
		tr.colMap = make(map[string]string)
	}
	saved := make(map[string]*string)
	set := func(k, v string) {
		if old, ok := tr.colMap[k]; ok {
			s := old
			saved[k] = &s
		} else {
			saved[k] = nil
		}
		tr.colMap[k] = v
	}
	set("счёт", "a.code")
	set("счет", "a.code")
	for i := range ar.Subconto {
		col := metadata.SubcontoColumn(i + 1)
		set(lowerFast(col), "r."+col)
		set(lowerFast(ar.Subconto[i].Name), "r."+col)
	}
	// Существующий отбор по одноимённому субконто сохраняет своё значение.
	// Во внешнем ГДЕ колонка Забалансовый всегда относится к счёту.
	if _, subconto := saved["забалансовый"]; !subconto {
		set("забалансовый", "a.off_balance")
	}
	res := tr.translateFilterTokens(tokens)
	for k, v := range saved {
		if v == nil {
			delete(tr.colMap, k)
		} else {
			tr.colMap[k] = *v
		}
	}
	return res
}

// accountMomentCondition — аналог momentTimeCondition для регистра бухгалтерии:
// таблица движений присоединяется под алиасом r, а колонка регистратора —
// «регистратор» (не recorder). Строит «строго до момента» с исключением самого
// документа при перепроведении.
func (tr *translator) accountMomentCondition(mt momentTimeValue) string {
	d := dialectOrDefault(tr.opts.Dialect)
	period, docID := mt.PointInTime()
	tr.args = append(tr.args, period)
	pph := d.Placeholder(len(tr.args))
	if docID == "" {
		return "r.period <= " + pph
	}
	id, err := uuid.Parse(docID)
	if err != nil {
		return "r.period <= " + pph
	}
	tr.args = append(tr.args, period)
	pph2 := d.Placeholder(len(tr.args))
	if d.Name() == "sqlite" {
		tr.args = append(tr.args, id.String())
	} else {
		tr.args = append(tr.args, id)
	}
	docPH := d.Placeholder(len(tr.args))
	return fmt.Sprintf("(r.period < %s OR (r.period = %s AND r.регистратор != %s))",
		pph, pph2, docPH)
}

// accountSubcontoSelect returns SELECT and GROUP BY fragments that roll account
// balances/turnovers out by every declared subconto (aliased субконтоN).
func accountSubcontoSelect(ar *metadata.AccountRegister) (selCols []string, groupCols []string) {
	for i := range ar.Subconto {
		col := metadata.SubcontoColumn(i + 1)
		selCols = append(selCols, "r."+col+" AS "+col)
		groupCols = append(groupCols, "r."+col)
	}
	return selCols, groupCols
}

// buildAccountVT generates a SQL subquery for an accounting register virtual table.
func (tr *translator) buildAccountVT(vtKind, regName string, args [][]tok) (subq, alias string, err error) {
	ar := tr.findAccountRegister(regName)
	if ar == nil {
		return "", "", fmt.Errorf("accounting register %q not found; pass AccountRegs in CompileOpts", regName)
	}
	switch vtKind {
	case "balances":
		return tr.genAccountBalances(ar, args)
	case "turnovers":
		return tr.genAccountTurnovers(ar, args)
	}
	return "", "", fmt.Errorf("unknown accounting virtual table: %s", vtKind)
}

func (tr *translator) genAccountBalances(ar *metadata.AccountRegister, args [][]tok) (string, string, error) {
	table := metadata.AccountRegTableName(ar.Name)
	alias := "остатки_" + lowerFast(ar.Name)

	// План 80: быстрый путь через предрасчитанные помесячные итоги вместо SUM по
	// всей истории проводок. Включается, когда заведомо эквивалентен on-the-fly:
	// итоги применимы, нет отбора по счёту (args[1]) и нет активной строковой
	// политики. Текущие остатки — SUM по всем месяцам; Остатки(&Момент) — месяцы
	// до момента (из итогов) + хвост проводок месяца момента (из акк_).
	if ar.TotalsUsable() && !accountHasFilterArg(args) && tr.sourceRowFilter("register", ar.Name) == nil {
		if !anyArgTokens(args) {
			return tr.genAccountBalancesFromTotals(ar), alias, nil
		}
		if sql, ok, err := tr.genAccountBalancesFromTotalsAtMoment(ar, args[0]); err != nil {
			return "", "", err
		} else if ok {
			return sql, alias, nil
		}
		// момент/дата не распознаны как значение — обычный путь ниже
	}

	var resCols []string
	for _, r := range ar.Resources {
		col := lowerFast(r.Name)
		resCols = append(resCols,
			"COALESCE(SUM(CASE WHEN r.счётдт = a.code THEN r."+col+" ELSE 0 END),0) AS "+col+"_дт",
			"COALESCE(SUM(CASE WHEN r.счёткт = a.code THEN r."+col+" ELSE 0 END),0) AS "+col+"_кт",
			"COALESCE(SUM(CASE WHEN r.счётдт = r.счёткт THEN 0 WHEN r.счётдт = a.code THEN r."+col+" ELSE -r."+col+" END),0) AS "+col+"остаток",
		)
	}

	subSel, subGroup := accountSubcontoSelect(ar)

	selectList := "a.code AS счёт, a.name AS наименование"
	if len(subSel) > 0 {
		selectList += ", " + strings.Join(subSel, ", ")
	}
	if len(resCols) > 0 {
		selectList += ", " + strings.Join(resCols, ", ")
	}

	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(selectList + ", a.off_balance AS забалансовый")
	sb.WriteString(" FROM _accounts a LEFT JOIN ")
	sb.WriteString(table)
	sb.WriteString(" r ON (r.счётдт = a.code OR r.счёткт = a.code)")

	var conds []string
	if len(args) > 0 && len(args[0]) > 0 {
		// Первый аргумент — момент времени (&МВ = МоментВремени документа) или дата.
		if mt := tr.firstArgMoment(args[0]); mt != nil {
			conds = append(conds, tr.accountMomentCondition(mt))
		} else if s := tr.translateFilterTokens(args[0]); s != "" && s != "NULL" {
			conds = append(conds, "r.period <= "+s)
		}
	}
	if len(conds) > 0 {
		sb.WriteString(" AND ")
		sb.WriteString(strings.Join(conds, " AND "))
	}
	if s, err := tr.rowFilterCondition("register", ar.Name, storage.AccountRegisterPredicateEntity(ar), "r"); err != nil {
		return "", "", fmt.Errorf("row filter %s: %w", ar.Name, err)
	} else if s != "" {
		sb.WriteString(" AND ")
		sb.WriteString(s)
	}
	sb.WriteString(" WHERE ")
	sb.WriteString(tr.accountChartCond(ar, "a"))
	if len(args) > 1 && len(args[1]) > 0 {
		if s := tr.translateAccountFilter(ar, args[1]); s != "" {
			sb.WriteString(" AND (")
			sb.WriteString(s)
			sb.WriteString(")")
		}
	}
	sb.WriteString(" GROUP BY a.code, a.name, a.off_balance")
	if len(subGroup) > 0 {
		sb.WriteString(", " + strings.Join(subGroup, ", "))
	}

	return sb.String(), alias, nil
}

// accountHasFilterArg сообщает, передан ли виртуальной таблице бухрегистра отбор
// по счёту (args[1]). При отборе быстрый путь итогов не используется.
func accountHasFilterArg(args [][]tok) bool {
	return len(args) >= 2 && len(args[1]) > 0
}

// genAccountBalancesFromTotals — текущие остатки бухрегистра из предрасчитанных
// итогов (план 80): сальдо счёта = Σ(Дт − Кт) по всем месяцам. LEFT JOIN на
// _accounts и набор колонок совпадают с genAccountBalances, чтобы внешний запрос
// не различал источник (счета без проводок дают строку с нулевым сальдо).
func (tr *translator) genAccountBalancesFromTotals(ar *metadata.AccountRegister) string {
	totals := metadata.AccountRegTotalsTableName(ar.Name)
	var resCols []string
	for _, r := range ar.Resources {
		col := metadata.LogicalColumnName(r)
		dc, cc := col+"_дт", col+"_кт"
		resCols = append(resCols,
			"COALESCE(SUM(t."+dc+"),0) AS "+dc,
			"COALESCE(SUM(t."+cc+"),0) AS "+cc,
			"COALESCE(SUM(t."+dc+" - t."+cc+"),0) AS "+col+"остаток",
		)
	}
	selectList := "a.code AS счёт, a.name AS наименование"
	var subGroup []string
	for i := range ar.Subconto {
		col := metadata.SubcontoColumn(i + 1)
		selectList += ", t." + col + " AS " + col
		subGroup = append(subGroup, "t."+col)
	}
	if len(resCols) > 0 {
		selectList += ", " + strings.Join(resCols, ", ")
	}
	sql := "SELECT " + selectList + ", a.off_balance AS забалансовый FROM _accounts a LEFT JOIN " + totals +
		" t ON t.счёт = a.code WHERE " + tr.accountChartCond(ar, "a") + " GROUP BY a.code, a.name, a.off_balance"
	if len(subGroup) > 0 {
		sql += ", " + strings.Join(subGroup, ", ")
	}
	return sql
}

// genAccountBalancesFromTotalsAtMoment — остатки бухрегистра НА МОМЕНТ из итогов:
// обороты Дт/Кт месяцев СТРОГО ДО месяца момента (из итоги_акк_*) + хвост проводок
// внутри месяца момента до самого момента (из акк_*), развёрнутый на дебет/кредит.
// Границу месяца вычисляем в Go, поэтому в SQL нет диалектных функций дат. Колонки
// (счёт, наименование, субконто…, <res>_дт/_кт/остаток) и LEFT JOIN на _accounts
// совпадают с genAccountBalances. ok=false — момент/дата не распознаны как значение
// (вызывающий падает на обычный расчёт).
//
// SQLite-плейсхолдеры анонимные ('?'), поэтому аргументы добавляются в tr.args
// СТРОГО в порядке появления плейсхолдеров в тексте: prior (ключ месяца), затем
// каждая tail-половина (начало месяца + условие момента со своими аргументами).
func (tr *translator) genAccountBalancesFromTotalsAtMoment(ar *metadata.AccountRegister, arg0 []tok) (string, bool, error) {
	d := dialectOrDefault(tr.opts.Dialect)

	var period time.Time
	var buildCond func() string
	if mt := tr.firstArgMoment(arg0); mt != nil {
		period, _ = mt.PointInTime()
		buildCond = func() string { return tr.accountMomentCondition(mt) }
	} else if dt, ok := tr.firstArgDate(arg0); ok {
		period = dt
		buildCond = func() string {
			tr.args = append(tr.args, dt)
			return "r.period <= " + d.Placeholder(len(tr.args))
		}
	} else {
		return "", false, nil
	}
	period = period.UTC()
	var subCols []string
	for i := range ar.Subconto {
		subCols = append(subCols, metadata.SubcontoColumn(i+1))
	}

	// prior: обороты Дт/Кт месяцев строго до месяца момента из итогов.
	tr.args = append(tr.args, period.Format("2006-01"))
	mkPH := d.Placeholder(len(tr.args))
	priorSel := append([]string{"счёт"}, subCols...)
	for _, res := range ar.Resources {
		col := metadata.LogicalColumnName(res)
		priorSel = append(priorSel, col+"_дт", col+"_кт")
	}
	prior := "SELECT " + strings.Join(priorSel, ", ") + " FROM " + metadata.AccountRegTotalsTableName(ar.Name) +
		" WHERE " + metadata.RegisterTotalsMonthCol + " < " + mkPH

	// tail-половина: проводки [начало месяца момента; момент], развёрнутые на счёт.
	tailHalf := func(acctCol string, debit bool) string {
		tr.args = append(tr.args, monthStartOf(period))
		msPH := d.Placeholder(len(tr.args))
		cond := buildCond()
		sel := []string{"r." + acctCol + " AS счёт"}
		for _, c := range subCols {
			sel = append(sel, "r."+c+" AS "+c)
		}
		for _, res := range ar.Resources {
			col := metadata.LogicalColumnName(res)
			if debit {
				sel = append(sel, "r."+col+" AS "+col+"_дт", "0 AS "+col+"_кт")
			} else {
				sel = append(sel, "0 AS "+col+"_дт", "r."+col+" AS "+col+"_кт")
			}
		}
		return "SELECT " + strings.Join(sel, ", ") + " FROM " + metadata.AccountRegTableName(ar.Name) +
			" r WHERE r.period >= " + msPH + " AND " + cond
	}
	tailDt := tailHalf("счётдт", true)
	tailKt := tailHalf("счёткт", false)
	inner := prior + " UNION ALL " + tailDt + " UNION ALL " + tailKt

	// Внешний агрегат: LEFT JOIN _accounts (все счета) + сальдо = Σ(Дт − Кт).
	outer := "a.code AS счёт, a.name AS наименование"
	var groupSub []string
	for _, c := range subCols {
		outer += ", u." + c + " AS " + c
		groupSub = append(groupSub, "u."+c)
	}
	for _, res := range ar.Resources {
		col := metadata.LogicalColumnName(res)
		dc, cc := col+"_дт", col+"_кт"
		outer += ", COALESCE(SUM(u." + dc + "),0) AS " + dc +
			", COALESCE(SUM(u." + cc + "),0) AS " + cc +
			", COALESCE(SUM(u." + dc + " - u." + cc + "),0) AS " + col + "остаток"
	}
	// Аргументы inner уже добавлены выше: условие на план стоит в тексте после него.
	sql := "SELECT " + outer + ", a.off_balance AS забалансовый FROM _accounts a LEFT JOIN (" + inner + ") u ON u.счёт = a.code WHERE " +
		tr.accountChartCond(ar, "a") + " GROUP BY a.code, a.name, a.off_balance"
	if len(groupSub) > 0 {
		sql += ", " + strings.Join(groupSub, ", ")
	}
	return sql, true, nil
}

// accountTurnoversHasFilterArg — передан ли оборотам отбор по счёту (args[2]).
func accountTurnoversHasFilterArg(args [][]tok) bool {
	return len(args) >= 3 && len(args[2]) > 0
}

// turnoverTotalsSel — колонки итогов для оборотов: счёт, субконто…, <res>_дт/_кт.
func turnoverTotalsSel(ar *metadata.AccountRegister, subCols []string) []string {
	sel := append([]string{"счёт"}, subCols...)
	for _, res := range ar.Resources {
		col := metadata.LogicalColumnName(res)
		sel = append(sel, col+"_дт", col+"_кт")
	}
	return sel
}

// genAccountTurnoversFromTotals — обороты бухрегистра из помесячных итогов (план 80).
// Полный период (без границ) — сумма всех итогов. Диапазон [from, to] дат: полные
// месяцы строго между месяцами from и to берутся из итогов, частичные месяцы на
// концах — из проводок акк_ (развёрнутых на Дт/Кт). Один месяц — целиком из проводок.
// Момент/одна граница/не-дата → ok=false (обычный расчёт). Аргументы добавляются в
// порядке плейсхолдеров (анонимные '?' SQLite).
func (tr *translator) genAccountTurnoversFromTotals(ar *metadata.AccountRegister, args [][]tok) (string, bool, error) {
	d := dialectOrDefault(tr.opts.Dialect)
	var subCols []string
	for i := range ar.Subconto {
		subCols = append(subCols, metadata.SubcontoColumn(i+1))
	}
	totals := metadata.AccountRegTotalsTableName(ar.Name)

	hasFrom := len(args) > 0 && len(args[0]) > 0
	hasTo := len(args) > 1 && len(args[1]) > 0

	// Полный период: сумма всех помесячных итогов по счёту.
	if !hasFrom && !hasTo {
		inner := "SELECT " + strings.Join(turnoverTotalsSel(ar, subCols), ", ") + " FROM " + totals
		return tr.accountTurnoversOuter(ar, subCols, inner), true, nil
	}
	if !hasFrom || !hasTo {
		return "", false, nil // односторонний диапазон — на лету
	}
	fromT, ok1 := tr.firstArgDate(args[0])
	toT, ok2 := tr.firstArgDate(args[1])
	if !ok1 || !ok2 {
		return "", false, nil // моменты/не-даты — на лету
	}
	fromT, toT = fromT.UTC(), toT.UTC()

	// tail-половина: проводки периода [lo, hi)/[lo, hi], развёрнутые на счёт.
	tailHalf := func(acctCol string, debit bool, lo, hi time.Time, hiIncl bool) string {
		tr.args = append(tr.args, lo)
		loPH := d.Placeholder(len(tr.args))
		tr.args = append(tr.args, hi)
		hiPH := d.Placeholder(len(tr.args))
		hiOp := " < "
		if hiIncl {
			hiOp = " <= "
		}
		sel := []string{"r." + acctCol + " AS счёт"}
		for _, c := range subCols {
			sel = append(sel, "r."+c+" AS "+c)
		}
		for _, res := range ar.Resources {
			col := metadata.LogicalColumnName(res)
			if debit {
				sel = append(sel, "r."+col+" AS "+col+"_дт", "0 AS "+col+"_кт")
			} else {
				sel = append(sel, "0 AS "+col+"_дт", "r."+col+" AS "+col+"_кт")
			}
		}
		return "SELECT " + strings.Join(sel, ", ") + " FROM " + metadata.AccountRegTableName(ar.Name) +
			" r WHERE r.period >= " + loPH + " AND r.period" + hiOp + hiPH
	}

	var halves []string
	if fromT.Format("2006-01") == toT.Format("2006-01") {
		// один месяц — весь диапазон из проводок.
		halves = append(halves,
			tailHalf("счётдт", true, fromT, toT, true),
			tailHalf("счёткт", false, fromT, toT, true))
	} else {
		// полные месяцы строго между from и to — из итогов.
		tr.args = append(tr.args, fromT.Format("2006-01"))
		mkFromPH := d.Placeholder(len(tr.args))
		tr.args = append(tr.args, toT.Format("2006-01"))
		mkToPH := d.Placeholder(len(tr.args))
		prior := "SELECT " + strings.Join(turnoverTotalsSel(ar, subCols), ", ") + " FROM " + totals +
			" WHERE " + metadata.RegisterTotalsMonthCol + " > " + mkFromPH +
			" AND " + metadata.RegisterTotalsMonthCol + " < " + mkToPH
		fromNext := monthStartOf(fromT).AddDate(0, 1, 0)
		toStart := monthStartOf(toT)
		halves = append(halves, prior,
			tailHalf("счётдт", true, fromT, fromNext, false),
			tailHalf("счёткт", false, fromT, fromNext, false),
			tailHalf("счётдт", true, toStart, toT, true),
			tailHalf("счёткт", false, toStart, toT, true))
	}
	return tr.accountTurnoversOuter(ar, subCols, strings.Join(halves, " UNION ALL ")), true, nil
}

// accountTurnoversOuter агрегирует внутренний источник (итоги/разворот) в обороты
// Дт/Кт по счёту, присоединяя наименование из _accounts. Только счета с движениями
// (их и содержит источник) — как HAVING в genAccountTurnovers.
func (tr *translator) accountTurnoversOuter(ar *metadata.AccountRegister, subCols []string, inner string) string {
	out := "u.счёт AS счёт, a.name AS наименование"
	var groupSub []string
	for _, c := range subCols {
		out += ", u." + c + " AS " + c
		groupSub = append(groupSub, "u."+c)
	}
	for _, res := range ar.Resources {
		col := metadata.LogicalColumnName(res)
		out += ", COALESCE(SUM(u." + col + "_дт),0) AS " + col + "_дт" +
			", COALESCE(SUM(u." + col + "_кт),0) AS " + col + "_кт"
	}
	// Аргументы inner добавлены до вызова: условие на план стоит в тексте после него.
	sql := "SELECT " + out + ", a.off_balance AS забалансовый FROM (" + inner + ") u JOIN _accounts a ON a.code = u.счёт AND " +
		tr.accountChartCond(ar, "a") + " GROUP BY u.счёт, a.name, a.off_balance"
	if len(groupSub) > 0 {
		sql += ", " + strings.Join(groupSub, ", ")
	}
	return sql
}

func (tr *translator) genAccountTurnovers(ar *metadata.AccountRegister, args [][]tok) (string, string, error) {
	table := metadata.AccountRegTableName(ar.Name)
	alias := "обороты_" + lowerFast(ar.Name)

	// План 80: быстрый путь оборотов через помесячные итоги. Применим без отбора по
	// счёту (args[2]) и без строковой политики. Полный период или обе границы-даты —
	// из итогов (+ хвосты частичных месяцев); момент/односторонний диапазон — на лету.
	if ar.TotalsUsable() && !accountTurnoversHasFilterArg(args) && tr.sourceRowFilter("register", ar.Name) == nil {
		if sql, ok, err := tr.genAccountTurnoversFromTotals(ar, args); err != nil {
			return "", "", err
		} else if ok {
			return sql, alias, nil
		}
	}

	var resCols []string
	for _, r := range ar.Resources {
		col := lowerFast(r.Name)
		resCols = append(resCols,
			"COALESCE(SUM(CASE WHEN r.счётдт = a.code THEN r."+col+" ELSE 0 END),0) AS "+col+"_дт",
			"COALESCE(SUM(CASE WHEN r.счёткт = a.code THEN r."+col+" ELSE 0 END),0) AS "+col+"_кт",
		)
	}

	subSel, subGroup := accountSubcontoSelect(ar)

	selectList := "a.code AS счёт, a.name AS наименование"
	if len(subSel) > 0 {
		selectList += ", " + strings.Join(subSel, ", ")
	}
	if len(resCols) > 0 {
		selectList += ", " + strings.Join(resCols, ", ")
	}

	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(selectList + ", a.off_balance AS забалансовый")
	sb.WriteString(" FROM _accounts a LEFT JOIN ")
	sb.WriteString(table)
	sb.WriteString(" r ON (r.счётдт = a.code OR r.счёткт = a.code)")

	var conds []string
	if len(args) > 0 && len(args[0]) > 0 {
		if s := tr.translateFilterTokens(args[0]); s != "" && s != "NULL" {
			conds = append(conds, "r.period >= "+s)
		}
	}
	if len(args) > 1 && len(args[1]) > 0 {
		if s := tr.translateFilterTokens(args[1]); s != "" && s != "NULL" {
			conds = append(conds, "r.period <= "+s)
		}
	}
	if len(conds) > 0 {
		sb.WriteString(" AND ")
		sb.WriteString(strings.Join(conds, " AND "))
	}
	if s, err := tr.rowFilterCondition("register", ar.Name, storage.AccountRegisterPredicateEntity(ar), "r"); err != nil {
		return "", "", fmt.Errorf("row filter %s: %w", ar.Name, err)
	} else if s != "" {
		sb.WriteString(" AND ")
		sb.WriteString(s)
	}
	sb.WriteString(" WHERE ")
	sb.WriteString(tr.accountChartCond(ar, "a"))
	if len(args) > 2 && len(args[2]) > 0 {
		if s := tr.translateAccountFilter(ar, args[2]); s != "" {
			sb.WriteString(" AND (")
			sb.WriteString(s)
			sb.WriteString(")")
		}
	}
	sb.WriteString(" GROUP BY a.code, a.name, a.off_balance")
	if len(subGroup) > 0 {
		sb.WriteString(", " + strings.Join(subGroup, ", "))
	}
	sb.WriteString(" HAVING SUM(CASE WHEN r.id IS NOT NULL THEN 1 ELSE 0 END) > 0")

	return sb.String(), alias, nil
}

func (tr *translator) genBalances(reg *metadata.Register, args [][]tok) (string, string, error) {
	tableName := metadata.RegisterTableName(reg.Name)
	alias := virtualAlias("balances", reg.Name)

	// План 80: быстрый путь через предрасчитанные помесячные итоги вместо SUM по
	// всей истории. Включается только когда заведомо эквивалентен on-the-fly:
	// итоги применимы (включены, регистр балансовый и без атрибутов), нет отбора
	// в аргументах (args[1]) и нет активной строковой политики (её применяет
	// обычный путь). Текущие остатки — SUM по всем месяцам; Остатки(&Момент) —
	// месяцы до момента + хвост движений месяца момента.
	if reg.TotalsUsable() && !hasFilterArg(args) && tr.sourceRowFilter("register", reg.Name) == nil {
		if !anyArgTokens(args) {
			return tr.genBalancesFromTotals(reg), alias, nil
		}
		if sql, ok, err := tr.genBalancesFromTotalsAtMoment(reg, args[0]); err != nil {
			return "", "", err
		} else if ok {
			return sql, alias, nil
		}
		// момент/дата не распознаны как значение — обычный путь ниже
	}

	dims := dimCols(reg.Dimensions)       // actual col names for GROUP BY / WHERE
	selDims := dimSelCols(reg.Dimensions) // aliased names for SELECT

	var cols []string
	cols = append(cols, selDims...)
	for _, r := range reg.Resources {
		col := lowerFast(r.Name)
		cols = append(cols,
			"SUM(CASE WHEN вид_движения = 'Приход' THEN "+col+" ELSE -"+col+" END) AS "+col+"остаток")
	}
	// атрибуты — не часть ключа измерения, но должны быть
	// доступны в outer SELECT/WHERE. Агрегат — attributeAggCols: MIN, а для
	// ссылок и булевых на PostgreSQL — их собственные формы (см. там).
	cols = append(cols, attributeAggCols(reg.Attributes, tr.opts.Dialect)...)

	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(cols, ", "))
	sb.WriteString(" FROM ")
	sb.WriteString(tableName)

	var conds []string
	if len(args) > 0 && len(args[0]) > 0 {
		// момент времени документа — особое условие.
		if mt := tr.firstArgMoment(args[0]); mt != nil {
			conds = append(conds, tr.momentTimeCondition(mt))
		} else if s := tr.translateFilterTokens(args[0]); s != "" && s != "NULL" {
			conds = append(conds, "period <= "+s)
		}
	}
	if len(args) > 1 && len(args[1]) > 0 {
		if s := tr.translateRegisterFilter(registerFields(reg), args[1]); s != "" {
			conds = append(conds, s)
		}
	}
	if s, err := tr.rowFilterCondition("register", reg.Name, storage.RegisterPredicateEntity(reg), ""); err != nil {
		return "", "", fmt.Errorf("row filter %s: %w", reg.Name, err)
	} else if s != "" {
		conds = append(conds, s)
	}
	if len(conds) > 0 {
		sb.WriteString(" WHERE ")
		sb.WriteString(strings.Join(conds, " AND "))
	}
	if len(dims) > 0 {
		sb.WriteString(" GROUP BY ")
		sb.WriteString(strings.Join(dims, ", "))
	}

	return sb.String(), alias, nil
}

// anyArgTokens сообщает, есть ли у виртуальной таблицы непустые аргументы
// (момент времени или условие отбора). Пусто → «текущие остатки».
func anyArgTokens(args [][]tok) bool {
	for _, a := range args {
		if len(a) > 0 {
			return true
		}
	}
	return false
}

// hasFilterArg сообщает, передан ли виртуальной таблице отбор (args[1]).
// При отборе быстрый путь итогов не используется — работает обычный расчёт.
func hasFilterArg(args [][]tok) bool {
	return len(args) >= 2 && len(args[1]) > 0
}

func monthStartOf(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// genBalancesFromTotals — текущие остатки из помесячных итогов: SUM оборотов по
// всем месяцам. Колонки совпадают с обычным genBalances (измерения +
// <ресурс>остаток), чтобы внешний запрос не различал источник.
func (tr *translator) genBalancesFromTotals(reg *metadata.Register) string {
	cols := append([]string{}, dimSelCols(reg.Dimensions)...)
	for _, r := range reg.Resources {
		col := lowerFast(r.Name)
		cols = append(cols, "SUM("+col+") AS "+col+"остаток")
	}
	sql := "SELECT " + strings.Join(cols, ", ") + " FROM " + metadata.RegisterTotalsTableName(reg.Name)
	if len(reg.Dimensions) > 0 {
		sql += " GROUP BY " + strings.Join(dimCols(reg.Dimensions), ", ")
	}
	return sql
}

// firstArgDate распознаёт первый аргумент VT как &Param со значением time.Time
// (простая дата, не момент времени). Нужен для быстрого пути Остатки(&Дата).
func (tr *translator) firstArgDate(args []tok) (time.Time, bool) {
	if len(args) != 1 || args[0].kind != tParam {
		return time.Time{}, false
	}
	if t, ok := tr.paramValues[args[0].val].(time.Time); ok {
		return t, true
	}
	return time.Time{}, false
}

// genBalancesFromTotalsAtMoment строит остатки на момент времени из итогов:
// обороты месяцев СТРОГО ДО месяца момента (из итоги_*) + знаковый хвост
// движений внутри месяца момента до самого момента (из рег_*). Границу месяца
// (месяц-ключ и его начало) вычисляем в Go из значения момента/даты, поэтому в
// SQL нет диалектных функций дат. ok=false — момент/дата не распознаны как
// значение (вызывающий падает на обычный путь).
func (tr *translator) genBalancesFromTotalsAtMoment(reg *metadata.Register, arg0 []tok) (string, bool, error) {
	d := dialectOrDefault(tr.opts.Dialect)

	emit := func(period time.Time, condSQL func() string) string {
		period = period.UTC()
		// Порядок добавления аргументов = порядку плейсхолдеров в SQL:
		// сначала месяц-ключ (prior), затем начало месяца (tail), затем условие
		// момента (его аргументы добавляет condSQL).
		tr.args = append(tr.args, period.Format("2006-01"))
		mkPH := d.Placeholder(len(tr.args))
		tr.args = append(tr.args, monthStartOf(period))
		msPH := d.Placeholder(len(tr.args))
		cond := condSQL()
		return tr.buildTotalsMomentSQL(reg, mkPH, msPH, cond)
	}

	if mt := tr.firstArgMoment(arg0); mt != nil {
		period, _ := mt.PointInTime()
		return emit(period, func() string { return tr.momentTimeCondition(mt) }), true, nil
	}
	if dt, ok := tr.firstArgDate(arg0); ok {
		return emit(dt, func() string {
			tr.args = append(tr.args, dt)
			return "period <= " + d.Placeholder(len(tr.args))
		}), true, nil
	}
	return "", false, nil
}

// buildTotalsMomentSQL собирает подзапрос «prior UNION ALL tail» и внешнюю
// агрегацию. Внутренние ресурсы приводятся к алиасам r0, r1… (знаковый оборот),
// внешний SELECT суммирует их в <ресурс>остаток — колонки как у genBalances.
func (tr *translator) buildTotalsMomentSQL(reg *metadata.Register, mkPH, msPH, condSQL string) string {
	totals := metadata.RegisterTotalsTableName(reg.Name)
	src := metadata.RegisterTableName(reg.Name)
	dims := dimCols(reg.Dimensions)

	priorCols := append([]string{}, dims...)
	tailCols := append([]string{}, dims...)
	for i, r := range reg.Resources {
		rescol := lowerFast(r.Name)
		ri := fmt.Sprintf("r%d", i)
		priorCols = append(priorCols, rescol+" AS "+ri)
		tailCols = append(tailCols, "CASE WHEN вид_движения = 'Приход' THEN "+rescol+" ELSE -"+rescol+" END AS "+ri)
	}
	prior := "SELECT " + strings.Join(priorCols, ", ") + " FROM " + totals +
		" WHERE " + metadata.RegisterTotalsMonthCol + " < " + mkPH
	tail := "SELECT " + strings.Join(tailCols, ", ") + " FROM " + src +
		" WHERE period >= " + msPH + " AND " + condSQL
	inner := prior + " UNION ALL " + tail

	outerCols := append([]string{}, dimSelCols(reg.Dimensions)...)
	for i, r := range reg.Resources {
		rescol := lowerFast(r.Name)
		outerCols = append(outerCols, "SUM(r"+fmt.Sprint(i)+") AS "+rescol+"остаток")
	}
	sql := "SELECT " + strings.Join(outerCols, ", ") + " FROM (" + inner + ") AS итоги_мт"
	if len(dims) > 0 {
		sql += " GROUP BY " + strings.Join(dims, ", ")
	}
	return sql
}

// genBalancesAndTurnoversFromTotals строит ОстаткиИОбороты(&start, &end) из
// итогов. Начальный остаток (period < start) = обороты месяцев до месяца start
// (из итоги_*) + знаковый хвост движений месяца start до start (из рег_*).
// Приход/расход = движения в [start, end] по виду. Конечный = начальный +
// приход − расход. Колонки совпадают с обычным genBalancesAndTurnovers.
func (tr *translator) genBalancesAndTurnoversFromTotals(reg *metadata.Register, start, end time.Time) string {
	d := dialectOrDefault(tr.opts.Dialect)
	totals := metadata.RegisterTotalsTableName(reg.Name)
	src := metadata.RegisterTableName(reg.Name)
	dims := dimCols(reg.Dimensions)

	// Аргументы в порядке появления плейсхолдеров в SQL.
	// Ключи итогов и границы месяцев хранятся в UTC. Без нормализации момент
	// около начала месяца с ненулевым offset мог выбрать соседний месяц итогов.
	tr.args = append(tr.args, start.UTC().Format("2006-01"))
	mkPH := d.Placeholder(len(tr.args))
	tr.args = append(tr.args, monthStartOf(start))
	msPH := d.Placeholder(len(tr.args))
	tr.args = append(tr.args, start)
	s1PH := d.Placeholder(len(tr.args))
	tr.args = append(tr.args, start)
	s2PH := d.Placeholder(len(tr.args))
	tr.args = append(tr.args, end)
	ePH := d.Placeholder(len(tr.args))

	// Внутренние алиасы на ресурс i: n=начальный вклад, p=приход, r=расход.
	priorCols := append([]string{}, dims...)
	ntailCols := append([]string{}, dims...)
	turnCols := append([]string{}, dims...)
	for i, res := range reg.Resources {
		c := lowerFast(res.Name)
		n, p, r := fmt.Sprintf("n%d", i), fmt.Sprintf("p%d", i), fmt.Sprintf("r%d", i)
		priorCols = append(priorCols, c+" AS "+n, "0 AS "+p, "0 AS "+r)
		ntailCols = append(ntailCols,
			"CASE WHEN вид_движения = 'Приход' THEN "+c+" ELSE -"+c+" END AS "+n, "0 AS "+p, "0 AS "+r)
		turnCols = append(turnCols, "0 AS "+n,
			"CASE WHEN вид_движения = 'Приход' THEN "+c+" ELSE 0 END AS "+p,
			"CASE WHEN вид_движения = 'Расход' THEN "+c+" ELSE 0 END AS "+r)
	}
	prior := "SELECT " + strings.Join(priorCols, ", ") + " FROM " + totals +
		" WHERE " + metadata.RegisterTotalsMonthCol + " < " + mkPH
	ntail := "SELECT " + strings.Join(ntailCols, ", ") + " FROM " + src +
		" WHERE period >= " + msPH + " AND period < " + s1PH
	turn := "SELECT " + strings.Join(turnCols, ", ") + " FROM " + src +
		" WHERE period >= " + s2PH + " AND period <= " + ePH
	inner := prior + " UNION ALL " + ntail + " UNION ALL " + turn

	outer := append([]string{}, dimSelCols(reg.Dimensions)...)
	for i, res := range reg.Resources {
		c := lowerFast(res.Name)
		n, p, r := fmt.Sprintf("n%d", i), fmt.Sprintf("p%d", i), fmt.Sprintf("r%d", i)
		outer = append(outer,
			"SUM("+n+") AS "+c+"начальный",
			"SUM("+p+") AS "+c+"приход",
			"SUM("+r+") AS "+c+"расход",
			"SUM("+n+") + SUM("+p+") - SUM("+r+") AS "+c+"конечный")
	}
	sql := "SELECT " + strings.Join(outer, ", ") + " FROM (" + inner + ") AS оио_" + lowerFast(reg.Name)
	if len(dims) > 0 {
		sql += " GROUP BY " + strings.Join(dims, ", ")
	}
	return sql
}

func (tr *translator) genTurnovers(reg *metadata.Register, args [][]tok) (string, string, error) {
	tableName := metadata.RegisterTableName(reg.Name)
	alias := virtualAlias("turnovers", reg.Name)
	d := dialectOrDefault(tr.opts.Dialect)
	dims := dimCols(reg.Dimensions)
	selDims := dimSelCols(reg.Dimensions)

	// Detect periodicity in args[2]: if it is a single keyword like Месяц/День/…,
	// treat it as periodicity and shift the filter to args[3] (if present).
	var periodLevel string
	filterArgIdx := 2
	if len(args) > 2 && len(args[2]) > 0 {
		if pl, ok := detectPeriodicity(args[2]); ok {
			periodLevel = pl
			filterArgIdx = -1
		}
	}

	var cols []string
	// Period column (truncated) — first, before dimensions, matching 1C convention.
	// Alias is the physical "period" column name (Latin), so that the outer query's
	// Период → systemColAlias → "period" reference resolves on both engines.
	if periodLevel != "" {
		cols = append(cols, periodTruncSQL(periodLevel, d)+" AS period")
	}
	cols = append(cols, selDims...)
	for _, r := range reg.Resources {
		col := lowerFast(r.Name)
		cols = append(cols,
			"SUM(CASE WHEN вид_движения = 'Приход' THEN "+col+" ELSE 0 END) AS "+col+"приход",
			"SUM(CASE WHEN вид_движения = 'Расход' THEN "+col+" ELSE 0 END) AS "+col+"расход",
			"SUM(CASE WHEN вид_движения = 'Приход' THEN "+col+" ELSE -"+col+" END) AS "+col+"оборот",
		)
	}
	cols = append(cols, attributeAggCols(reg.Attributes, tr.opts.Dialect)...)

	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(cols, ", "))
	sb.WriteString(" FROM ")
	sb.WriteString(tableName)

	var conds []string
	if len(args) > 0 && len(args[0]) > 0 {
		if s := tr.translateFilterTokens(args[0]); s != "" && s != "NULL" {
			conds = append(conds, "period >= "+s)
		}
	}
	if len(args) > 1 && len(args[1]) > 0 {
		if s := tr.translateFilterTokens(args[1]); s != "" && s != "NULL" {
			conds = append(conds, "period <= "+s)
		}
	}
	// Filter: from args[filterArgIdx] when periodicity is absent, or from args[3]
	// when periodicity was detected in args[2].
	filterTokens := filterArg(filterArgIdx, periodLevel, args)
	if len(filterTokens) > 0 {
		if s := tr.translateRegisterFilter(registerFields(reg), filterTokens); s != "" {
			conds = append(conds, s)
		}
	}
	if s, err := tr.rowFilterCondition("register", reg.Name, storage.RegisterPredicateEntity(reg), ""); err != nil {
		return "", "", fmt.Errorf("row filter %s: %w", reg.Name, err)
	} else if s != "" {
		conds = append(conds, s)
	}
	if len(conds) > 0 {
		sb.WriteString(" WHERE ")
		sb.WriteString(strings.Join(conds, " AND "))
	}
	if len(dims) > 0 || periodLevel != "" {
		var groupBy []string
		if periodLevel != "" {
			groupBy = append(groupBy, periodTruncSQL(periodLevel, d))
		}
		groupBy = append(groupBy, dims...)
		sb.WriteString(" GROUP BY ")
		sb.WriteString(strings.Join(groupBy, ", "))
	}

	return sb.String(), alias, nil
}

// filterArg returns the filter tokens from args, accounting for periodicity shift.
// When periodicity was detected in args[2], the filter lives in args[3].
func filterArg(idx int, periodLevel string, args [][]tok) []tok {
	if periodLevel != "" {
		// periodicity consumed args[2]; filter is in args[3] if present
		if len(args) > 3 && len(args[3]) > 0 {
			return args[3]
		}
		return nil
	}
	if idx >= 0 && len(args) > idx && len(args[idx]) > 0 {
		return args[idx]
	}
	return nil
}

// filterPresent сообщает, задан ли аргумент-условие (граница/отбор) непусто и
// не «пусто» (одиночный &Param с nil/пустым списком). Проверяет структурно, БЕЗ
// трансляции — чтобы не добавить аргумент раньше времени (иначе плейсхолдеры и
// аргументы разъедутся при повторной трансляции границ).
func (tr *translator) filterPresent(tokens []tok) bool {
	if len(tokens) == 0 {
		return false
	}
	if len(tokens) == 1 && tokens[0].kind == tParam {
		v := tr.paramValues[tokens[0].val]
		if v == nil {
			return false
		}
		if arr, ok := v.([]any); ok && len(arr) == 0 {
			return false
		}
	}
	return true
}

func (tr *translator) genBalancesAndTurnovers(reg *metadata.Register, args [][]tok) (string, string, error) {
	tableName := metadata.RegisterTableName(reg.Name)
	alias := virtualAlias("balances_turnovers", reg.Name)
	dims := dimCols(reg.Dimensions)
	selDims := dimSelCols(reg.Dimensions)

	// План 80, этап 3: быстрый путь ОстаткиИОбороты(&Начало, &Конец). Начальный
	// остаток (вся история до начала — самая дорогая часть) берётся из итогов,
	// приход/расход — сканом движений, ограниченным периодом [начало, конец];
	// конечный = начальный + приход − расход (выводится). Только когда обе
	// границы — даты-значения, нет отбора (args[2]) и активной строковой политики;
	// иначе обычный расчёт ниже.
	if reg.TotalsUsable() && tr.sourceRowFilter("register", reg.Name) == nil &&
		(len(args) <= 2 || len(args[2]) == 0) && len(args) >= 2 {
		if start, ok1 := tr.firstArgDate(args[0]); ok1 {
			if end, ok2 := tr.firstArgDate(args[1]); ok2 {
				// Обратный диапазон оставляем обычному пути: его историческая
				// семантика ограничения строк period <= end отличается от UNION.
				if !start.After(end) {
					return tr.genBalancesAndTurnoversFromTotals(reg, start, end), alias, nil
				}
			}
		}
	}

	// Границы начало/конец транслируются заново на КАЖДОЕ вхождение (start()/
	// end()/periodCond()), а не один раз. На SQLite плейсхолдер '?' анонимный и
	// позиционный: один startSQL/endSQL, вставленный в SQL многократно, давал бы
	// больше '?', чем привязанных аргументов, — запрос падал с «missing
	// argument». Повторная трансляция добавляет аргумент под каждый плейсхолдер;
	// порядок добавления совпадает с порядком плейсхолдеров в собираемом SQL
	// (столбцы SELECT слева направо, затем WHERE). На PostgreSQL это лишь
	// дублирует значение под разными $N — результат тот же.
	hasStart := len(args) > 0 && tr.filterPresent(args[0])
	hasEnd := len(args) > 1 && tr.filterPresent(args[1])
	hasFilter := len(args) > 2 && tr.filterPresent(args[2])
	start := func() string { return tr.translateFilterTokens(args[0]) }
	end := func() string { return tr.translateFilterTokens(args[1]) }
	periodCond := func() string {
		switch {
		case hasStart && hasEnd:
			return " AND period >= " + start() + " AND period <= " + end()
		case hasStart:
			return " AND period >= " + start()
		case hasEnd:
			return " AND period <= " + end()
		}
		return ""
	}

	var cols []string
	cols = append(cols, selDims...)
	for _, r := range reg.Resources {
		col := lowerFast(r.Name)
		if hasStart {
			cols = append(cols,
				"SUM(CASE WHEN вид_движения = 'Приход' AND period < "+start()+
					" THEN "+col+" WHEN вид_движения = 'Расход' AND period < "+start()+
					" THEN -"+col+" ELSE 0 END) AS "+col+"начальный")
		}
		// periodCond() вызывается отдельно для прихода и расхода — каждый со
		// своими плейсхолдерами (нельзя переиспользовать одну строку на SQLite).
		cols = append(cols,
			"SUM(CASE WHEN вид_движения = 'Приход'"+periodCond()+" THEN "+col+" ELSE 0 END) AS "+col+"приход",
			"SUM(CASE WHEN вид_движения = 'Расход'"+periodCond()+" THEN "+col+" ELSE 0 END) AS "+col+"расход",
		)
		if hasEnd {
			cols = append(cols,
				"SUM(CASE WHEN вид_движения = 'Приход' AND period <= "+end()+
					" THEN "+col+" WHEN вид_движения = 'Расход' AND period <= "+end()+
					" THEN -"+col+" ELSE 0 END) AS "+col+"конечный")
		}
	}
	cols = append(cols, attributeAggCols(reg.Attributes, tr.opts.Dialect)...)

	var sb strings.Builder
	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(cols, ", "))
	sb.WriteString(" FROM ")
	sb.WriteString(tableName)

	var conds []string
	if hasEnd {
		conds = append(conds, "period <= "+end())
	}
	if hasFilter {
		conds = append(conds, tr.translateRegisterFilter(registerFields(reg), args[2]))
	}
	if s, err := tr.rowFilterCondition("register", reg.Name, storage.RegisterPredicateEntity(reg), ""); err != nil {
		return "", "", fmt.Errorf("row filter %s: %w", reg.Name, err)
	} else if s != "" {
		conds = append(conds, s)
	}
	if len(conds) > 0 {
		sb.WriteString(" WHERE ")
		sb.WriteString(strings.Join(conds, " AND "))
	}
	if len(dims) > 0 {
		sb.WriteString(" GROUP BY ")
		sb.WriteString(strings.Join(dims, ", "))
	}

	return sb.String(), alias, nil
}

// attributeAggCols returns "MIN(col) AS col" expressions for each attribute.
// Атрибуты не часть ключа измерения, поэтому в SELECT их нельзя оставлять
// без агрегата (SQL ошибся бы). MIN — детерминированный выбор. Если атрибут
// варьируется в пределах одного значения измерения, MIN отдаст
// лексикографически минимальное; в стабильных учётных моделях такое
// нехарактерно.
//
// На PostgreSQL у uuid и boolean агрегата min нет (function min(uuid) does not
// exist): ссылочный реквизит берётся минимумом текста с обратным приведением к
// uuid — тот же порядок, что у SQLite, где ссылка хранится текстом, — а
// булев — bool_and, то есть тот же минимум (ЛОЖЬ < ИСТИНА). На SQLite оба
// хранятся TEXT/INTEGER, и MIN работает как есть.
func attributeAggCols(attrs []metadata.Field, dialect storage.Dialect) []string {
	pg := dialectOrDefault(dialect).Name() == "postgres"
	out := make([]string, 0, len(attrs))
	for _, a := range attrs {
		col := metadata.ColumnName(a)
		// Наружу — логическое имя, как у измерений (dimSelCols): внешний
		// запрос и авто-JOIN ссылки обращаются к «мастер», а не к «мастер_id».
		name := lowerFast(a.Name)
		switch {
		case pg && a.RefEntity != "":
			out = append(out, "MIN("+col+"::text)::uuid AS "+name)
		case pg && a.Type == metadata.FieldTypeBool:
			out = append(out, "bool_and("+col+") AS "+name)
		default:
			out = append(out, "MIN("+col+") AS "+name)
		}
	}
	return out
}

// genInfoSlice generates SrezPoslednih/SrezPervyh SQL.
// direction: "DESC" → СрезПоследних (last); "ASC" → СрезПервых (first).
// For non-periodic info registers, DISTINCT semantics are unnecessary —
// we just SELECT FROM the table with WHERE filter.
func (tr *translator) genInfoSlice(ir *metadata.InfoRegister, args [][]tok, direction string, kind string) (string, string, error) {
	d := dialectOrDefault(tr.opts.Dialect)
	tableName := metadata.InfoRegTableName(ir.Name)
	alias := virtualAlias(kind, ir.Name)
	dims := dimCols(ir.Dimensions)
	selDims := dimSelCols(ir.Dimensions)

	// Resources, like dimensions, expose logical names outside the slice while
	// reading physical columns (reference fields are stored as <name>_id).
	resCols := dimSelCols(ir.Resources)

	periodOp := "<="
	if direction == "ASC" {
		periodOp = ">="
	}

	var conds []string
	if ir.Periodic && len(args) > 0 && len(args[0]) > 0 {
		// МоментВремени для info-регистра — берём только Period,
		// recorder в info-таблицах не используется для исключения.
		if mt := tr.firstArgMoment(args[0]); mt != nil {
			d := dialectOrDefault(tr.opts.Dialect)
			p, _ := mt.PointInTime()
			tr.args = append(tr.args, p)
			conds = append(conds, "period "+periodOp+" "+d.Placeholder(len(tr.args)))
		} else if s := tr.translateFilterTokens(args[0]); s != "" && s != "NULL" {
			conds = append(conds, "period "+periodOp+" "+s)
		}
	}
	filterIdx := 1
	if !ir.Periodic {
		filterIdx = 0
	}
	if len(args) > filterIdx && len(args[filterIdx]) > 0 {
		if s := tr.translateRegisterFilter(infoRegisterFields(ir), args[filterIdx]); s != "" {
			conds = append(conds, s)
		}
	}
	if s, err := tr.rowFilterCondition("inforeg", ir.Name, storage.InfoRegisterPredicateEntity(ir), ""); err != nil {
		return "", "", fmt.Errorf("row filter %s: %w", ir.Name, err)
	} else if s != "" {
		conds = append(conds, s)
	}
	where := strings.Join(conds, " AND ")

	if ir.Periodic && len(dims) > 0 {
		// SELECT (per dim) the row with latest/earliest period — uses
		// d.LatestPerKey, which gives DISTINCT ON for PG and ROW_NUMBER()
		// OVER (PARTITION BY) for SQLite.
		// selDims: aliased col names for SELECT; dims: actual col names for PARTITION BY.
		selectCols := append([]string{"period"}, append(append([]string{}, selDims...), resCols...)...)
		return d.LatestPerKey(selectCols, dims, []string{"period " + direction}, tableName, "", where), alias, nil
	}

	// Non-periodic or no dimensions — plain SELECT.
	var sb strings.Builder
	var allCols []string
	allCols = append(allCols, selDims...)
	allCols = append(allCols, resCols...)
	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(allCols, ", "))
	sb.WriteString(" FROM ")
	sb.WriteString(tableName)
	if where != "" {
		sb.WriteString(" WHERE ")
		sb.WriteString(where)
	}
	return sb.String(), alias, nil
}

func (tr *translator) genLastSlice(ir *metadata.InfoRegister, args [][]tok) (string, string, error) {
	return tr.genInfoSlice(ir, args, "DESC", "last_slice")
}

func (tr *translator) genFirstSlice(ir *metadata.InfoRegister, args [][]tok) (string, string, error) {
	return tr.genInfoSlice(ir, args, "ASC", "first_slice")
}

// --- reference dimension auto-join ---

// preScanRefDims pre-scans tokens to find the first simple (non-virtual) register source
// and returns reference dimension info for auto-JOIN generation. Only fields actually
// referenced in the query produce JOINs to avoid ambiguous-column errors.
func preScanRefDims(tokens []tok, opts CompileOpts) []refDimInfo {
	return filterUsedRefDims(preScanAllRefDims(tokens, opts), tokens)
}

func preScanAllRefDims(tokens []tok, opts CompileOpts) []refDimInfo {
	for i := 0; i+2 < len(tokens); i++ {
		t := tokens[i]
		// Check the source shape before converting a potentially long field name.
		if t.kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		upper := upperFast(t.val)
		if !isSourceType(upper) {
			continue
		}
		regName := tokens[i+2].val
		// VT source: TypeName.EntityName.VTName(...)
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			if isAccumRegType(upper) {
				for _, reg := range opts.Registers {
					if strings.EqualFold(reg.Name, regName) {
						return buildVTRefDimInfos(append(reg.Dimensions, reg.Attributes...), opts.Entities)
					}
				}
			} else if isInfoRegType(upper) {
				for _, ir := range opts.InfoRegs {
					if strings.EqualFold(ir.Name, regName) {
						fields := append([]metadata.Field(nil), ir.Dimensions...)
						return buildVTRefDimInfos(append(fields, ir.Resources...), opts.Entities)
					}
				}
			}
			return nil
		}
		// Regular source
		if isAccumRegType(upper) {
			for _, reg := range opts.Registers {
				if strings.EqualFold(reg.Name, regName) {
					// С entities, чтобы refIsDoc выставился: измерение-ссылка на
					// документ должно отображаться через .номер, а не .наименование.
					return buildRefDimInfosWithEntities(append(reg.Dimensions, reg.Attributes...), opts.Entities)
				}
			}
		} else if isInfoRegType(upper) {
			for _, ir := range opts.InfoRegs {
				if strings.EqualFold(ir.Name, regName) {
					fields := append([]metadata.Field(nil), ir.Dimensions...)
					return buildRefDimInfosWithEntities(append(fields, ir.Resources...), opts.Entities)
				}
			}
		}
		// Document / Catalog sources
		for _, ent := range opts.Entities {
			if strings.EqualFold(ent.Name, regName) {
				return buildRefDimInfosWithEntities(ent.Fields, opts.Entities)
			}
		}
	}
	return nil
}

// filterUsedRefDims removes refDims for fields not referenced in the query tokens.
// This avoids unnecessary JOINs that can cause "ambiguous column name" errors when
// a joined table shares column names (e.g. дата) with the main table.
func filterUsedRefDims(dims []refDimInfo, tokens []tok) []refDimInfo {
	if len(dims) == 0 {
		return nil
	}
	used := make(map[string]bool, len(tokens))
	for _, t := range tokens {
		if t.kind == tIdent {
			used[lowerFast(t.val)] = true
		}
	}
	var out []refDimInfo
	for _, rd := range dims {
		if used[rd.fieldName] {
			out = append(out, rd)
		}
	}
	return out
}

// buildVTRefDimInfos creates refDimInfos for VT outer queries where the subquery
// aliases _id columns to logical names, so JOIN ON uses fieldName instead of idCol.
// entities позволяет выставить refIsDoc: ссылка-измерение на документ отображается
// через .номер, а не .наименование (у документов нет наименования).
func buildVTRefDimInfos(dims []metadata.Field, entities []*metadata.Entity) []refDimInfo {
	var result []refDimInfo
	for _, d := range dims {
		if d.RefEntity != "" {
			fn := lowerFast(d.Name)
			rd := refDimInfo{
				fieldName:  fn,
				idCol:      fn, // VT aliased from _id
				joinAlias:  "ref_" + fn,
				joinTable:  lowerFast(d.RefEntity),
				isVT:       true,
				refEntity:  d.RefEntity,
				refSrcType: "СПРАВОЧНИК",
			}
			for _, e := range entities {
				if strings.EqualFold(e.Name, d.RefEntity) {
					rd.refEntity = e.Name // оригинальный регистр имени из метаданных
					if e.Kind == metadata.KindDocument {
						rd.refIsDoc = true
						rd.refSrcType = "ДОКУМЕНТ"
					}
					break
				}
			}
			result = append(result, rd)
		}
	}
	return result
}

func buildRefDimInfosWithEntities(dims []metadata.Field, entities []*metadata.Entity) []refDimInfo {
	var result []refDimInfo
	for _, d := range dims {
		if d.RefEntity != "" {
			rd := refDimInfo{
				fieldName:  lowerFast(d.Name),
				idCol:      lowerFast(d.Name) + "_id",
				joinAlias:  "ref_" + lowerFast(d.Name),
				joinTable:  lowerFast(d.RefEntity),
				refEntity:  d.RefEntity,
				refSrcType: "СПРАВОЧНИК",
			}
			for _, e := range entities {
				if strings.EqualFold(e.Name, d.RefEntity) {
					rd.refEntity = e.Name // оригинальный регистр имени из метаданных
					if e.Kind == metadata.KindDocument {
						rd.refIsDoc = true
						rd.refSrcType = "ДОКУМЕНТ"
					}
					break
				}
			}
			result = append(result, rd)
		}
	}
	return result
}

// joinedRefSource — источник, присоединённый явным СОЕДИНЕНИЕМ, и его
// собственные ссылочные поля.
//
// Ссылочные поля разрешались по плоскому словарю главной таблицы: `refDims` и
// `colMap` строятся по первому источнику `ИЗ`, поэтому у присоединённого
// справочника имя реквизита не превращалось ни в физическую колонку `<поле>_id`,
// ни в авто-JOIN — запрос падал `no such column: п.главныйузел` при любом
// СОЕДИНЕНИИ (#1385). Здесь имя разрешается в пределах своего источника: по
// квалификатору перед точкой видно, чьё это поле.
type joinedRefSource struct {
	scopeID    int             // SELECT-scope, к которому относится источник
	alias      string          // алиас, которым источник эмитится в SQL
	qualifiers map[string]bool // имена, под которыми на него ссылаются в тексте
	dims       []refDimInfo    // ссылочные поля этого источника
	navigated  map[string]bool // поля, использованные навигацией через точку
	consumed   bool            // авто-JOIN'ы этого источника уже поставлены в очередь
}

// preScanJoinedRefSources заранее собирает ссылочные поля неглавных источников.
// Пред-скан обязателен по той же причине, что и preScanRefDims: список выборки
// транслируется раньше `ИЗ`, а `П.ГлавныйУзел` в нём уже обязан знать, чьё это
// поле.
//
// Собираем источники каждого SELECT-scope: у производной таблицы свой main и
// свои присоединённые источники, и их ссылочные поля разрешаются так же, как
// на верхнем уровне (круг 5 #1385: прежний пред-скан пропускал любую глубину
// больше нуля, и дефект выживал внутри производной таблицы).
func preScanJoinedRefSources(tokens []tok, opts CompileOpts, sourceCtx sourceContext) []joinedRefSource {
	var out []joinedRefSource
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind != tIdent {
			continue
		}
		upper := upperFast(tokens[i].val)
		if !isSourceType(upper) || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		isVT := i+3 < len(tokens) && tokens[i+3].kind == tDot
		position, source := sourceCtx.sources[i]
		if !source || position.main {
			// Главный источник идёт прежним путём (tr.refDims на верхнем
			// уровне): его авто-JOIN встаёт сразу за таблицей, а не после
			// чужого ПО. У вложенного scope — прежнее поведение подзапроса.
			continue
		}
		if isVT {
			continue
		}
		scopeID := position.scopeID
		var ent *metadata.Entity
		for _, e := range opts.Entities {
			if strings.EqualFold(e.Name, tokens[i+2].val) {
				ent = e
				break
			}
		}
		if ent == nil {
			continue
		}
		table := sourceToTable(upper, tokens[i+2].val)
		alias := table
		quals := map[string]bool{lowerFast(tokens[i+2].val): true, table: true}
		if i+4 < len(tokens) && tokens[i+3].kind == tIdent {
			if u := upperFast(tokens[i+3].val); u == "КАК" || u == "AS" {
				if tokens[i+4].kind == tIdent {
					alias = lowerFast(tokens[i+4].val)
					quals[alias] = true
				}
			}
		}
		dims, navigated := qualifiedRefDims(buildRefDimInfosWithEntities(ent.Fields, opts.Entities), quals, alias, tokens, sourceCtx, scopeID)
		if len(dims) == 0 {
			continue
		}
		out = append(out, joinedRefSource{scopeID: scopeID, alias: alias, qualifiers: quals, dims: dims, navigated: navigated})
	}
	return out
}

// qualifiedRefDims оставляет ссылочные поля, использованные именно с этим
// источником (`П.ГлавныйУзел`), включая корреляцию из дочерних SELECT, и отмечает те, где за полем
// идёт навигация (`П.ГлавныйУзел.Наименование`) — только им нужен авто-JOIN.
// Псевдоним JOIN'а содержит алиас источника: `ref_<поле>` уже может занимать
// главная таблица.
func qualifiedRefDims(dims []refDimInfo, quals map[string]bool, alias string, tokens []tok, sourceCtx sourceContext, scopeID int) ([]refDimInfo, map[string]bool) {
	if len(dims) == 0 {
		return nil, nil
	}
	used := map[string]bool{}
	navigated := map[string]bool{}
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		if !quals[lowerFast(tokens[i].val)] {
			continue
		}
		// Незатенённая корреляция использует ссылку внешнего владельца.
		// Локальное объявление того же квалификатора останавливает поиск.
		if sid, ok := sourceCtx.qualifierScopeIDAt(i, lowerFast(tokens[i].val)); !ok || sid != scopeID {
			continue
		}
		field := lowerFast(tokens[i+2].val)
		used[field] = true
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			navigated[field] = true
		}
	}
	var out []refDimInfo
	for _, rd := range dims {
		// Keep system references even without a declared path: a query may
		// name the reserved auto-JOIN alias directly. No JOIN is queued unless
		// navigation actually uses this field.
		if !used[rd.fieldName] && !metadata.IsSystemRefTarget(rd.refEntity) {
			continue
		}
		rd.joinAlias = "ref_" + alias + "_" + rd.fieldName
		out = append(out, rd)
	}
	return out, navigated
}

// findJoinedSource возвращает присоединённый источник по квалификатору перед
// точкой и его ссылочное поле, если имя — ссылочный реквизит этого источника.
// Владелец — ближайший SELECT с этим квалификатором. Локальный источник
// останавливает поиск даже без нужного поля; незатенённый внешний доступен
// для корреляции, а его авто-JOIN остаётся в области владельца.
func (tr *translator) findJoinedSource(qualifierPos int, name string) (*joinedRefSource, *refDimInfo) {
	if qualifierPos < 0 || qualifierPos >= len(tr.tokens) || tr.tokens[qualifierPos].kind != tIdent {
		return nil, nil
	}
	qualifier := lowerFast(tr.tokens[qualifierPos].val)
	qualifierScope, ok := tr.sourceCtx.qualifierScopeIDAt(qualifierPos, qualifier)
	if !ok {
		return nil, nil
	}
	for i := range tr.joinedRefs {
		if tr.joinedRefs[i].scopeID != qualifierScope || !tr.joinedRefs[i].qualifiers[qualifier] {
			continue
		}
		for j := range tr.joinedRefs[i].dims {
			if tr.joinedRefs[i].dims[j].fieldName == name {
				return &tr.joinedRefs[i], &tr.joinedRefs[i].dims[j]
			}
		}
		return &tr.joinedRefs[i], nil
	}
	return nil, nil
}

// shadowedRefNavigation запрещает заимствовать ссылочный реквизит внешнего
// источника у локального источника без такого поля. Производный alias экспортирует
// только свою проекцию; наличие внешней ссылки не добавляет ему навигацию.
func (tr *translator) shadowedRefNavigation(qualifierPos int, field string) bool {
	if qualifierPos < 0 || tr.tokens[qualifierPos].kind != tIdent {
		return false
	}
	qualifier := lowerFast(tr.tokens[qualifierPos].val)
	owner, ok := tr.sourceCtx.qualifierScopeIDAt(qualifierPos, qualifier)
	if !ok {
		return false
	}
	scope := tr.sourceCtx.scopes[owner]
	if entity, known := scope.entities[qualifier]; known && strings.HasPrefix(string(entity.fields[field]), "reference:") {
		return false
	}
	for id := scope.parent; id >= 0; id = tr.sourceCtx.scopes[id].parent {
		outer := tr.sourceCtx.scopes[id]
		if entity, known := outer.entities[qualifier]; known && strings.HasPrefix(string(entity.fields[field]), "reference:") {
			return true
		}
		// Не перескакиваем через промежуточное затенение без такого поля.
		if _, declared := outer.qualifiers[qualifier]; declared {
			return false
		}
		if _, derived := outer.derivedAliases[qualifier]; derived {
			return false
		}
	}
	return false
}

// queueJoinedRefJoins откладывает авто-JOIN'ы присоединённого источника: они
// обязаны встать ПОСЛЕ его ПО, иначе SQL рвётся между таблицей и её ON
// (план 143, п.50). Сопоставление — по алиасу в пределах своего SELECT-scope.
func (tr *translator) queueJoinedRefJoins(alias string, scopeID int) error {
	for i := range tr.joinedRefs {
		src := &tr.joinedRefs[i]
		if src.consumed || src.scopeID != scopeID || src.alias != alias {
			continue
		}
		src.consumed = true
		for _, rd := range src.dims {
			if !src.navigated[rd.fieldName] {
				// Без навигации через точку хватает физической колонки
				// `<алиас>.<поле>_id`: лишний JOIN только плодит неоднозначные
				// имена колонок.
				continue
			}
			joinCond := fmt.Sprintf("%s.id = %s.%s", rd.joinAlias, alias, rd.idCol)
			s, err := tr.rowFilterCondition(sourcePermKind(rd.refSrcType), rd.refEntity, tr.predicateEntityForSource(rd.refSrcType, rd.refEntity), rd.joinAlias)
			if err != nil {
				return err
			}
			if s != "" {
				joinCond += " AND " + s
			}
			tr.pendingRefJoins = append(tr.pendingRefJoins, pendingRefJoin{
				sql:   fmt.Sprintf("LEFT JOIN %s %s ON %s", rd.joinSource(), rd.joinAlias, joinCond),
				depth: tr.parenDepth,
			})
			// #14: чтение наименования связанной сущности — источник для RBAC.
			tr.addRefSource(rd)
		}
		return nil
	}
	return nil
}

// flushRefJoinsAtDepth выводит отложенные авто-JOIN'ы текущего SELECT-scope:
// вызывается на границе секции ПО — следующий СОЕДИНЕНИЕ, ГДЕ, СГРУППИРОВАТЬ,
// УПОРЯДОЧИТЬ, ИМЕЯ, ОБЪЕДИНИТЬ — и на закрывающей скобке производной таблицы.
// Отложенные JOIN внешнего scope не трогает: их граница позже.
func (tr *translator) flushRefJoinsAtDepth(depth int) {
	kept := tr.pendingRefJoins[:0]
	for _, j := range tr.pendingRefJoins {
		if j.depth == depth {
			tr.emit(j.sql)
			continue
		}
		kept = append(kept, j)
	}
	tr.pendingRefJoins = kept
}

// flushPendingRefJoins выводит все оставшиеся отложенные авто-JOIN'ы — конец
// запроса.
func (tr *translator) flushPendingRefJoins() {
	for _, j := range tr.pendingRefJoins {
		tr.emit(j.sql)
	}
	tr.pendingRefJoins = nil
}

// refAttrColumnForPrevQualifier подбирает КОЛОНКУ реквизита у сущности,
// присоединённой по ссылке: «Инициатор.УчётнаяЗапись» — это колонка
// «учётнаязапись_id», а не «учётнаязапись». Ссылочный реквизит хранится с
// суффиксом _id, и без подстановки запрос падал сырым «no such column» — только
// на реквизитах-ссылках, поэтому выглядело как опечатка в конфигурации (#1784).
//
// pos — позиция реквизита; квалификатор берётся прямо перед точкой. Пустая
// строка — «ничего не знаем», вызывающий оставляет имя как есть. refEntity —
// на что ссылается реквизит (пусто у нессылочного): в выборке значение такого
// разыменования — ссылка, как у прямого ссылочного реквизита. Тип также берётся
// у присоединённой сущности: одноимённое поле основного источника не задаёт CAST.
func (tr *translator) refAttrColumnForPrevQualifier(pos int, attr string) (col, refEntity string, fieldType metadata.FieldType) {
	if pos < 2 || pos >= len(tr.tokens) {
		return "", "", ""
	}
	if tr.tokens[pos-1].kind != tDot || tr.tokens[pos-2].kind != tIdent {
		return "", "", ""
	}
	// У пути Источник.Ссылка.Реквизит метаданные принадлежат именно
	// присоединённому источнику в его SELECT-scope. Одноимённая ссылка
	// главной таблицы не задаёт ни суффикс _id, ни CAST, ни тип результата.
	if pos >= 4 && tr.tokens[pos-3].kind == tDot {
		if src, rd := tr.findJoinedSource(pos-4, lowerFast(tr.tokens[pos-2].val)); src != nil {
			return tr.refAttrColumnForDim(rd, attr)
		}
	}
	return tr.refAttrColumn(pos-2, lowerFast(tr.tokens[pos-2].val), attr)
}

func (tr *translator) refAttrColumn(pos int, qualifier, attr string) (col, refEntity string, fieldType metadata.FieldType) {
	return tr.refAttrColumnForDim(tr.findRefDimAt(pos, qualifier), attr)
}

func (tr *translator) refAttrColumnForDim(rd *refDimInfo, attr string) (col, refEntity string, fieldType metadata.FieldType) {
	if rd == nil || rd.refEntity == "" {
		return "", "", ""
	}
	for _, ent := range tr.opts.Entities {
		if !strings.EqualFold(ent.Name, rd.refEntity) {
			continue
		}
		for _, f := range ent.Fields {
			if strings.EqualFold(f.Name, attr) {
				return metadata.ColumnName(f), strings.TrimSpace(f.RefEntity), f.Type
			}
		}
		return "", "", ""
	}
	return "", "", ""
}

// joinedSourceColumn — колонка БД поля «квалификатор.поле», если квалификатор —
// обычный (не виртуальный) источник SELECT: «ПО М.Склад = О.Склад» у
// присоединённого регистра сведений даёт «м.склад_id». Раньше поле переводилось
// по первому источнику всего запроса: ссылочное измерение без «_id», а
// одноимённое измерение главной виртуальной таблицы перехватывало перевод —
// запрос падал «no such column: м.склад». То же у главного источника
// вложенного SELECT (подзапрос в соединении). Виртуальные таблицы колонок
// здесь не имеют и идут прежним путём; навигацию «А.Ссылка.Реквизит»
// вызывающий не передаёт.
func (tr *translator) joinedSourceColumn(pos int, attr string) (string, bool) {
	if pos < 2 || pos >= len(tr.tokens) {
		return "", false
	}
	if tr.tokens[pos-1].kind != tDot || tr.tokens[pos-2].kind != tIdent {
		return "", false
	}
	qualifier := lowerFast(tr.tokens[pos-2].val)
	scope, ok := tr.sourceCtx.qualifierScopeAt(pos, qualifier)
	if !ok {
		return "", false
	}
	cols := scope.physicalCols[qualifier]
	if cols == nil {
		return "", false
	}
	col, ok := cols[attr]
	return col, ok
}

func (tr *translator) findRefDim(name string) *refDimInfo {
	return tr.findRefDimAt(tr.pos-1, name)
}

// findRefDimAt binds qualified navigation to the nearest visible source,
// including correlated references. A local source without the field must not
// borrow another SELECT's metadata or auto-JOIN.
func (tr *translator) findRefDimAt(pos int, name string) *refDimInfo {
	id, ok := tr.sourceCtx.scopeIDAt(pos)
	if !ok {
		return nil
	}
	owner := id
	if pos >= 2 && tr.tokens[pos-1].kind == tDot && tr.tokens[pos-2].kind == tIdent {
		qualifier := lowerFast(tr.tokens[pos-2].val)
		owner, ok = tr.sourceCtx.qualifierScopeIDAt(pos, qualifier)
		if !ok || !tr.selectStates[owner].refSources[qualifier] {
			return nil
		}
	} else {
		// Virtual tables can export a reference dimension absent from the
		// physical source's colTypes. Keep its local auto-JOIN authoritative.
		local := false
		for _, rd := range tr.refDims {
			if rd.fieldName == name {
				local = true
				break
			}
		}
		if !local {
			owner = tr.referenceOwner(id, name)
			if owner < 0 {
				return nil
			}
		}
	}
	dims := tr.selectStates[owner].refDims
	if owner == tr.activeSelect {
		dims = tr.refDims
	}
	for i := range dims {
		rd := &dims[i]
		if rd.fieldName != name {
			continue
		}
		for child := id; child != owner; child = tr.sourceCtx.scopes[child].parent {
			scope := tr.sourceCtx.scopes[child]
			_, source := scope.qualifiers[rd.joinAlias]
			_, derived := scope.derivedAliases[rd.joinAlias]
			if source || derived {
				return nil
			}
		}
		return rd
	}
	return nil
}

// emitVTSubquery emits a VT subquery with its alias, detects optional user alias (КАК),
// and adds auto-JOINs for reference dimensions using the correct alias.
func (tr *translator) emitVTSubquery(subq, defaultAlias string, sourcePos int) error {
	alias := defaultAlias
	if p := tr.peek(0); p.kind == tIdent {
		pUpper := upperFast(p.val)
		if pUpper == "КАК" || pUpper == "AS" {
			tr.advance()
			if a := tr.peek(0); a.kind == tIdent {
				alias = lowerFast(tr.advance().val)
			}
		}
	}
	// Аргументы VT и её КАК уже прочитаны, поэтому область берём от исходного
	// токена источника. ПО этого JOIN не должно наследовать прежний источник;
	// вложенный SELECT при этом не меняет владельца ПО внешней области.
	if tr.sourceCtx.sectionAt(sourcePos) == sectionFrom {
		if scopeID, ok := tr.sourceCtx.scopeIDAt(sourcePos); ok {
			tr.onSourceAliases[scopeID] = alias
		}
	}
	tr.sourceRefs[len(tr.sourceRefs)-1].Qualifier = alias
	tr.sourceRefs[len(tr.sourceRefs)-1].Virtual = true
	tr.sourceRefs[len(tr.sourceRefs)-1].OutputColumns = generatedSourceColumns(subq)
	tr.emit("(" + subq + ") AS " + alias)
	// Авто-JOIN refDims — только для главной таблицы (первого источника FROM),
	// иначе при присоединении через явный JOIN авто-JOIN вклинивается перед ON
	// присоединяемого источника (план 143, п.50).
	if tr.section == sectionFrom && !tr.mainEmitted {
		for _, rd := range tr.refDims {
			if rd.isVT {
				joinCond := fmt.Sprintf("%s.id = %s.%s", rd.joinAlias, alias, rd.fieldName)
				if s, err := tr.rowFilterCondition(sourcePermKind(rd.refSrcType), rd.refEntity, tr.predicateEntityForSource(rd.refSrcType, rd.refEntity), rd.joinAlias); err != nil {
					return err
				} else if s != "" {
					joinCond += " AND " + s
				}
				tr.emit(fmt.Sprintf("LEFT JOIN %s %s ON %s", rd.joinSource(), rd.joinAlias, joinCond))
				// #14: связанная сущность ссылочного измерения VT — источник RBAC.
				tr.addRefSource(rd)
			}
		}
	}
	tr.mainEmitted = true
	return nil
}

// --- main translator loop ---

// buildColMap creates a mapping from lowercase field name to actual DB column name
// for reference-type fields. It scans tokens to find the specific source register
// so that reference dims from one register don't pollute queries against another.
func buildColMap(tokens []tok, opts CompileOpts) map[string]string {
	m := map[string]string{}
	addFields := func(fields []metadata.Field) {
		for _, f := range fields {
			name := lowerFast(f.Name)
			col := metadata.ColumnName(f)
			if col != name {
				m[name] = col
			}
		}
	}

	// Find the specific register being queried (same scan as preScanRefDims).
	vtSourceFound := false
	for i := 0; i+2 < len(tokens); i++ {
		t := tokens[i]
		if t.kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		upper := upperFast(t.val)
		if !isSourceType(upper) {
			continue
		}
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			vtSourceFound = true
			continue // skip virtual tables
		}
		regName := tokens[i+2].val
		if isAccumRegType(upper) {
			for _, reg := range opts.Registers {
				if strings.EqualFold(reg.Name, regName) {
					addFields(reg.Dimensions)
					addFields(reg.Resources)
					addFields(reg.Attributes)
					return m
				}
			}
		} else if isInfoRegType(upper) {
			for _, ir := range opts.InfoRegs {
				if strings.EqualFold(ir.Name, regName) {
					addFields(ir.Dimensions)
					addFields(ir.Resources)
					return m
				}
			}
		}
		// Found a source but not a register — stop searching (entity query needs no colMap)
		return m
	}

	// VT query: the subquery already aliases _id cols to DSL names, so the outer
	// query must reference those logical names — return empty colMap.
	if vtSourceFound {
		return m
	}

	// Fallback: no explicit register source — build from all (rare, backward-compat)
	for _, reg := range opts.Registers {
		addFields(reg.Dimensions)
		addFields(reg.Resources)
		addFields(reg.Attributes)
	}
	for _, ir := range opts.InfoRegs {
		addFields(ir.Dimensions)
		addFields(ir.Resources)
	}
	return m
}

// preScanMainRefSource находит первый источник запроса, у которого есть
// собственная ссылка, — справочник или документ, — и квалификаторы, под которыми
// на него ссылаются («ИЗ Документ.Приход КАК р» → Приход, {приход, р}).
//
// Регистр и виртуальная таблица собственной ссылки не имеют, поэтому для них
// возвращается пустая сущность: `Ссылка` там либо не поле вовсе, либо приезжает
// из подзапроса, и обещать её тип нельзя.
func preScanMainRefSource(tokens []tok, opts CompileOpts) mainRefSource {
	for i := 0; i+2 < len(tokens); i++ {
		t := tokens[i]
		if t.kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		upper := upperFast(t.val)
		if !isSourceType(upper) {
			continue
		}
		// VT-источник (Тип.Имя.Остатки(...)) — не сущность.
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			return mainRefSource{}
		}
		if isAccumRegType(upper) || isInfoRegType(upper) || isAccountRegType(upper) {
			return mainRefSource{}
		}
		name := tokens[i+2].val
		for _, ent := range opts.Entities {
			if !strings.EqualFold(ent.Name, name) {
				continue
			}
			refEntity := ent.Name
			if tps, ok := opts.tablePartSources[lowerFast(name)]; ok {
				refEntity = tps.owner.Name
			}
			src := mainRefSource{
				Entity:     refEntity,
				Qualifiers: map[string]bool{lowerFast(name): true, lowerFast(sourceToTable(upper, name)): true},
			}
			if i+4 < len(tokens) && tokens[i+3].kind == tIdent && tokens[i+4].kind == tIdent {
				if kw := upperFast(tokens[i+3].val); kw == "КАК" || kw == "AS" {
					src.Qualifiers[lowerFast(tokens[i+4].val)] = true
				}
			}
			return src
		}
		return mainRefSource{}
	}
	return mainRefSource{}
}

// noteRefOutput запоминает, что только что эмитированная колонка-идентификатор
// попадает в результат и ссылается на entity. Имя выходной колонки — явный алиас
// «КАК X», иначе `id`: именно так называет её SQL (Ссылка → id, Реквизит.Ссылка →
// ref_реквизит.id).
func (tr *translator) noteRefOutput(entity string) {
	tr.noteRefOutputAs(entity, "id")
}

// noteRefOutputAs — то же с именем колонки результата по умолчанию (без «КАК»).
func (tr *translator) noteRefOutputAs(entity, defaultOut string) {
	if entity == "" || tr.section != sectionSelect || tr.parenDepth > 0 {
		return
	}
	out := defaultOut
	if p := upperFast(tr.peek(0).val); p == "КАК" || p == "AS" {
		if n := tr.peek(1); n.kind == tIdent {
			// `КАК Ссылка` — имя зарезервировано: SQL-алиасом становится всё тот
			// же id (ветка prevAlias ниже), а не слово «ссылка».
			if alias := lowerFast(n.val); isReferenceName(alias) {
				out = "id"
			} else {
				out = alias
			}
		}
	}
	if tr.refCols == nil {
		tr.refCols = map[string]string{}
	}
	tr.refCols[out] = entity
}

// refEntityForQualifier определяет, чью ссылку вернёт `<квалификатор>.Ссылка`.
// pos — позиция токена-квалификатора в потоке. Ссылочный реквизит даёт сущность,
// на которую он ссылается; имя или алиас главного источника — сам источник.
// Всё остальное (чужой алиас, неизвестное имя) — пусто: угадывать нельзя.
func (tr *translator) refEntityForQualifier(pos int) string {
	if pos < 0 || pos >= len(tr.tokens) || tr.tokens[pos].kind != tIdent {
		return ""
	}
	lower := lowerFast(tr.tokens[pos].val)
	if pos >= 2 && tr.tokens[pos-1].kind == tDot {
		if src, rd := tr.findJoinedSource(pos-2, lower); src != nil {
			if rd != nil {
				return rd.refEntity
			}
			return ""
		}
	}
	if rd := tr.findRefDimAt(pos, lower); rd != nil {
		return rd.refEntity
	}
	if tr.mainRef.Qualifiers[lower] {
		return tr.mainRef.Entity
	}
	return ""
}

// buildColTypes маппит имя поля (lowercase) → его тип для запрашиваемого
// источника (справочник/документ ИЛИ регистр). В отличие от buildColMap (только
// поля с переименованной колонкой), здесь — ВСЕ поля, чтобы:
//   - п.48: квалифицировать собственные колонки префиксом таблицы при авто-JOIN
//     (иначе одноимённая колонка присоединённого каталога даёт ambiguous column);
//   - п.49: на SQLite оборачивать number-колонки в CAST(... AS NUMERIC) в
//     сравнениях/сортировке (number хранится как TEXT → иначе строковое сравнение).
func buildColTypes(tokens []tok, opts CompileOpts) map[string]metadata.FieldType {
	for i := 0; i+2 < len(tokens); i++ {
		t := tokens[i]
		if t.kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		upper := upperFast(t.val)
		if !isSourceType(upper) {
			continue
		}
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			return map[string]metadata.FieldType{} // VT: глобальные правила работают по логическим алиасам
		}
		return sourceColumnTypes(upper, tokens[i+2].val, opts)
	}
	return map[string]metadata.FieldType{}
}

// sourceColumnTypes возвращает логические типы полей одного источника. В
// отличие от buildColTypes, этот помощник применим и к виртуальной таблице:
// имена её измерений и атрибутов сохраняются в сгенерированном подзапросе.
// Производные имена ресурсов (например, СуммаОстаток) здесь не синтезируются.
// sourcePhysicalColumns records every known field, including unchanged names.
// An identity mapping is positive ownership evidence, not a missing mapping.
func sourcePhysicalColumns(typeUpper, name string, opts CompileOpts) map[string]string {
	m := map[string]string{}
	add := func(fields []metadata.Field) {
		for _, f := range fields {
			m[lowerFast(f.Name)] = metadata.ColumnName(f)
		}
	}
	switch {
	case isAccumRegType(typeUpper):
		for _, reg := range opts.Registers {
			if strings.EqualFold(reg.Name, name) {
				for column := range accumulationRegisterProjectionKeys(reg).counts {
					m[column] = column
				}
				add(reg.Dimensions)
				add(reg.Resources)
				add(reg.Attributes)
				return m
			}
		}
	case isInfoRegType(typeUpper):
		for _, ir := range opts.InfoRegs {
			if strings.EqualFold(ir.Name, name) {
				for column := range infoRegisterProjectionKeys(ir).counts {
					m[column] = column
				}
				add(ir.Dimensions)
				add(ir.Resources)
				return m
			}
		}
	case isAccountRegType(typeUpper):
		for _, ar := range opts.AccountRegs {
			if strings.EqualFold(ar.Name, name) {
				for column := range accountRegisterProjectionKeys(ar).counts {
					m[column] = column
				}
				add(ar.Resources)
				return m
			}
		}
	default: // справочник / документ
		for _, e := range opts.Entities {
			if strings.EqualFold(e.Name, name) {
				// Reuse the physical SELECT * layout, including kind-dependent
				// system columns. DB.List intentionally exports a smaller set.
				for column := range entityProjectionKeys(e).counts {
					m[column] = column
				}
				add(e.Fields)
				return m
			}
		}
	}
	return nil // Unknown source metadata must not prove a field absent.
}

func sourceColumnTypes(typeUpper, name string, opts CompileOpts) map[string]metadata.FieldType {
	m := map[string]metadata.FieldType{}
	add := func(fields []metadata.Field) {
		for _, f := range fields {
			m[lowerFast(f.Name)] = f.Type
		}
	}
	switch {
	case isAccumRegType(typeUpper):
		for _, reg := range opts.Registers {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Dimensions)
				add(reg.Resources)
				add(reg.Attributes)
				return m
			}
		}
	case isAccountRegType(typeUpper):
		for _, reg := range opts.AccountRegs {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Resources)
				for i, subconto := range reg.Subconto {
					m[lowerFast(metadata.SubcontoColumn(i+1))] = subconto.Type
				}
				return m
			}
		}
	case isInfoRegType(typeUpper):
		for _, ir := range opts.InfoRegs {
			if strings.EqualFold(ir.Name, name) {
				add(ir.Dimensions)
				add(ir.Resources)
				return m
			}
		}
	default: // справочник / документ
		for _, e := range opts.Entities {
			if strings.EqualFold(e.Name, name) {
				add(e.Fields)
				return m
			}
		}
	}
	return m
}

// buildScopedColTypes maps each SELECT scope to the types of the columns its own
// sources expose without a qualifier. buildColTypes deliberately describes only
// the first source of the whole token stream, so an unqualified argument inside
// a nested SELECT or another UNION branch would otherwise be typed by a foreign
// source. A name that two sources of the same scope type differently is dropped:
// the compiler must not guess which one the author meant.
func buildScopedColTypes(tokens []tok, opts CompileOpts, sourceCtx sourceContext, derived map[int]map[string]map[string]metadata.FieldType) map[int]map[string]metadata.FieldType {
	scoped := map[int]map[string]metadata.FieldType{}
	ambiguous := map[int]map[string]bool{}
	add := func(scopeID int, fields map[string]metadata.FieldType) {
		if scoped[scopeID] == nil {
			scoped[scopeID] = map[string]metadata.FieldType{}
			ambiguous[scopeID] = map[string]bool{}
		}
		for name, typ := range fields {
			if ambiguous[scopeID][name] {
				continue
			}
			if current, exists := scoped[scopeID][name]; exists {
				if current != typ {
					delete(scoped[scopeID], name)
					ambiguous[scopeID][name] = true
				}
				continue
			}
			scoped[scopeID][name] = typ
		}
	}
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		typeUpper := upperFast(tokens[i].val)
		if !isSourceType(typeUpper) {
			continue
		}
		if scopeID, ok := sourceCtx.scopeIDAt(i); ok {
			add(scopeID, sourceColTypes(typeUpper, tokens[i+2].val, opts))
		}
	}
	for scopeID, sources := range derived {
		for _, fields := range sources {
			add(scopeID, fields)
		}
	}
	return scoped
}

// buildQualifiedColTypes maps each unambiguous source qualifier to the field
// types of that exact source within its SELECT scope. Scalar functions are
// rewritten before FROM is emitted, so a qualified argument such as Other.Value
// cannot use colTypes: that map intentionally describes only the first source
// of the query. Qualifiers must stay scoped because the same alias may denote
// different sources in a nested SELECT or another UNION branch.
func buildQualifiedColTypes(tokens []tok, opts CompileOpts, sourceCtx sourceContext) map[int]map[string]map[string]metadata.FieldType {
	qualified := map[int]map[string]map[string]metadata.FieldType{}
	ambiguous := map[int]map[string]bool{}

	sameTypes := func(a, b map[string]metadata.FieldType) bool {
		if len(a) != len(b) {
			return false
		}
		for name, typ := range a {
			if b[name] != typ {
				return false
			}
		}
		return true
	}
	addQualifier := func(scopeID int, name string, fields map[string]metadata.FieldType) {
		name = lowerFast(name)
		if name == "" {
			return
		}
		if qualified[scopeID] == nil {
			qualified[scopeID] = map[string]map[string]metadata.FieldType{}
		}
		if ambiguous[scopeID] == nil {
			ambiguous[scopeID] = map[string]bool{}
		}
		if ambiguous[scopeID][name] {
			return
		}
		if current, ok := qualified[scopeID][name]; ok {
			if !sameTypes(current, fields) {
				delete(qualified[scopeID], name)
				ambiguous[scopeID][name] = true
			}
			return
		}
		qualified[scopeID][name] = fields
	}

	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		typeUpper := upperFast(tokens[i].val)
		if !isSourceType(typeUpper) {
			continue
		}
		scopeID, ok := sourceCtx.scopeIDAt(i)
		if !ok {
			continue
		}
		name := tokens[i+2].val
		fields := sourceColTypes(typeUpper, name, opts)
		if fields == nil {
			continue
		}
		addQualifier(scopeID, name, fields)
		addQualifier(scopeID, sourceToTable(typeUpper, name), fields)

		// У виртуальной таблицы пользовательский алиас стоит после списка
		// аргументов: Регистр.X.Остатки(...) КАК Р (та же логика, что в
		// разборе областей FROM).
		if i+5 < len(tokens) && tokens[i+3].kind == tDot && tokens[i+5].kind == tLParen {
			depth := 0
			for j := i + 5; j < len(tokens); j++ {
				switch tokens[j].kind {
				case tLParen:
					depth++
				case tRParen:
					depth--
					if depth == 0 {
						aliasPos := j + 1
						if aliasPos+1 < len(tokens) && tokens[aliasPos].kind == tIdent {
							aliasUpper := upperFast(tokens[aliasPos].val)
							if (aliasUpper == "КАК" || aliasUpper == "AS") && tokens[aliasPos+1].kind == tIdent {
								addQualifier(scopeID, tokens[aliasPos+1].val, fields)
							}
						}
						j = len(tokens)
					}
				}
			}
			continue
		}

		// A regular source has its optional alias directly after the entity name.
		aliasPos := i + 3
		if aliasPos+1 < len(tokens) && tokens[aliasPos].kind == tIdent {
			aliasUpper := upperFast(tokens[aliasPos].val)
			if (aliasUpper == "КАК" || aliasUpper == "AS") && tokens[aliasPos+1].kind == tIdent {
				addQualifier(scopeID, tokens[aliasPos+1].val, fields)
			}
		}
	}
	return qualified
}

func sourceColTypes(typeUpper, name string, opts CompileOpts) map[string]metadata.FieldType {
	fields := map[string]metadata.FieldType{}
	add := func(items []metadata.Field) {
		for _, field := range items {
			fields[lowerFast(field.Name)] = field.Type
		}
	}
	switch {
	case isAccumRegType(typeUpper):
		for _, reg := range opts.Registers {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Dimensions)
				add(reg.Resources)
				add(reg.Attributes)
				fields["period"] = metadata.FieldTypeDate
				fields["период"] = metadata.FieldTypeDate
				return fields
			}
		}
	case isInfoRegType(typeUpper):
		for _, reg := range opts.InfoRegs {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Dimensions)
				add(reg.Resources)
				fields["period"] = metadata.FieldTypeDate
				fields["период"] = metadata.FieldTypeDate
				return fields
			}
		}
	case isAccountRegType(typeUpper):
		for _, reg := range opts.AccountRegs {
			if strings.EqualFold(reg.Name, name) {
				add(reg.Resources)
				add(reg.Subconto)
				fields["period"] = metadata.FieldTypeDate
				fields["период"] = metadata.FieldTypeDate
				return fields
			}
		}
	default:
		for _, entity := range opts.Entities {
			if strings.EqualFold(entity.Name, name) {
				// Physical system flags and their DSL aliases share one type.
				// An explicitly declared field still owns its logical name.
				fields["deletion_mark"] = metadata.FieldTypeBool
				fields["пометкаудаления"] = metadata.FieldTypeBool
				if entity.Kind == metadata.KindDocument {
					fields["posted"] = metadata.FieldTypeBool
					fields["проведен"] = metadata.FieldTypeBool
				}
				add(entity.Fields)
				return fields
			}
		}
	}
	return nil
}

// needsNumberCast — true, если колонку поля number нужно обернуть в
// CAST(... AS NUMERIC): только на SQLite (там number хранится как TEXT) и только
// в позициях сравнения/сортировки (WHERE/HAVING/ORDER BY). В ВЫБРАТЬ не кастим —
// вывод остаётся точным TEXT.
func (tr *translator) needsNumberCast(lower string) bool {
	idx := tr.pos - 1
	qualifier := tr.columnQualifierAt(idx)
	if qualifier == "" && (tr.inUnionOrder() || tr.sourceCtx.isOutputAliasAt(idx, lower)) {
		return false
	}
	typ, _, known := tr.columnTypeAt(idx, lower, qualifier)
	return known && tr.needsNumberCastForType(typ)
}

// Квалифицированный реквизит получает тип от своего источника, независимо
// от одноимённых полей основного источника и алиасов вывода.
func (tr *translator) needsNumberCastForType(fieldType metadata.FieldType) bool {
	if fieldType != metadata.FieldTypeNumber {
		return false
	}
	if dialectOrDefault(tr.opts.Dialect).Name() != "sqlite" {
		return false
	}
	switch tr.sourceCtx.sectionAt(tr.pos - 1) {
	case sectionWhere, sectionHaving, sectionOrderBy:
		return true
	}
	return false
}

// sqliteDateParamComparedToField распознаёт time.Time-параметр в прямом
// сравнении с полем date объекта. Такие параметры сериализуются тем же UTC
// RFC3339, что и значения полей сущностей: иначе SQLite сравнивает разные
// TEXT-форматы лексикографически по разделителю ('T' против пробела) и
// ошибается (#462). Для регистра нормализуются оба операнда, поскольку
// публичная запись допускает несколько физических форматов даты.
func (tr *translator) sqliteDateParamComparedToField(idx int) bool {
	return tr.sqliteDateParamField(idx) >= 0
}

// sqliteDateParamField возвращает последний токен поля в прямом сравнении.
// Выражения над датами сохраняют прежнюю трансляцию. Строковая граница
// регистра нормализуется только в паре с time.Time в прямом BETWEEN.
func (tr *translator) sqliteDateParamField(idx int) int {
	if field, ok := tr.registerDateOperands[idx]; ok {
		return field
	}
	if dialectOrDefault(tr.opts.Dialect).Name() != "sqlite" {
		return -1
	}
	if field := tr.sqliteRegisterDateBetweenField(idx); field >= 0 {
		return field
	}
	if !tr.timeParamAt(idx) {
		return -1
	}
	if tr.dateFieldAt(idx-2) && tr.comparisonOpAt(idx-1) {
		return idx - 2
	}
	if tr.comparisonOpAt(idx + 1) {
		field := idx + 2
		for field+2 < len(tr.tokens) && tr.tokens[field].kind == tIdent &&
			tr.tokens[field+1].kind == tDot && tr.tokens[field+2].kind == tIdent {
			field += 2
		}
		if tr.dateFieldAt(field) {
			return field
		}
	}
	// Для регистра обе границы проверяет sqliteRegisterDateBetweenField.
	// Здесь остаются только параметры BETWEEN для полей объектов.
	if tr.dateFieldAt(idx-2) && !tr.registerFieldAt(idx-2) && tr.keywordAt(idx-1, "МЕЖДУ", "BETWEEN") {
		return idx - 2
	}
	if tr.dateFieldAt(idx-4) && !tr.registerFieldAt(idx-4) &&
		tr.keywordAt(idx-3, "МЕЖДУ", "BETWEEN") &&
		tr.timeParamAt(idx-2) &&
		tr.keywordAt(idx-1, "И", "AND") {
		return idx - 4
	}
	return -1
}

// Обе границы должны быть отдельными параметрами, хотя бы один — time.Time.
// Только валидная RFC3339-строка второй границы может разделить UTC-ключ с ним.
// Решение общее для колонки и обеих границ, чтобы не смешать три формата.
func (tr *translator) sqliteRegisterDateBetweenField(idx int) int {
	for _, first := range []int{idx, idx - 2} {
		field, last := first-2, first+2
		if !tr.dateFieldAt(field) || !tr.registerFieldAt(field) ||
			!tr.keywordAt(first-1, "МЕЖДУ", "BETWEEN") || !tr.keywordAt(first+1, "И", "AND") ||
			!tr.dateBoundaryParamAt(first) || !tr.dateBoundaryParamAt(last) ||
			(!tr.timeParamAt(first) && !tr.timeParamAt(last)) {
			continue
		}
		// Арифметика, вызов функции и иные выражения после верхней границы
		// не являются прямым BETWEEN двух параметров.
		if last+1 >= len(tr.tokens) {
			continue
		}
		next := tr.tokens[last+1]
		switch next.kind {
		case tEOF, tRParen, tComma:
			return field
		case tIdent:
			if kw, ok := sqlKW(next.val); ok {
				switch kw {
				case "AND", "OR", "GROUP", "HAVING", "ORDER", "UNION", "LIMIT",
					"WHEN", "THEN", "ELSE", "END", "AS", "FROM", "WHERE",
					"INNER", "LEFT", "RIGHT", "FULL", "CROSS", "JOIN", "ASC", "DESC":
					return field
				}
			}
		}
	}
	return -1
}

func (tr *translator) dateBoundaryParamAt(idx int) bool {
	if tr.timeParamAt(idx) {
		return true
	}
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tParam {
		return false
	}
	value, ok := tr.paramValues[tr.tokens[idx].val].(string)
	if !ok {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

func (tr *translator) addSQLiteDateParam(name string, register bool) string {
	format := func(t time.Time) string {
		if register {
			return storage.SQLiteDateComparisonKey(t)
		}
		return t.UTC().Format(time.RFC3339)
	}
	var value any
	if items, ok := tr.paramValues[name].([]any); ok {
		return tr.addSQLiteDateList(items)
	}
	switch v := tr.paramValues[name].(type) {
	case string:
		value = v
		if register {
			// Строковая граница уже проверена в dateBoundaryParamAt.
			t, _ := time.Parse(time.RFC3339Nano, v)
			value = storage.SQLiteDateComparisonKey(t)
		}
	case time.Time:
		value = format(v)
	case *time.Time:
		if v != nil {
			value = format(*v)
		}
	}
	tr.args = append(tr.args, value)
	return dialectOrDefault(tr.opts.Dialect).Placeholder(len(tr.args))
}

// uuidParamComparedToStringField: на PostgreSQL параметр — строка, похожая на
// UUID (или список таких), а сравнивается он со строковым полем: «Р.Объект =
// &Объект», «&Объект = Р.Объект», «Р.Объект В (&Объекты)». Так хранят ссылки
// внешней системы (реестр соответствий). Обычное приведение «::uuid» давало
// «text = uuid» (ivanarama/onebase#1981) — здесь параметр уходит текстом.
func (tr *translator) uuidParamComparedToStringField(idx int) bool {
	if dialectOrDefault(tr.opts.Dialect).Name() != "postgres" || idx < 0 || idx >= len(tr.tokens) ||
		tr.tokens[idx].kind != tParam || !uuidLikeParam(tr.paramValues[tr.tokens[idx].val]) {
		return false
	}
	if tr.paramFieldTypeAt(idx-2) == metadata.FieldTypeString && tr.comparisonOpAt(idx-1) {
		return true
	}
	if idx >= 1 && tr.tokens[idx-1].kind == tLParen && tr.keywordAt(idx-2, "В", "IN") &&
		tr.paramFieldTypeAt(idx-3) == metadata.FieldTypeString {
		return true
	}
	if !tr.comparisonOpAt(idx + 1) {
		return false
	}
	field := idx + 2
	if field+2 < len(tr.tokens) && tr.tokens[field+1].kind == tDot {
		field += 2
	}
	return tr.paramFieldTypeAt(field) == metadata.FieldTypeString
}

// paramFieldTypeAt accepts the last token of a direct field expression. A local
// qualifier shadows outer SELECTs even when the requested field is unknown.
// Names, suffixes and types from unrelated sources never supply a missing type.
func (tr *translator) paramFieldTypeAt(idx int) metadata.FieldType {
	if idx+1 < len(tr.tokens) && idx >= 0 && tr.tokens[idx+1].kind == tDot {
		return ""
	}
	return tr.paramFieldTypeAtEnd(idx)
}

func (tr *translator) paramFieldTypeAtEnd(idx int) metadata.FieldType {
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tIdent {
		return ""
	}
	scopeID, ok := tr.sourceCtx.scopeIDAt(idx)
	if !ok {
		return ""
	}
	name := lowerFast(tr.tokens[idx].val)
	if idx >= 2 && tr.tokens[idx-1].kind == tDot && tr.tokens[idx-2].kind == tIdent {
		if idx >= 3 && tr.tokens[idx-3].kind == tDot {
			return tr.parameterReferenceAttributeType(tr.paramFieldTypeAtEnd(idx-2), name)
		}
		qualifier := lowerFast(tr.tokens[idx-2].val)
		for scopeID >= 0 {
			scope := tr.sourceCtx.scopes[scopeID]
			_, source := scope.qualifiers[qualifier]
			_, derived := scope.derivedAliases[qualifier]
			if source || derived {
				if typ, known := tr.paramQualifiedTypes[scopeID][qualifier][name]; known {
					return typ
				}
				return parameterSystemRefType(scope, qualifier, name)
			}
			if typ, known := tr.paramQualifiedTypes[scopeID][scope.mainTable][qualifier]; known && metadata.IsReference(typ) {
				return tr.parameterReferenceAttributeType(typ, name)
			}
			scopeID = scope.parent
		}
		return ""
	}
	if typ, known := tr.paramColTypes[scopeID][name]; known {
		return typ
	}
	scope := tr.sourceCtx.scopes[scopeID]
	return parameterSystemRefType(scope, scope.mainTable, name)
}

func (tr *translator) parameterReferenceAttributeType(reference metadata.FieldType, name string) metadata.FieldType {
	if !metadata.IsReference(reference) {
		return ""
	}
	for _, entity := range tr.opts.Entities {
		if strings.EqualFold(entity.Name, metadata.RefName(reference)) {
			for _, field := range entity.Fields {
				if strings.EqualFold(field.Name, name) {
					return field.Type
				}
			}
			if isReferenceName(name) {
				return reference
			}
			return ""
		}
	}
	return ""
}

func parameterSystemRefType(scope sourceScope, qualifier, name string) metadata.FieldType {
	class := scope.qualifiers[qualifier]
	if (class == sourceClassEntity && isReferenceName(name)) ||
		(class == sourceClassRegister && name == "регистратор") {
		return metadata.FieldType("reference:system")
	}
	return ""
}

func (tr *translator) emptyRefParamAt(idx int) bool {
	op, field := idx-1, idx-2
	if !tr.comparisonOpAt(op) {
		op, field = idx+1, idx+2
		if !tr.comparisonOpAt(op) {
			return false
		}
		// The resolver expects the final token, including reference navigation.
		for field+2 < len(tr.tokens) && tr.tokens[field].kind == tIdent &&
			tr.tokens[field+1].kind == tDot && tr.tokens[field+2].kind == tIdent {
			field += 2
		}
	}
	switch tr.tokens[op].val {
	case "=", "<>", "!=":
		return emptyStringAgainstRef(dialectOrDefault(tr.opts.Dialect),
			tr.paramValues[tr.tokens[idx].val], tr.paramFieldTypeAt(field))
	}
	return false
}

func uuidLikeParam(v any) bool {
	switch v := v.(type) {
	case string:
		return isUUID(v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && isUUID(s) {
				return true
			}
		}
	}
	return false
}

// addTextParam — параметр с приведением «::text» и своим номером: тот же
// параметр в другом месте запроса может сравниваться со ссылкой как uuid.
func (tr *translator) addTextParam(name string) string {
	d := dialectOrDefault(tr.opts.Dialect)
	items, isList := tr.paramValues[name].([]any)
	if !isList {
		items = []any{tr.paramValues[name]}
	}
	var placeholders []string
	for _, item := range items {
		if item == nil {
			continue
		}
		tr.args = append(tr.args, item)
		placeholders = append(placeholders, d.Placeholder(len(tr.args))+"::text")
	}
	if len(placeholders) == 0 {
		return "NULL"
	}
	return strings.Join(placeholders, ", ")
}

func (tr *translator) dateFieldAt(idx int) bool {
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tIdent {
		return false
	}
	if tr.registerFieldAt(idx) {
		typ, _, known := tr.columnTypeAt(idx, lowerFast(tr.tokens[idx].val), tr.columnQualifierAt(idx))
		return known && typ == metadata.FieldTypeDate
	}
	return tr.colTypes[lowerFast(tr.tokens[idx].val)] == metadata.FieldTypeDate
}

// Общий ключ даты нужен при прямом сравнении регистра с параметром-моментом
// или с датой объекта, записанной в другом формате SQLite.
func (tr *translator) sqliteRegisterDateComparisonAt(idx int) bool {
	if tr.mixedDateColumns[idx] {
		return true
	}
	if !tr.dateFieldAt(idx) || !tr.registerFieldAt(idx) {
		return false
	}
	start := idx
	for start >= 2 && tr.tokens[start-1].kind == tDot && tr.tokens[start-2].kind == tIdent {
		start -= 2
	}
	for _, param := range []int{idx + 2, idx + 4, start - 2} {
		if tr.sqliteDateParamField(param) == idx {
			return true
		}
	}
	_, grouped := tr.registerDateOperands[idx]
	return grouped
}

// registerFieldAt — поле в позиции idx принадлежит источнику-регистру: по
// квалификатору «Р.Поле» или, без квалификатора, по главному источнику SELECT.
// Путь через ссылку («Р.Мастер.Поле») ведёт к объекту и регистром не считается.
func (tr *translator) registerFieldAt(idx int) bool {
	if idx >= 2 && tr.tokens[idx-1].kind == tDot && tr.tokens[idx-2].kind == tIdent {
		if idx >= 3 && tr.tokens[idx-3].kind == tDot {
			// В Р.Мастер.Поле имя Мастер — ссылочный реквизит, даже если
			// другой источник SELECT использует его как свой алиас.
			return false
		}
		qualifier := lowerFast(tr.tokens[idx-2].val)
		scope, ok := tr.sourceCtx.qualifierScopeAt(idx, qualifier)
		if !ok {
			return false
		}
		class, known := scope.qualifiers[qualifier]
		return known && class == sourceClassRegister
	}
	scope, ok := tr.sourceCtx.scopeAt(idx)
	return ok && scope.main == sourceClassRegister
}

func (tr *translator) timeParamAt(idx int) bool {
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tParam {
		return false
	}
	switch tr.paramValues[tr.tokens[idx].val].(type) {
	case time.Time, *time.Time:
		return true
	default:
		return false
	}
}

func (tr *translator) comparisonOpAt(idx int) bool {
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tOp {
		return false
	}
	switch tr.tokens[idx].val {
	case "=", "<>", "!=", "<", "<=", ">", ">=":
		return true
	default:
		return false
	}
}

func (tr *translator) keywordAt(idx int, names ...string) bool {
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tIdent {
		return false
	}
	got := upperFast(tr.tokens[idx].val)
	for _, name := range names {
		if got == name {
			return true
		}
	}
	return false
}

// qualifyOwn префиксует собственную колонку основной таблицы её именем/алиасом,
// когда активны авто-JOIN'ы (п.48) — иначе одноимённая колонка присоединённого
// каталога вызывает ambiguous column. Неизвестные идентификаторы не трогаем.
func (tr *translator) qualifyOwn(col, lower string) string {
	idx := tr.pos - 1
	if tr.sourceCtx.isOutputAliasAt(idx, lower) || tr.inUnionOrder() {
		return col
	}
	if len(tr.refDims) > 0 {
		if _, source, known := tr.columnSourceAt(idx, lower, ""); known {
			if source.qualifier != "" {
				return source.qualifier + "." + col
			}
			if source.generatedAlias != "" {
				return source.generatedAlias + "." + col
			}
		}
	}
	return col
}

// qualifyReference квалифицирует виртуальное поле Ссылка/Reference/Ref по
// основному источнику именно текущего SELECT-scope. Выходные алиасы обрабатываются
// отдельно: глобальная tr.aliases не должна влиять на вложенные/UNION SELECT.
func (tr *translator) qualifyReference(col string) string {
	if tr.inUnionOrder() {
		return col
	}
	scope, ok := tr.sourceCtx.scopeAt(tr.pos - 1)
	if !ok || scope.mainTable == "" {
		return col
	}
	if len(tr.refDims) == 0 && scope.sourceCount < 2 {
		// Preserve explicit qualification when another SELECT has an auto-JOIN,
		// without borrowing its reference metadata for navigation.
		hasRefJoin := false
		for _, state := range tr.selectStates {
			if len(state.refDims) > 0 {
				hasRefJoin = true
				break
			}
		}
		if !hasRefJoin {
			return col
		}
	}
	return scope.mainTable + "." + col
}

func (tr *translator) inUnionOrder() bool {
	for depth := tr.parenDepth; depth >= 0; depth-- {
		if tr.unionOrders[depth] {
			return true
		}
	}
	return false
}

func isReferenceName(lower string) bool {
	return lower == "ссылка" || lower == "reference" || lower == "ref"
}

// emitOwnColumn эмитит неквалифицированную собственную колонку с учётом п.48/п.49.
func (tr *translator) emitOwnColumn(col, lower string) {
	col = tr.qualifyOwn(col, lower)
	if tr.sqliteRegisterDateComparisonAt(tr.pos - 1) {
		tr.emit("ob_utc_datetime(" + col + ")")
		return
	}
	if tr.needsNumberCast(lower) {
		tr.emit("CAST(" + col + " AS NUMERIC)")
		return
	}
	if tr.needsEmptyTextCoalesce(lower, "") {
		tr.emit("COALESCE(" + col + ", '')")
		return
	}
	tr.emit(col)
}

// needsEmptyTextCoalesce — нужно ли трактовать незаполненное значение колонки как
// ПУСТУЮ СТРОКУ в сравнении на равенство/неравенство.
//
// Незаполненный реквизит в прикладной модели — пустое значение, а не «неизвестно»:
// `Состояние <> "Завершено"` для записи без состояния истинно. В SQL же
// NULL <> 'Завершено' даёт NULL, и такие записи молча выпадали из отбора — ровно
// те, ради которых пишут отчёты «что висит». Обёртка возвращает сравнению
// ожидаемый смысл; заодно `Поле = ""` начинает находить незаполненные:
//
//	COALESCE(состояние, '') <> 'Завершено'
//
// (Литерал пустой строки стоит блоком кода намеренно: в обычной строке
// док-комментария gofmt заменяет две одиночные кавычки одной типографской.)
//
// Границы намеренные:
//   - только строка и перечисление. У числа пустое значение — 0, и текущее
//     поведение (NULL не попадает в `<> 0`) уже совпадает с прикладным смыслом;
//     COALESCE там только помешал бы индексу. Дата и булево — по той же причине.
//   - только рядом с «=», «<>», «!=»: колонка в списке выборки, в ГРУППИРОВАТЬ и
//     в УПОРЯДОЧИТЬ остаётся собой, и NULL в выводе не подменяется пустой строкой.
//   - алиас вывода (КАК ...) не колонка, его не трогаем.
//   - секцию ИЗ не трогаем: единственное сравнение там — условие соединения
//     (ПО), а обёртка склеила бы в нём все незаполненные строки друг с другом.
//     Неквалифицированная колонка в этой секции и так уходит в SQL как есть,
//     так что правило одинаково для обеих записей.
//   - присоединённые источники: только ГДЕ и сравнение с литералом/параметром;
//     присоединённое поле в сравнении между колонками не получает COALESCE.
//     Для полей главного источника прежнее правило COALESCE действует и в
//     сравнении между его колонками. Секцию ПО правило не охватывает.
//
// Секция берётся из пред-скана (sourceCtx), а не из бегущей tr.section. Бегущая —
// одно поле на весь запрос: подзапрос в ИЗ переключает её своим ГДЕ и обратно уже
// не возвращает, поэтому все последующие ПО оказывались под обёрткой — ровно тот
// склеенный JOIN, ради которого секция ИЗ и выведена из-под правила. Пред-скан
// ведёт секцию отдельно для каждого SELECT-кадра и снимает кадр на закрывающей
// скобке, так что после подзапроса секция снова ИЗ.
//
// qualifier — квалификатор колонки (алиас.поле), пустая строка для колонки без
// него. Запись с квалификатором занимает три токена, поэтому оператор слева
// стоит не вплотную к имени поля.
func (tr *translator) needsEmptyTextCoalesce(lower, qualifier string) bool {
	idx := tr.pos - 1
	if tr.sourceCtx.isOutputAliasAt(idx, lower) {
		return false
	}
	if tr.sourceCtx.sectionAt(idx) == sectionFrom {
		return false
	}
	t, _, known := tr.columnTypeAt(idx, lower, qualifier)
	if !known || (t != metadata.FieldTypeString && !metadata.IsEnum(t)) {
		return false
	}
	// Расширение на присоединённый источник разрешено только в ГДЕ и
	// при сравнении с литералом/параметром. Колонка = колонка может быть
	// соединением через запятую: NULL с NULL там по-прежнему не совпадает.
	if !tr.isMainSourceColumn(idx, qualifier) &&
		(tr.sourceCtx.sectionAt(idx) != sectionWhere || !tr.textComparisons[idx]) {
		return false
	}
	if tr.textEqIndex[idx] {
		return false
	}
	left := idx - 1
	if qualifier != "" {
		left = idx - 3 // <оператор> алиас . поле
	}
	return tr.equalityOpAt(idx+1) || tr.equalityOpAt(left)
}

// isMainSourceColumn сохраняет прежнюю границу вне доказанного расширения
// ГДЕ. Источник и его тип определяются отдельно по columnSources.
func (tr *translator) isMainSourceColumn(idx int, qualifier string) bool {
	scope, ok := tr.sourceCtx.scopeAt(idx)
	if !ok {
		return false
	}
	_, source, known := tr.columnSourceAt(idx, lowerFast(tr.tokens[idx].val), qualifier)
	return known && source.tokenPos == scope.mainSourcePos
}

func (tr *translator) equalityOpAt(idx int) bool {
	if idx < 0 || idx >= len(tr.tokens) || tr.tokens[idx].kind != tOp {
		return false
	}
	switch tr.tokens[idx].val {
	case "=", "<>", "!=":
		return true
	default:
		return false
	}
}

// emitQualifiedColumn эмитит колонку после точки (алиас.поле). Для number на
// SQLite оборачивает весь `алиас.поле` в CAST, для текстового поля в сравнении —
// в COALESCE; в обоих случаях забирает уже эмитнутые алиас и "." из tr.parts
// (build() не ставит пробелов вокруг точки).
//
// Обёртки обязаны совпадать с теми, что ставит emitOwnColumn для колонки ТОГО ЖЕ
// источника: один и тот же отбор, записанный с алиасом основного источника и без
// него, обязан возвращать один и тот же набор строк. Разойдись они — к потере
// записей добавилась бы непоследовательность, а алиас в запросе с соединением
// обязателен.
func (tr *translator) emitQualifiedColumn(col, lower string) {
	if len(tr.parts) >= 2 && tr.parts[len(tr.parts)-1] == "." {
		if tr.sqliteRegisterDateComparisonAt(tr.pos - 1) {
			tr.emit("ob_utc_datetime(" + tr.takeQualifier() + col + ")")
			return
		}
		if tr.needsNumberCast(lower) {
			tr.emit("CAST(" + tr.takeQualifier() + col + " AS NUMERIC)")
			return
		}
		if tr.needsEmptyTextCoalesce(lower, tr.parts[len(tr.parts)-2]) {
			tr.emit("COALESCE(" + tr.takeQualifier() + col + ", '')")
			return
		}
	}
	tr.emit(col)
	tr.emitDerivedReferenceAlias(col, lower)
}

// emitDerivedReferenceAlias сохраняет логическое имя простой ссылочной
// проекции производной таблицы. Без КАК SQL называет её физической колонкой
// *_id, тогда как внешний SELECT обращается к логическому имени поля.
// Прозрачные скобки получают AS после всего выражения. Явные алиасы,
// составные выражения и проекции вне FROM/JOIN-подзапросов не меняются.
func (tr *translator) emitDerivedReferenceAlias(col, lower string) {
	// Hashed reference columns no longer carry a literal _id suffix. Match
	// the same physical name as metadata.ColumnName before exporting the alias.
	if col == lower || (!strings.HasSuffix(col, "_id") && col != metadata.SQLIdent(lower+"_id")) {
		return
	}
	pos := tr.pos - 1
	scope, ok := tr.sourceCtx.scopeAt(pos)
	if !ok || !tr.sourceCtx.scopes[scope.unionFirst].derivedProjection {
		return
	}
	start := pos
	for start >= 2 && tr.tokens[start-1].kind == tDot && tr.tokens[start-2].kind == tIdent {
		start -= 2
	}
	_, end, whole := tr.transparentSelectItem(start, tr.pos)
	if !whole {
		return
	}
	if kw, ok := sqlKW(tr.tokens[end].val); ok && kw == "AS" {
		return
	}
	if end > tr.pos {
		if tr.derivedAs == nil {
			tr.derivedAs = map[int]string{}
		}
		tr.derivedAs[end-1] = lower
		return
	}
	tr.emit("AS")
	tr.emit(lower)
}

func (tr *translator) emitRefAttrColumn(col string, fieldType metadata.FieldType) {
	if len(tr.parts) >= 2 && tr.parts[len(tr.parts)-1] == "." && tr.sqliteRegisterDateComparisonAt(tr.pos-1) {
		tr.emit("ob_utc_datetime(" + tr.takeQualifier() + col + ")")
		return
	}
	if len(tr.parts) >= 2 && tr.parts[len(tr.parts)-1] == "." && tr.needsNumberCastForType(fieldType) {
		tr.emit("CAST(" + tr.takeQualifier() + col + " AS NUMERIC)")
		return
	}
	tr.emit(col)
}

// takeQualifier снимает с вывода уже эмитнутые «алиас .» и возвращает их текстом:
// обёртка ставится вокруг всего `алиас.поле`, а не вокруг одного имени поля.
func (tr *translator) takeQualifier() string {
	alias := tr.parts[len(tr.parts)-2]
	tr.parts = tr.parts[:len(tr.parts)-2]
	return alias + "."
}

// preScanMainTable заранее (до основного прохода) находит имя основной таблицы
// или её алиас (КАК/AS). Нужно для п.48: колонки секции ВЫБРАТЬ эмитятся раньше
// ИЗ, поэтому без пред-скана mainTable там ещё пуст и квалификация не сработала бы.
// Для VT-источника возвращает "" (внешний запрос работает по логическим алиасам).
func preScanMainTable(tokens []tok) string {
	for i := 0; i+2 < len(tokens); i++ {
		t := tokens[i]
		if t.kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		upper := upperFast(t.val)
		if !isSourceType(upper) {
			continue
		}
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			return ""
		}
		table := sourceToTable(upper, tokens[i+2].val)
		if j := i + 3; j+1 < len(tokens) && tokens[j].kind == tIdent {
			if u := upperFast(tokens[j].val); u == "КАК" || u == "AS" {
				if tokens[j+1].kind == tIdent {
					return lowerFast(tokens[j+1].val)
				}
			}
		}
		return table
	}
	return ""
}

// preScanSourceContext определяет по каждому SELECT-scope, какие квалификаторы
// относятся к регистрам, а какие — к документам/справочникам. Это нужно до
// основного прохода, потому что SELECT транслируется раньше FROM, а русские
// имена системных колонок регистра (Период, Регистратор, ...) совпадают с
// допустимыми прикладными полями сущностей. Scope привязан к токенам, а не
// только к глубине скобок: Период внутри Год(Период) остаётся в родительском
// SELECT, а SELECT-подзапрос получает собственный main/aliases.
func preScanSourceContext(tokens []tok) sourceContext {
	return preScanSourceContextWithOpts(tokens, CompileOpts{})
}

func preScanSourceContextWithOpts(tokens []tok, opts CompileOpts) sourceContext {
	ctx := sourceContext{
		sources:      map[int]sourcePosition{},
		tokenScope:   make([]int, len(tokens)),
		tokenSection: make([]querySection, len(tokens)),
		tokenDepth:   make([]int, len(tokens)),
	}
	for i := range ctx.tokenScope {
		ctx.tokenScope[i] = -1
		ctx.tokenSection[i] = sectionOther
	}
	type scopeFrame struct {
		id    int
		depth int
	}
	var active []scopeFrame
	var sections []querySection
	depth := 0

	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		ctx.tokenDepth[i] = depth
		// Reuse keyword classification across the scope, section and source scans.
		kw, keyword := "", false
		if t.kind == tIdent {
			kw, keyword = sqlKW(t.val)
			if keyword && kw == "SELECT" {
				// UNION starts a sibling SELECT at the same depth; nested SELECT
				// keeps every shallower parent frame active.
				unionFirst := len(ctx.scopes)
				if len(active) > 0 && active[len(active)-1].depth == depth {
					unionFirst = ctx.scopes[active[len(active)-1].id].unionFirst
				}
				for len(active) > 0 && active[len(active)-1].depth >= depth {
					active = active[:len(active)-1]
				}
				parent := -1
				if len(active) > 0 {
					parent = active[len(active)-1].id
				}
				scopeID := len(ctx.scopes)
				ctx.scopes = append(ctx.scopes, sourceScope{
					parent:          parent,
					mainSourcePos:   -1,
					entities:        map[string]sourceEntity{},
					unionFirst:      unionFirst,
					qualifiers:      map[string]sourceClass{},
					derivedAliases:  map[string]int{},
					wildcardColumns: map[string]map[string]string{},
					outputAliases:   map[string]struct{}{},
					refAliases:      map[string]struct{}{},
					physicalCols:    map[string]map[string]string{},
				})
				sections = append(sections, sectionSelect)
				active = append(active, scopeFrame{id: scopeID, depth: depth})
			}
		}
		if len(active) > 0 {
			frame := active[len(active)-1]
			scopeID := frame.id
			// EXTRACT(YEAR FROM ...) содержит SQL-слово FROM внутри выражения.
			// Секцию SELECT меняют только ключевые слова на глубине самого SELECT.
			if t.kind == tIdent && depth == frame.depth {
				if keyword {
					switch kw {
					case "SELECT":
						sections[scopeID] = sectionSelect
					case "FROM":
						sections[scopeID] = sectionFrom
					case "WHERE":
						sections[scopeID] = sectionWhere
					case "GROUP":
						sections[scopeID] = sectionGroupBy
					case "ORDER":
						sections[scopeID] = sectionOrderBy
					case "HAVING":
						sections[scopeID] = sectionHaving
					}
				}
			}
			ctx.tokenScope[i] = scopeID
			ctx.tokenSection[i] = sections[scopeID]
			if sections[scopeID] == sectionSelect && t.kind == tIdent && depth == frame.depth {
				if keyword && kw == "AS" &&
					i+1 < len(tokens) && tokens[i+1].kind == tIdent {
					alias := lowerFast(tokens[i+1].val)
					ctx.scopes[scopeID].outputAliases[alias] = struct{}{}
					if isReferenceName(alias) {
						ctx.scopes[scopeID].refAliases[alias] = struct{}{}
					}
				}
			}
		}

		// Производная таблица в FROM/JOIN сама является источником текущего
		// SELECT. Без этого следующий обычный JOIN ошибочно становился mainTable.
		if t.kind == tIdent && len(active) > 0 {
			if keyword && (kw == "FROM" || kw == "JOIN") &&
				i+2 < len(tokens) && tokens[i+1].kind == tLParen &&
				tokens[i+2].kind == tIdent {
				if nestedKW, nested := sqlKW(tokens[i+2].val); nested && nestedKW == "SELECT" {
					scope := &ctx.scopes[active[len(active)-1].id]
					isMain := scope.sourceCount == 0
					scope.sourceCount++
					position := sourcePosition{scopeID: active[len(active)-1].id, main: isMain}
					if isMain {
						scope.mainSourcePos = i
					}
					nesting := 0
					for j := i + 1; j < len(tokens); j++ {
						switch tokens[j].kind {
						case tLParen:
							nesting++
						case tRParen:
							nesting--
							if nesting == 0 {
								aliasPos := j + 1
								if aliasPos+1 < len(tokens) && tokens[aliasPos].kind == tIdent {
									aliasUpper := upperFast(tokens[aliasPos].val)
									if (aliasUpper == "КАК" || aliasUpper == "AS") && tokens[aliasPos+1].kind == tIdent {
										alias := lowerFast(tokens[aliasPos+1].val)
										position.alias = alias
										if isMain {
											scope.mainTable = alias
										}
									}
								}
								j = len(tokens)
							}
						}
					}
					ctx.sources[i+1] = position
				}
			}
		}

		if i+2 >= len(tokens) {
			switch t.kind {
			case tLParen:
				depth++
			case tRParen:
				for len(active) > 0 && active[len(active)-1].depth >= depth {
					active = active[:len(active)-1]
				}
				if depth > 0 {
					depth--
				}
			}
			continue
		}
		if tokens[i].kind != tIdent {
			switch t.kind {
			case tLParen:
				depth++
			case tRParen:
				for len(active) > 0 && active[len(active)-1].depth >= depth {
					active = active[:len(active)-1]
				}
				if depth > 0 {
					depth--
				}
			}
			continue
		}
		if len(active) == 0 || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		typeUpper := upperFast(tokens[i].val)
		if !isSourceType(typeUpper) {
			continue
		}
		scope := &ctx.scopes[active[len(active)-1].id]
		isMain := scope.sourceCount == 0
		scope.sourceCount++
		ctx.sources[i] = sourcePosition{scopeID: active[len(active)-1].id, main: isMain, alias: sourceToTable(typeUpper, tokens[i+2].val)}

		class := sourceClassEntity
		if isAccumRegType(typeUpper) || isInfoRegType(typeUpper) || isAccountRegType(typeUpper) {
			class = sourceClassRegister
		}
		if scope.main == sourceClassUnknown {
			scope.main = class
		}
		if isMain {
			scope.mainSourcePos = i
			scope.mainColTypes = sourceColumnTypes(typeUpper, tokens[i+2].val, opts)
			// Виртуальная таблица эмитится как подзапрос со специальным алиасом,
			// который здесь не вычисляем. Для обычного источника сохраняем имя,
			// чтобы bare-Ссылка квалифицировалась в своём SELECT-scope.
			if i+3 >= len(tokens) || tokens[i+3].kind != tDot {
				scope.mainTable = sourceToTable(typeUpper, tokens[i+2].val)
			}
		}

		// Обычная таблица экспортирует физические имена ссылок через *,
		// виртуальная таблица уже задаёт логические SQL-алиасы.
		virtual := i+3 < len(tokens) && tokens[i+3].kind == tDot
		wildcardColumns := sourceWildcardColumns(typeUpper, tokens[i+2].val, virtual, opts)

		entityName := lowerFast(tokens[i+2].val)
		scope.wildcardColumns[entityName] = wildcardColumns
		scope.wildcardColumns[sourceToTable(typeUpper, tokens[i+2].val)] = wildcardColumns
		scope.qualifiers[entityName] = class
		scope.qualifiers[sourceToTable(typeUpper, tokens[i+2].val)] = class
		// Колонки обычного источника; у виртуальной таблицы (Тип.Имя.ВТ(...))
		// подзапрос сам называет колонки логическими именами.
		var physCols map[string]string
		if i+3 >= len(tokens) || tokens[i+3].kind != tDot {
			physCols = sourcePhysicalColumns(typeUpper, tokens[i+2].val, opts)
			if physCols != nil {
				scope.physicalCols[entityName] = physCols
				scope.physicalCols[sourceToTable(typeUpper, tokens[i+2].val)] = physCols
			}
		}
		// Для источника-объекта запоминаем вид и собственные реквизиты: по ним
		// решается системный алиас (#1436). Регистрам это не нужно — у них свой
		// механизм по классу источника.
		var entityInfo *sourceEntity
		if class == sourceClassEntity {
			if info, found := scopeEntityInfo(tokens[i+2].val, opts); found {
				entityInfo = &info
				if isMain {
					scope.refEntities = scopeReferenceEntities(tokens[i+2].val, opts)
				}
				scope.entities[entityName] = info
				scope.entities[sourceToTable(typeUpper, tokens[i+2].val)] = info
			}
		}

		// У обычного источника КАК/AS следует сразу за именем сущности.
		aliasPos := i + 3
		if aliasPos+1 < len(tokens) && tokens[aliasPos].kind == tIdent {
			aliasUpper := upperFast(tokens[aliasPos].val)
			if (aliasUpper == "КАК" || aliasUpper == "AS") && tokens[aliasPos+1].kind == tIdent {
				alias := lowerFast(tokens[aliasPos+1].val)
				position := ctx.sources[i]
				position.alias = alias
				ctx.sources[i] = position
				scope.qualifiers[alias] = class
				scope.wildcardColumns[alias] = wildcardColumns
				if entityInfo != nil {
					scope.entities[alias] = *entityInfo
				}
				if physCols != nil {
					scope.physicalCols[alias] = physCols
				}
				if isMain {
					scope.mainTable = alias
				}
				continue
			}
		}

		// У виртуальной таблицы пользовательский алиас находится после списка
		// аргументов: Регистр.X.Остатки(...) КАК Р.
		if i+5 >= len(tokens) || tokens[i+3].kind != tDot || tokens[i+5].kind != tLParen {
			continue
		}
		depth := 0
		for j := i + 5; j < len(tokens); j++ {
			switch tokens[j].kind {
			case tLParen:
				depth++
			case tRParen:
				depth--
				if depth == 0 {
					aliasPos = j + 1
					if aliasPos+1 < len(tokens) && tokens[aliasPos].kind == tIdent {
						aliasUpper := upperFast(tokens[aliasPos].val)
						if (aliasUpper == "КАК" || aliasUpper == "AS") && tokens[aliasPos+1].kind == tIdent {
							alias := lowerFast(tokens[aliasPos+1].val)
							scope.qualifiers[alias] = class
							scope.wildcardColumns[alias] = wildcardColumns
							if isMain {
								scope.mainTable = alias
							}
						}
					}
					j = len(tokens)
				}
			}
		}
	}
	linkDerivedSourceScopes(tokens, &ctx)
	return ctx
}

func linkDerivedSourceScopes(tokens []tok, ctx *sourceContext) {
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind != tIdent || tokens[i+1].kind != tLParen || tokens[i+2].kind != tIdent {
			continue
		}
		kw, ok := sqlKW(tokens[i].val)
		if !ok || (kw != "FROM" && kw != "JOIN") {
			continue
		}
		nestedKW, ok := sqlKW(tokens[i+2].val)
		if !ok || nestedKW != "SELECT" {
			continue
		}
		parentID, parentOK := ctx.scopeIDAt(i)
		childID, childOK := ctx.scopeIDAt(i + 2)
		if !parentOK || !childOK || parentID == childID {
			continue
		}

		nesting := 0
		for j := i + 1; j < len(tokens); j++ {
			switch tokens[j].kind {
			case tLParen:
				nesting++
			case tRParen:
				nesting--
				if nesting != 0 {
					continue
				}
				aliasPos := j + 1
				if aliasPos+1 < len(tokens) && tokens[aliasPos].kind == tIdent {
					aliasKW, aliasOK := sqlKW(tokens[aliasPos].val)
					if aliasOK && aliasKW == "AS" && tokens[aliasPos+1].kind == tIdent {
						alias := lowerFast(tokens[aliasPos+1].val)
						ctx.scopes[parentID].derivedAliases[alias] = childID
						ctx.scopes[childID].derivedProjection = true
					}
				}
				j = len(tokens)
			}
		}
	}
}

func (ctx sourceContext) scopeProjectsSystemColumn(tokens []tok, scopeID int, name string, seen map[int]bool) bool {
	if scopeID < 0 || scopeID >= len(ctx.scopes) || seen[scopeID] {
		return false
	}
	// Явный выходной алиас сохраняет своё имя, даже если в той же
	// проекции есть не переименованная системная колонка или звёздочка.
	if _, explicit := ctx.scopes[scopeID].outputAliases[lowerFast(name)]; explicit {
		return false
	}
	seen[scopeID] = true
	defer delete(seen, scopeID)

	selectPos := -1
	baseDepth := 0
	for i, t := range tokens {
		id, ok := ctx.scopeIDAt(i)
		if !ok || id != scopeID || t.kind != tIdent {
			continue
		}
		if kw, ok := sqlKW(t.val); ok && kw == "SELECT" {
			selectPos = i
			baseDepth = ctx.tokenDepth[i]
			break
		}
	}
	if selectPos < 0 {
		return false
	}

	end := len(tokens)
	for i := selectPos + 1; i < len(tokens); i++ {
		id, ok := ctx.scopeIDAt(i)
		if !ok || id != scopeID || ctx.tokenDepth[i] != baseDepth || tokens[i].kind != tIdent {
			continue
		}
		if kw, ok := sqlKW(tokens[i].val); ok && kw == "FROM" {
			end = i
			break
		}
	}

	exprStart := selectPos + 1
	for i := exprStart; i <= end; i++ {
		if i < end && (tokens[i].kind != tComma || ctx.tokenDepth[i] != baseDepth) {
			continue
		}
		if ctx.projectionIsSystemColumn(tokens, scopeID, baseDepth, exprStart, i, name, seen) {
			return true
		}
		exprStart = i + 1
	}
	return false
}

func (ctx sourceContext) projectionIsSystemColumn(
	tokens []tok,
	scopeID, baseDepth, start, end int,
	name string,
	seen map[int]bool,
) bool {
	for start < end && tokens[start].kind == tIdent {
		if kw, ok := sqlKW(tokens[start].val); ok && (kw == "DISTINCT" || kw == "ALL") {
			start++
			continue
		}
		break
	}
	if start >= end {
		return false
	}

	for i := start; i+1 < end; i++ {
		id, ok := ctx.scopeIDAt(i)
		if !ok || id != scopeID || ctx.tokenDepth[i] != baseDepth || tokens[i].kind != tIdent {
			continue
		}
		if kw, ok := sqlKW(tokens[i].val); ok && kw == "AS" && tokens[i+1].kind == tIdent {
			if !strings.EqualFold(tokens[i+1].val, name) {
				return false
			}
			return ctx.systemColumnIdentifierAt(tokens, i+1, seen)
		}
	}

	start, end = trimProjectionParentheses(tokens, start, end)
	if end-start == 1 && tokens[start].kind == tStar {
		scope := ctx.scopes[scopeID]
		if childID, derived := scope.derivedAliases[scope.mainTable]; derived {
			return ctx.scopeProjectsSystemColumn(tokens, childID, name, seen)
		}
		if _, _, objectAlias := entitySystemColAlias(name); objectAlias {
			_, resolved := scope.entitySystemColumn(scope.mainTable, name)
			return resolved
		}
		return scope.main == sourceClassRegister
	}
	if end-start == 3 && tokens[start].kind == tIdent && tokens[start+1].kind == tDot &&
		tokens[start+2].kind == tStar {
		scope := ctx.scopes[scopeID]
		qualifier := lowerFast(tokens[start].val)
		if class, known := scope.qualifiers[qualifier]; known {
			if _, _, objectAlias := entitySystemColAlias(name); objectAlias {
				_, resolved := scope.entitySystemColumn(qualifier, name)
				return resolved
			}
			return class == sourceClassRegister
		}
		if childID, derived := scope.derivedAliases[qualifier]; derived {
			return ctx.scopeProjectsSystemColumn(tokens, childID, name, seen)
		}
		return false
	}
	if end-start == 1 && tokens[start].kind == tIdent && strings.EqualFold(tokens[start].val, name) {
		return ctx.systemColumnIdentifierAt(tokens, start, seen)
	}
	if end-start == 3 && tokens[start].kind == tIdent && tokens[start+1].kind == tDot &&
		tokens[start+2].kind == tIdent && strings.EqualFold(tokens[start+2].val, name) {
		return ctx.systemColumnIdentifierAt(tokens, start+2, seen)
	}
	if end-start == 5 && tokens[start].kind == tIdent && tokens[start+1].kind == tDot &&
		tokens[start+2].kind == tIdent && tokens[start+3].kind == tDot &&
		tokens[start+4].kind == tIdent && strings.EqualFold(tokens[start+4].val, name) {
		return ctx.systemColumnIdentifierAt(tokens, start+4, seen)
	}
	return false
}

func trimProjectionParentheses(tokens []tok, start, end int) (int, int) {
	for end-start >= 2 && tokens[start].kind == tLParen && tokens[end-1].kind == tRParen {
		nesting := 0
		match := -1
		for i := start; i < end; i++ {
			switch tokens[i].kind {
			case tLParen:
				nesting++
			case tRParen:
				nesting--
				if nesting == 0 {
					match = i
					i = end
				}
			}
		}
		if match != end-1 {
			break
		}
		start++
		end--
	}
	return start, end
}

func (ctx sourceContext) systemColumnIdentifierAt(tokens []tok, tokenPos int, seen map[int]bool) bool {
	if tokenPos < 0 || tokenPos >= len(tokens) || tokens[tokenPos].kind != tIdent {
		return false
	}
	name := tokens[tokenPos].val
	_, registerAlias := systemColAlias(name)
	_, _, objectAlias := entitySystemColAlias(name)
	if !registerAlias && !objectAlias {
		return false
	}
	scopeID, ok := ctx.scopeIDAt(tokenPos)
	if !ok {
		return false
	}
	scope := ctx.scopes[scopeID]
	if tokenPos >= 2 && tokens[tokenPos-1].kind == tDot {
		qualifier := lowerFast(tokens[tokenPos-2].val)
		// Главный переводчик разворачивает один переход по ссылке. Сохраняем
		// то же происхождение колонки для внешней производной таблицы.
		if objectAlias {
			if target, reference := scope.refEntities[qualifier]; reference {
				if tokenPos >= 4 && tokens[tokenPos-3].kind == tDot {
					if lowerFast(tokens[tokenPos-4].val) != scope.mainTable {
						return false
					}
				} else if _, source := scope.qualifiers[qualifier]; source {
					// Обычный квалификатор источника имеет приоритет над ссылкой.
					_, resolved := scope.entitySystemColumn(qualifier, name)
					return resolved
				}
				_, resolved := target.systemColumn(name)
				return resolved
			}
			var found bool
			scope, found = ctx.qualifierScopeAt(tokenPos, qualifier)
			if !found {
				return false
			}
		}
		if class, known := scope.qualifiers[qualifier]; known {
			if class == sourceClassRegister {
				return registerAlias
			}
			_, resolved := scope.entitySystemColumn(qualifier, name)
			return resolved
		}
		if childID, derived := scope.derivedAliases[qualifier]; derived {
			return ctx.scopeProjectsSystemColumn(tokens, childID, name, seen)
		}
		return false
	}
	if childID, derived := scope.derivedAliases[scope.mainTable]; derived {
		return ctx.scopeProjectsSystemColumn(tokens, childID, name, seen)
	}
	if registerAlias && scope.main == sourceClassRegister {
		return true
	}
	_, resolved := scope.entitySystemColumn(scope.mainTable, name)
	return resolved
}

// rewriteGroupingReferenceAliases разворачивает зарезервированный выходной
// алиас Ссылка/Reference/Ref обратно в выражение SELECT при обращении из
// GROUP BY/HAVING. PostgreSQL не разрешает SELECT-алиасы в HAVING, а при
// авто-JOIN оба диалекта могут трактовать id как неоднозначную входную колонку.
// ORDER BY оставляем без изменений: там выходной алиас имеет нужный приоритет.
func rewriteGroupingReferenceAliases(tokens []tok) []tok {
	ctx := preScanSourceContext(tokens)
	expressions := make(map[int][]tok)

	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].kind != tIdent || tokens[i+1].kind != tIdent {
			continue
		}
		kw, ok := sqlKW(tokens[i].val)
		if !ok || kw != "AS" || !isReferenceName(lowerFast(tokens[i+1].val)) {
			continue
		}
		scopeID, ok := ctx.scopeIDAt(i)
		if !ok || ctx.sectionAt(i) != sectionSelect {
			continue
		}
		start := selectExpressionStart(tokens, ctx, scopeID, i)
		if start >= i {
			continue
		}
		expressions[scopeID] = copyGroupingAliasExpression(tokens, ctx, start, i)
	}
	if len(expressions) == 0 {
		return tokens
	}

	out := make([]tok, 0, len(tokens))
	for i, t := range tokens {
		section := ctx.sectionAt(i)
		if t.kind == tIdent && isReferenceName(lowerFast(t.val)) &&
			(section == sectionGroupBy || section == sectionHaving) &&
			(i == 0 || tokens[i-1].kind != tDot) {
			if scopeID, ok := ctx.scopeIDAt(i); ok {
				if expr := expressions[scopeID]; len(expr) > 0 {
					out = append(out, tok{kind: tLParen, val: "("})
					out = append(out, expr...)
					out = append(out, tok{kind: tRParen, val: ")"})
					continue
				}
			}
		}
		out = append(out, t)
	}
	return out
}

func selectExpressionStart(tokens []tok, ctx sourceContext, scopeID, aliasPos int) int {
	nesting := 0
	for i := aliasPos - 1; i >= 0; i-- {
		switch tokens[i].kind {
		case tRParen:
			nesting++
			continue
		case tLParen:
			if nesting > 0 {
				nesting--
				continue
			}
		}
		if nesting != 0 {
			continue
		}
		if id, ok := ctx.scopeIDAt(i); !ok || id != scopeID {
			continue
		}
		if tokens[i].kind == tComma {
			return i + 1
		}
		if tokens[i].kind == tIdent {
			if kw, ok := sqlKW(tokens[i].val); ok && kw == "SELECT" {
				start := i + 1
				if start < aliasPos && tokens[start].kind == tIdent {
					if kw, ok := sqlKW(tokens[start].val); ok && (kw == "DISTINCT" || kw == "ALL") {
						start++
					}
				}
				return start
			}
		}
	}
	return aliasPos
}

func copyGroupingAliasExpression(tokens []tok, ctx sourceContext, start, end int) []tok {
	expr := make([]tok, 0, end-start)
	for i := start; i < end; i++ {
		t := tokens[i]
		if t.kind == tIdent && isReferenceName(lowerFast(t.val)) &&
			(i == start || tokens[i-1].kind != tDot) {
			prevAlias := i > start && tokens[i-1].kind == tIdent &&
				(strings.EqualFold(tokens[i-1].val, "КАК") || strings.EqualFold(tokens[i-1].val, "AS"))
			if !prevAlias && !ctx.isReferenceAliasAt(i, lowerFast(t.val)) {
				if scope, ok := ctx.scopeAt(i); ok && scope.mainTable != "" {
					expr = append(expr,
						tok{kind: tIdent, val: scope.mainTable},
						tok{kind: tDot, val: "."},
					)
				}
			}
		}
		expr = append(expr, t)
	}
	return expr
}

// entitySystemColumnAlias разрешает системную колонку документа или справочника.
// Квалификатор берётся из текста запроса, а для неквалифицированного имени —
// главный источник области. Производная таблица наследует физическое имя
// только от не переименованной проекции. Явные и автоматические JOIN требуют
// префикса: deletion_mark есть у каждой таблицы объекта.
func (tr *translator) entitySystemColumnAlias(name string, prevDot bool) (string, bool) {
	col, _, ok := entitySystemColAlias(name)
	if !ok {
		return "", false
	}
	scope, hasScope := tr.sourceCtx.scopeAt(tr.pos - 1)
	if !hasScope {
		return "", false
	}
	if !prevDot {
		if tr.inUnionOrder() {
			scope = tr.sourceCtx.scopes[scope.unionFirst]
		}
		section := tr.sourceCtx.sectionAt(tr.pos - 1)
		if section == sectionOrderBy || section == sectionGroupBy {
			if _, outputAlias := scope.outputAliases[lowerFast(name)]; outputAlias {
				return "", false
			}
		}
	}
	qualifier := scope.mainTable
	if prevDot && tr.pos >= 3 {
		qualifier = lowerFast(tr.tokens[tr.pos-3].val)
		// Навигация уже заменила исходный квалификатор на alias авто-JOIN.
		// Метаданные цели относятся только к уже эмитированному alias JOIN.
		if rd := tr.findRefDimAt(tr.pos-3, qualifier); rd != nil && len(tr.parts) >= 2 &&
			tr.parts[len(tr.parts)-1] == "." && tr.parts[len(tr.parts)-2] == rd.joinAlias {
			if target, found := scopeEntityInfo(rd.refEntity, tr.opts); found {
				return target.systemColumn(name)
			}
			return "", false
		}
		var found bool
		scope, found = tr.sourceCtx.qualifierScopeAt(tr.pos-1, qualifier)
		if !found {
			return "", false
		}
	}
	if childID, derived := scope.derivedAliases[qualifier]; derived {
		ok = tr.sourceCtx.scopeProjectsSystemColumn(tr.tokens, childID, name, map[int]bool{})
	} else {
		col, ok = scope.entitySystemColumn(qualifier, name)
	}
	if !ok {
		return "", false
	}
	if !prevDot {
		col = tr.qualifyReference(col)
	}
	return col, true
}

// systemColumnAlias разрешает русское имя системной колонки только в контексте
// регистра. Для документов и справочников такое имя является обычным
// прикладным полем и должно остаться кириллическим.
func (tr *translator) systemColumnAlias(name string, prevDot bool) (string, bool) {
	col, ok := systemColAlias(name)
	if !ok {
		return "", false
	}
	scope, hasScope := tr.sourceCtx.scopeAt(tr.pos - 1)
	if !hasScope {
		return "", false
	}
	if !prevDot {
		if tr.inUnionOrder() {
			scope = tr.sourceCtx.scopes[scope.unionFirst]
		}
		section := tr.sourceCtx.sectionAt(tr.pos - 1)
		if section == sectionOrderBy || section == sectionGroupBy {
			if _, outputAlias := scope.outputAliases[lowerFast(name)]; outputAlias {
				return "", false
			}
		}
	}
	if prevDot && tr.pos >= 3 {
		qualifier := lowerFast(tr.tokens[tr.pos-3].val)
		if class, known := scope.qualifiers[qualifier]; known {
			return col, class == sourceClassRegister
		}
		if childID, derived := scope.derivedAliases[qualifier]; derived {
			return col, tr.sourceCtx.scopeProjectsSystemColumn(
				tr.tokens,
				childID,
				name,
				map[int]bool{},
			)
		}
		// Обращение через ссылочное поле регистра ведёт к документу или
		// справочнику, поэтому Регистр.Документ.Период — не системный period.
		if tr.findRefDimAt(tr.pos-3, qualifier) != nil {
			return "", false
		}
	}
	if childID, derived := scope.derivedAliases[scope.mainTable]; derived {
		return col, tr.sourceCtx.scopeProjectsSystemColumn(
			tr.tokens,
			childID,
			name,
			map[int]bool{},
		)
	}
	return col, scope.main == sourceClassRegister
}

// projectionFieldNames extracts identifiers used by SELECT expressions before
// aliases are applied. It deliberately errs on the safe side: qualifiers and
// otherwise harmless identifiers may be included, but an underlying field must
// never be omitted merely because it is wrapped in an expression or renamed.
func projectionFieldNames(tokens []tok) []string {
	type selectFrame struct {
		depth  int
		active bool
	}
	var frames []selectFrame
	depth := 0
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		key := lowerFast(name)
		if name == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, name)
	}
	projectionActive := func() bool {
		for i := len(frames) - 1; i >= 0; i-- {
			if frames[i].active {
				return true
			}
		}
		return false
	}

	for i, t := range tokens {
		switch t.kind {
		case tLParen:
			depth++
			continue
		case tRParen:
			for len(frames) > 0 && frames[len(frames)-1].depth >= depth {
				frames = frames[:len(frames)-1]
			}
			if depth > 0 {
				depth--
			}
			continue
		}
		if t.kind == tIdent {
			kw, isKW := sqlKW(t.val)
			switch kw {
			case "SELECT":
				frames = append(frames, selectFrame{depth: depth, active: true})
				continue
			case "FROM":
				for j := len(frames) - 1; j >= 0; j-- {
					if frames[j].depth == depth && frames[j].active {
						frames[j].active = false
						break
					}
				}
				continue
			}
			if !projectionActive() || isKW {
				continue
			}
			if i > 0 && tokens[i-1].kind == tIdent {
				prev := upperFast(tokens[i-1].val)
				if prev == "КАК" || prev == "AS" {
					continue // output alias, not a source field
				}
			}
			if i+1 < len(tokens) && tokens[i+1].kind == tLParen {
				continue // function name; its arguments are inspected separately
			}
			add(t.val)
			continue
		}
		if t.kind == tStar && projectionActive() {
			add("*")
		}
	}
	return out
}

func expandReferenceProjection(fields []string, dims []refDimInfo) []string {
	out := append([]string(nil), fields...)
	contains := func(name string) bool {
		for _, field := range fields {
			if strings.EqualFold(field, name) {
				return true
			}
		}
		return false
	}
	appendUnique := func(name string) {
		for _, field := range out {
			if strings.EqualFold(field, name) {
				return
			}
		}
		out = append(out, name)
	}
	for _, dim := range dims {
		if !contains(dim.fieldName) {
			continue
		}
		if dim.refIsDoc {
			appendUnique("Номер")
		} else {
			appendUnique("Наименование")
		}
	}
	return out
}

func translate(tokens []tok, opts CompileOpts) (Result, error) {
	if opts.Params == nil {
		opts.Params = map[string]any{}
	}
	projectionFields := projectionFieldNames(tokens)
	projectionPlan := analyzeProjection(tokens)
	// Типы нужно снять до раскрытия функций: после Год(Момент) → EXTRACT/strftime
	// исходная граница аргумента теряется, а локализовать можно только date-момент,
	// не произвольную строку и не будущий localdate (#1243).
	colTypes := buildColTypes(tokens, opts)
	scalarSourceCtx := preScanSourceContextWithOpts(tokens, opts)
	projectionKeys := newProjectionKeyResolver(tokens, opts, scalarSourceCtx)
	scopedColTypes, qualifiedColTypes := buildScalarColumnTypes(tokens, opts, scalarSourceCtx, projectionKeys)
	boolColumns := scopedBoolOutputColumns(tokens, opts, scalarSourceCtx, scopedColTypes, qualifiedColTypes, projectionKeys)
	dateOutputs := simpleProjectionDateOutputs(tokens, projectionPlan, scalarSourceCtx, scopedColTypes, qualifiedColTypes, projectionKeys)
	dateColumns := mergeDateOutputColumns(tokens, projectionPlan, projectionKeys, dateOutputs)
	tokens = rewriteGroupingReferenceAliases(tokens)
	// расширяем НачалоДня/Год/Месяц/ОКР/АБС/ЦЕЛ/... в SQL-эквиваленты
	// до основной трансляции, чтобы остальные шаги ничего не знали о них.
	tokens = rewriteScalarFuncs(tokens, dialectName(opts.Dialect), scopedColTypes, qualifiedColTypes, scalarSourceCtx, 0, opts.Params)
	tokens = rewriteStrftime(tokens, dialectName(opts.Dialect))
	sctx := preScanSourceContextWithOpts(tokens, opts)
	tr := &translator{
		tokens:          tokens,
		params:          map[string]int{},
		paramValues:     opts.Params,
		opts:            opts,
		colMap:          buildColMap(tokens, opts),
		colTypes:        colTypes,
		mainTable:       preScanMainTable(tokens),
		refDims:         preScanRefDims(tokens, opts),
		mainRef:         preScanMainRefSource(tokens, opts),
		sourceCtx:       sctx,
		joinedRefs:      preScanJoinedRefSources(tokens, opts, sctx),
		onSourceAliases: map[int]string{},
		aliases:         map[string]struct{}{},
		unionDepths:     map[int]bool{},
		unionOrders:     map[int]bool{},
		section:         sectionOther,
		activeSelect:    -1,
	}
	if len(opts.Params) > 0 {
		tr.paramColTypes, tr.paramQualifiedTypes = buildScalarColumnTypes(tokens, opts, tr.sourceCtx, newProjectionKeyResolver(tokens, opts, tr.sourceCtx))
	}
	tr.initSelectStates()
	tr.assignRefJoinAliases()
	tr.columnSources = indexColumnSources(tokens, opts, tr.sourceCtx)
	hasRegister := len(opts.InfoRegs)+len(opts.Registers)+len(opts.AccountRegs) > 0
	if hasRegister && len(opts.Entities) > 0 && dialectOrDefault(opts.Dialect).Name() == "sqlite" {
		tr.mixedDateColumns = tr.sqliteMixedDateColumns()
	}
	tr.registerDateOperands = tr.indexRegisterDateParams()
	tr.textComparisons = scalarTextComparisons(tokens, tr.sourceCtx)
	tr.textEqIndex = positiveTextEqualities(tokens, tr.sourceCtx)
	for {
		t := tr.peek(0)
		if t.kind == tEOF {
			break
		}
		if scopeID, ok := tr.sourceCtx.scopeIDAt(tr.pos); ok {
			tr.activateSelect(scopeID)
		}
		upper := upperFast(t.val)

		// Source type: TypeName.EntityName[.VirtualTable(args)] → table or subquery
		if t.kind == tIdent && isSourceType(upper) &&
			tr.peek(1).kind == tDot && tr.peek(2).kind == tIdent {

			sourcePos := tr.pos

			// Check for virtual table: TypeName.EntityName.VTName(...)
			if tr.peek(3).kind == tDot && tr.peek(4).kind == tIdent &&
				tr.peek(5).kind == tLParen {
				vt4Upper := upperFast(tr.peek(4).val)

				if vtKind, ok := accumVTKinds[vt4Upper]; ok && isAccumRegType(upper) {
					tr.advance() // TypeName
					tr.advance() // .
					regName := tr.advance().val
					tr.addSource(upper, regName)
					tr.advance() // .
					tr.advance() // VTName
					tr.advance() // (
					vtArgs := tr.parseVTArgs()
					subq, alias, err := tr.buildAccumVT(vtKind, regName, vtArgs)
					if err != nil {
						return Result{}, err
					}
					if err := tr.emitVTSubquery(subq, alias, sourcePos); err != nil {
						return Result{}, err
					}
					continue
				}

				if vtKind, ok := infoVTKinds[vt4Upper]; ok && isInfoRegType(upper) {
					tr.advance() // TypeName
					tr.advance() // .
					regName := tr.advance().val
					tr.addSource(upper, regName)
					tr.advance() // .
					tr.advance() // VTName
					tr.advance() // (
					vtArgs := tr.parseVTArgs()
					subq, alias, err := tr.buildInfoVT(vtKind, regName, vtArgs)
					if err != nil {
						return Result{}, err
					}
					if err := tr.emitVTSubquery(subq, alias, sourcePos); err != nil {
						return Result{}, err
					}
					continue
				}

				if vtKind, ok := accumVTKinds[vt4Upper]; ok && isAccountRegType(upper) {
					tr.advance() // TypeName
					tr.advance() // .
					regName := tr.advance().val
					tr.addSource(upper, regName)
					tr.advance() // .
					tr.advance() // VTName
					tr.advance() // (
					vtArgs := tr.parseVTArgs()
					subq, alias, err := tr.buildAccountVT(vtKind, regName, vtArgs)
					if err != nil {
						return Result{}, err
					}
					if err := tr.emitVTSubquery(subq, alias, sourcePos); err != nil {
						return Result{}, err
					}
					continue
				}
			}

			// п.47: известное имя VT после источника, но без "(" — иначе суффикс
			// молча уходит в имя физической таблицы и падает рантайм `no such table`.
			// Выдаём понятную ошибку компиляции вместо тихой поломки виджета.
			if tr.peek(3).kind == tDot && tr.peek(4).kind == tIdent && tr.peek(5).kind != tLParen {
				vtName := tr.peek(4).val
				vtU := upperFast(vtName)
				_, isAccumVT := accumVTKinds[vtU]
				_, isInfoVT := infoVTKinds[vtU]
				if isAccumVT || isInfoVT {
					return Result{}, i18nerr.Errorf("виртуальная таблица %q требует круглые скобки: .%s(...)", vtName, vtName)
				}
			}

			// Regular source: TypeName.EntityName → table_name [+ КАК alias] [+ auto-JOINs]
			tr.advance()
			tr.advance()
			entity := tr.advance()
			tps, isTablePart := tr.opts.tablePartSources[lowerFast(entity.val)]
			if isTablePart {
				tr.addTablePartSource(upper, entity.val, tps)
			} else {
				tr.addSource(upper, entity.val)
			}
			tableName := sourceToTable(upper, entity.val)
			// Главная таблица — первый источник FROM. Присоединяемые через явный
			// JOIN (ЛЕВОЕ СОЕДИНЕНИЕ ... ПО ...) не должны перезаписывать mainTable
			// и не порождают повторных авто-JOIN'ов refDims (это поля главной
			// таблицы) — иначе авто-JOIN вклинивается между присоединяемой таблицей
			// и её ON, ломая SQL (план 143, п.50).
			isMain := !tr.mainEmitted
			if position, source := tr.sourceCtx.sources[sourcePos]; source && !position.main {
				isMain = false
			}
			if isMain {
				tr.mainTable = tableName
			}
			sourceAlias := tableName
			hasAlias := false
			// Consume optional КАК/AS alias before emitting the source. Joined
			// restricted sources are scoped as subqueries and need the final alias
			// up front.
			if p := tr.peek(0); p.kind == tIdent {
				pUpper := upperFast(p.val)
				if pUpper == "КАК" || pUpper == "AS" {
					tr.advance()
					if a := tr.peek(0); a.kind == tIdent {
						aliasName := lowerFast(tr.advance().val)
						sourceAlias = aliasName
						hasAlias = true
						// Собственные колонки квалифицируем алиасом, а не именем
						// таблицы (иначе `таблица.col` не совпадёт с `AS алиас`).
						if isMain {
							tr.mainTable = aliasName
						}
					}
				}
			}
			if tr.sourceCtx.sectionAt(sourcePos) == sectionFrom {
				if scopeID, ok := tr.sourceCtx.scopeIDAt(sourcePos); ok {
					tr.onSourceAliases[scopeID] = sourceAlias
				}
			}
			tr.sourceRefs[len(tr.sourceRefs)-1].Qualifier = sourceAlias
			if isTablePart {
				sql, err := tr.tablePartSourceSQL(upper, tps, sourceAlias)
				if err != nil {
					return Result{}, err
				}
				tr.emit(sql)
			} else if !isMain || tr.parenDepth > 0 {
				filtered, ok, err := tr.rowFilteredSourceSQL(upper, entity.val, tableName, sourceAlias)
				if err != nil {
					return Result{}, err
				}
				if ok {
					tr.emit(filtered)
				} else {
					tr.emitPublicSource(upper, entity.val, tableName, sourceAlias, hasAlias)
				}
			} else {
				tr.emitPublicSource(upper, entity.val, tableName, sourceAlias, hasAlias)
				if err := tr.addPendingRowFilter(upper, entity.val, sourceAlias); err != nil {
					return Result{}, err
				}
			}

			if tr.sourceCtx.sectionAt(sourcePos) == sectionFrom && !isMain {
				// Присоединённый источник: его авто-JOIN'ы ждут конца ПО (#1385).
				if scopeID, ok := tr.sourceCtx.scopeIDAt(sourcePos); ok {
					if err := tr.queueJoinedRefJoins(sourceAlias, scopeID); err != nil {
						return Result{}, err
					}
				}
			}
			if tr.sourceCtx.sectionAt(sourcePos) == sectionFrom && isMain {
				// ON ссылается на источник через tr.mainTable: это имя таблицы
				// либо её алиас (КАК р). Использование сырого tableName при
				// наличии алиаса давало `no such column: таблица.col`.
				for _, rd := range tr.refDims {
					joinCond := fmt.Sprintf("%s.id = %s.%s", rd.joinAlias, tr.mainTable, rd.idCol)
					if s, err := tr.rowFilterCondition(sourcePermKind(rd.refSrcType), rd.refEntity, tr.predicateEntityForSource(rd.refSrcType, rd.refEntity), rd.joinAlias); err != nil {
						return Result{}, err
					} else if s != "" {
						joinCond += " AND " + s
					}
					tr.emit(fmt.Sprintf("LEFT JOIN %s %s ON %s", rd.joinSource(), rd.joinAlias, joinCond))
					// #14: авто-JOIN ссылочного поля читает наименование/номер
					// связанной сущности — регистрируем её как источник для RBAC,
					// иначе чтение через ссылку обходит проверку прав.
					tr.addRefSource(rd)
				}
				tr.selectStates[tr.activeSelect].refJoinsEmitted = len(tr.refDims) > 0
			}
			tr.mainEmitted = true
			continue
		}

		// Multi-word: СГРУППИРОВАТЬ ПО / УПОРЯДОЧИТЬ ПО
		if t.kind == tIdent && (upper == "СГРУППИРОВАТЬ" || upper == "УПОРЯДОЧИТЬ") {
			// Граница секции ПО своего scope: отложенные авто-JOIN'ы выводим
			// здесь и внутри производной таблицы тоже.
			tr.flushRefJoinsAtDepth(tr.parenDepth)
			if tr.parenDepth == 0 {
				// Русские multi-word границы обрабатываются до общей ветки
				// ключевых слов ниже, поэтому отложенные фильтры строк нужно
				// внедрить здесь, пока они ещё могут стоять перед WHERE/GROUP/ORDER.
				tr.closeRowFilterGroup()
				if err := tr.emitPendingRowFiltersAsWhere(); err != nil {
					return Result{}, err
				}
			}
			tr.advance()
			if upper == "УПОРЯДОЧИТЬ" {
				if tr.unionDepths[tr.parenDepth] {
					tr.unionOrders[tr.parenDepth] = true
				}
				tr.section = sectionOrderBy
				tr.emit("ORDER BY")
			} else {
				tr.section = sectionGroupBy
				tr.emit("GROUP BY")
			}
			if tr.peek(0).kind == tIdent && upperFast(tr.peek(0).val) == "ПО" {
				tr.advance()
			}
			continue
		}

		// Parameter: &Name → $N or NULL
		if t.kind == tParam {
			tr.prevWasDot = false
			normalizeDate := tr.sqliteDateParamComparedToField(tr.pos)
			registerDate := normalizeDate && tr.registerFieldAt(tr.sqliteDateParamField(tr.pos))
			tr.advance()
			if normalizeDate {
				tr.emit(tr.addSQLiteDateParam(t.val, registerDate))
			} else if tr.emptyRefParamAt(tr.pos - 1) {
				tr.emit("NULL")
			} else if tr.uuidParamComparedToStringField(tr.pos - 1) {
				tr.emit(tr.addTextParam(t.val))
			} else {
				tr.emit(tr.addParam(t.val))
			}
			continue
		}

		// String literal
		if t.kind == tStr {
			tr.prevWasDot = false
			tr.advance()
			tr.emit("'" + strings.ReplaceAll(t.val, "'", "''") + "'")
			continue
		}

		// Number / star / operator
		if t.kind == tNum || t.kind == tStar || t.kind == tOp {
			// Автор.* разворачивается в ref_автор.* и раскрывает всю строку
			// _users, минуя проверку имён реквизитов в ветке tIdent ниже.
			if t.kind == tStar && tr.prevWasDot {
				if rd := tr.systemRefQualifierAt(tr.pos - 2); rd != nil {
					return Result{}, i18nerr.Errorf(
						"у ссылки на учётную запись в запросе доступны только Ссылка, Наименование, Логин и ПолноеИмя: «%s.%s» недоступно",
						tr.tokens[tr.pos-2].val, "*")
				}
			}
			tr.prevWasDot = false
			tr.advance()
			tr.emit(t.val)
			continue
		}

		// Punctuation
		if t.kind == tComma || t.kind == tLParen || t.kind == tRParen {
			tr.prevWasDot = false
			// Считаем глубину подзапросов/группировок: источник ИЗ, встреченный
			// при parenDepth>0, лежит внутри подзапроса, а не в верхнем FROM.
			// (Скобки виртуальных таблиц регистров съедает parseVTArgs — сюда не
			// попадают, баланс не нарушают.)
			if t.kind == tLParen {
				if position, source := tr.sourceCtx.sources[tr.pos]; source {
					tr.onSourceAliases[position.scopeID] = position.alias
				}
				tr.parenDepth++
			} else if t.kind == tRParen && tr.parenDepth > 0 {
				// Авто-JOIN'ы закрывающегося scope обязаны остаться внутри его
				// скобок: после ")" они рвали бы внешний запрос.
				tr.flushRefJoinsAtDepth(tr.parenDepth)
				delete(tr.unionDepths, tr.parenDepth)
				delete(tr.unionOrders, tr.parenDepth)
				tr.parenDepth--
			}
			tr.advance()
			tr.emit(t.val)
			if alias, ok := tr.derivedAs[tr.pos-1]; ok {
				tr.emit("AS")
				tr.emit(alias)
				delete(tr.derivedAs, tr.pos-1)
			}
			continue
		}

		if t.kind == tDot {
			tr.advance()
			tr.emit(".")
			tr.prevWasDot = true
			continue
		}

		// Identifiers: aggregate function (only before "("), keyword, or lowercase field name
		if t.kind == tIdent {
			tr.advance()
			prevDot := tr.prevWasDot
			tr.prevWasDot = false
			lower := lowerFast(t.val)
			nextIsDot := tr.peek(0).kind == tDot
			prevAlias := false
			if tr.pos >= 2 {
				if pv := upperFast(tr.tokens[tr.pos-2].val); pv == "КАК" || pv == "AS" {
					prevAlias = !prevDot
				}
			}
			// Псевдоним авто-JOIN учётных записей (ref_автор) — служебное имя
			// транслятора, а не часть языка. Через него читалась бы вся строка
			// _users мимо проверки объявленных реквизитов ниже, поэтому в
			// тексте запроса он недоступен в любой позиции, кроме объявления.
			_, ownField := tr.colTypes[lower]
			if !prevDot && !prevAlias && (!ownField || nextIsDot) {
				if rd := tr.systemRefByJoinAlias(lower); rd != nil {
					// Ключ — одним литералом: i18ncheck собирает ключи из исходника.
					return Result{}, i18nerr.Errorf(
						"«%s» — служебное имя соединения с учётными записями, в запросе оно недоступно: реквизиты учётной записи читаются через точку от ссылки — Ссылка, Наименование, Логин и ПолноеИмя",
						t.val)
				}
			}
			if prevDot && nextIsDot && (tr.pos < 4 || tr.tokens[tr.pos-4].kind != tDot) && tr.shadowedRefNavigation(tr.pos-3, lower) {
				return Result{}, i18nerr.Errorf("у локального источника %s нет ссылочного реквизита %s; внешняя ссылка затенена", tr.tokens[tr.pos-3].val, t.val)
			}
			// Булевы литералы Истина/Ложь. Без этой ветки они уезжали в SQL как
			// имена колонок, и естественный отбор `ГДЕ Активен = Истина` падал
			// «no such column: истина» (issue #704). Слово остаётся именем там,
			// где оно синтаксически имя: после точки (Т.Истина), в позиции алиаса
			// (КАК Истина), в ссылке на уже объявленный алиас вывода
			// (... КАК Истина ... УПОРЯДОЧИТЬ ПО Истина) и при одноимённом поле
			// источника.
			_, isAlias := tr.aliases[lower]
			isAlias = isAlias || tr.unionOutputAlias(lower)
			if !prevDot && !prevAlias && !nextIsDot && !ownField && !isAlias {
				if lit, ok := boolLiteralSQL(lower, dialectName(tr.opts.Dialect)); ok {
					tr.emit(lit)
					continue
				}
			}
			// Ссылка / Reference → id (virtual primary-key field, like 1C).
			// Работает и после точки (Н.Ссылка → н.id), и без алиаса
			// (ВЫБРАТЬ Ссылка ИЗ Справочник.X → SELECT id FROM x).
			if isReferenceName(lower) {
				switch {
				case prevAlias:
					// Имя виртуального поля зарезервировано: исторически
					// `КАК Ссылка` создаёт SQL-алиас id. Важно не пропускать его
					// через qualifyReference — `AS таблица.id` невалиден.
					tr.emit("id")
				case prevDot:
					// tr.pos-1 — сама «Ссылка», tr.pos-2 — точка, tr.pos-3 —
					// квалификатор: ссылочный реквизит или имя/алиас источника.
					tr.noteRefOutput(tr.refEntityForQualifier(tr.pos - 3))
					tr.emit("id")
				case tr.sourceCtx.isReferenceAliasAt(tr.pos-1, lower):
					tr.emit("id")
				default:
					tr.noteRefOutput(tr.mainRef.Entity)
					tr.emit(tr.qualifyReference("id"))
				}
				continue
			}
			// Учётная запись входа (reference:_users, #1646) — системная таблица,
			// а не сущность конфигурации: источником прав она сознательно не
			// регистрируется, поэтому через точку читается только объявленное —
			// Ссылка (выше), Наименование, Логин и ПолноеИмя. Раньше любое имя
			// уходило в SQL дословно, и «Автор.password_hash» с «Автор.totp_secret»
			// отдавали хеш пароля и секрет второго фактора любому запросу, в том
			// числе ИИ-помощнику, работающему от имени не-администратора.
			if prevDot {
				if rd := tr.systemRefQualifierAt(tr.pos - 3); rd != nil {
					if err := tr.emitSystemRefAttribute(rd, tr.pos-3, t.val); err != nil {
						return Result{}, err
					}
					continue
				}
			}
			// Системные колонки регистра — PascalCase русские алиасы
			// (см. systemColAlias). Работает и с префиксом (Х.Период), и без,
			// но только если соответствующий источник действительно регистр.
			// Объявление алиаса и квалификатор источника — не имена колонок.
			if !prevAlias && !nextIsDot {
				if col, ok := tr.systemColumnAlias(t.val, prevDot); ok {
					tr.emit(col)
					continue
				}
			}
			// Системные колонки самого объекта (Проведен, ПометкаУдаления):
			// разрешаются по метаданным источника, см. entitySystemColumn.
			// КАК объявляет алиас, GROUP/ORDER BY могут ссылаться на него
			// только в своей SELECT-области. WHERE/HAVING и квалифицированные
			// имена всегда разрешают поле источника, даже при коллизии алиаса.
			if !prevAlias && !nextIsDot {
				if col, ok := tr.entitySystemColumnAlias(t.val, prevDot); ok {
					tr.emit(col)
					continue
				}
			}
			if prevDot && !nextIsDot && tr.shadowedSourceColumn(tr.pos-1, lower) {
				return Result{}, i18nerr.Errorf("поле %s локального источника %s не разрешено однозначно; внешнее поле затенено", t.val, tr.tokens[tr.pos-3].val)
			}
			if agg, ok := sqlAgg(t.val); ok && tr.peek(0).kind == tLParen {
				tr.emit(agg)
			} else if kw, ok := sqlKW(t.val); ok {
				// Граница секции ПО своего scope: отложенные авто-JOIN'ы
				// присоединённого источника выводим здесь, до следующего
				// соединения или ГДЕ, — и внутри производной таблицы тоже.
				switch kw {
				case "LEFT", "INNER", "RIGHT", "FULL", "JOIN", "WHERE", "GROUP", "ORDER", "HAVING", "UNION":
					tr.flushRefJoinsAtDepth(tr.parenDepth)
				}
				// Составной постфиксный оператор «НЕ ЕСТЬ ПУСТО» — форма, которую
				// предлагает конструктор отбора консоли. Пословная трансляция
				// давала «NOT IS NULL»: постфиксная запись, которую не парсит ни
				// одна СУБД (#1542). Разворачиваем тройку на месте. Префиксное
				// отрицание не задето: у него после «НЕ» стоит выражение, а не
				// пара «ЕСТЬ ПУСТО».
				if kw == "NOT" && tr.nullCheckTripleAhead() {
					tr.advance()
					tr.advance()
					tr.emit("IS NOT NULL")
					continue
				}
				switch kw {
				case "UNION":
					// Каждая ветвь ОБЪЕДИНИТЬ — самостоятельный SELECT со своим
					// WHERE (план 79). Отложенный фильтр текущей ветви внедряем
					// ДО ключевого слова, после чего накопление начинается
					// заново: внешний WHERE относился бы только к одной ветви,
					// и раньше такие запросы отклонялись целиком.
					//
					// Только на верхнем уровне: источники внутри скобок
					// фильтруются собственным скоуп-подзапросом
					// (rowFilteredSourceSQL), в tr.rowFilters они не попадают.
					if tr.parenDepth == 0 {
						tr.closeRowFilterGroup()
						if err := tr.emitPendingRowFiltersAsWhere(); err != nil {
							return Result{}, err
						}
						tr.rowFilters = nil
						tr.rowsScoped = false
					}
					tr.unionDepths[tr.parenDepth] = true
				case "WHERE":
					tr.emit("WHERE")
					tr.section = sectionWhere
					if tr.parenDepth == 0 {
						if err := tr.emitPendingRowFiltersAfterWhere(); err != nil {
							return Result{}, err
						}
					}
					continue
				case "GROUP", "HAVING", "ORDER":
					if tr.parenDepth == 0 {
						tr.closeRowFilterGroup()
						if err := tr.emitPendingRowFiltersAsWhere(); err != nil {
							return Result{}, err
						}
					}
					if kw == "ORDER" && tr.unionDepths[tr.parenDepth] {
						tr.unionOrders[tr.parenDepth] = true
					}
				}
				tr.emit(kw)
				// track clause context
				switch kw {
				case "SELECT":
					tr.section = sectionSelect
				case "FROM":
					tr.section = sectionFrom
				case "GROUP":
					tr.section = sectionGroupBy
				case "HAVING":
					tr.section = sectionHaving
				case "ORDER":
					tr.section = sectionOrderBy
				}
			} else {
				if prevAlias {
					// Имя алиаса вывода (КАК <name>) — не колонка: эмитим как есть
					// и запоминаем, чтобы ссылки на него не квалифицировать/CAST'ить.
					tr.aliases[lower] = struct{}{}
					tr.emit(lower)
				} else if tr.section == sectionFrom && !prevDot {
					if tr.mixedDateColumns[tr.pos-1] {
						lower = "ob_utc_datetime(" + lower + ")"
					}
					tr.emit(lower)
				} else if lower == "подобно" && tr.prevEndsOperand() && (tr.section == sectionWhere || tr.section == sectionHaving) {
					// «ПОДОБНО» в позиции оператора сравнения — шаблон LIKE,
					// который предлагает конструктор отбора (#1542). Имя не
					// резервируется глобально: в позиции операнда (после ГДЕ,
					// И, НЕ, скобки, запятой) слово уходит в ветки поля ниже,
					// поэтому существующее поле или алиас «Подобно» работает
					// как раньше — в том числе рядом с оператором:
					// «ГДЕ Подобно ПОДОБНО "а%"».
					tr.emit("LIKE")
				} else if !prevDot && !nextIsDot && tr.unionOutputAlias(lower) {
					tr.emit(lower)
				} else if nextIsDot && !prevDot && (tr.sourceCtx.localQualifierAt(tr.pos-1, lower) || tr.sourceCtx.isDerivedQualifierAt(tr.pos-1, lower)) {
					// A local source alias takes precedence over a namesake field.
					tr.emit(lower)
				} else if rd := tr.findRefDim(lower); rd != nil && !prevDot {
					if nextIsDot {
						if err := tr.assertSingleHopNavigation(rd); err != nil {
							return Result{}, err
						}
						tr.emit(rd.joinAlias)
					} else {
						switch tr.section {
						case sectionSelect:
							tr.emit(rd.displayCol())
							// Only a complete projection needs an implicit name;
							// AS inside COUNT(field) or another expression is invalid SQL.
							if p := upperFast(tr.peek(0).val); p != "КАК" && p != "AS" && tr.standaloneSelectItem(tr.pos-1, tr.pos) {
								tr.emit("AS")
								tr.emit(rd.fieldName)
								tr.aliases[lowerFast(rd.fieldName)] = struct{}{}
							}
						case sectionGroupBy, sectionOrderBy:
							tr.emit(rd.displayCol())
						default:
							// Колонка-идентификатор ссылки квалифицируется так же,
							// как любая своя колонка (п.48). Без этого условие
							// «ГДЕ Сайт = &Сайт» ломалось, как только у
							// присоединённого по другой ссылке справочника
							// заводили одноимённое поле: JOIN приносил второй
							// «сайт_id», и запрос падал ambiguous column name.
							// Правка в конфигурации при этом выглядит совершенно
							// посторонней — падает не тот запрос, который меняли.
							// VT-источник не трогаем: там idCol — логический
							// алиас подзапроса, а не колонка основной таблицы.
							if rd.isVT {
								tr.emit(rd.idCol)
							} else {
								tr.emit(tr.referenceIDColumn(rd, lower))
							}
						}
					}
				} else if col, ok := tr.colMap[lower]; ok && !prevDot {
					tr.emitOwnColumn(col, lower)
				} else if src, jrd := tr.findJoinedSource(tr.pos-3, lower); prevDot && (tr.pos < 4 || tr.tokens[tr.pos-4].kind != tDot) && src != nil {
					// Только начало пути задаёт источник: средний сегмент
					// П.Ссылка.Реквизит не переопределяет владельца при
					// совпадении с алиасом другого JOIN.
					// Имя разрешается в пределах своего источника, а не по
					// плоскому словарю главной таблицы: одноимённое поле
					// присоединённого справочника иначе получало чужой суффикс
					// `_id` либо не получало его вовсе (#1385).
					//
					// Авто-JOIN для навигации нельзя безопасно дописать внутри
					// собственного ON: его псевдоним оказался бы использован до
					// объявления. Явно отклоняем такую форму вместо невалидного SQL.
					if jrd != nil && nextIsDot && tr.sourceCtx.sectionInScopeAt(tr.pos-1, src.scopeID) == sectionFrom && src.alias == tr.onSourceAliases[src.scopeID] {
						return Result{}, i18nerr.Errorf(
							"навигация по ссылке присоединённого источника внутри ПО не поддерживается; соедини %s явно через СОЕДИНЕНИЕ",
							jrd.refEntity)
					}
					switch {
					case jrd != nil && nextIsDot && tr.dropSourceQualifier(jrd):
						if err := tr.assertSingleHopNavigation(jrd); err != nil {
							return Result{}, err
						}
						tr.emit(jrd.joinAlias)
					case jrd != nil:
						tr.emit(jrd.idCol)
					default:
						col := lower
						if physical, known := tr.joinedSourceColumn(tr.pos-1, lower); known {
							col = physical
						}
						tr.emitQualifiedColumn(col, lower)
					}
				} else if prevDot {
					if !nextIsDot && tr.isDerivedColumnAt(tr.pos-1) {
						tr.emitQualifiedColumn(tr.derivedColumnAt(tr.pos-1, lower), lower)
					} else if col, fieldType, ok := tr.qualifiedSourceColumn(tr.pos-1, lower); ok && !nextIsDot {
						tr.emitRefAttrColumn(col, fieldType)
					} else if col, refEntity, fieldType := tr.refAttrColumnForPrevQualifier(tr.pos-1, lower); col != "" {
						// После точки реквизит принадлежит сущности квалификатора,
						// даже если у основного источника есть одноимённое поле.
						tr.emitRefAttrColumn(col, fieldType)
						tr.noteRefOutputAs(refEntity, col)
						tr.emitDerivedReferenceAlias(col, lower)
					} else if col, ok := tr.joinedSourceColumn(tr.pos-1, lower); ok && !nextIsDot {
						tr.emitQualifiedColumn(col, lower)
					} else if rd := tr.findRefDim(lower); rd != nil {
						// Двухуровневая навигация: Источник.Ссылка.Реквизит.
						// LEFT JOIN на связанную таблицу к этому моменту уже
						// построен — не хватало только подстановки. Раньше путь
						// уходил в SQL как есть и падал сырым «no such column:
						// сигналыrag.профиль_id.наименование» (#705).
						//
						// Квалификатор источника («сигналыrag» и точку) снимаем:
						// реквизит берётся из псевдонима присоединённой таблицы,
						// а не из колонки-идентификатора.
						if nextIsDot && tr.dropSourceQualifier(rd) {
							if err := tr.assertSingleHopNavigation(rd); err != nil {
								return Result{}, err
							}
							tr.emit(rd.joinAlias)
						} else {
							tr.emit(rd.idCol)
							tr.emitDerivedReferenceAlias(rd.idCol, lower)
						}
					} else {
						// Qualified unknown/absent fields keep their own name. The
						// main source cannot lend a physical column to this owner.
						tr.emitQualifiedColumn(lower, lower)
					}
					if rd := tr.findRefDim(lower); rd != nil && !nextIsDot {
						tr.emitGroupingPresentation(rd)
					}
				} else {
					tr.emitOwnColumn(lower, lower)
				}
			}
			continue
		}

		tr.advance()
	}
	tr.flushPendingRefJoins()
	tr.closeRowFilterGroup()
	if err := tr.emitPendingRowFiltersAsWhere(); err != nil {
		return Result{}, err
	}
	if err := tr.assertRowFiltersApplied(); err != nil {
		return Result{}, err
	}
	// Имена и типы результата задаёт первая область, даже если последней
	// транслировалась другая ветвь UNION или вложенный SELECT.
	if len(tr.selectStates) > 0 {
		tr.activateSelect(0)
	}
	sql := tr.build()
	longLabels, ambiguousLabels := longOutputLabels(tokens, sql, tr.sourceCtx)
	if ambiguousLabels {
		projectionPlan.Simple = false
		dateOutputs = nil
		dateColumns = nil
	}
	typedColumns, dslColumnAliases := typedProjectionColumns(projectionPlan, tokens, opts, tr.sourceCtx, tr.refCols)
	// The descriptor path also normalizes dates. Do not let it restore a type
	// rejected by the projection proof (duplicate or unknown SQL output names).
	for key, desc := range typedColumns {
		if desc.Type == metadata.FieldTypeDate && !dateOutputs[key] {
			delete(typedColumns, key)
		}
	}
	return Result{
		SQL:               sql,
		LongIdents:        longLabels,
		Args:              tr.args,
		Sources:           tr.sources,
		SourceOccurrences: tr.sourceRefs,
		ProjectionFields:  expandReferenceProjection(projectionFields, tr.refDims),
		Projection:        expandProjectionRefDims(projectionPlan, tr.refDims),
		BoolColumns:       boolColumns,
		DateColumns:       dateColumns,
		RefColumns:        refOutputColumns(projectionPlan, tr.refCols),
		TypedColumns:      typedColumns,
		DSLColumnAliases:  dslColumnAliases,
	}, nil
}

// refOutputColumns отдаёт собранные транслятором колонки-ссылки, но только для
// простой проекции: при ОБЪЕДИНИТЬ и подзапросах имя колонки результата может
// прийти из другой ветки, и обещать по нему тип нельзя. Явный JOIN это не
// запрещает: translator уже знает точный SQL-выход выбранной ссылки.
func refOutputColumns(p ProjectionPlan, cols map[string]string) map[string]string {
	if !p.Simple || len(cols) == 0 {
		return nil
	}
	return cols
}

func singleProjectionSource(p ProjectionPlan, sourceCtx sourceContext) bool {
	return p.Simple && len(sourceCtx.scopes) == 1 && sourceCtx.scopes[0].sourceCount == 1
}

type typedProjectionSource struct {
	fields     map[string]typedempty.Descriptor
	qualifiers map[string]bool
	system     map[string]bool
	self       typedempty.Descriptor
}

// typedProjectionColumns proves a result type only for a direct field of one
// declared non-virtual source. JOIN, UNION, expressions and unresolved paths
// deliberately keep SQL NULL as the general DSL Неопределено.
func typedProjectionColumns(
	p ProjectionPlan,
	tokens []tok,
	opts CompileOpts,
	sourceCtx sourceContext,
	refCols map[string]string,
) (map[string]typedempty.Descriptor, map[string]string) {
	if !singleProjectionSource(p, sourceCtx) {
		return nil, nil
	}
	source, ok := projectionSource(tokens, opts, sourceCtx.scopes[0])
	if !ok {
		return nil, nil
	}
	out := make(map[string]typedempty.Descriptor)
	aliases := make(map[string]string)
	for _, col := range p.Columns {
		if col.Star || col.Output == "" || len(col.Path) == 0 {
			continue
		}
		path := append([]string(nil), col.Path...)
		if len(path) > 1 && source.qualifiers[lowerFast(path[0])] {
			path = path[1:]
		}
		if len(path) != 1 {
			// Exact reference links are added from translator.refCols below: it
			// knows the actual SQL output key after compiler rewriting.
			continue
		}
		name := path[0]
		if isReferenceName(lowerFast(name)) && source.self.RefEntity != "" {
			continue
		}
		desc, exists := source.fields[lowerFast(name)]
		if !exists {
			continue
		}
		if desc.RefEntity != "" {
			// A bare reference requisit is rewritten to its presentation.
			desc = typedempty.Descriptor{Type: metadata.FieldTypeString}
		}
		output := col.Output
		if col.Alias == "" && source.system[lowerFast(name)] {
			if actual, system := systemColAlias(name); system && actual != output {
				aliases[output] = actual
				output = actual
			}
		}
		out[output] = desc
	}
	for output, entity := range refCols {
		out[output] = typedempty.Descriptor{
			Type:      metadata.FieldType("reference:" + entity),
			RefEntity: entity,
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	if len(aliases) == 0 {
		aliases = nil
	}
	return out, aliases
}

func projectionSource(tokens []tok, opts CompileOpts, scope sourceScope) (typedProjectionSource, bool) {
	source := typedProjectionSource{
		fields:     map[string]typedempty.Descriptor{},
		qualifiers: map[string]bool{},
		system:     map[string]bool{},
	}
	for qualifier := range scope.qualifiers {
		source.qualifiers[lowerFast(qualifier)] = true
	}
	addFields := func(fields []metadata.Field) {
		for i := range fields {
			if desc, ok := typedempty.FromField(&fields[i]); ok {
				source.fields[lowerFast(fields[i].Name)] = desc
			}
		}
	}
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind != tIdent || tokens[i+1].kind != tDot || tokens[i+2].kind != tIdent {
			continue
		}
		typeUpper := upperFast(tokens[i].val)
		if !isSourceType(typeUpper) {
			continue
		}
		// Virtual-table columns have derived names (НачОстаток/Оборот/etc.).
		// They require their own exact descriptor map; do not guess from the
		// underlying register fields.
		if i+3 < len(tokens) && tokens[i+3].kind == tDot {
			return typedProjectionSource{}, false
		}
		name := tokens[i+2].val
		switch {
		case isAccumRegType(typeUpper):
			for _, reg := range opts.Registers {
				if reg != nil && strings.EqualFold(reg.Name, name) {
					addFields(reg.Dimensions)
					addFields(reg.Resources)
					addFields(reg.Attributes)
					addRegisterSystemFields(&source, true, true)
					return source, true
				}
			}
		case isInfoRegType(typeUpper):
			for _, reg := range opts.InfoRegs {
				if reg != nil && strings.EqualFold(reg.Name, name) {
					addFields(reg.Dimensions)
					addFields(reg.Resources)
					if reg.Periodic {
						addRegisterSystemFields(&source, true, false)
					}
					return source, true
				}
			}
		case isAccountRegType(typeUpper):
			for _, reg := range opts.AccountRegs {
				if reg != nil && strings.EqualFold(reg.Name, name) {
					addFields(reg.Resources)
					addFields(reg.Subconto)
					addRegisterSystemFields(&source, true, false)
					return source, true
				}
			}
		default:
			for _, entity := range opts.Entities {
				if entity != nil && strings.EqualFold(entity.Name, name) {
					addFields(entity.Fields)
					source.self = typedempty.Descriptor{
						Type:      metadata.FieldType("reference:" + entity.Name),
						RefEntity: entity.Name,
					}
					return source, true
				}
			}
		}
		return typedProjectionSource{}, false
	}
	return typedProjectionSource{}, false
}

func addRegisterSystemFields(source *typedProjectionSource, period, movement bool) {
	if period {
		desc := typedempty.Descriptor{Type: metadata.FieldTypeDate}
		source.fields["period"] = desc
		source.fields["период"] = desc
		source.system["period"] = true
		source.system["период"] = true
	}
	if movement {
		desc := typedempty.Descriptor{Type: metadata.FieldTypeString}
		source.fields["вид_движения"] = desc
		source.fields["виддвижения"] = desc
		source.system["вид_движения"] = true
		source.system["виддвижения"] = true
	}
}

// simpleProjectionDateOutputs — колонки простой проекции, доказанно несущие
// дату: поле-дата любого источника по его псевдониму (`Зв.Дата` при
// присоединённом `Документ.Звонок КАК Зв`) и МИНИМУМ/МАКСИМУМ такого поля.
// Типы — те же, что выводятся для колонок подзапроса (scalarProjectionTypes),
// до раскрытия скалярных функций. Без этого дата из присоединённого источника
// и из агрегата приходила в DSL строкой «2026-10-18T14:30:13Z», и разность
// дат молча давала Неопределено.
func simpleProjectionDateOutputs(tokens []tok, p ProjectionPlan, ctx sourceContext,
	scoped map[int]map[string]metadata.FieldType, qualified map[int]map[string]map[string]metadata.FieldType,
	keys *projectionKeyResolver,
) map[string]bool {
	if !p.Simple {
		return nil
	}
	start, ok := singleSelectStart(tokens)
	if !ok {
		return nil
	}
	scopeID, ok := ctx.scopeIDAt(start)
	if !ok {
		return nil
	}
	out := map[string]bool{}
	for name, typ := range scalarProjectionTypes(tokens, ctx, scopeID, scoped[scopeID], qualified[scopeID], keys) {
		if typ == metadata.FieldTypeDate {
			out[name] = true
		}
	}
	return out
}

// mergeDateOutputColumns сохраняет порядок доказанных колонок-дат по реальным
// SQL-ключам. Прежний глобальный список не добавляется: он не знает источник
// поля и может вернуть отвергнутый resolver тип после коллизии с соседним выходом.
func mergeDateOutputColumns(tokens []tok, p ProjectionPlan, keys *projectionKeyResolver, proven map[string]bool) []string {
	if !p.Simple || len(proven) == 0 {
		return nil
	}
	start, ok := singleSelectStart(tokens)
	if !ok {
		return nil
	}
	var out []string
	from := selectProjectionStart(tokens, start)
	for _, item := range splitProjectionItems(tokens[from:topLevelFrom(tokens, start)]) {
		column, _ := parseProjectionItem(item)
		key, known := keys.outputSQLKey(column, from, from+len(item))
		if !column.Star && known && proven[key] && !containsString(out, key) {
			out = append(out, key)
		}
		from += len(item) + 1 // separator comma
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// boolLiteralSQL переводит булев литерал текста запроса в литерал диалекта.
// SQLite хранит булево в INTEGER 0/1 (SQLiteDialect.TypeBool), и литералы там
// пишутся числами — так же, как в DDL (boolTrueLit/boolFalseLit в storage).
func boolLiteralSQL(lower, dialect string) (string, bool) {
	var val bool
	switch lower {
	case "истина", "true":
		val = true
	case "ложь", "false":
		val = false
	default:
		return "", false
	}
	switch {
	case dialect == "sqlite" && val:
		return "1", true
	case dialect == "sqlite":
		return "0", true
	case val:
		return "TRUE", true
	default:
		return "FALSE", true
	}
}

// dialectName возвращает строковое имя диалекта SQL для opts.Dialect; nil → "pg"
// (значение по умолчанию из dialectOrDefault). Используется в выборе шаблонов
// функций даты — strftime в SQLite, EXTRACT в PostgreSQL.
func dialectName(d storage.Dialect) string {
	if d == nil {
		return "pg"
	}
	return d.Name()
}

// funcRewrite — пара prefix/suffix токенов, которые оборачивают исходный
// аргумент скалярной функции. Например, Год(x) в SQLite → CAST(strftime('%Y', x)
// AS INTEGER), а ОКР(x, 2) → ROUND(x, 2).
type funcRewrite struct {
	prefix []tok
	suffix []tok
}

// tokenizeFragment токенизирует SQL-фрагмент и убирает финальный EOF.
func tokenizeFragment(s string) []tok {
	t := tokenize(s)
	if len(t) > 0 && t[len(t)-1].kind == tEOF {
		t = t[:len(t)-1]
	}
	return t
}

// scalarFuncRewrites возвращает таблицу замен скалярных 1С-функций под нужный
// диалект: функции даты (Год/НачалоДня/…) и математика (ОКР/АБС/ЦЕЛ). Ключи в
// нижнем регистре, сопоставление case-insensitive. Набор имён согласован со
// скриптовым DSL (см. interpreter/builtins.go), чтобы Окр/Абс/Цел работали и в
// модуле, и в тексте запроса (issue #39).
func scalarFuncRewrites(dialect string) map[string]funcRewrite {
	rw := func(prefix, suffix string) funcRewrite {
		return funcRewrite{prefix: tokenizeFragment(prefix), suffix: tokenizeFragment(suffix)}
	}
	// Математика. ROUND/ABS существуют в обоих диалектах с той же сигнатурой,
	// поэтому общие. round/abs-алиасы — для симметрии с RU-именами (фактически
	// no-op, нативный SQL и так бы прошёл).
	m := map[string]funcRewrite{
		"окр":   rw("ROUND(", ")"),
		"round": rw("ROUND(", ")"),
		"абс":   rw("ABS(", ")"),
		"abs":   rw("ABS(", ")"),
		// ЕстьNULL(Значение, ЗначениеЕслиNULL) — подстановка вместо NULL.
		// COALESCE есть в обоих диалектах с той же семантикой.
		"естьnull": rw("COALESCE(", ")"),
		"isnull":   rw("COALESCE(", ")"),
		"coalesce": rw("COALESCE(", ")"),
	}
	switch dialect {
	case "sqlite":
		m["нрег"] = rw("ob_lower(", ")")
		m["врег"] = rw("ob_upper(", ")")
		// Цел — усечение к нулю (как decimal.Truncate(0) в DSL). В SQLite
		// CAST(x AS INTEGER) усекает к нулю.
		m["цел"] = rw("CAST(", " AS INTEGER)")
		m["int"] = rw("CAST(", " AS INTEGER)")
		m["началодня"] = rw("date(", ")")
		m["startofday"] = rw("date(", ")")
		m["конецдня"] = rw("datetime(date(", "), '+1 day', '-1 second')")
		m["endofday"] = rw("datetime(date(", "), '+1 day', '-1 second')")
		m["началомесяца"] = rw("date(", ", 'start of month')")
		m["startofmonth"] = rw("date(", ", 'start of month')")
		m["началогода"] = rw("date(", ", 'start of year')")
		m["startofyear"] = rw("date(", ", 'start of year')")
		m["год"] = rw("CAST(strftime('%Y',", ") AS INTEGER)")
		m["year"] = rw("CAST(strftime('%Y',", ") AS INTEGER)")
		m["месяц"] = rw("CAST(strftime('%m',", ") AS INTEGER)")
		m["month"] = rw("CAST(strftime('%m',", ") AS INTEGER)")
		m["день"] = rw("CAST(strftime('%d',", ") AS INTEGER)")
		m["day"] = rw("CAST(strftime('%d',", ") AS INTEGER)")
	default: // pg
		m["нрег"] = rw("LOWER(", ")")
		m["врег"] = rw("UPPER(", ")")
		// Цел — усечение к нулю. В PG CAST(x AS INTEGER) округлял бы (half-even),
		// поэтому берём TRUNC, которое усекает к нулю.
		m["цел"] = rw("TRUNC(", ")")
		m["int"] = rw("TRUNC(", ")")
		m["началодня"] = rw("date_trunc('day',", ")")
		m["startofday"] = rw("date_trunc('day',", ")")
		m["конецдня"] = rw("(date_trunc('day',", ") + INTERVAL '1 day' - INTERVAL '1 microsecond')")
		m["endofday"] = rw("(date_trunc('day',", ") + INTERVAL '1 day' - INTERVAL '1 microsecond')")
		m["началомесяца"] = rw("date_trunc('month',", ")")
		m["startofmonth"] = rw("date_trunc('month',", ")")
		m["началогода"] = rw("date_trunc('year',", ")")
		m["startofyear"] = rw("date_trunc('year',", ")")
		// CAST(... AS INTEGER) — портативно (PG поддерживает обе формы,
		// :: не транслируется нашим токенизатором).
		m["год"] = rw("CAST(EXTRACT(YEAR FROM", ") AS INTEGER)")
		m["year"] = rw("CAST(EXTRACT(YEAR FROM", ") AS INTEGER)")
		m["месяц"] = rw("CAST(EXTRACT(MONTH FROM", ") AS INTEGER)")
		m["month"] = rw("CAST(EXTRACT(MONTH FROM", ") AS INTEGER)")
		m["день"] = rw("CAST(EXTRACT(DAY FROM", ") AS INTEGER)")
		m["day"] = rw("CAST(EXTRACT(DAY FROM", ") AS INTEGER)")
	}
	return m
}

// rewriteScalarFuncs обходит токены и разворачивает скалярные 1С-функции —
// Год(x), НачалоДня(x), ОКР(x, n), ЦЕЛ(x), … — в соответствующий SQL-шаблон
// диалекта. Раскрытие — на уровне токенов: сохраняются tIdent/tStr/tLParen и
// т.п., чтобы основной транслятор обработал внутренний аргумент через обычные
// правила (resolve ref dims, параметры и т.п.). Рекурсивно для вложенных
// вызовов: Месяц(НачалоМесяца(x)) и ОКР(СУММА(x), 0) тоже разворачиваются.
func rewriteScalarFuncs(tokens []tok, dialect string, scopedColTypes map[int]map[string]metadata.FieldType, qualifiedColTypes map[int]map[string]map[string]metadata.FieldType, sourceCtx sourceContext, tokenOffset int, params map[string]any) []tok {
	rewrites := scalarFuncRewrites(dialect)
	var out []tok
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.kind == tIdent && i+1 < len(tokens) && tokens[i+1].kind == tLParen && isDateDiffFunc(lowerFast(t.val)) {
			if expanded, end, ok := rewriteDateDiff(tokens, i, dialect, scopedColTypes, qualifiedColTypes, sourceCtx, tokenOffset, params); ok {
				out = append(out, expanded...)
				i = end
				continue
			}
		}
		if t.kind == tIdent && i+1 < len(tokens) && tokens[i+1].kind == tLParen {
			key := lowerFast(t.val)
			rw, ok := rewrites[key]
			agg, isAgg := sqlAgg(t.val)
			numberAggregate := dialect == "sqlite" && isAgg && (agg == "MIN" || agg == "MAX")
			if numberAggregate {
				rw = funcRewrite{prefix: tokenizeFragment(agg + "("), suffix: tokenizeFragment(")")}
				ok = true
			}
			if ok {
				// поиск парной закрывающей )
				depth := 0
				end := -1
				for j := i + 1; j < len(tokens); j++ {
					switch tokens[j].kind {
					case tLParen:
						depth++
					case tRParen:
						depth--
						if depth == 0 {
							end = j
						}
					}
					if end >= 0 {
						break
					}
				}
				if end < 0 {
					// нет пары — оставляем как есть, пусть SQL потом упадёт явно
					out = append(out, t)
					continue
				}
				rawInner := tokens[i+2 : end]
				inner := rewriteScalarFuncs(rawInner, dialect, scopedColTypes, qualifiedColTypes, sourceCtx, tokenOffset+i+2, params) // рекурсия
				// SQLite хранит date как UTC-текст. Переводим момент в стенные
				// часы приложения до календарной операции, но только когда тип
				// аргумента это доказывает. Поэтому будущий localdate останется
				// «как записан», а строка с похожим содержимым не сменит смысл.
				// Тип аргумента доказывает область компилируемого SELECT, а не
				// первый источник всего потока: одноимённое поле соседней
				// области не должно решать за эту (#1243, круг 4).
				var scopeColTypes map[string]metadata.FieldType
				var scopeQualified map[string]map[string]metadata.FieldType
				if scopeID, ok := sourceCtx.scopeIDAt(tokenOffset + i); ok {
					scopeColTypes = scopedColTypes[scopeID]
					scopeQualified = qualifiedColTypes[scopeID]
				}
				argument := rawInner
				modifier := 0
				if len(argument) > 0 && argument[0].kind == tIdent {
					if kw, ok := sqlKW(argument[0].val); ok && (kw == "DISTINCT" || kw == "ALL") {
						argument = argument[1:]
						modifier = 1
					}
				}
				if numberAggregate && scalarProjectionExpressionType(argument, scopeColTypes, scopeQualified) == metadata.FieldTypeNumber {
					// Preserve DISTINCT/ALL outside CAST; wrapping an unproven string
					// or expression would silently change its SQL semantics.
					wrapped := append([]tok(nil), inner[:modifier]...)
					wrapped = append(wrapped, tokenizeFragment("CAST(")...)
					wrapped = append(wrapped, inner[modifier:]...)
					inner = append(wrapped, tokenizeFragment(" AS NUMERIC)")...)
				}
				if dialect == "sqlite" && isCalendarDateFunc(key) && dateArgumentIsMoment(rawInner, scopeColTypes, scopeQualified, params) {
					wrapped := tokenizeFragment("ob_local_datetime(")
					wrapped = append(wrapped, inner...)
					wrapped = append(wrapped, tokenizeFragment(")")...)
					inner = wrapped
				}
				out = append(out, rw.prefix...)
				out = append(out, inner...)
				out = append(out, rw.suffix...)
				i = end // пропускаем закрывающую )
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// РАЗНОСТЬДАТ(Дата1, Дата2, Единица) — как в 1С: Дата2 − Дата1 в целых
// единицах, причём обе даты сначала усекаются до начала единицы (23:59:59 и
// 00:00:01 следующего дня — один ДЕНЬ). Календарь — местное время приложения,
// как у Год()/НачалоДня(): на SQLite доказанный момент переводится через
// ob_local_datetime, на PostgreSQL зона сессии уже равна зоне приложения.
var dateDiffUnits = map[string]string{
	"СЕКУНДА": "second", "SECOND": "second",
	"МИНУТА": "minute", "MINUTE": "minute",
	"ЧАС": "hour", "HOUR": "hour",
	"ДЕНЬ": "day", "DAY": "day",
	"МЕСЯЦ": "month", "MONTH": "month",
	"КВАРТАЛ": "quarter", "QUARTER": "quarter",
	"ГОД": "year", "YEAR": "year",
}

func isDateDiffFunc(name string) bool { return name == "разностьдат" || name == "datediff" }

// splitTopLevelArgs делит токены аргументов вызова по запятым верхнего уровня.
func splitTopLevelArgs(tokens []tok) [][]tok {
	var args [][]tok
	depth, start := 0, 0
	for j, t := range tokens {
		switch t.kind {
		case tLParen:
			depth++
		case tRParen:
			depth--
		case tComma:
			if depth == 0 {
				args = append(args, tokens[start:j])
				start = j + 1
			}
		}
	}
	return append(args, tokens[start:])
}

// rewriteDateDiff разворачивает РАЗНОСТЬДАТ, начинающийся с tokens[at]. ok=false —
// вызов не распознан (нет пары скобок, не три аргумента, неизвестная единица):
// токены остаются как есть и SQL падает явно, а не считает что-то другое.
func rewriteDateDiff(tokens []tok, at int, dialect string, scopedColTypes map[int]map[string]metadata.FieldType, qualifiedColTypes map[int]map[string]map[string]metadata.FieldType, sourceCtx sourceContext, tokenOffset int, params map[string]any) ([]tok, int, bool) {
	depth, end := 0, -1
	for j := at + 1; j < len(tokens) && end < 0; j++ {
		switch tokens[j].kind {
		case tLParen:
			depth++
		case tRParen:
			depth--
			if depth == 0 {
				end = j
			}
		}
	}
	if end < 0 {
		return nil, 0, false
	}
	args := splitTopLevelArgs(tokens[at+2 : end])
	if len(args) != 3 || len(args[2]) != 1 || args[2][0].kind != tIdent {
		return nil, 0, false
	}
	unit, ok := dateDiffUnits[upperFast(args[2][0].val)]
	if !ok {
		return nil, 0, false
	}
	var scopeColTypes map[string]metadata.FieldType
	var scopeQualified map[string]map[string]metadata.FieldType
	if scopeID, ok := sourceCtx.scopeIDAt(tokenOffset + at); ok {
		scopeColTypes = scopedColTypes[scopeID]
		scopeQualified = qualifiedColTypes[scopeID]
	}
	offset := tokenOffset + at + 2
	operand := func(raw []tok) []tok {
		inner := rewriteScalarFuncs(raw, dialect, scopedColTypes, qualifiedColTypes, sourceCtx, offset, params)
		offset += len(raw) + 1
		wrapped := tokenizeFragment("(")
		if dialect == "sqlite" && dateArgumentIsMoment(raw, scopeColTypes, scopeQualified, params) {
			wrapped = append(wrapped, tokenizeFragment("ob_local_datetime(")...)
			wrapped = append(wrapped, inner...)
			wrapped = append(wrapped, tokenizeFragment(")")...)
		} else {
			wrapped = append(wrapped, inner...)
		}
		return append(wrapped, tokenizeFragment(")")...)
	}
	a, b := operand(args[0]), operand(args[1])
	frag := func(parts ...any) []tok {
		var out []tok
		for _, p := range parts {
			switch v := p.(type) {
			case string:
				out = append(out, tokenizeFragment(v)...)
			case []tok:
				out = append(out, v...)
			}
		}
		return out
	}
	var out []tok
	if dialect == "sqlite" {
		// Секунды от начала эпохи у стенных часов, усечённых до единицы.
		epoch := func(x []tok, format string) []tok {
			return frag("CAST(strftime('%s', strftime('"+format+"', ", x, ")) AS INTEGER)")
		}
		ym := func(x []tok) []tok {
			return frag("(CAST(strftime('%Y', ", x, ") AS INTEGER) * 12 + CAST(strftime('%m', ", x, ") AS INTEGER) - 1)")
		}
		switch unit {
		case "second":
			out = frag("(", epoch(b, "%Y-%m-%d %H:%M:%S"), " - ", epoch(a, "%Y-%m-%d %H:%M:%S"), ")")
		case "minute":
			out = frag("((", epoch(b, "%Y-%m-%d %H:%M:00"), " - ", epoch(a, "%Y-%m-%d %H:%M:00"), ") / 60)")
		case "hour":
			out = frag("((", epoch(b, "%Y-%m-%d %H:00:00"), " - ", epoch(a, "%Y-%m-%d %H:00:00"), ") / 3600)")
		case "day":
			out = frag("CAST(julianday(date(", b, ")) - julianday(date(", a, ")) AS INTEGER)")
		case "month":
			out = frag("(", ym(b), " - ", ym(a), ")")
		case "quarter":
			out = frag("((", ym(b), " / 3) - (", ym(a), " / 3))")
		case "year":
			out = frag("(CAST(strftime('%Y', ", b, ") AS INTEGER) - CAST(strftime('%Y', ", a, ") AS INTEGER))")
		}
	} else {
		trunc := func(level string, x []tok) []tok { return frag("date_trunc('"+level+"', ", x, ")") }
		seconds := func(level string) []tok {
			// Remove the zone after truncating in session time. Subtraction of
			// TIMESTAMPTZ would count elapsed time across a daylight saving change.
			return frag("CAST(EXTRACT(EPOCH FROM (CAST(", trunc(level, b), " AS TIMESTAMP) - CAST(",
				trunc(level, a), " AS TIMESTAMP))) AS BIGINT)")
		}
		ym := func(x []tok) []tok {
			return frag("(CAST(EXTRACT(YEAR FROM ", x, ") AS INTEGER) * 12 + CAST(EXTRACT(MONTH FROM ", x, ") AS INTEGER) - 1)")
		}
		switch unit {
		case "second":
			out = seconds("second")
		case "minute":
			out = frag("(", seconds("minute"), " / 60)")
		case "hour":
			out = frag("(", seconds("hour"), " / 3600)")
		case "day":
			out = frag("(CAST(", trunc("day", b), " AS DATE) - CAST(", trunc("day", a), " AS DATE))")
		case "month":
			out = frag("(", ym(b), " - ", ym(a), ")")
		case "quarter":
			out = frag("((", ym(b), " / 3) - (", ym(a), " / 3))")
		case "year":
			out = frag("(CAST(EXTRACT(YEAR FROM ", b, ") AS INTEGER) - CAST(EXTRACT(YEAR FROM ", a, ") AS INTEGER))")
		}
	}
	// Результат — Число, как в 1С: дальнейшее деление дробное
	// (РАЗНОСТЬДАТ(…, СЕКУНДА) / 60 — минуты с долями, а не целое деление
	// SQL). PostgreSQL NUMERIC поддерживает также ROUND(число, точность).
	numeric := " AS NUMERIC)"
	if dialect == "sqlite" {
		numeric = " AS REAL)"
	}
	return frag("CAST(", out, numeric), end, true
}

func isCalendarDateFunc(name string) bool {
	switch name {
	case "началодня", "startofday", "конецдня", "endofday",
		"началомесяца", "startofmonth", "началогода", "startofyear",
		"год", "year", "месяц", "month", "день", "day":
		return true
	default:
		return false
	}
}

// dateArgumentIsMoment распознаёт только аргумент, чей моментный тип доказан
// метаданными/параметром. Системный Период регистра тоже является моментом;
// одноимённое прикладное поле сначала проверяется по метаданным. ЕстьNULL
// сохраняет моментный тип, когда он доказан для всех её аргументов.
func dateArgumentIsMoment(tokens []tok, colTypes map[string]metadata.FieldType, qualifiedColTypes map[string]map[string]metadata.FieldType, params map[string]any) bool {
	start, end := trimProjectionParentheses(tokens, 0, len(tokens))
	tokens = tokens[start:end]
	if len(tokens) >= 4 && tokens[0].kind == tIdent && tokens[1].kind == tLParen && tokens[len(tokens)-1].kind == tRParen {
		switch lowerFast(tokens[0].val) {
		case "естьnull", "isnull", "coalesce":
			args := splitTopLevelArgs(tokens[2 : len(tokens)-1])
			for _, arg := range args {
				if !dateArgumentIsMoment(arg, colTypes, qualifiedColTypes, params) {
					return false
				}
			}
			return len(args) >= 2
		}
	}
	if len(tokens) == 1 {
		switch tokens[0].kind {
		case tIdent:
			name := projectionInputSQLKey(tokens[0].val)
			if typ, ok := colTypes[name]; ok {
				return typ == metadata.FieldTypeDate
			}
			return name == "период" || name == "period"
		case tParam:
			switch params[tokens[0].val].(type) {
			case time.Time, *time.Time:
				return true
			}
		}
		return false
	}
	if len(tokens) == 3 && tokens[0].kind == tIdent && tokens[1].kind == tDot && tokens[2].kind == tIdent {
		fields, ok := qualifiedColTypes[lowerFast(tokens[0].val)]
		if !ok {
			return false
		}
		if typ, ok := fields[projectionInputSQLKey(tokens[2].val)]; ok {
			return typ == metadata.FieldTypeDate
		}
		return false
	}
	return false
}

// momentTimeValue — контракт для DSL-значения «момент времени».
// Реализуется *runtime.MomentTime; интерфейс объявлен здесь чтобы не
// тянуть импорт runtime в query.
type momentTimeValue interface {
	PointInTime() (period time.Time, docID string)
}

// momentTimeCondition строит SQL-условие «строго до момента»:
//
//	(period < $1 OR (period = $1 AND recorder != $2))
//
// Логика «recorder != docID» гарантирует, что при перепроведении сам
// документ исключается из собственной сводки.
func (tr *translator) momentTimeCondition(mt momentTimeValue) string {
	d := dialectOrDefault(tr.opts.Dialect)
	period, docID := mt.PointInTime()
	tr.args = append(tr.args, period)
	periodPH := d.Placeholder(len(tr.args))
	if docID == "" {
		// document-less moment — простое сравнение
		return "period <= " + periodPH
	}
	id, err := uuid.Parse(docID)
	if err != nil {
		// docID — невалидный UUID, безопасный fallback: только по периоду.
		return "period <= " + periodPH
	}
	// period используется в SQL дважды (period < ... OR period = ...).
	// SQLite-плейсхолдеры анонимные ('?') — каждый '?' это отдельный
	// позиционный аргумент, поэтому period нужно добавить ВТОРЫМ аргументом
	// под второй плейсхолдер, иначе аргументы съезжают («missing argument»).
	// Для нумерованных диалектов ($n) лишний дубль period безвреден.
	tr.args = append(tr.args, period)
	periodPH2 := d.Placeholder(len(tr.args))
	if d.Name() == "sqlite" {
		tr.args = append(tr.args, id.String())
	} else {
		tr.args = append(tr.args, id)
	}
	docPH := d.Placeholder(len(tr.args))
	return fmt.Sprintf("(period < %s OR (period = %s AND recorder != %s))",
		periodPH, periodPH2, docPH)
}

// firstArgMoment возвращает *MomentTime если первый аргумент VT —
// это &Param и paramValues[name] = *MomentTime. Иначе nil — fallback на
// обычное period <= ...
func (tr *translator) firstArgMoment(args []tok) momentTimeValue {
	if len(args) != 1 || args[0].kind != tParam {
		return nil
	}
	v := tr.paramValues[args[0].val]
	if mt, ok := v.(momentTimeValue); ok {
		return mt
	}
	return nil
}

// systemColAlias maps the PascalCase русский alias for register system columns
// (period / вид_движения / recorder / line_number) to the actual DB column name.
// Используется и в SELECT/WHERE верхнего уровня, и после точки (alias.Период).
// entitySystemColAlias — системные колонки САМОГО объекта: в таблице они лежат
// физическими именами, а в языке запросов пишутся по-русски, как у регистров
// (#1436). documentOnly отмечает колонку, которой у справочника нет.
func entitySystemColAlias(name string) (col string, documentOnly, ok bool) {
	switch lowerFast(name) {
	case "проведен":
		return "posted", true, true
	case "пометкаудаления":
		return "deletion_mark", false, true
	}
	return "", false, false
}

// scopeEntityInfo собирает вид объекта и его собственные реквизиты.
func scopeEntityInfo(name string, opts CompileOpts) (sourceEntity, bool) {
	for _, e := range opts.Entities {
		if !strings.EqualFold(e.Name, name) {
			continue
		}
		fields := make(map[string]metadata.FieldType, len(e.Fields))
		for _, f := range e.Fields {
			fields[lowerFast(f.Name)] = f.Type
		}
		return sourceEntity{document: e.Kind == metadata.KindDocument, fields: fields}, true
	}
	return sourceEntity{}, false
}

// scopeReferenceEntities сохраняет метаданные целей ссылок главного источника,
// для которых основной переводчик строит авто-JOIN. Второй переход не добавляем.
func scopeReferenceEntities(name string, opts CompileOpts) map[string]sourceEntity {
	for _, e := range opts.Entities {
		if !strings.EqualFold(e.Name, name) {
			continue
		}
		targets := make(map[string]sourceEntity)
		for _, f := range e.Fields {
			if f.RefEntity == "" {
				continue
			}
			if target, ok := scopeEntityInfo(f.RefEntity, opts); ok {
				targets[lowerFast(f.Name)] = target
			}
		}
		return targets
	}
	return nil
}

// entitySystemColumn разрешает системную колонку объекта по ФАКТИЧЕСКИМ
// метаданным источника, а не по классу: класс не отличает документ от
// справочника. Собственный реквизит с тем же именем всегда важнее алиаса —
// иначе правка молча поменяла бы смысл уже работающего запроса.
func (s sourceScope) entitySystemColumn(qualifier, name string) (string, bool) {
	src, known := s.entities[lowerFast(qualifier)]
	if !known {
		return "", false
	}
	return src.systemColumn(name)
}

func (src sourceEntity) systemColumn(name string) (string, bool) {
	col, documentOnly, ok := entitySystemColAlias(name)
	if !ok {
		return "", false
	}
	if _, own := src.fields[lowerFast(name)]; own {
		return "", false
	}
	if documentOnly && !src.document {
		return "", false
	}
	return col, true
}

func systemColAlias(name string) (string, bool) {
	switch lowerFast(name) {
	case "период":
		return "period", true
	case "виддвижения":
		return "вид_движения", true
	case "регистратор":
		return "recorder", true
	case "номерстроки":
		return "line_number", true
	}
	return "", false
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
	}
	return true
}

// pgCast returns a PostgreSQL explicit cast suffix for v.
func pgCast(v any) string {
	switch v := v.(type) {
	case time.Time:
		return "::timestamptz"
	case string:
		// Строка, похожая на UUID, — ссылка. Приведение нужно: без него
		// «(&Склад ЕСТЬ ПУСТО ИЛИ …)» не типизируется («could not determine
		// data type of parameter»). Сравнение со строковым полем — отдельно,
		// см. uuidParamComparedToStringField.
		if isUUID(v) {
			return "::uuid"
		}
		return "::text"
	case float64, float32, decimal.Decimal:
		return "::numeric"
	case int, int32, int64, uint, uint32, uint64:
		return "::bigint"
	case bool:
		return "::boolean"
	}
	return ""
}
