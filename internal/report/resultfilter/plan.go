package resultfilter

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/query"
	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/shopspring/decimal"
)

const MaxConditions = 64
const MaxValueBytes = 4096
const MaxListValues = 100

type EnumLookup func(name string) []string

// ReferenceSelection resolves an authorised reference presentation or group selection
// to the actual catalog identifiers before a source result is scanned.
type ReferenceSelection func(field Field, op string, values []string) ([]uuid.UUID, error)

type condition struct {
	field   Field
	op      string
	value   any
	members map[uuid.UUID]struct{}
}
type Plan struct{ conditions []condition }

// New validates every condition before SQL or any row is read. It does not
// silently discard an invalid/withdrawn field from a saved preset.
func New(fields []Field, filters []reportpkg.Filter, enums EnumLookup, resolve ...ReferenceSelection) (*Plan, error) {
	if len(filters) > MaxConditions {
		return nil, fmt.Errorf("слишком много условий отбора")
	}
	byName := map[string]Field{}
	for _, f := range fields {
		byName[strings.ToLower(f.Name)] = f
	}
	p := &Plan{}
	for _, raw := range filters {
		f, ok := byName[strings.ToLower(raw.Field)]
		if !ok {
			return nil, fmt.Errorf("поле отбора недоступно или его происхождение не доказано")
		}
		valid := false
		for _, op := range f.Operators {
			if raw.Op == op {
				valid = true
			}
		}
		if !valid {
			return nil, fmt.Errorf("недопустимый оператор отбора")
		}
		if len(raw.Value) > MaxValueBytes {
			return nil, fmt.Errorf("значение отбора слишком велико")
		}
		if (raw.Op == "eq" || raw.Op == "ne" || raw.Op == "in" || raw.Op == "not_in") && len(f.KeyPath) != 0 && len(resolve) != 0 {
			values := raw.Values
			if raw.Op == "eq" || raw.Op == "ne" {
				values = []string{raw.Value}
			}
			if len(values) <= MaxListValues {
				if _, err := resolve[0](f, raw.Op, values); err != nil {
					return nil, err
				}
			}
		}
		c := condition{field: f, op: raw.Op}
		switch raw.Op {
		case "is_null", "not_null", "filled", "unfilled":
			if raw.Value != "" || len(raw.Values) != 0 {
				return nil, fmt.Errorf("условие заполнения не принимает значение")
			}
		case "in", "not_in", "in_group", "not_in_group":
			if raw.Value != "" || len(raw.Values) == 0 || len(raw.Values) > MaxListValues {
				return nil, fmt.Errorf("отбор требует список значений")
			}
			if raw.Op == "in_group" || raw.Op == "not_in_group" {
				if f.RefEntity == "" || len(resolve) == 0 {
					return nil, fmt.Errorf("отбор по группе для этого поля недоступен")
				}
				ids, err := resolve[0](f, raw.Op, raw.Values)
				if err != nil {
					return nil, err
				}
				c.members = idSet(ids)
			} else {
				values := make([]any, 0, len(raw.Values))
				for _, item := range raw.Values {
					if len(item) > MaxValueBytes {
						return nil, fmt.Errorf("значение отбора слишком велико")
					}
					v, err := parseValue(f, item, enums)
					if err != nil {
						return nil, fmt.Errorf("некорректное значение списка для %s", f.Name)
					}
					values = append(values, v)
				}
				c.value = values
			}
		default:
			if len(raw.Values) != 0 {
				return nil, fmt.Errorf("условие принимает одно значение")
			}
			if raw.Op == "contains" && f.RefEntity != "" {
				if len(resolve) == 0 {
					return nil, fmt.Errorf("поиск по представлению ссылки недоступен")
				}
				ids, err := resolve[0](f, raw.Op, []string{raw.Value})
				if err != nil {
					return nil, err
				}
				c.members = idSet(ids)
			} else {
				v, err := parseValue(f, raw.Value, enums)
				if err != nil {
					return nil, fmt.Errorf("некорректное значение отбора для %s", f.Name)
				}
				c.value = v
			}
		}
		p.conditions = append(p.conditions, c)
	}
	return p, nil
}
func (p *Plan) Empty() bool { return p == nil || len(p.conditions) == 0 }
func parseValue(f Field, raw string, enums EnumLookup) (any, error) {
	if f.RefEntity != "" {
		return uuid.Parse(raw)
	}
	if f.EnumName != "" {
		if enums != nil {
			for _, value := range enums(f.EnumName) {
				if raw == value {
					return raw, nil
				}
			}
		}
		return nil, fmt.Errorf("enum")
	}
	switch f.Type {
	case "string":
		return raw, nil
	case "number":
		// Bound both coefficient and exponent before decimal comparisons allocate.
		if len(raw) > 128 {
			return nil, fmt.Errorf("number")
		}
		d, err := decimal.NewFromString(raw)
		if err != nil || d.Exponent() < -1000 || d.Exponent() > 1000 {
			return nil, fmt.Errorf("number")
		}
		return d, nil
	case "bool":
		if raw == "true" {
			return true, nil
		}
		if raw == "false" {
			return false, nil
		}
		return nil, fmt.Errorf("bool")
	case "date", "datetime":
		if d, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return d, nil
		}
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02", "02.01.2006"} {
			if d, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
				return d, nil
			}
		}
	}
	return nil, fmt.Errorf("type")
}
func (p *Plan) Match(row map[string]any) (bool, error) {
	if p.Empty() {
		return true, nil
	}
	for _, c := range p.conditions {
		column := c.field.Name
		if len(c.field.KeyPath) != 0 {
			if c.field.KeyColumn == "" {
				return false, fmt.Errorf("идентификатор ссылочного поля недоступен")
			}
			column = c.field.KeyColumn
		}
		value, ok := row[column]
		if !ok {
			return false, fmt.Errorf("схема результата отчёта изменилась")
		}
		if c.op == "is_null" {
			if value != nil {
				return false, nil
			}
			continue
		}
		if c.op == "not_null" {
			if value == nil {
				return false, nil
			}
			continue
		}
		if c.op == "filled" || c.op == "unfilled" {
			if filterFilled(c.field, value) != (c.op == "filled") {
				return false, nil
			}
			continue
		}
		// SQL-style NULL comparisons never match, including !=. Empty strings,
		// false, zero and zero UUID remain actual typed values.
		if value == nil {
			return false, nil
		}
		matched, err := c.matches(value)
		if err != nil || !matched {
			return false, err
		}
	}
	return true, nil
}

