package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

type refPickerTree struct {
	requested    bool
	available    bool
	active       bool
	parent       string
	chooseGroup  bool
	explicitLeaf bool
}

type refPickerTreeItem struct {
	Folder bool     `json:"folder,omitempty"`
	Pick   bool     `json:"pick"`
	Path   []string `json:"path,omitempty"`
}

func newRefPickerTree(ent *metadata.Entity, view, parent string) refPickerTree {
	requested := view == "tree" || view == "list"
	available := requested && ent.Kind == metadata.KindCatalog && ent.Hierarchical
	return refPickerTree{
		requested: requested, available: available, active: available && view == "tree",
		parent: strings.TrimSpace(parent),
	}
}

// A branch uses the same source, filters and permissions as the ordinary
// picker page. Including folders for navigation does not grant their selection.
func (tree *refPickerTree) prepare(params *storage.ListParams, search string) error {
	if !tree.active {
		return nil
	}
	tree.chooseGroup = params.IncludeFolders
	branch := strings.TrimSpace(search) == ""
	for i, predicate := range params.ChoicePredicates {
		if folder, ok := predicate.Value.(bool); strings.EqualFold(predicate.Field, "is_folder") && ok {
			tree.chooseGroup = folder
			if branch && !folder {
				// For an items-only field, expose the matching folders just
				// to navigate. Selection validation still uses the original rule.
				tree.explicitLeaf = true
				params.ChoicePredicates = slices.Delete(slices.Clone(params.ChoicePredicates), i, i+1)
			}
			break
		}
	}
	if !branch {
		return nil
	}
	parent := "root"
	if tree.parent != "" {
		id, err := uuid.Parse(tree.parent)
		if err != nil || id == uuid.Nil {
			return fmt.Errorf("invalid picker parent")
		}
		parent = id.String()
	}
	params.ParentStr = parent
	params.IncludeFolders = true
	return nil
}

func (s *Server) refPickerTreeResponse(ctx context.Context, ent *metadata.Entity, tree refPickerTree, query string, rows []map[string]any) (map[string]refPickerTreeItem, error) {
	if !tree.active {
		return nil, nil
	}
	meta := make(map[string]refPickerTreeItem, len(rows))
	var ancestors map[uuid.UUID]refPickerAncestor
	if len(rows) != 0 && strings.TrimSpace(query) != "" {
		var err error
		ancestors, err = s.refPickerAncestors(ctx, ent, rows)
		if err != nil {
			return nil, err
		}
	}
	for _, row := range rows {
		folder := asBool(row["is_folder"])
		item := refPickerTreeItem{Folder: folder, Pick: !folder || tree.chooseGroup}
		if tree.explicitLeaf && row["is_folder"] == nil {
			item.Pick = false
		}
		id := refPickerParentID(row)
		for depth := 0; id != uuid.Nil && depth < refPickerMaxDepth; depth++ {
			ancestor, ok := ancestors[id]
			if !ok {
				break
			}
			item.Path = append(item.Path, ancestor.label)
			id = ancestor.parent
		}
		slices.Reverse(item.Path)
		meta[refValueString(row["id"])] = item
	}
	return meta, nil
}

const refPickerMaxDepth = 32

type refPickerAncestor struct {
	parent uuid.UUID
	label  string
}

func refPickerParentID(row map[string]any) uuid.UUID {
	id, _ := uuid.Parse(refValueString(row["parent_id"]))
	return id
}

// Read each layer in a single batch with the same configured row and field
// policies as the result list. A hidden ancestor contributes no breadcrumb.
func (s *Server) refPickerAncestors(ctx context.Context, ent *metadata.Entity, rows []map[string]any) (map[uuid.UUID]refPickerAncestor, error) {
	params, err := s.rowFilterFor(ctx, ent, "read", storage.ListParams{})
	if err != nil {
		return nil, err
	}
	ancestors := make(map[uuid.UUID]refPickerAncestor)
	seen := make(map[uuid.UUID]bool)
	pending := make([]uuid.UUID, 0, len(rows))
	add := func(id uuid.UUID) {
		if id != uuid.Nil && !seen[id] {
			seen[id] = true
			pending = append(pending, id)
		}
	}
	for _, row := range rows {
		add(refPickerParentID(row))
	}
	for depth := 0; depth < refPickerMaxDepth && len(pending) > 0; depth++ {
		batch, err := s.store.GetByIDsFiltered(ctx, ent, pending, params.RowFilter)
		if err != nil {
			return nil, err
		}
		pending = pending[:0]
		for key, row := range batch {
			folder := asBool(row["is_folder"])
			if !folder {
				continue
			}
			id, err := uuid.Parse(key)
			if err != nil {
				continue
			}
			parent := refPickerParentID(row)
			s.maskRecord(ctx, ent, row)
			label := firstStringField(row, ent)
			ancestors[id] = refPickerAncestor{parent: parent, label: label}
			add(parent)
		}
	}
	return ancestors, nil
}
