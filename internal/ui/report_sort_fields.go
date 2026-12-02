package ui

import (
	"strings"

	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/resultfilter"
)

type reportSortField struct {
	Name  string
	Label string
}

// Names stay stable in saved settings. Only fields proven by the result
// schema get a label and appear in the selection control.
func (s *Server) reportSortFields(fields []resultfilter.Field, rep *reportpkg.Report, comp *reportpkg.Composition, lang string) []reportSortField {
	labels := make(map[string]string)
	for _, param := range rep.Params {
		labels[strings.ToLower(param.Name)] = param.DisplayLabel(lang)
	}
	if comp != nil {
		for _, measure := range comp.Measures {
			if measure.Title != "" {
				labels[strings.ToLower(measure.Field)] = measure.Title
			}
		}
	}
	out := make([]reportSortField, 0, len(fields))
	for _, field := range fields {
		label := labels[strings.ToLower(field.Name)]
		if label == "" && strings.EqualFold(field.Name, field.SourceField) {
			if source := s.sourceMeta(field.Source.Kind, field.Source.Name); source != nil {
				for _, meta := range source.Fields {
					if strings.EqualFold(meta.Name, field.SourceField) {
						label = meta.DisplayName(lang)
						break
					}
				}
			}
		}
		if label == "" {
			label = capitalize(field.Name)
		}
		out = append(out, reportSortField{Name: field.Name, Label: label})
	}
	return out
}
