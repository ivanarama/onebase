package configcheck

import (
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/typedempty"
)

func lintDeadlineWarnings(proj *project.Project) []Issue {
	var warnings []Issue
	check := func(owner *metadata.Entity, form *metadata.FormModule) {
		walkFormElements(form.Elements, func(el *metadata.FormElement) {
			if el.DeadlineWarn == 0 || supportsDeadlineWarn(owner, form, el) {
				return
			}
			warnings = append(warnings, formKeyIssue(owner, form, el, "form.deadline-warn",
				"deadline_warn действует только у ПолеВвода для однострочного текста или даты.",
				"Используйте ПолеВвода с реквизитом string без multiline или с реквизитом date либо уберите deadline_warn."))
		})
	}
	forEachProjectForm(proj, check)
	for _, proc := range proj.Processors {
		if proc == nil || len(proc.Forms) == 0 {
			continue
		}
		owner := proc.VirtualEntity()
		for _, form := range proc.Forms {
			if form != nil {
				check(owner, form)
			}
		}
	}
	return warnings
}

// Как в templates_managed.go, поле объекта имеет приоритет над реквизитом формы.
func supportsDeadlineWarn(owner *metadata.Entity, form *metadata.FormModule, el *metadata.FormElement) bool {
	if el.Kind != metadata.FormElementField {
		return false
	}
	name := formDataPathField(el.DataPath)
	for _, field := range owner.Fields {
		if field.Name == name {
			return field.Type == metadata.FieldTypeDate || (field.Type == metadata.FieldTypeString && !el.Multiline && el.Type != "file")
		}
	}
	if el.Type == "file" {
		return false
	}
	for _, attr := range form.Attributes {
		if attr != nil && attr.Name == name {
			desc, ok := typedempty.FromFormType(attr.TypeRef, attr.Length, attr.Precision)
			return attr.TypeRef == "" || (ok && (desc.Type == metadata.FieldTypeDate || desc.Type == metadata.FieldTypeString))
		}
	}
	return false
}
