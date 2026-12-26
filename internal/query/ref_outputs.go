package query

import (
	"sort"
	"strconv"
	"strings"

	"github.com/ivantit66/onebase/internal/metadata"
)

// Колонки-ссылки результата (#1150, #2690, #2868).
//
// Транслятор отмечает каждый путь списка выборки, который он эмитировал
// идентификатором ссылки (refSpan): собственная Ссылка источника — главного и
// присоединённого, Реквизит.Ссылка, ссылочный реквизит через квалификатор
// (П.Товар), Регистратор регистра, ссылочное субконто бухрегистра. Отметка
// ставится в момент эмиссии: только транслятор знает, во что разрешился путь,
// — одноимённые алиасы, затенение и навигация решаются там.
//
// После трансляции referenceOutputs сопоставляет отметки с колонками
// результата. Элемент выборки — ссылка, если он целиком совпадает с
// отмеченным путём, если это ВЫБОР, каждая ветвь которого — ссылка или NULL,
// или колонка производной таблицы, доказанная ссылкой внутри неё. Колонка
// ОБЪЕДИНИТЬ — ссылка, только если ссылка стоит на её позиции во всех ветвях.
// Всё остальное — не ссылка, как бы ни выглядело значение: потребители
// подставляют подпись по доказательству, а не по виду строки (#2690).

// refSpan — путь [from, to) списка выборки, эмитированный идентификатором
// ссылки на одну из сущностей targets. key — имя колонки результата, если у
// элемента нет «КАК».
type refSpan struct {
	from, to int
	targets  []string
	key      string
	// typed — путь прежнего контракта TypedColumns (план 159): собственная
	// Ссылка источника и Реквизит.Ссылка. Пустое значение остальных форм
	// остаётся Неопределено, как было.
	typed bool
}

// refOutput — колонка результата, доказанная ссылкой.
type refOutput struct {
	targets []string
	// direct — элемент выборки сам является отмеченным путём, а не ВЫБОР и не
	// колонка производной таблицы.
	direct bool
	typed  bool
}

// noteRefSpan отмечает путь, который заканчивается только что разобранным
// идентификатором, если он стоит в списке выборки.
func (tr *translator) noteRefSpan(targets []string, key string, typed bool) {
	last := tr.pos - 1
	if len(targets) == 0 || key == "" || tr.sourceCtx.sectionAt(last) != sectionSelect {
		return
	}
	start := last
	for start >= 2 && tr.tokens[start-1].kind == tDot && tr.tokens[start-2].kind == tIdent {
		start -= 2
	}
	tr.refSpans = append(tr.refSpans, refSpan{from: start, to: tr.pos, targets: targets, key: key, typed: typed})
}

func refTarget(entity string) []string {
	if entity == "" {
		return nil
	}
	return []string{entity}
}

// recorderTargets — на что может указывать Регистратор: движения пишет
// проведение документа, но и запись любого объекта (#2868). Документы стоят
// первыми — их ищут раньше; порядок не зависит от порядка реестра.
func (tr *translator) recorderTargets() []string {
	if tr.recorders != nil {
		return tr.recorders
	}
	var docs, rest []string
	for _, e := range tr.opts.Entities {
		if e == nil {
			continue
		}
		// Синтетическая сущность табличной части — не объект базы.
		if _, tablePart := tr.opts.tablePartSources[lowerFast(e.Name)]; tablePart {
			continue
		}
		if e.Kind == metadata.KindDocument {
			docs = append(docs, e.Name)
		} else {
			rest = append(rest, e.Name)
		}
	}
	sort.Strings(docs)
	sort.Strings(rest)
	tr.recorders = append(append([]string{}, docs...), rest...)
	return tr.recorders
}

