// Package listfilter validates form filters without executing queries or resolving a session.
package listfilter

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

type Error struct {
	Field, Op string
	Cause     error
}

func (e *Error) Error() string { return fmt.Sprintf("field=%q op=%q: %v", e.Field, e.Op, e.Cause) }

// Compile leaves the current user symbolic. Query execution stays with the caller.
func Compile(ent *metadata.Entity, c metadata.FormListCondition, lookup func(string) *metadata.Entity) (storage.Predicate, error) {
	p, err := compile(ent, c, lookup)
	if err != nil {
		return storage.Predicate{}, &Error{c.Field, c.Op, err}
	}
	return p, nil
}

func compile(ent *metadata.Entity, c metadata.FormListCondition, lookup func(string) *metadata.Entity) (storage.Predicate, error) {
	var p storage.Predicate
	op := strings.ToLower(strings.TrimSpace(c.Op))
	field := strings.TrimSpace(c.Field)
	if c.ValueQuery != "" {
		_, err := c.ValueQueryField(ent)
		return p, err
	}
	if strings.TrimSpace(c.Query) != "" {
		if field != "" || op != "" || c.Value != "" {
			return p, fmt.Errorf("query несовместим с field, op или value")
		}
		return p, nil
	}
	switch op {
	case "":
		op = "eq"
	case "eq", "ne", "empty", "not_empty":
	default:
		return p, fmt.Errorf("оператор %q не поддерживается для скалярного значения", op)
	}
	head, attr, nested := strings.Cut(field, ".")
	if nested && (strings.TrimSpace(attr) == "" || head == "" || strings.Contains(attr, ".")) {
		return p, fmt.Errorf("допустимо одно разыменование без пустых сегментов")
	}
	f := storage.PredicateField(ent, head)
	if f == nil {
		return p, fmt.Errorf("поле %q не найдено у %s", head, ent.Name)
	}
	if nested {
		if f.RefEntity == "" {
			return p, fmt.Errorf("%q не ссылочный реквизит", head)
		}
		if strings.HasPrefix(f.RefEntity, "_") {
			if !strings.EqualFold(f.RefEntity, metadata.SystemUsersEntity) || !strings.EqualFold(attr, "id") {
				return p, fmt.Errorf("системное разыменование не поддерживается")
			}
			field = head
		} else {
			target := lookup(f.RefEntity)
			if target == nil {
				return p, fmt.Errorf("сущность %q не найдена", f.RefEntity)
			}
			f = storage.PredicateField(target, attr)
			if f == nil {
				return p, fmt.Errorf("реквизит %q не найден у %s", attr, target.Name)
			}
			p.Field, p.RefEntity = head, target
			field = attr
		}
	}
	leaf := storage.Predicate{Field: field, Op: op}
	if op == "empty" || op == "not_empty" {
		// UUID columns must never be compared with an empty string.
		if f.RefEntity != "" {
			leaf.Op = "eq"
			if op == "not_empty" {
				leaf.Op = "ne"
			}
		}
	} else {
		v, err := literal(f, c.Value)
		if err != nil {
			return p, err
		}
		leaf.Value = v
	}
	if p.RefEntity == nil {
		return leaf, nil
	}
	p.RefPredicate = &leaf
	return p, nil
}

func literal(f *metadata.Field, raw string) (any, error) {
	if raw == metadata.ListFilterCurrentUser {
		if f.RefEntity == "" && f.Type != metadata.FieldTypeString {
			return nil, fmt.Errorf("тип поля не допускает %s", raw)
		}
		return raw, nil
	}
	if raw == "" && (f.RefEntity != "" || f.Type == metadata.FieldTypeDate || f.Type == metadata.FieldTypeBool || f.Type == metadata.FieldTypeNumber) {
		return nil, nil
	}
	switch {
	case f.RefEntity != "":
		return uuid.Parse(raw)
	case f.Type == metadata.FieldTypeNumber:
		return storage.PredicateNumberValue(f, raw)
	case f.Type == metadata.FieldTypeBool:
		if v, ok := storage.ParseBoolValue(raw); ok {
			return v, nil
		}
		return nil, fmt.Errorf("некорректное логическое значение")
	case f.Type == metadata.FieldTypeDate:
		if v, ok := storage.ParseRegPeriod(raw); ok {
			return v, nil
		}
		return nil, fmt.Errorf("некорректная дата")
	}
	return raw, nil
}
