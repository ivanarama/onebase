package storage

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
)

func referenceListCondition(d Dialect, column string, argIdx int, filter FilterValue) (string, []any) {
	values := filter.ReferenceValues
	switch filter.ReferenceOperator {
	case "eq", "ne":
		if len(values) != 1 {
			return "1 = 0", nil
		}
	case "in", "not_in":
		if len(values) == 0 || len(values) > MaxListReferenceValues {
			return "1 = 0", nil
		}
	default:
		return "1 = 0", nil
	}

	var args []any
	var placeholders []string
	includeEmpty := false
	for _, value := range values {
		if value == EmptyListReference {
			includeEmpty = true
			continue
		}
		id, err := uuid.Parse(value)
		if err != nil {
			return "1 = 0", nil
		}
		placeholders = append(placeholders, d.Placeholder(argIdx+len(args)))
		args = append(args, idArg(d, id))
	}
	var alternatives []string
	if len(placeholders) > 0 {
		// Make membership two-valued so its negation can include unset fields.
		alternatives = append(alternatives, fmt.Sprintf("(%s IS NOT NULL AND %s IN (%s))", column, column, strings.Join(placeholders, ", ")))
	}
	if includeEmpty {
		alternatives = append(alternatives, fmt.Sprintf("(%s IS NULL OR %s = %s)", column, column, d.Placeholder(argIdx+len(args))))
		args = append(args, idArg(d, uuid.Nil))
	}
	condition := "(" + strings.Join(alternatives, " OR ") + ")"
	if filter.ReferenceOperator == "ne" || filter.ReferenceOperator == "not_in" {
		condition = "NOT " + condition
	}
	return condition, args
}
