package configcheck

import (
	"path/filepath"
	"strings"
	"testing"
)

// The public check path must accept both sides of the integration, while
// continuing to diagnose a misspelled neighboring key.
func TestRunFullWithLintDeadlineAndEqualColumns(t *testing.T) {
	for _, typo := range []string{"", "deadline_war", "equal_column"} {
		t.Run("key="+typo, func(t *testing.T) {
			dir := t.TempDir()
			mkFile(t, filepath.Join(dir, "config/app.yaml"), "name: test\n")
			mkFile(t, filepath.Join(dir, "catalogs/образец.yaml"), "name: Образец\nfields:\n- name: Срок\n  type: string\n")
			body := `schema: onebase.form/v1
form:
  name: Форма
  kind: object
  entity: Образец
elements:
- kind: ГруппаФормы
  name: Группа
  orientation: horizontal
  equal_columns: true
  children:
  - kind: ПолеВвода
    name: ПолеСрок
    data_path: Объект.Срок
    deadline_warn: 30
`
			if typo != "" {
				correct := map[string]string{"deadline_war": "deadline_warn", "equal_column": "equal_columns"}[typo]
				body = strings.Replace(body, correct+":", typo+":", 1)
			}
			mkFile(t, filepath.Join(dir, "forms/образец/объекта.form.yaml"), body)
			result := RunFullWithOptions(dir, Options{Lint: true})
			if !result.OK {
				t.Fatalf("check failed: %+v", result)
			}
			var unknown []string
			for _, warning := range result.Warnings {
				if warning.Code == "metadata.unvalidated-key" {
					unknown = append(unknown, warning.Message)
				}
			}
			if typo == "" && len(unknown) != 0 {
				t.Fatalf("supported keys rejected: %v", unknown)
			}
			if typo != "" && (len(unknown) != 1 || !strings.Contains(unknown[0], typo)) {
				t.Fatalf("typo %q not diagnosed: %v", typo, unknown)
			}
		})
	}
}

func TestLintDeadlineWarnTargets(t *testing.T) {
	dir := t.TempDir()
	mkFile(t, filepath.Join(dir, "config/app.yaml"), "name: test\n")
	mkFile(t, filepath.Join(dir, "catalogs/items.yaml"), `name: Items
fields:
  - {name: Text, type: string}
  - {name: Due, type: date}
  - {name: Amount, type: number}
  - {name: Active, type: bool}
  - {name: ParentItem, type: "reference:Items"}
tableparts:
  - name: Lines
    fields:
      - {name: Until, type: date}
`)
	mkFile(t, filepath.Join(dir, "forms/items/object.form.yaml"), `schema: onebase.form/v1
form: {name: Card, kind: object, entity: Items}
attributes:
  - {name: Alarm, type: dateTime, save: false}
elements:
  - kind: ГруппаФормы
    name: Main
    children:
      - {kind: ПолеВвода, name: Single, data_path: Объект.Text, deadline_warn: 30}
      - {kind: ПолеВвода, name: DateInput, data_path: Объект.Due, deadline_warn: 30}
      - {kind: ПолеВвода, name: Local, data_path: Форма.Alarm, deadline_warn: 30}
      - {kind: ПолеДаты, name: Picker, data_path: Объект.Due, deadline_warn: 30}
      - {kind: ПолеВвода, name: Notes, data_path: Объект.Text, multiline: true, deadline_warn: 30}
      - {kind: ПолеВвода, name: Price, data_path: Объект.Amount, deadline_warn: 30}
      - {kind: ПолеВвода, name: Flag, data_path: Объект.Active, deadline_warn: 30}
      - {kind: ПолеВвода, name: Link, data_path: Объект.ParentItem, deadline_warn: 30}
      - {kind: ПолеВвода, name: Ordinary, data_path: Объект.Amount}
  - kind: ТабличнаяЧасть
    name: Rows
    data_path: Объект.Lines
    children:
      - {kind: Колонка, name: DeadlineColumn, data_path: Объект.Lines.Until, deadline_warn: 30}
`)
	for _, w := range RunFullWithOptions(dir, Options{}).Warnings {
		if w.Code == "form.deadline-warn" {
			t.Errorf("unexpected warning without --lint: %+v", w)
		}
	}
	res := RunFullWithOptions(dir, Options{Lint: true})
	if !res.OK {
		t.Fatalf("check: %+v", res.Issues)
	}
	want := map[string]bool{"Picker": true, "Notes": true, "Price": true, "Flag": true, "Link": true, "DeadlineColumn": true}
	for _, w := range res.Warnings {
		if w.Code != "form.deadline-warn" {
			continue
		}
		if w.File != "forms/items/object.form.yaml" || w.Object != "Items" || !strings.Contains(w.Message, "deadline_warn") {
			t.Errorf("incomplete diagnostic: %+v", w)
		}
		found := false
		for name := range want {
			if strings.Contains(w.Message, `"`+name+`"`) {
				delete(want, name)
				found = true
				break
			}
		}
		if !found {
			t.Errorf("unexpected warning: %+v", w)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing warnings: %v", want)
	}
}
