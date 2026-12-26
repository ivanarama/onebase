package cli

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ivantit66/onebase/internal/storage"
	"github.com/spf13/cobra"
)

// The example must be executable as emitted, not just valid DSL syntax.
func TestExamplePostingCreatesMovement(t *testing.T) {
	dir := t.TempDir()
	writeProcrunFixture(t, dir, "config/app.yaml", "name: posting-example\nversion: \"1.0\"\n")
	for _, name := range []string{"Номенклатура", "Склад"} {
		writeProcrunFixture(t, dir, "catalogs/"+name+".yaml", "name: "+name+"\nfields:\n  - {name: Наименование, type: string}\n")
	}
	writeProcrunFixture(t, dir, "documents/ЗаказПокупателя.yaml", `name: ЗаказПокупателя
posting: true
fields:
  - {name: Склад, type: reference:Склад}
tableparts:
  - name: Товары
    fields:
      - {name: Номенклатура, type: reference:Номенклатура}
      - {name: Количество, type: number}
`)
	writeProcrunFixture(t, dir, "registers/ОстаткиТоваров.yaml", `name: ОстаткиТоваров
dimensions:
  - {name: Номенклатура, type: reference:Номенклатура}
  - {name: Склад, type: reference:Склад}
resources:
  - {name: Количество, type: number}
`)
	cmd := &cobra.Command{}
	cmd.Flags().Bool("list", false, "")
	snippet, err := captureStdout(t, func() error { return runExamples(cmd, []string{"posting"}) })
	if err != nil {
		t.Fatal(err)
	}
	writeProcrunFixture(t, dir, "src/заказпокупателя.posting.os", snippet)
	writeProcrunFixture(t, dir, "processors/ТестПроведения.yaml", "name: ТестПроведения\n")
	writeProcrunFixture(t, dir, "src/тестпроведения.proc.os", `Процедура Выполнить()
    Товар = Справочники.Номенклатура.Создать();
    Товар.Наименование = "Товар";
    Товар.Записать();
    Товар = Справочники.Номенклатура.НайтиПоНаименованию("Товар");
    Склад = Справочники.Склад.Создать();
    Склад.Наименование = "Склад";
    Склад.Записать();
    Склад = Справочники.Склад.НайтиПоНаименованию("Склад");
    Док = Документы.ЗаказПокупателя.Создать();
    Док.Склад = Склад;
    Стр = Док.Товары.Добавить();
    Стр.Номенклатура = Товар;
    Стр.Количество = 2;
    Док.Провести();
КонецПроцедуры
`)
	if out, err := runCheckCmd(t, runCheck, dir, nil); err != nil {
		t.Fatalf("check: %v\n%s", err, out)
	}
	dbPath := filepath.Join(t.TempDir(), "posting.db")
	if out, err := captureStdout(t, func() error { return runMigrate(migrateCmdFor(t, dir, dbPath, nil), nil) }); err != nil {
		t.Fatalf("migrate: %v\n%s", err, out)
	}
	if out, err := captureStdout(t, func() error {
		return runProcrun(procrunCommandFor(t, dir, dbPath, "ТестПроведения"), nil)
	}); err != nil {
		t.Fatalf("procrun: %v\n%s", err, out)
	}
	ctx := context.Background()
	db, err := storage.ConnectSQLite(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var posted int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM заказпокупателя WHERE posted = 1`).Scan(&posted); err != nil || posted != 1 {
		t.Fatalf("posted documents = %d, err=%v; want 1", posted, err)
	}
	var count, expenses int
	var quantity float64
	if err := db.QueryRow(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN вид_движения='Расход' THEN 1 ELSE 0 END),0), COALESCE(SUM(CAST(количество AS REAL)),0) FROM рег_остаткитоваров`).Scan(&count, &expenses, &quantity); err != nil {
		t.Fatal(err)
	}
	if count != 1 || expenses != 1 || quantity != 2 {
		t.Fatalf("movements=%d expenses=%d quantity=%v; want 1, 1, 2", count, expenses, quantity)
	}
}
