package ui

import (
	"strings"

	"github.com/ivantit66/onebase/internal/access"
	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/resultfilter"
)

type reportMeasureOption struct {
	Field   string
	Label   string
	Checked bool
}

func reportMeasureOptions(base, effective *reportpkg.Composition, fields []resultfilter.Field, labels map[string]string, mask access.QueryMaskPlan) []reportMeasureOption {
	if effective == nil || base == nil {
		return nil
	}
	// Offered fields are the accessible projection and the author's resources.
	available := make(map[string]bool, len(fields)+len(base.Measures))
	for _, field := range fields {
		if field.Type == "number" && !mask.MasksColumn(field.Name) {
			available[strings.ToLower(field.Name)] = true
		}
	}
	for _, measure := range base.Measures {
		if !mask.MasksColumn(measure.Field) {
			available[strings.ToLower(measure.Field)] = true
		}
	}
	seen := make(map[string]bool, len(available))
	options := make([]reportMeasureOption, 0, len(available))
	add := func(field, label string, checked bool) {
		key := strings.ToLower(field)
		if !available[key] || seen[key] {
			return
		}
		seen[key] = true
		if label == "" {
			label = labels[key]
		}
		if label == "" {
			label = capitalize(field)
		}
		options = append(options, reportMeasureOption{Field: field, Label: label, Checked: checked})
	}
	for _, measure := range effective.Measures {
		add(measure.Field, measure.Title, true)
	}
	for _, measure := range base.Measures {
		add(measure.Field, measure.Title, false)
	}
	for _, field := range fields {
		add(field.Name, "", false)
	}
	return options
}

func reportGroupingOptions(columns []string, labels map[string]string, mask access.QueryMaskPlan) []reportSortField {
	options := make([]reportSortField, 0, len(columns))
	for _, column := range columns {
		if mask.MasksColumn(column) {
			continue
		}
		label := labels[strings.ToLower(column)]
		if label == "" {
			label = capitalize(column)
		}
		options = append(options, reportSortField{Name: column, Label: label})
	}
	return options
}
