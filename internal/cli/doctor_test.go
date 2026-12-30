package cli

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
)

// #610: --forget-document обязан отказать, если названный тип регистратора всё
// ещё есть в конфигурации как документ. Удаление движений необратимо, а следом
// пересчитываются итоги — опечатка в имени живого документа стёрла бы его
// историю без следа. Осиротевшими движения становятся только когда документ
// убран из конфигурации.
func TestForgetTypesInConfig(t *testing.T) {
	proj := &project.Project{
		Entities: []*metadata.Entity{
			{Name: "Реализация", Kind: metadata.KindDocument},
			{Name: "Номенклатура", Kind: metadata.KindCatalog},
		},
	}

	// Живой документ — отказ (в т.ч. при отличии только регистром).
	for _, name := range []string{"Реализация", "реализация", "  Реализация  "} {
		if bad := forgetTypesInConfig(proj, []string{name}); len(bad) != 1 {
			t.Errorf("%q: документ есть в конфигурации, ожидался отказ, получили %v", name, bad)
		}
	}

	// Справочник документом-регистратором не является — под forget не подпадает.
	if bad := forgetTypesInConfig(proj, []string{"Номенклатура"}); len(bad) != 0 {
		t.Errorf("справочник ошибочно принят за документ: %v", bad)
	}

	// Действительно выбывший тип — пропускаем к удалению.
	if bad := forgetTypesInConfig(proj, []string{"СовсемУбранныйДокумент"}); len(bad) != 0 {
		t.Errorf("выбывший документ не должен блокироваться: %v", bad)
	}

	// Смесь: часть живая — возвращаем только живые.
	bad := forgetTypesInConfig(proj, []string{"Реализация", "СовсемУбранныйДокумент", ""})
	if len(bad) != 1 || bad[0] != "Реализация" {
		t.Errorf("ожидался только живой документ, получили %v", bad)
	}
}

func TestDoctorSQLiteDiagnosticsReadOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "app.yaml"), []byte("name: Demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "diagnostic.db")
	cmd := &cobra.Command{}
	cmd.Flags().String("project", dir, "")
	cmd.Flags().String("sqlite", path, "")
	cmd.Flags().String("config-source", "file", "")
	cmd.Flags().StringSlice("check", []string{"integrity"}, "")
	cmd.Flags().StringSlice("fix", nil, "")
	cmd.Flags().StringSlice("forget-document", nil, "")
	cmd.Flags().Bool("dry-run", false, "")
	cmd.Flags().Bool("json", true, "")
	if err := runDoctor(cmd, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing source: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("diagnostic created the database: %v", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE; CREATE TABLE example (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := runDoctor(cmd, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("diagnosis modified the SQLite file")
	}
}
