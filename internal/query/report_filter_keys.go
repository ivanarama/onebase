package query

import (
	"fmt"
	"slices"
	"strings"
)

// ReportKeysAvailable permits a second projection of a direct reference's
// identity without changing DISTINCT, grouped or compound query cardinality.
func reportKeysAvailable(tokens []tok) bool {
	start, ok := singleSelectStart(tokens)
	if !ok || topLevelFrom(tokens, start) == len(tokens) {
		return false
	}
	for i, t := range tokens {
		if t.kind != tIdent {
			continue
		}
		switch upperFast(t.val) {
		case "DISTINCT", "РАЗЛИЧНЫЕ", "GROUP", "СГРУППИРОВАТЬ":
			return false
		}
		if i+1 < len(tokens) && tokens[i+1].kind == tLParen {
			switch upperFast(t.val) {
			case "COUNT", "SUM", "AVG", "MIN", "MAX", "КОЛИЧЕСТВО", "СУММА", "СРЕДНЕЕ", "МИНИМУМ", "МАКСИМУМ":
				return false
			}
		}
	}
	return true
}

// addReportKeys adds private UUID columns from already proven, direct
// projections. The keys are consumed by the filter before returning any row.
func addReportKeys(tokens []tok, paths map[string][]string) ([]tok, map[string]string, error) {
	if len(paths) == 0 {
		return tokens, nil, nil
	}
	if !reportKeysAvailable(tokens) {
		return nil, nil, fmt.Errorf("поля источника нельзя отобрать по идентификатору")
	}
	start, _ := singleSelectStart(tokens)
	end := topLevelFrom(tokens, start)
	var additions []tok
	used := map[string]bool{}
	for _, t := range tokens {
		if t.kind == tIdent {
			used[strings.ToLower(t.val)] = true
		}
	}
	var names []string
	for name := range paths {
		names = append(names, name)
	}
	slices.Sort(names)
	keys := make(map[string]string, len(names))
	for i, name := range names {
		path := paths[name]
		if len(path) == 0 {
			return nil, nil, fmt.Errorf("отсутствует путь ссылочного поля")
		}
		alias := fmt.Sprintf("__ob_report_key_%d", i)
		for used[alias] {
			alias += "_"
		}
		used[alias] = true
		keys[name] = alias
		additions = append(additions, tok{kind: tComma, val: ","})
		for _, part := range path {
			additions = append(additions, tok{kind: tIdent, val: part}, tok{kind: tDot, val: "."})
		}
		additions = append(additions, tok{kind: tIdent, val: "Ссылка"}, tok{kind: tIdent, val: "КАК"}, tok{kind: tIdent, val: alias})
	}
	return slices.Concat(tokens[:end], additions, tokens[end:]), keys, nil
}
