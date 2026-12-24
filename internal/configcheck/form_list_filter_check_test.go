package configcheck

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
)

// Хвост ревью #2172: ошибочное условие form.filter проходило onebase check, а
// список падал на сервере. Теперь check называет неизвестное поле (в том числе
// реквизит связанной сущности) и неподдерживаемый оператор.
func TestCheckFormListFilters(t *testing.T) {
	user := &metadata.Entity{Name: "Пользователи", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{{Name: "УчётнаяЗапись", Type: "reference:_users", RefEntity: "_users"}}}
	proj := func(conds ...metadata.FormListCondition) *project.Project {
		task := &metadata.Entity{Name: "Задача", Kind: metadata.KindCatalog, Hierarchical: true, Fields: []metadata.Field{
			{Name: "Автор", Type: metadata.FieldTypeString},
			{Name: "Инициатор", Type: "reference:Пользователи", RefEntity: "Пользователи"},
		}}
		task.Forms = []*metadata.FormModule{{Name: "ФормаСписка", Kind: "list", EntityName: task.Name,
			LayoutKind: metadata.FormLayoutManaged, ListFilter: conds}}
		return &project.Project{Entities: []*metadata.Entity{task, user}}
	}
	for _, ok := range [][]metadata.FormListCondition{
		{{Field: "Автор", Value: metadata.ListFilterCurrentUser}},
		{{Field: "Инициатор.УчётнаяЗапись", Value: metadata.ListFilterCurrentUser, Roles: []string{"Оператор"}}},
		{{Field: "Автор", Op: "ne", Value: "x"}, {Field: "is_folder", Op: "empty"}},
	} {
		if issues := CheckFormListFilters(proj(ok...)); len(issues) != 0 {
			t.Fatalf("корректный filter %+v отклонён: %+v", ok, issues)
		}
	}
	for _, tc := range []struct {
		cond metadata.FormListCondition
		want string
	}{
		{metadata.FormListCondition{Field: "MissingAuthor", Value: "me"}, "не найдено"},
		{metadata.FormListCondition{Field: "Автор", Op: "gt", Value: "me"}, "не поддерживается"},
		{metadata.FormListCondition{Field: "Инициатор.Нет", Value: "me"}, "не найден у Пользователи"},
		{metadata.FormListCondition{Field: "Автор.Поле", Value: "me"}, "не ссылочный"},
		{metadata.FormListCondition{Field: "Инициатор.УчётнаяЗапись.Login", Value: "me"}, "одно разыменование"},
	} {
		issues := CheckFormListFilters(proj(tc.cond))
		if len(issues) != 1 || !strings.Contains(issues[0].Message, tc.want) || issues[0].Code != "form.list-filter" {
			t.Fatalf("%+v: %+v, want %q", tc.cond, issues, tc.want)
		}
	}
}

// The public check pipeline must reject unsupported system navigation instead
// of accepting a condition that the list would silently discard.
func TestRunFullListFilterSystemReferences(t *testing.T) {
	for _, tc := range []struct {
		field, target string
		valid         bool
	}{
		{"Author", "_users", true},
		{"Author.id", "_users", true},
		{"author.ID", "_users", true},
		{"Author.Missing", "_users", false},
		{"Author.login", "_users", false},
		{"Author.password_hash", "_users", false},
		{"Author.id.More", "_users", false},
		{"Author.id", "_unknown_system", false},
	} {
		t.Run(tc.field+"/"+tc.target, func(t *testing.T) {
			dir := t.TempDir()
			mkFile(t, filepath.Join(dir, "catalogs", "tasks.yaml"), fmt.Sprintf("name: Tasks\nfields:\n  - name: Наименование\n    type: string\n  - name: Author\n    type: reference:%s\n", tc.target))
			mkFile(t, filepath.Join(dir, "forms", "tasks", "list.form.yaml"), fmt.Sprintf("schema: onebase.form/v1\nform:\n  name: TaskList\n  kind: list\n  entity: Tasks\n  filter:\n    - field: %s\n      value: '@ТекущийПользователь'\n", tc.field))
			result := RunFull(dir)
			if tc.valid {
				if !result.OK {
					t.Fatalf("valid condition rejected: %+v", result.Issues)
				}
			} else {
				found := false
				for _, issue := range result.Issues {
					if issue.Code == "form.list-filter" || (tc.target == "_unknown_system" && issue.Code == "project.load-failed") {
						found = true
					}
				}
				if result.OK || !found {
					t.Fatalf("unsupported condition accepted or missing form.list-filter: %+v", result)
				}
			}
		})
	}
}

func TestRunFullListFilterLiterals(t *testing.T) {
	dir := t.TempDir()
	mkFile(t, filepath.Join(dir, "catalogs", "tasks.yaml"), `name: Tasks
fields:
  - {name: Наименование, type: string}
  - {name: Amount, type: number}
  - {name: Done, type: bool}
  - {name: Due, type: date}
`)
	for _, tc := range []struct {
		condition string
		valid     bool
	}{
		{"field: Amount, value: много", false},
		{"field: Done, value: perhaps", false},
		{"field: Due, value: 2026-02-30", false},
		{"field: Ссылка, value: oops", false},
		{"field: Done, value: '@ТекущийПользователь'", false},
		{"field: Done, op: in, value: 'true,false'", false},
		{"field: Done, query: 'ВЫБРАТЬ 1 КАК А'", false},
		{"field: Amount, value: '123.45', op: ne", true},
		{"field: ПометкаУдаления, value: Нет", true},
		{"field: Due, value: '2026-12-01'", true},
		{"field: Ссылка, op: empty, value: ignored", true},
		{"field: Amount, value: ''", true},
	} {
		t.Run(tc.condition, func(t *testing.T) {
			mkFile(t, filepath.Join(dir, "forms", "tasks", "special.form.yaml"), "schema: onebase.form/v1\nform:\n  name: TaskList\n  kind: list\n  entity: Tasks\n  filter:\n    - {"+tc.condition+", removable: true, roles: [Operator]}\n")
			for _, lint := range []bool{false, true} {
				r := RunFullWithOptions(dir, Options{Lint: lint})
				found := false
				for _, is := range r.Issues {
					if is.Code == "form.list-filter" && strings.HasSuffix(is.File, "special.form.yaml") && strings.Contains(is.Message, "filter[0]") {
						found = true
					}
				}
				if r.OK != tc.valid || found == tc.valid {
					t.Fatalf("lint=%v: %+v", lint, r.Issues)
				}
			}
		})
	}
}