// sourcesForQualifier — позиции источников области scopeID, доступных под
// квалификатором q: по имени объекта, имени таблицы или алиасу «КАК».
func (tr *translator) sourcesForQualifier(scopeID int, q string) []int {
	var out []int
	for p, sp := range tr.sourceCtx.sources {
		if sp.scopeID != scopeID || p+2 >= len(tr.tokens) || tr.tokens[p].kind != tIdent {
			continue
		}
		typeUpper := upperFast(tr.tokens[p].val)
		if !isSourceType(typeUpper) {
			continue
		}
		name := tr.tokens[p+2].val
		if lowerFast(name) == q || sourceToTable(typeUpper, name) == q || tr.sourceAliasAt(p) == q {
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}

// sourceAliasAt — алиас «КАК» источника в позиции p; у виртуальной таблицы
// он стоит после списка аргументов.
func (tr *translator) sourceAliasAt(p int) string {
	toks := tr.tokens
	end := p + 3
	if end+2 < len(toks) && toks[end].kind == tDot && toks[end+2].kind == tLParen {
		depth := 0
	args:
		for j := end + 2; j < len(toks); j++ {
			switch toks[j].kind {
			case tLParen:
				depth++
			case tRParen:
				depth--
				if depth == 0 {
					end = j + 1
					break args
				}
			}
		}
	}
	if end+1 < len(toks) && toks[end].kind == tIdent && toks[end+1].kind == tIdent {
		if kw, ok := sqlKW(toks[end].val); ok && kw == "AS" {
			return lowerFast(toks[end+1].val)
		}
	}
	return ""
}

// sourceEntityByQualifier — сущность, чью собственную Ссылку даёт «q.Ссылка»:
// справочник или документ под этим квалификатором (табличная часть — её
// владелец). Регистр, виртуальная таблица и производная таблица своей ссылки
// не имеют; два разных объекта под одним именем — неоднозначность.
func (tr *translator) sourceEntityByQualifier(pos int, q string) string {
	scopeID, ok := tr.sourceCtx.qualifierScopeIDAt(pos, q)
	if !ok {
		return ""
	}
	if _, derived := tr.sourceCtx.scopes[scopeID].derivedAliases[q]; derived {
		return ""
	}
	entity := ""
	for _, p := range tr.sourcesForQualifier(scopeID, q) {
		e := tr.entitySourceName(p)
		if e == "" || (entity != "" && !strings.EqualFold(entity, e)) {
			return ""
		}
		entity = e
	}
	return entity
}

func (tr *translator) entitySourceName(p int) string {
	typeUpper := upperFast(tr.tokens[p].val)
	if !isEntitySourceType(typeUpper) || (p+3 < len(tr.tokens) && tr.tokens[p+3].kind == tDot) {
		return ""
	}
	name := tr.tokens[p+2].val
	if tps, ok := tr.opts.tablePartSources[lowerFast(name)]; ok {
		return tps.owner.Name
	}
	for _, e := range tr.opts.Entities {
		if e != nil && strings.EqualFold(e.Name, name) {
			return e.Name
		}
	}
	return ""
}

// subcontoTarget — сущность ссылочного субконто «[Q.]СубконтоN» бухрегистра
// (таблицы или виртуальной таблицы): колонка субконтоN хранит идентификатор
// значения разреза, а не его представление.
func (tr *translator) subcontoTarget(pos int, prevDot bool) string {
	const prefix = "субконто"
	name := lowerFast(tr.tokens[pos].val)
	if !strings.HasPrefix(name, prefix) {
		return ""
	}
	n, err := strconv.Atoi(name[len(prefix):])
	if err != nil || n < 1 {
		return ""
	}
	var sources []int
	if prevDot {
		if pos < 2 || (pos >= 3 && tr.tokens[pos-3].kind == tDot) {
			return "" // Q.R.СубконтоN — навигация по ссылке, не колонка регистра
		}
		q := lowerFast(tr.tokens[pos-2].val)
		scopeID, ok := tr.sourceCtx.qualifierScopeIDAt(pos, q)
		if !ok {
			return ""
		}
		sources = tr.sourcesForQualifier(scopeID, q)
	} else if scope, ok := tr.sourceCtx.scopeAt(pos); ok && scope.mainSourcePos >= 0 {
		sources = []int{scope.mainSourcePos}
	}
	target := ""
	for _, p := range sources {
		if p+2 >= len(tr.tokens) || tr.tokens[p].kind != tIdent || !isAccountRegType(upperFast(tr.tokens[p].val)) {
			return ""
		}
		ar := tr.findAccountRegister(tr.tokens[p+2].val)
		if ar == nil || n > len(ar.Subconto) {
			return ""
		}
		e := strings.TrimSpace(ar.Subconto[n-1].RefEntity)
		if e == "" || (target != "" && !strings.EqualFold(target, e)) {
			return ""
		}
		target = e
	}
	return target
}

// referenceOutputs — колонки-ссылки результата по имени колонки (в нижнем
// регистре, как у RefColumns).
func (tr *translator) referenceOutputs() map[string]refOutput {
	if len(tr.sourceCtx.scopes) == 0 {
		return nil
	}
	// Имена результата задаёт первый SELECT и его ветви ОБЪЕДИНИТЬ. Второй
	// SELECT верхнего уровня вне этой цепочки (ветвь в скобках) соответствие
	// колонок не доказывает.
	for _, scope := range tr.sourceCtx.scopes {
		if scope.parent < 0 && scope.unionFirst != 0 {
			return nil
		}
	}
	p := refOutputProver{tr: tr, spans: make(map[[2]int]refSpan, len(tr.refSpans)), memo: map[int]map[string]refOutput{}}
	for _, sp := range tr.refSpans {
		p.spans[[2]int{sp.from, sp.to}] = sp
	}
	return p.group(0)
}

type refOutputProver struct {
	tr    *translator
	spans map[[2]int]refSpan
	memo  map[int]map[string]refOutput
}

// group доказывает колонки SELECT first и его ветвей ОБЪЕДИНИТЬ по позициям.
func (p *refOutputProver) group(first int) map[string]refOutput {
	if out, done := p.memo[first]; done {
		return out
	}
	p.memo[first] = nil // рекурсия через производную таблицу самой себя не доказывает
	var branches []int
	for id, scope := range p.tr.sourceCtx.scopes {
		if scope.unionFirst == first {
			branches = append(branches, id)
		}
	}
	type column struct {
		key string
		out *refOutput
	}
	var columns []column
	for bi, id := range branches {
		items, ok := p.tr.projectionItems(id)
		if !ok || (bi > 0 && len(items) != len(columns)) {
			return nil
		}
		for i, item := range items {
			if item.star {
				// Звёздочка не доказывает своих колонок; в ОБЪЕДИНИТЬ она
				// сдвигает позиции, и сопоставить ветви уже нельзя.
				if len(branches) > 1 {
					return nil
				}
				columns = append(columns, column{})
				continue
			}
			out, key := p.item(id, item.from, item.to)
			if bi == 0 {
				switch {
				case item.alias != "" && isReferenceName(item.alias):
					key = "id" // «КАК Ссылка» эмитит алиас id (#1150)
				case item.alias != "":
					key = item.alias
				case out == nil:
					key = p.tr.plainOutputKey(item.from, item.to)
				}
				columns = append(columns, column{key: key, out: out})
				continue
			}
			c := &columns[i]
			if c.out == nil {
				continue
			}
			if out == nil {
				c.out = nil
				continue
			}
			c.out = &refOutput{targets: mergeTargets(c.out.targets, out.targets), direct: c.out.direct && out.direct}
		}
	}
	// Одно имя у нескольких элементов: в строке результата остаётся одно
	// значение, и оно ссылка, только если ссылками доказаны все одноимённые
	// элементы. Сравнение — по физическому имени, как его видит СУБД.
	type named struct {
		key     string
		out     refOutput
		blocked bool
	}
	byPhysical := map[string]*named{}
	var order []string
	for _, c := range columns {
		if c.key == "" {
			continue
		}
		physical := metadata.SQLIdent(c.key)
		prev := byPhysical[physical]
		if prev == nil {
			n := &named{key: c.key, blocked: c.out == nil}
			if c.out != nil {
				n.out = *c.out
			}
			byPhysical[physical] = n
			order = append(order, physical)
			continue
		}
		if c.out == nil || prev.blocked || prev.key != c.key {
			prev.blocked = true
			continue
		}
		prev.out = refOutput{targets: mergeTargets(prev.out.targets, c.out.targets), direct: prev.out.direct && c.out.direct}
	}
	out := map[string]refOutput{}
	for _, physical := range order {
		if n := byPhysical[physical]; !n.blocked {
			out[n.key] = n.out
		}
	}
	p.memo[first] = out
	return out
}

// item доказывает элемент выборки [from, to) без «КАК». Второе значение — имя
// колонки, которое ему даёт SQL без явного алиаса (пусто — не известно).
func (p *refOutputProver) item(scopeID, from, to int) (*refOutput, string) {
	if sp, ok := p.spans[[2]int{from, to}]; ok {
		return &refOutput{targets: sp.targets, direct: true, typed: sp.typed}, sp.key
	}
	toks := p.tr.tokens
	if to-from >= 3 && isKeywordTok(toks[from], "CASE") && isKeywordTok(toks[to-1], "END") {
		if targets := p.caseTargets(scopeID, from, to); len(targets) > 0 {
			// Без «КАК» СУБД называет колонку ВЫБОР по-своему — имени нет.
			return &refOutput{targets: targets}, ""
		}
		return nil, ""
	}
	return p.derived(scopeID, from, to)
}

// caseTargets — сущности ссылок, которые возвращает ВЫБОР [from, to): каждая
// ветвь ТОГДА/ИНАЧЕ обязана быть доказанной ссылкой или NULL (отсутствие
// ИНАЧЕ — тоже NULL). Хотя бы одна ветвь — ссылка.
func (p *refOutputProver) caseTargets(scopeID, from, to int) []string {
	toks := p.tr.tokens
	var results [][2]int
	depth, nested, start := 0, 0, -1
	for i := from + 1; i < to-1; i++ {
		switch toks[i].kind {
		case tLParen:
			depth++
			continue
		case tRParen:
			depth--
			continue
		case tIdent:
		default:
			continue
		}
		if depth != 0 {
			continue
		}
		kw, ok := sqlKW(toks[i].val)
		if !ok {
			continue
		}
		switch kw {
		case "CASE":
			nested++
		case "END":
			if nested == 0 {
				return nil // ВЫБОР закрылся раньше конца элемента: это выражение
			}
			nested--
		case "WHEN", "ELSE":
			if nested > 0 {
				continue
			}
			if start >= 0 {
				results = append(results, [2]int{start, i})
				start = -1
			}
			if kw == "ELSE" {
				start = i + 1
			}
		case "THEN":
			if nested == 0 {
				start = i + 1
			}
		}
	}
	if start >= 0 {
		results = append(results, [2]int{start, to - 1})
	}
	if depth != 0 || nested != 0 {
		return nil
	}
	var targets []string
	for _, r := range results {
		if r[1]-r[0] == 1 && isKeywordTok(toks[r[0]], "NULL") {
			continue
		}
		out, _ := p.item(scopeID, r[0], r[1])
		if out == nil {
			return nil
		}
		targets = mergeTargets(targets, out.targets)
	}
	return targets
}

// derived доказывает колонку производной таблицы — «Д.Поле» или голое «Поле»,
// когда производная таблица — единственный источник, — по проекции самого
// подзапроса.
func (p *refOutputProver) derived(scopeID, from, to int) (*refOutput, string) {
	tr, toks := p.tr, p.tr.tokens
	scope := tr.sourceCtx.scopes[scopeID]
	var qualifier, name string
	switch {
	case to-from == 1 && toks[from].kind == tIdent && scope.sourceCount == 1:
		qualifier, name = scope.mainTable, lowerFast(toks[from].val)
	case to-from == 3 && toks[from].kind == tIdent && toks[from+1].kind == tDot && toks[from+2].kind == tIdent:
		qualifier, name = lowerFast(toks[from].val), lowerFast(toks[from+2].val)
	default:
		return nil, ""
	}
	child, ok := scope.derivedAliases[qualifier]
	if !ok {
		return nil, ""
	}
	key := "id"
	if !isReferenceName(name) {
		key = tr.sourceCtx.derivedOutputColumn(toks, child, name, map[int]bool{})
	}
	out, ok := p.group(tr.sourceCtx.scopes[child].unionFirst)[key]
	if !ok {
		return nil, ""
	}
	return &refOutput{targets: out.targets}, key
}

// projectionItem — элемент списка выборки: выражение [from, to) и алиас «КАК».
type projectionItem struct {
	from, to int
	alias    string
	star     bool
}

// projectionItems делит список выборки области scopeID на элементы по
// запятым её уровня скобок.
func (tr *translator) projectionItems(scopeID int) ([]projectionItem, bool) {
	toks, ctx := tr.tokens, tr.sourceCtx
	start := -1
	for i, t := range toks {
		if id, ok := ctx.scopeIDAt(i); ok && id == scopeID && isKeywordTok(t, "SELECT") {
			start = i
			break
		}
	}
	if start < 0 {
		return nil, false
	}
	depth := ctx.tokenDepth[start]
	from := selectProjectionStart(toks, start)
	var items []projectionItem
	add := func(to int) bool {
		item := projectionItem{from: from, to: to}
		for j := from; j < to; j++ {
			if ctx.tokenDepth[j] != depth || !isKeywordTok(toks[j], "AS") {
				continue
			}
			if j+2 != to || toks[j+1].kind != tIdent {
				return false
			}
			item.to, item.alias = j, lowerFast(toks[j+1].val)
			break
		}
		if item.to <= item.from {
			return false
		}
		item.star = toks[item.to-1].kind == tStar
		items = append(items, item)
		return true
	}
	i := from
scan:
	for ; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tEOF || ctx.tokenDepth[i] < depth {
			break
		}
		if ctx.tokenDepth[i] > depth {
			continue
		}
		switch t.kind {
		case tRParen:
			break scan
		case tComma:
			if !add(i) {
				return nil, false
			}
			from = i + 1
		case tIdent:
			if kw, ok := sqlKW(t.val); ok {
				switch kw {
				case "FROM", "UNION", "WHERE", "GROUP", "ORDER", "HAVING":
					break scan
				}
			}
		}
	}
	if !add(i) {
		return nil, false
	}
	return items, true
}

// plainOutputKey — имя колонки результата у элемента без «КАК», который не
// доказан ссылкой: нужно, чтобы одноимённая ссылка не забрала его значение.
func (tr *translator) plainOutputKey(from, to int) string {
	col, _ := parseProjectionItem(tr.tokens[from:to])
	if col.Output == "" || len(col.Path) == 0 {
		return ""
	}
	return projectionSQLKey(tr.tokens, tr.sourceCtx, col, from+2*len(col.Path)-1)
}

func isKeywordTok(t tok, kw string) bool {
	if t.kind != tIdent {
		return false
	}
	got, ok := sqlKW(t.val)
	return ok && got == kw
}

// mergeTargets объединяет списки сущностей без повторов, сохраняя порядок.
func mergeTargets(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, name := range b {
		dup := false
		for _, have := range out {
			if strings.EqualFold(have, name) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, name)
		}
	}
	return out
}

// qualifiedRefTarget — сущность ссылочного реквизита «Q.Реквизит» источника Q:
// такая колонка хранит идентификатор, а голый «Реквизит» разворачивается в
// представление.
func (tr *translator) qualifiedRefTarget(pos int, lower string) string {
	typ, _, known := tr.columnTypeAt(pos, lower, tr.columnQualifierAt(pos))
	if !known || !metadata.IsReference(typ) {
		return ""
	}
	return strings.TrimSpace(metadata.RefName(typ))
}

// refSpanKey — имя колонки результата без «КАК»: алиас, выставленный колонке
// производной таблицы, иначе сама колонка.
func refSpanKey(alias, col string) string {
	if alias != "" {
		return alias
	}
	return col
}
