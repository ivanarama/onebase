package storage

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
)

// RegFilter — отбор для списков регистров: точные значения измерений и период
// от/до включительно (issue #45). Dims сохраняет строковый HTTP-контракт;
// DimValues нужен типизированным внутренним вызовам (DSL), чтобы ссылка не
// превращалась через fmt.Sprintf в display-name, а дата/число не теряли тип.
type RegFilter struct {
	Dims      map[string]string // имя измерения → строка из HTTP/query
	DimValues map[string]any    // имя измерения → типизированное значение
	From      *time.Time
	To        *time.Time
	RowFilter *Predicate // additional SQL-side row-level access predicate
}

// IsEmpty сообщает, задан ли хоть один критерий отбора.
func (f RegFilter) IsEmpty() bool {
	return len(f.Dims) == 0 && len(f.DimValues) == 0 && f.From == nil && f.To == nil
}

// dimWhereClause строит условия WHERE по измерениям регистра и периоду.
// Присутствие имени измерения в Dims/DimValues и есть отбор: пустая строка —
// такое же точное значение, как любое другое (у строкового измерения это
// законный ключ), поэтому она даёт условие, а не пропуск. «Отбора нет»
// выражается отсутствием ключа в карте; вызывающая сторона обязана не класть
// туда значения, которых пользователь не задавал.
// Принимает только измерения, фактически принадлежащие dims (защита от
// инъекции имён колонок). Значения подставляются через плейсхолдеры.
// includeFrom/includeTo управляют включением границ периода (для остатков
// From игнорируется). startIdx — номер первого плейсхолдера (с 1).
func dimWhereClause(d Dialect, dims []metadata.Field, f RegFilter, startIdx int, includeFrom, includeTo bool) (string, []any, error) {
	return dimWhereClauseWithPeriod(d, dims, f, startIdx, includeFrom, includeTo, func(p time.Time) any { return p })
}

// Границы должны иметь тот же формат, что и период при записи регистра.
func dimWhereClauseWithPeriod(d Dialect, dims []metadata.Field, f RegFilter, startIdx int, includeFrom, includeTo bool, periodArg func(time.Time) any) (string, []any, error) {
	var conds []string
	var args []any
	idx := startIdx

	for _, fld := range dims {
		val, ok := f.DimValues[fld.Name]
		if !ok {
			var text string
			text, ok = f.Dims[fld.Name]
			val = text
		}
		if !ok || val == nil {
			continue
		}
		col := metadata.ColumnName(fld)
		// Число канонизируется тем же приёмом, что и при записи (#912). Иначе
		// отбор по числовому измерению зависел бы от источника значения: из URL
		// приходит строка «7», из DSL — float64, а колонка number на SQLite —
		// TEXT, где «7» и «7.0» просто разный текст.
		arg, err := normalizeRegField(d, fld, val)
		if err != nil {
			return "", nil, fmt.Errorf("register filter dimension %s: %w", fld.Name, err)
		}
		// Для ссылочного измерения колонка хранит UUID — оборачиваем idArg,
		// чтобы PG получил uuid.UUID, а SQLite — строку (как при записи).
		if fld.RefEntity != "" {
			var id uuid.UUID
			var err error
			switch value := val.(type) {
			case uuid.UUID:
				id = value
			case *uuid.UUID:
				if value == nil {
					err = fmt.Errorf("nil UUID")
				} else {
					id = *value
				}
			case refUUIDGetter:
				id, err = uuid.Parse(value.GetRefUUID())
			case string:
				id, err = uuid.Parse(value)
			default:
				err = fmt.Errorf("unsupported reference filter %T", val)
			}
			if err != nil {
				// Значение не UUID (например ручной ?Измерение=мусор в URL) —
				// ссылочная колонка хранит UUID, совпадений быть не может.
				// Подставляем заведомо ложное условие (пустой результат на обоих
				// диалектах), а не сырую строку: на PostgreSQL `col(uuid) = 'мусор'`
				// упал бы с 500 (invalid input syntax for uuid).
				conds = append(conds, "1=0")
				continue
			}
			arg = idArg(d, id)
		}
		conds = append(conds, fmt.Sprintf("%s = %s", col, d.Placeholder(idx)))
		args = append(args, arg)
		idx++
	}

	if includeFrom && f.From != nil {
		conds = append(conds, fmt.Sprintf("period >= %s", d.Placeholder(idx)))
		args = append(args, periodArg(*f.From))
		idx++
	}
	if includeTo && f.To != nil {
		conds = append(conds, fmt.Sprintf("period <= %s", d.Placeholder(idx)))
		args = append(args, periodArg(*f.To))
	}

	if len(conds) == 0 {
		return "", nil, nil
	}
	return strings.Join(conds, " AND "), args, nil
}
