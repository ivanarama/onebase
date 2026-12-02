package ui

import (
	"strings"

	"github.com/ivantit66/onebase/internal/access"
	reportpkg "github.com/ivantit66/onebase/internal/report"
)

type reportMeasureOption struct {
	Field   string
	Label   string
	Checked bool
}

func reportMeasureOptions(base, effective *reportpkg.Composition, columns []string, mask access.QueryMaskPlan) []reportMeasureOption {
	if effective == nil || base == nil {
		return nil
	}
	// Offered fields are the accessible projection and the author's resources.
	available := make(map[string]bool, len(columns)+len(base.Measures))
	for _, field := range columns {
		available[strings.ToLower(field)] = !mask.MasksColumn(field)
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
	for _, column := range columns {
		add(column, "", false)
	}
	return options
}
