package access

import (
	"fmt"
	"strings"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func compileReferenceEquality(p auth.RowPolicy, source *metadata.Entity, lookup EntityLookup) (storage.Predicate, error) {
	deny := storage.Predicate{Deny: true}
	if lookup == nil || source == nil || len(p.All) != 0 || len(p.Any) != 0 || p.Not != nil ||
		p.Op != "" || p.SameAs != "" || p.Value.User != "" || p.Value.UserAttr != "" ||
		p.Value.UserCard != nil || p.Value.LiteralSet || p.Value.Literal != nil || p.Value.List != nil {
		return deny, fmt.Errorf("same_reference requires precisely two typed reference paths")
	}
	left, leftTarget, err := referenceEqualityPath(source, p.Field, lookup)
	if err != nil {
		return deny, err
	}
	right, rightTarget, err := referenceEqualityPath(source, p.SameReference, lookup)
	if err != nil {
		return deny, err
	}
	if !strings.EqualFold(leftTarget.Name, rightTarget.Name) {
		return deny, fmt.Errorf("same_reference paths must refer to the same entity")
	}
	return storage.Predicate{ReferenceEquality: &storage.ReferenceEquality{
		Left: left, Right: right, Target: leftTarget,
	}}, nil
}

func referenceEqualityPath(source *metadata.Entity, path string, lookup EntityLookup) ([]storage.ReferencePathStep, *metadata.Entity, error) {
	var steps []storage.ReferencePathStep
	for _, name := range strings.Split(path, ".") {
		field, ok := referenceField(source, strings.TrimSpace(name))
		if !ok {
			return nil, nil, fmt.Errorf("same_reference path %q has an unknown reference %q", path, name)
		}
		steps = append(steps, storage.ReferencePathStep{Owner: source, Field: field})
		source = lookup.GetEntity(field.RefEntity)
		if source == nil || (source.Kind != metadata.KindCatalog && source.Kind != metadata.KindDocument) {
			return nil, nil, fmt.Errorf("same_reference path %q requires a catalog or document reference", path)
		}
	}
	return steps, source, nil
}
