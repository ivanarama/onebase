package cli

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/dsl/loader"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/stretchr/testify/require"
)

func TestExampleSnippet_Aliases(t *testing.T) {
	got, ok := exampleSnippet(" справочник ")
	if !ok {
		t.Fatal("справочник alias not found")
	}
	if !strings.Contains(got, "name: Контрагент") || !strings.Contains(got, "fields:") {
		t.Fatalf("catalog example looks wrong:\n%s", got)
	}

	got, ok = exampleSnippet("QUERY")
	if !ok {
		t.Fatal("QUERY alias not found")
	}
	if !strings.Contains(got, "РегистрНакопления.ОстаткиТоваров.Остатки") {
		t.Fatalf("query example does not show accumulation-register virtual table:\n%s", got)
	}

	got, ok = exampleSnippet("роль")
	if !ok {
		t.Fatal("роль alias not found")
	}
	if !strings.Contains(got, "permissions:") || !strings.Contains(got, "processors:") {
		t.Fatalf("role example does not match roles/*.yaml format:\n%s", got)
	}
}

func TestExampleKindsSorted(t *testing.T) {
	kinds := exampleKinds()
	if len(kinds) == 0 {
		t.Fatal("empty example kind list")
	}
	if !sort.StringsAreSorted(kinds) {
		t.Fatalf("example kinds are not sorted: %v", kinds)
	}
	for _, want := range []string{"catalog", "document", "query", "service"} {
		var found bool
		for _, got := range kinds {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("example kind %q not listed in %v", want, kinds)
		}
	}
}

func TestExamplesFormLoadsAsManagedForm(t *testing.T) {
	output, err := captureStdout(t, func() error {
		_, err := executeRootArgs(t, "examples", "form")
		return err
	})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "пример.form.yaml")
	require.NoError(t, os.WriteFile(path, []byte(output), 0600))
	form, err := loader.NewManagedFormLoader().LoadFormFile(path, "ЗаказПокупателя")
	require.NoError(t, err)
	require.Equal(t, "ЗаказПокупателя", form.EntityName)
	require.Equal(t, "ФормаОбъекта", form.Name)
	require.Equal(t, "object", form.Kind)
	require.True(t, form.IsManaged())
	require.Len(t, form.Elements, 3)
	require.Equal(t, "Объект.Дата", form.Elements[0].DataPath)
	require.Equal(t, "Объект.Контрагент", form.Elements[1].DataPath)
	require.Equal(t, metadata.FormElementTablePart, form.Elements[2].Kind)
	require.Equal(t, "Объект.Товары", form.Elements[2].DataPath)
}
