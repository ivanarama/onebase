package query

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// RefLabelLookup находит подписи объектов одной сущности: ids — канонические
// строки UUID и сами идентификаторы; найденные подписи пишутся в out по тому
// же ключу. Права на объект, строковый доступ и маска полей — забота
// вызывающего: пакет запросов не знает пользователя.
type RefLabelLookup func(ctx context.Context, entity string, ids map[string]uuid.UUID, out map[string]string)

// ApplyRefLabels заменяет идентификаторы в колонках-ссылках результата
// подписями объектов — общий путь отчётов (экран, выгрузки) и виджетов.
//
// Колонку выбирает компилятор (Result.RefTargets), а не вид значения: строка,
// похожая на UUID, в нессылочной колонке остаётся строкой (#2690), даже если
// совпала с идентификатором чужого объекта. Ссылку на одну из нескольких
// сущностей (Регистратор, ВЫБОР и ОБЪЕДИНИТЬ из ссылок разных типов) ищем по
// сущностям-кандидатам по порядку; ненайденный или недоступный объект
// оставляет идентификатор как есть. keep — колонки, которые остаются сырыми
// (detail_link отчёта: по нему строится переход к документу).
func ApplyRefLabels(ctx context.Context, res *Result, rows []map[string]any, keep func(col string) bool, lookup RefLabelLookup) {
	if res == nil || len(res.RefTargets) == 0 || len(rows) == 0 || lookup == nil {
		return
	}
	// Колонки приходят в написании драйвера, RefTargets — в нижнем регистре.
	cols := map[string][]string{}
	checked := map[string]bool{}
	for _, row := range rows {
		for col := range row {
			if checked[col] {
				continue
			}
			checked[col] = true
			if targets := res.RefTargets[strings.ToLower(col)]; len(targets) > 0 && (keep == nil || !keep(col)) {
				cols[col] = targets
			}
		}
	}
	if len(cols) == 0 {
		return
	}

	// Идентификаторы каждой колонки ищем у её сущностей по порядку. Подписи
	// хранятся по сущности: один и тот же UUID в разных справочниках — разные
	// объекты, и подпись одного не должна подставиться за другой.
	labels := map[string]map[string]string{}
	asked := map[string]map[string]bool{}
	for col, targets := range cols {
		remaining := map[string]uuid.UUID{}
		for _, row := range rows {
			if id, ok := refLabelID(row[col]); ok {
				remaining[id.String()] = id
			}
		}
		for _, entity := range targets {
			if len(remaining) == 0 {
				break
			}
			key := strings.ToLower(entity)
			if labels[key] == nil {
				labels[key], asked[key] = map[string]string{}, map[string]bool{}
			}
			ask := map[string]uuid.UUID{}
			for s, id := range remaining {
				if !asked[key][s] {
					ask[s] = id
					asked[key][s] = true
				}
			}
			if len(ask) > 0 {
				lookup(ctx, entity, ask, labels[key])
			}
			for s := range remaining {
				if _, found := labels[key][s]; found {
					delete(remaining, s)
				}
			}
		}
	}

	for _, row := range rows {
		for col, targets := range cols {
			id, ok := refLabelID(row[col])
			if !ok {
				continue
			}
			s := id.String()
			for _, entity := range targets {
				if label, found := labels[strings.ToLower(entity)][s]; found {
					if label != "" {
						row[col] = label
					}
					break
				}
			}
		}
	}
}

// refLabelID — идентификатор из значения колонки-ссылки. Пустая ссылка и
// значение, уже заменённое маской, подписи не получают.
func refLabelID(v any) (uuid.UUID, bool) {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case []byte:
		s = string(t)
	default:
		return uuid.Nil, false
	}
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}
