package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/dbcheck"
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

func TestDoctorForgetDocumentDryRunJSON(t *testing.T) {
	dir := t.TempDir()
	writeProcrunFixture(t, dir, "config/app.yaml", "name: doctor-test\nversion: '1.0'\n")
	cmd := &cobra.Command{}
	flags := cmd.Flags()
	flags.String("project", dir, "")
	flags.String("sqlite", filepath.Join(t.TempDir(), "doctor.db"), "")
	flags.String("config-source", "file", "")
	flags.StringSlice("check", []string{"integrity"}, "")
	flags.StringSlice("fix", nil, "")
	flags.StringSlice("forget-document", []string{"RemovedDoc"}, "")
	flags.Bool("dry-run", true, "")
	asJSON := flags.Bool("json", true, "")
	run := func() string {
		t.Helper()
		out, err := captureStdout(t, func() error { return runDoctor(cmd, nil) })
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := run()
	var report dbcheck.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil || len(report.Results) != 1 {
		t.Fatalf("expected one JSON report, got %q (err=%v)", out, err)
	}
	*asJSON = false
	if text := run(); !strings.Contains(text, "Сухой прогон") || !strings.Contains(text, "RemovedDoc") {
		t.Fatalf("missing dry-run details: %s", text)
	}
}
