package resultfilter

import (
	"fmt"
	"strings"

	"github.com/ivantit66/onebase/internal/query"
	reportpkg "github.com/ivantit66/onebase/internal/report"
)

// OrderSource applies validated order to a source before the report can limit
// or paginate rows. Only an unmasked, unambiguous output column may be sorted.
func OrderSource(source query.Result, fields []Field, keys []reportpkg.SortKey, sqlite bool) (query.Result, error) {
	if len(keys) == 0 {
		return source, nil
	}
	if len(keys) > MaxConditions {
		return source, fmt.Errorf("слишком много полей сортировки")
	}
	byName := make(map[string]Field, len(fields))
	for _, field := range fields {
		byName[strings.ToLower(field.Name)] = field
	}
	order := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		name := strings.ToLower(key.Field)
		field, ok := byName[name]
		if !ok || field.PhysicalName == "" {
			return source, fmt.Errorf("поле сортировки недоступно или его происхождение не доказано")
		}
		if seen[name] {
			return source, fmt.Errorf("поле сортировки указано несколько раз")
		}
		seen[name] = true
		if key.Dir != "asc" && key.Dir != "desc" {
			return source, fmt.Errorf("недопустимое направление сортировки")
		}
		// Metadata gives physical identifiers, independently verified against
		// the result projection. Escaping also covers quotes in aliases.
		column := "\"" + strings.ReplaceAll(field.PhysicalName, "\"", "\"\"") + "\""
		if sqlite && (field.Type == "date" || field.Type == "datetime") {
			column = "julianday(" + column + ")"
		}
		order = append(order, column+" "+key.Dir+" NULLS LAST")
	}
	source.SQL = "SELECT * FROM (" + source.SQL + ") AS ob_report_order ORDER BY " + strings.Join(order, ", ")
	return source, nil
}
