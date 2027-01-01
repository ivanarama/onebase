package configcheck

import (
	"fmt"
	"strings"

	"github.com/ivantit66/onebase/internal/listfilter"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
)

// CheckFormListFilters проверяет все условия, даже снятые или ограниченные ролью.
func CheckFormListFilters(proj *project.Project) []Issue {
	var issues []Issue
	byName := make(map[string]*metadata.Entity, len(proj.Entities))
	for _, ent := range proj.Entities {
		byName[strings.ToLower(ent.Name)] = ent
	}
	for _, ent := range proj.Entities {
		for _, form := range ent.Forms {
			if form == nil {
				continue
			}
			for i, cond := range form.ListFilter {
				_, err := listfilter.Compile(ent, cond, func(name string) *metadata.Entity { return byName[strings.ToLower(name)] })
				if err != nil {
					issues = append(issues, Issue{
						File: formFileLabel(ent, form), Object: ent.Name, Kind: "Управляемая форма",
						Code:         "form.list-filter",
						Message:      fmt.Sprintf("filter[%d]: %s", i, err),
						SuggestedFix: "проверьте поле, оператор и значение отбора формы списка",
					})
				}
			}
		}
	}
	return issues
}
