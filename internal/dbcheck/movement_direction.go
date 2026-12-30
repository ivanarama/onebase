package dbcheck

import (
	"context"
	"fmt"

	"github.com/ivantit66/onebase/internal/metadata"
)

// Сверка итогов не замечает опечатку: обе суммы считают её расходом.
type movementDirectionCheck struct{}

func (movementDirectionCheck) Name() string { return "movement-direction" }
func (movementDirectionCheck) Title() string {
	return "Виды движений регистров накопления"
}
func (movementDirectionCheck) CanFix() bool                                   { return false }
func (movementDirectionCheck) Fix(context.Context, *Env, Result) (int, error) { return 0, nil }

func (c movementDirectionCheck) Run(ctx context.Context, env *Env) Result {
	res := ok(c, "неизвестных видов движения нет")
	total := 0
	for _, reg := range env.Registers {
		table := metadata.RegisterTableName(reg.Name)
		if !env.DB.HasTable(ctx, table) {
			continue
		}
		f, err := unknownDirections(ctx, env, table)
		if err != nil {
			return failed(c, fmt.Errorf("%s: %w", reg.Name, err))
		}
		if f.Count == 0 {
			continue
		}
		f.Object = reg.Name
		total += f.Count
		res.Findings = append(res.Findings, f)
	}
	if total > 0 {
		res.Severity = SeverityWarn
		res.Summary = fmt.Sprintf("движений с неизвестным видом: %d", total)
		res.FixHint = "Сверьте строки с первичными документами, исправьте модуль проведения, перепроведите документы и проверьте остатки."
	}
	return res
}

func unknownDirections(ctx context.Context, env *Env, table string) (Finding, error) {
	f := Finding{Detail: "неизвестный ВидДвижения"}
	q := fmt.Sprintf(`SELECT recorder_type, CAST(recorder AS TEXT), line_number, COALESCE(вид_движения, '<NULL>'), COUNT(*) OVER ()
FROM %s WHERE вид_движения IS NULL OR вид_движения NOT IN ('Приход','Расход')
ORDER BY recorder_type, recorder, line_number LIMIT %d`, quoteIdent(table), maxExamples)
	rows, err := env.DB.Query(ctx, q)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var typ, id, kind string
		var line int
		if err := rows.Scan(&typ, &id, &line, &kind, &f.Count); err != nil {
			return f, err
		}
		f.Examples = append(f.Examples, fmt.Sprintf("%s %s, строка %d: %q", typ, id, line, kind))
	}
	return f, rows.Err()
}
