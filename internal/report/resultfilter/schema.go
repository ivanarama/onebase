// Package resultfilter proves and evaluates user report filters before row caps.
// It never trusts a client-supplied type or source and never interpolates SQL.
package resultfilter

import (
	"slices"
	"strings"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/typedempty"
)

type Lookup func(kind, name string) *metadata.Entity

// Allowed is the shared report output/field policy, applied after lineage proof.
// A nil policy denies all columns. UUID describes a link, not its presentation.
type Allowed func(source query.SourceRef, meta *metadata.Entity, field string, uuid bool) bool

type Field struct {
	KeyPath      []string        `json:"-"`
	KeyColumn    string          `json:"-"`
	Hierarchical bool            `json:"hierarchical,omitempty"`
	Values       []string        `json:"values,omitempty"`
	Name         string          `json:"name"`
	PhysicalName string          `json:"-"`
	Type         string          `json:"type"`
	RefEntity    string          `json:"ref_entity,omitempty"`
	EnumName     string          `json:"enum_name,omitempty"`
	Operators    []string        `json:"operators"`
	Source       query.SourceRef `json:"-"`
	SourceField  string          `json:"-"`
	SourceCount  int             `json:"-"`
}

// Schema rejects ambiguous/derived output. Aliases only name a proven column.
// Virtual tables, wildcards and reference presentations need further compiler
// proof and deliberately do not become filterable here.
func Schema(res query.Result, lookup Lookup, allowed Allowed) []Field {
	if lookup == nil || allowed == nil {
		return nil
	}
	if !res.Projection.Simple {
		return nil
	}
	counts := map[string]int{}
	for _, col := range res.Projection.Columns {
		if col.Star || col.Output == "" {
			return nil
		}
		counts[strings.ToLower(outputName(res, col))]++
	}
	private := privateKeys(res.ReportFilterKeys)
	var out []Field
	for _, col := range res.Projection.Columns {
		name := outputName(res, col)
		if private[name] || counts[strings.ToLower(name)] != 1 || len(col.Path) == 0 {
			continue
		}
		source, path, ok := sourcePath(res.SourceOccurrences, col.Path)
		if !ok || source.Virtual || source.Kind == "" {
			continue
		}
		meta := lookup(source.Kind, source.Name)
		if meta == nil {
			continue
		}
		if source.TablePart != "" {
			var found *metadata.Entity
			for i := range meta.TableParts {
				if strings.EqualFold(meta.TableParts[i].Name, source.TablePart) {
					found = metadata.TablePartQueryEntity(meta, &meta.TableParts[i], meta.Name)
					break
				}
			}
			meta = found
			if meta == nil {
				continue
			}
		}
		var desc typedempty.Descriptor
		sourceField := ""
		isUUID := false
		var keyPath []string
		if len(path) == 1 && (strings.EqualFold(path[0], "Ссылка") || strings.EqualFold(path[0], "Ref")) && source.TablePart == "" && res.RefColumns[name] != "" && strings.EqualFold(res.RefColumns[name], source.Name) {
			desc = typedempty.Descriptor{Type: metadata.FieldType("reference:" + source.Name), RefEntity: source.Name}
			sourceField = path[0]
			isUUID = true
		} else {
			if len(path) < 1 || len(path) > 2 {
				continue
			}
			var field *metadata.Field
			for i := range meta.Fields {
				if strings.EqualFold(meta.Fields[i].Name, path[0]) {
					if field != nil {
						field = nil
						break
					}
					field = &meta.Fields[i]
				}
			}
			if field == nil {
				continue
			}
			desc, ok = typedempty.FromField(field)
			if !ok {
				continue
			}
			sourceField = field.Name
			if desc.RefEntity != "" {
				if len(path) == 1 && res.ReportKeysAvailable {
					keyPath = slices.Clone(col.Path)
				} else if len(path) != 2 || (!strings.EqualFold(path[1], "Ссылка") && !strings.EqualFold(path[1], "Ref")) || !strings.EqualFold(res.RefColumns[name], desc.RefEntity) {
					continue
				}
				isUUID = true
			} else if len(path) != 1 {
				continue
			}
		}
		if !allowed(source.SourceRef, meta, sourceField, isUUID) {
			continue
		}
		f := Field{Name: name, PhysicalName: physicalOutputName(res, col), KeyPath: keyPath, KeyColumn: res.ReportFilterKeys[name], Type: string(desc.Type), RefEntity: desc.RefEntity, EnumName: desc.EnumName, Source: source.SourceRef, SourceField: sourceField}
		for _, occurrence := range res.SourceOccurrences {
			if occurrence.SourceRef == source.SourceRef {
				f.SourceCount++
			}
		}
		f.Operators = operators(f)
		if len(f.Operators) > 0 {
			out = append(out, f)
		}
	}
	return out
}

// KeyPaths selects the compiled paths needed for active conditions. A bare
// reference's displayed value stays intact for composition and export.
func KeyPaths(fields []Field, filters []reportpkg.Filter) map[string][]string {
	wanted := make(map[string]bool, len(filters))
	for _, f := range filters {
		wanted[strings.ToLower(f.Field)] = true
	}
	out := make(map[string][]string)
	for _, f := range fields {
		if wanted[strings.ToLower(f.Name)] && len(f.KeyPath) != 0 {
			out[f.Name] = f.KeyPath
		}
	}
	return out
}

func privateKeys(keys map[string]string) map[string]bool {
	out := make(map[string]bool, len(keys))
	for _, key := range keys {
		out[key] = true
	}
	return out
}

func operators(f Field) []string {
	base := []string{"eq", "ne", "in", "not_in", "filled", "unfilled", "is_null", "not_null"}
	if f.RefEntity != "" {
		return append(base, "contains", "in_group", "not_in_group")
	}
	if f.EnumName != "" {
		return base
	}
	switch f.Type {
	case "string":
		return append(base, "contains", "not_contains", "starts_with", "not_starts_with")
	case "number", "date", "datetime":
		return append(base, "gt", "ge", "lt", "le")
	case "bool":
		return []string{"eq", "ne", "is_null", "not_null"}
	}
	return nil
}

func sourcePath(sources []query.SourceOccurrence, path []string) (query.SourceOccurrence, []string, bool) {
	if len(path) > 1 {
		var found query.SourceOccurrence
		n := 0
		for _, s := range sources {
			if !s.ImplicitReference && strings.EqualFold(s.Qualifier, path[0]) {
				found = s
				n++
			}
		}
		if n == 1 {
			return found, path[1:], true
		}
		if n > 1 {
			return query.SourceOccurrence{}, nil, false
		}
	}
	var source query.SourceOccurrence
	count := 0
	for _, occurrence := range sources {
		if !occurrence.ImplicitReference {
			source = occurrence
			count++
		}
	}
	return source, path, count == 1
}
func outputName(res query.Result, col query.ProjectionColumn) string {
	name := physicalOutputName(res, col)
	if logical := res.LongIdents[name]; logical != "" {
		return logical
	}
	return name
}

func physicalOutputName(res query.Result, col query.ProjectionColumn) string {
	name := strings.ToLower(col.Output)
	if col.Alias == "" {
		// DSLColumnAliases belongs to queryProxy's object materialization, not
		// query.Run/VisitQuery. Native report rows retain the physical SQL label.
		if len(col.Path) > 0 && (strings.EqualFold(col.Path[len(col.Path)-1], "Ссылка") || strings.EqualFold(col.Path[len(col.Path)-1], "Ref")) {
			if res.RefColumns["id"] != "" {
				name = "id"
			}
		}
	}
	return name
}
