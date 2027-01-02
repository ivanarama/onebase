package storage

import (
	"errors"
	"sort"

	"github.com/ivantit66/onebase/internal/metadata"
)

// referenceSource is the shared physical inventory for deletion and navigation.
// It never contains identifiers supplied by a request.
type referenceSource struct {
	ReferenceSite

	label string

	entity, predicateEntity *metadata.Entity
	recorder, recorderType  string
	navigable               bool
}

func referenceSources(target string, src RefSources) ([]referenceSource, error) {
	if src == nil {
		return nil, nil
	}
	var out []referenceSource
	var invalid bool

	add := func(s referenceSource, fields []metadata.Field, numbered bool) {
		for i, f := range fields {
			if metadata.IsReference(f.Type) && metadata.RefName(f.Type) != f.RefEntity && (metadata.RefName(f.Type) == target || f.RefEntity == target) {
				invalid = true
			}
			if f.RefEntity != target {
				continue
			}
			s.Field = f.Name
			s.Column = metadata.ColumnName(f)
			if numbered {
				s.Column = metadata.SubcontoColumn(i + 1)
			}
			out = append(out, s)
		}
	}
	for _, e := range src.Entities() {
		if e == nil {
			return nil, errors.New("missing entity metadata")
		}
		s := referenceSource{
			ReferenceSite: ReferenceSite{Kind: string(e.Kind), Owner: e.Name, Table: metadata.TableName(e.Name)},
			label:         e.Name,
			entity:        e, predicateEntity: e,
			navigable: e.Kind == metadata.KindCatalog || e.Kind == metadata.KindDocument,
		}
		s.Identity = []string{"id", "_version"}
		add(s, e.Fields, false)
		if e.Name == target && e.Hierarchical && e.Kind == metadata.KindCatalog {
			parent := s
			parent.Field = "parent_id"
			parent.Column = "parent_id"
			parent.navigable = false
			out = append(out, parent)
		}
		s.Identity = []string{"parent_id", "строка"}
		for _, tp := range e.TableParts {
			s.Part = tp.Name
			s.Table = metadata.TablePartTableName(e.Name, tp.Name)
			s.label = e.Name + "." + tp.Name
			add(s, tp.Fields, false)
		}
	}
	for _, r := range src.Registers() {
		if r == nil {
			return nil, errors.New("missing register metadata")
		}
		s := referenceSource{
			ReferenceSite:   ReferenceSite{Kind: "register", Owner: r.Name, Table: metadata.RegisterTableName(r.Name)},
			label:           "РегистрНакопления." + r.Name,
			predicateEntity: RegisterPredicateEntity(r),
			recorder:        "recorder", recorderType: "recorder_type", navigable: true,
		}
		s.Identity = []string{"id"}
		add(s, r.Dimensions, false)
		add(s, r.Resources, false)
		add(s, r.Attributes, false)
	}
	for _, r := range src.InfoRegisters() {
		if r == nil {
			return nil, errors.New("missing register metadata")
		}
		s := referenceSource{
			ReferenceSite:   ReferenceSite{Kind: "inforeg", Owner: r.Name, Table: metadata.InfoRegTableName(r.Name)},
			label:           "РегистрСведений." + r.Name,
			predicateEntity: InfoRegisterPredicateEntity(r),
			recorder:        "recorder", recorderType: "recorder_type", navigable: r.Recorder,
		}
		s.Identity = pkCols(r)
		add(s, r.Dimensions, false)
		add(s, r.Resources, false)
	}
	for _, r := range src.AccountRegisters() {
		if r == nil {
			return nil, errors.New("missing register metadata")
		}
		s := referenceSource{
			ReferenceSite:   ReferenceSite{Kind: "accountreg", Owner: r.Name, Table: metadata.AccountRegTableName(r.Name)},
			label:           "РегистрБухгалтерии." + r.Name,
			predicateEntity: AccountRegisterPredicateEntity(r),
			recorder:        "регистратор", recorderType: "регистратор_тип", navigable: true,
		}
		s.Identity = []string{"id"}
		add(s, r.Resources, false)
		add(s, r.Subconto, true)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Table != b.Table {
			return a.Table < b.Table
		}
		return a.Column < b.Column
	})
	if invalid {
		return nil, errors.New("inconsistent reference metadata")
	}
	return out, nil
}