func idSet(ids []uuid.UUID) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func (c condition) matches(value any) (bool, error) {
	if c.members != nil {
		id, err := uuid.Parse(fmt.Sprint(value))
		if err != nil {
			return false, fmt.Errorf("неверный тип ссылки результата")
		}
		_, found := c.members[id]
		return found != (c.op == "not_in_group"), nil
	}
	if list, ok := c.value.([]any); ok {
		for _, v := range list {
			cmp, err := compareValue(c.field, value, v)
			if err != nil {
				return false, err
			}
			if cmp == 0 {
				return c.op == "in", nil
			}
		}
		return c.op == "not_in", nil
	}
	switch c.op {
	case "contains", "not_contains", "starts_with", "not_starts_with":
		text, ok := value.(string)
		if !ok {
			return false, fmt.Errorf("неверный строковый тип результата")
		}
		text, search := strings.ToLower(text), strings.ToLower(c.value.(string))
		if c.op == "contains" || c.op == "not_contains" {
			return strings.Contains(text, search) == (c.op == "contains"), nil
		}
		return strings.HasPrefix(text, search) == (c.op == "starts_with"), nil
	}
	cmp, err := compareValue(c.field, value, c.value)
	if err != nil {
		return false, err
	}
	switch c.op {
	case "eq":
		return cmp == 0, nil
	case "ne":
		return cmp != 0, nil
	case "gt":
		return cmp > 0, nil
	case "ge":
		return cmp >= 0, nil
	case "lt":
		return cmp < 0, nil
	case "le":
		return cmp <= 0, nil
	default:
		return false, fmt.Errorf("недопустимый оператор отбора")
	}
}

func compareValue(field Field, value, target any) (int, error) {
	cmp := 0
	switch target := target.(type) {
	case decimal.Decimal:
		var d decimal.Decimal
		switch v := value.(type) {
		case decimal.Decimal:
			d = v
		case string:
			var err error
			d, err = decimal.NewFromString(v)
			if err != nil {
				return 0, fmt.Errorf("неверный тип числового результата")
			}
		case int64:
			d = decimal.NewFromInt(v)
		case int:
			d = decimal.NewFromInt(int64(v))
		default:
			return 0, fmt.Errorf("неверный тип числового результата")
		}
		if d.Exponent() < -1000 || d.Exponent() > 1000 {
			return 0, fmt.Errorf("число вне диапазона отбора")
		}
		cmp = d.Cmp(target)
	case time.Time:
		d, ok := query.ToDateValue(value)
		if !ok {
			return 0, fmt.Errorf("неверный тип даты результата")
		}
		if d.Before(target) {
			cmp = -1
		} else if d.After(target) {
			cmp = 1
		}
	case bool:
		v, ok := query.ToBoolValue(value)
		if !ok {
			return 0, fmt.Errorf("неверный булев тип результата")
		}
		if v != target {
			cmp = 1
		}
	case uuid.UUID:
		var id uuid.UUID
		var err error
		switch v := value.(type) {
		case uuid.UUID:
			id = v
		case string:
			id, err = uuid.Parse(v)
		default:
			err = fmt.Errorf("uuid")
		}
		if err != nil {
			return 0, fmt.Errorf("неверный тип ссылки результата")
		}
		if id != target {
			cmp = 1
		}
	case string:
		s, ok := value.(string)
		if !ok {
			return 0, fmt.Errorf("неверный строковый тип результата")
		}
		cmp = strings.Compare(s, target)
	default:
		return 0, fmt.Errorf("неподдержанный тип отбора %s", strconv.Quote(field.Type))
	}
	return cmp, nil
}

func filterFilled(field Field, value any) bool {
	if value == nil {
		return false
	}
	switch {
	case field.RefEntity != "":
		id, err := uuid.Parse(fmt.Sprint(value))
		return err == nil && id != uuid.Nil
	case field.Type == "date" || field.Type == "datetime":
		date, ok := query.ToDateValue(value)
		return ok && !date.IsZero()
	case field.Type == "number":
		cmp, err := compareValue(field, value, decimal.Zero)
		return err == nil && cmp != 0
	case field.Type == "string" || field.EnumName != "":
		text, ok := value.(string)
		return ok && strings.TrimSpace(text) != ""
	default:
		return true
	}
}
