package configcheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Сверяем схемы с непубличными структурами загрузчика без экспорта raw-типов.
func TestLintLoaderYAMLTags(t *testing.T) {
	accounting := accountRegisterYAMLSchema()
	for _, tc := range []struct {
		file, name string
		schema     *yamlLintSchema
	}{
		{"yaml.go", "rawRegister", registerYAMLSchema()},
		{"yaml.go", "rawTotals", registerYAMLSchema().keys["totals"]},
		{"yaml.go", "rawConstant", constantsYAMLSchema().keys["constants"].elem},
		{"accountreg.go", "rawAccountReg", accounting},
		{"accountreg.go", "rawAccountRegField", accounting.keys["resources"].elem},
		{"form_module.go", "FormElement", formModuleYAMLSchema().keys["elements"].elem},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.schema == nil {
				t.Fatal("missing lint schema")
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "metadata", tc.file), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			var loader *ast.StructType
			for typ := range ast.Preorder(f) {
				if spec, ok := typ.(*ast.TypeSpec); ok && spec.Name.Name == tc.name {
					loader, _ = spec.Type.(*ast.StructType)
					break
				}
			}
			if loader == nil {
				t.Fatalf("missing loader struct %s", tc.name)
			}
			for _, field := range loader.Fields.List {
				if field.Tag == nil {
					continue
				}
				tag, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					t.Fatal(err)
				}
				key, _, _ := strings.Cut(reflect.StructTag(tag).Get("yaml"), ",")
				if _, ok := tc.schema.keys[key]; !ok && key != "" && key != "-" {
					t.Errorf("lint misses YAML key %q", key)
				}
			}
		})
	}
}

func TestLintLoaderKeysAndTypos(t *testing.T) {
	dir := t.TempDir()
	mkFile(t, filepath.Join(dir, "registers/stock.yaml"), "totals: {enabled: true, enabld: true}\n")
	mkFile(t, filepath.Join(dir, "constants/settings.yaml"), "constants: [{name: City, type: string, required: true}]\n")
	mkFile(t, filepath.Join(dir, "accountregs/books.yaml"), `totals: {enabled: true}
resources: [{name: Amount, type: number, title: Sum, titles: {en: Sum}, pii: false, id: amount}]
subconto: [{name: Client, type: string, label: Customer, allow_inline_create: true}]
`)
	mkFile(t, filepath.Join(dir, "forms/order/object.form.yaml"), `elements:
  - kind: ТабличнаяЧасть
    columns:
      - kind: ПолеВвода
        data_path: Объект.Rows.Item
        choice_filter: {Category: Объект.Category}
        widht: 20
`)
	want := map[string]bool{"totals.enabld": true, "resources[].id": true, "subconto[].label": true, "subconto[].allow_inline_create": true, "elements[].columns[].widht": true}
	for _, issue := range CheckLintYAML(dir) {
		if issue.Code != "metadata.unvalidated-key" {
			continue
		}
		parts := strings.Split(issue.Message, `"`)
		if len(parts) < 3 || !want[parts[1]] {
			t.Errorf("unexpected: %s", issue.Message)
			continue
		}
		delete(want, parts[1])
	}
	if len(want) > 0 {
		t.Errorf("missing warnings: %v", want)
	}
}
