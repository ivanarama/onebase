package query

import (
	"strings"
	"time"
)

// dateOperand describes the original token positions of a scalar column or
// parameter, including any parentheses enclosing the entire operand.
type dateOperand struct {
	first, last int
	token       int
}

func (tr *translator) dateOperandAt(pos, step int) (dateOperand, bool) {
	inRange := func(i int) bool { return i >= 0 && i < len(tr.tokens) }
	open, close := tLParen, tRParen
	if step < 0 {
		open, close = close, open
	}
	i, depth := pos, 0
	for inRange(i) && tr.tokens[i].kind == open {
		depth++
		i += step
	}
	if !inRange(i) || tr.tokens[i].kind != tParam && tr.tokens[i].kind != tIdent {
		return dateOperand{}, false
	}
	leaf := i
	if tr.tokens[i].kind == tIdent {
		for inRange(i+2*step) && tr.tokens[i+step].kind == tDot && tr.tokens[i+2*step].kind == tIdent {
			i += 2 * step
		}
		leaf = max(i, leaf)
	}
	for ; depth > 0; depth-- {
		i += step
		if !inRange(i) || tr.tokens[i].kind != close {
			return dateOperand{}, false
		}
	}
	return dateOperand{first: min(pos, i), last: max(pos, i), token: leaf}, true
}

// Only mark complete operands. A function call or arithmetic expression
// may contain the same date field or parameter without evaluating to a date.
func (tr *translator) dateOperandBoundary(i int, left bool) bool {
	if i < 0 || i >= len(tr.tokens) {
		return true
	}
	t := tr.tokens[i]
	switch t.kind {
	case tEOF, tComma:
		return true
	case tLParen:
		return left
	case tRParen:
		return !left
	case tIdent:
		_, ok := sqlKW(t.val)
		return ok
	default:
		return false
	}
}

func (tr *translator) dateInParams(start int) ([]int, int) {
	if start >= len(tr.tokens) || tr.tokens[start].kind != tLParen {
		return nil, start
	}
	var params []int
	for i := start + 1; i < len(tr.tokens); {
		item, ok := tr.dateOperandAt(i, 1)
		if !ok || !tr.dateInParam(item.token) {
			return nil, i
		}
		params = append(params, item.token)
		i = item.last + 1
		if i >= len(tr.tokens) {
			return nil, i
		}
		switch tr.tokens[i].kind {
		case tRParen:
			return params, i + 1
		case tComma:
			i++
		default:
			return nil, i
		}
	}
	return nil, start
}

// Array parameters use the same date encoding as scalar IN items. An untyped
// or heterogeneous list retains the ordinary parameter expansion.
func (tr *translator) dateInParam(pos int) bool {
	if tr.timeParamAt(pos) {
		return true
	}
	if tr.tokens[pos].kind != tParam {
		return false
	}
	items, ok := tr.paramValues[tr.tokens[pos].val].([]any)
	if !ok {
		return false
	}
	hasDate := false
	for _, item := range items {
		switch v := item.(type) {
		case time.Time, *time.Time:
			hasDate = true
		case nil:
		case string:
			if v != "" {
				return false
			}
		default:
			return false
		}
	}
	return hasDate
}

// IN arrays ordinarily bind time.Time directly. On SQLite that would truncate
// fractional seconds and leave UTC offsets incomparable with textual register dates.
func (tr *translator) addSQLiteDateList(items []any) string {
	var placeholders []string
	for _, item := range items {
		var moment time.Time
		switch v := item.(type) {
		case time.Time:
			moment = v
		case *time.Time:
			if v == nil {
				placeholders = append(placeholders, "NULL")
				continue
			}
			moment = *v
		default:
			continue // nil and empty string, as in addParam
		}
		tr.args = append(tr.args, moment.UTC().Format(time.RFC3339Nano))
		placeholders = append(placeholders, "ob_utc_datetime(?)")
	}
	return strings.Join(placeholders, ", ")
}

// Index both halves of a register comparison together. Positions remain tied
// to the source text so parentheses, repeated parameters and aliases survive
// emission, while string comparisons and scalar expressions stay unchanged.
func (tr *translator) indexRegisterDateParams() map[int]int {
	if dialectOrDefault(tr.opts.Dialect).Name() != "sqlite" || len(tr.paramValues) == 0 ||
		(len(tr.opts.Registers)+len(tr.opts.InfoRegs)+len(tr.opts.AccountRegs) == 0) {
		return nil
	}
	var fields map[int]int
	for op := range tr.tokens {
		cmp := tr.comparisonOpAt(op)
		between := tr.keywordAt(op, "МЕЖДУ", "BETWEEN")
		in := tr.keywordAt(op, "В", "IN")
		if !cmp && !between && !in {
			continue
		}
		leftEnd := op - 1
		if (in || between) && tr.keywordAt(leftEnd, "НЕ", "NOT") {
			leftEnd--
		}
		left, ok := tr.dateOperandAt(leftEnd, -1)
		if !ok || !tr.dateOperandBoundary(left.first-1, true) {
			continue
		}
		field := left.token
		var params []int
		var end int
		if in {
			params, end = tr.dateInParams(op + 1)
		} else {
			right, ok := tr.dateOperandAt(op+1, 1)
			if !ok {
				continue
			}
			end = right.last + 1
			if between {
				if !tr.keywordAt(end, "И", "AND") {
					continue
				}
				hi, ok := tr.dateOperandAt(end+1, 1)
				if !ok || !tr.dateBoundaryParamAt(right.token) || !tr.dateBoundaryParamAt(hi.token) ||
					(!tr.timeParamAt(right.token) && !tr.timeParamAt(hi.token)) {
					continue
				}
				params = []int{right.token, hi.token}
				end = hi.last + 1
			} else if tr.timeParamAt(right.token) {
				params = []int{right.token}
			} else if tr.timeParamAt(left.token) {
				field, params = right.token, []int{left.token}
			}
		}
		if len(params) == 0 || !tr.dateOperandBoundary(end, false) || !tr.registerFieldAt(field) || !tr.dateFieldAt(field) {
			continue
		}
		if fields == nil {
			fields = make(map[int]int)
		}
		fields[field] = field
		for _, param := range params {
			fields[param] = field
		}
	}
	return fields
}
