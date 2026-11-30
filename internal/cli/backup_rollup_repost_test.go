package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ivantit66/onebase/internal/backup"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestBackupRetainsClosedDocumentPeriod(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	config := filepath.Join(root, "project")
	for name, body := range map[string]string{
		"config/app.yaml":        "name: Stock\nversion: '1.0'",
		"documents/receipt.yaml": "name: Receipt\nposting: true\nfields:\n  - {name: Дата, type: date}\n  - {name: Номер, type: string}\n  - {name: Qty, type: 'number(18,10)'}",
		"registers/stock.yaml":   "name: Stock\ndimensions:\n  - {name: Item, type: string}\nresources:\n  - {name: Qty, type: 'number(18,10)'}",
		"processors/seed.yaml":   "name: Seed",
		"processors/repost.yaml": "name: Repost",
		"src/receipt.posting.os": `Процедура ОбработкаПроведения(Отказ, РежимПроведения)
Дв = Движения.Stock.Добавить();
Дв.ВидДвижения = "Приход"; Дв.Период = this.Дата; Дв.Item = "goods"; Дв.Qty = this.Qty;
КонецПроцедуры`,
		"src/seed.proc.os": `Процедура Выполнить()
Д = Документы.Receipt.Создать(); Д.Дата = Дата(2026,1,10); Д.Номер = "01"; Д.Qty = Число("23.0000000001"); Д.Провести();
Д = Документы.Receipt.Создать(); Д.Дата = Дата(2026,3,10); Д.Номер = "02"; Д.Qty = 1; Д.Провести();
КонецПроцедуры`,
		"src/repost.proc.os": `Процедура Выполнить()
Ссылка = Документы.Receipt.НайтиПоНомеру("01"); Д = Ссылка.ПолучитьОбъект(); Д.Провести();
КонецПроцедуры`,
	} {
		file := filepath.Join(config, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(body+"\n"), 0600))
	}
	command := func(dir, path string) *cobra.Command {
		cmd := &cobra.Command{}
		addBaseFlags(cmd)
		require.NoError(t, cmd.Flags().Set("project", dir))
		require.NoError(t, cmd.Flags().Set("sqlite", path))
		return cmd
	}
	proc := func(name, dir, path string) error {
		cmd := command(dir, path)
		cmd.Flags().String("proc", name, "")
		return runProcrun(cmd, nil)
	}
	sourcePath := filepath.Join(root, "source.db")
	require.NoError(t, runMigrate(command(config, sourcePath), nil))
	require.NoError(t, proc("Seed", config, sourcePath))
	cmd := command(config, sourcePath)
	cmd.Flags().String("date", "2026-02-10", "")
	cmd.Flags().Bool("yes", true, "")
	cmd.Flags().Bool("keep-documents", true, "")
	require.NoError(t, runRollup(cmd, nil))
	source, err := storage.ConnectSQLite(ctx, sourcePath)
	require.NoError(t, err)
	defer source.Close()

	reg := &metadata.Register{Name: "Stock", Dimensions: []metadata.Field{{Name: "Item", Type: "string"}}, Resources: []metadata.Field{{Name: "Qty", Type: "number"}}}
	assertFrozen := func(t *testing.T, dir string, db *storage.DB) {
		t.Helper()
		checkBalance := func() {
			t.Helper()
			rows, err := db.GetBalances(ctx, "Stock", reg, storage.RegFilter{})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, "24.0000000001", fmt.Sprint(rows[0]["Qty"]))
		}
		checkBalance()
		var journal int
		require.NoError(t, db.QueryRow(ctx, "SELECT COUNT(*) FROM _rollup WHERE cutoff='2026-02-10'").Scan(&journal))
		require.Equal(t, 1, journal)
		require.ErrorContains(t, proc("Repost", dir, db.SQLitePath()), "свёрнутому периоду")
		checkBalance()
	}
	assertFrozen(t, config, source)
	t.Run("physical", func(t *testing.T) {
		dump, err := backup.DumpSQLite(ctx, sourcePath, t.TempDir())
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "restored.db")
		require.NoError(t, backup.RestoreSQLite(ctx, path, dump))
		db, err := storage.ConnectSQLite(ctx, path)
		require.NoError(t, err)
		defer db.Close()
		assertFrozen(t, config, db)
	})
	var archive bytes.Buffer
	require.NoError(t, backup.ExportUniversal(ctx, source, "file", config, "", "stock", &archive))
	for _, mode := range []backup.ExchangeRestoreMode{backup.ExchangeRestoreClone, backup.ExchangeRestoreDisasterRecovery} {
		t.Run(string(mode), func(t *testing.T) {
			dir := t.TempDir()
			db, err := storage.ConnectSQLite(ctx, filepath.Join(t.TempDir(), "restored.db"))
			require.NoError(t, err)
			defer db.Close()
			_, err = backup.ImportUniversalWithOptions(ctx, db, "file", dir, "", bytes.NewReader(archive.Bytes()), int64(archive.Len()), backup.ImportOptions{ExchangeMode: mode})
			require.NoError(t, err)
			assertFrozen(t, dir, db)
		})
	}
}
