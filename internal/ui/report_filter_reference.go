package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/report/resultfilter"
	"github.com/ivantit66/onebase/internal/storage"
)

func (s *Server) reportReferenceSelection(ctx context.Context) resultfilter.ReferenceSelection {
	return func(field resultfilter.Field, op string, values []string) ([]uuid.UUID, error) {
		ent := s.reg.GetEntity(field.RefEntity)
		user := auth.UserFromContext(ctx)
		if ent == nil || (user != nil && !user.Has(string(ent.Kind), ent.Name, "read")) {
			return nil, fmt.Errorf("нет доступа к значениям ссылочного поля")
		}
		switch op {
		case "eq", "ne", "in", "not_in":
			ids := make([]uuid.UUID, 0, len(values))
			expected := make(map[uuid.UUID]bool, len(values))
			for _, value := range values {
				id, err := uuid.Parse(value)
				if err != nil || id == uuid.Nil {
					return nil, fmt.Errorf("значение ссылочного поля недоступно")
				}
				if !expected[id] {
					ids = append(ids, id)
					expected[id] = true
				}
			}
			if len(ids) == 0 {
				return nil, fmt.Errorf("выберите значения ссылочного поля")
			}
			rows, err := s.referenceOptionsWithParams(ctx, ent, refOptionsFilter, storage.ListParams{
				Limit: len(ids), IncludeFolders: ent.Hierarchical,
				ChoicePredicates: []storage.ChoicePredicate{{ByIDs: true, IDs: ids}},
			})
			if err != nil {
				return nil, err
			}
			if len(rows) != len(ids) {
				return nil, fmt.Errorf("значение ссылочного поля недоступно")
			}
			return ids, nil
		}
		if op != "contains" && (!ent.Hierarchical || ent.Kind != metadata.KindCatalog) {
			return nil, fmt.Errorf("отбор по группе доступен для иерархических справочников")
		}
		// Scan only rows available to this actor through the ordinary picker.
		// Resolve once per condition, outside the streaming report query.
		const page = 500
		rows := make([]map[string]any, 0)
		for offset := 0; ; offset += page {
			batch, err := s.referenceOptionsWithParams(ctx, ent, refOptionsFilter, storage.ListParams{
				Limit: page, Offset: offset, Sort: "id", IncludeFolders: ent.Hierarchical,
			})
			if err != nil {
				return nil, err
			}
			if len(rows)+len(batch) > resultfilter.DefaultMaxScan {
				return nil, fmt.Errorf("отбор ссылок превысил предел строк справочника")
			}
			rows = append(rows, batch...)
			if len(batch) < page {
				break
			}
		}
		if op == "contains" {
			needle := strings.ToLower(values[0])
			var ids []uuid.UUID
			for _, row := range rows {
				label, _ := row["_label"].(string)
				if strings.Contains(strings.ToLower(label), needle) {
					if id := reportFilterRowID(row["id"]); id != uuid.Nil {
						ids = append(ids, id)
					}
				}
			}
			return ids, nil
		}
		return reportFilterGroupIDs(rows, values)
	}
}

func reportFilterRowID(value any) uuid.UUID {
	id, _ := uuid.Parse(fmt.Sprint(value))
	return id
}

func reportFilterGroupIDs(rows []map[string]any, values []string) ([]uuid.UUID, error) {
	children := map[uuid.UUID][]uuid.UUID{}
	roots := map[uuid.UUID]bool{}
	for _, row := range rows {
		id := reportFilterRowID(row["id"])
		if id == uuid.Nil {
			continue
		}
		parent := reportFilterRowID(row["parent_id"])
		if parent == uuid.Nil {
			switch row["is_folder"] {
			case true, int64(1), int(1):
				roots[id] = true
			}
		} else {
			children[parent] = append(children[parent], id)
		}
	}
	queue := make([]uuid.UUID, 0, len(values))
	for _, v := range values {
		id, err := uuid.Parse(v)
		if err != nil || !roots[id] {
			return nil, fmt.Errorf("выбранная папка верхнего уровня недоступна")
		}
		queue = append(queue, id)
	}
	visited := map[uuid.UUID]bool{}
	out := make([]uuid.UUID, 0, len(queue))
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		out = append(out, id)
		queue = append(queue, children[id]...)
	}
	return out, nil
}
