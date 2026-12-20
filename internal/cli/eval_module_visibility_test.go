package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
)

func TestEvalModuleVisibility(t *testing.T) {
	const private = "Функция СтрНайти()\n Возврат 99;\nКонецФункции\n"
	const public = "Функция СтрНайти(Текст, Поиск) Экспорт\n Возврат 42;\nКонецФункции\n"
	const local = "Функция СтрНайти(Текст, Поиск)\n Возврат 7;\nКонецФункции\n"
	const call = `СтрНайти("abc", "b")`
	for _, tc := range []struct {
		name, a, z, own, expr, want string
	}{
		{"builtin", "", "", "", call, "2"},
		{"private-first", private, "", "", call, "2"},
		{"private-last", "", private, "", call, "2"},
		{"local", public, "", local, call, "7"},
		{"export-before-builtin", "", public, "", call, "42"},
		{"private-before-export", private, public, "", call, "42"},
		{"qualified", private, public, local, "Z." + call, "42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "project")
			runInitInto(t, dir, "")
			src := filepath.Join(dir, "src")
			if err := os.MkdirAll(src, 0755); err != nil {
				t.Fatal(err)
			}
			caller := tc.own + "Функция Проверить() Экспорт\n Возврат " + tc.expr + ";\nКонецФункции\n"
			for name, body := range map[string]string{"A": tc.a, "Call": caller, "Z": tc.z} {
				if body != "" {
					if err := os.WriteFile(filepath.Join(src, name+".module.os"), []byte(body), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			evalCmd.Flags().VisitAll(func(f *pflag.Flag) {
				value, changed := f.Value.String(), f.Changed
				t.Cleanup(func() {
					if err := f.Value.Set(value); err != nil {
						t.Error(err)
					}
					f.Changed = changed
				})
			})
			rootCmd.SetArgs([]string{"eval", "--project", dir, "--json", "Call.Проверить()"})
			t.Cleanup(func() { rootCmd.SetArgs(nil) })
			out, err := captureStdout(t, rootCmd.Execute)
			if err != nil {
				t.Fatal(err)
			}
			var payload struct{ Result json.Number }
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Result.String() != tc.want {
				t.Fatalf("want %s, got %s", tc.want, out)
			}
		})
	}
}
