package cli

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestLocalDateCheck(t *testing.T) {
	for _, spec := range []string{"localdate", "localdate, precision: day", "localdate, precision: second", "localdate, precision: minute", "date, precision: second", "localdate(second)"} {
		t.Run(spec, func(t *testing.T) {
			dir := checkFixture(t, false)
			writeProcrunFixture(t, dir, "catalogs/Товар.yaml", "name: Товар\nfields:\n  - {name: Наименование, type: string}\n  - {name: Часы, type: "+spec+"}\n")
			out, err := runCheckCmd(t, runCheck, dir, nil)
			if spec == "localdate" || spec == "localdate, precision: day" || spec == "localdate, precision: second" {
				require.NoError(t, err, out)
				require.NotContains(t, out, "не распознан")
			} else {
				require.Error(t, err, out)
			}
		})
	}
}

func TestLocalDateMigrateMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		flags := map[string]string{}
		path := db.SQLitePath()
		if db.IsPostgres() {
			var schema string
			require.NoError(t, db.QueryRow(ctx, "SELECT current_schema()").Scan(&schema))
			dsn := os.Getenv("TEST_DATABASE_URL")
			sep := " "
			if strings.HasPrefix(dsn, "postgres") {
				sep = "?"
				if strings.Contains(dsn, "?") {
					sep = "&"
				}
			}
			flags["db"] = dsn + sep + "search_path=" + schema
		}
		dir := t.TempDir()
		writeProcrunFixture(t, dir, "config/app.yaml", "name: Calendar\n")
		write := func(typ, id, extra string) {
			writeProcrunFixture(t, dir, "catalogs/Calendar.yaml", "name: Calendar\nfields:\n"+extra+"  - {name: Birthday, type: "+typ+id+"}\n  - {name: ClockValue, type: localdate, precision: second, id: clock}\n")
		}
		migrate := func(mode string) error {
			if mode == "preview" {
				prepareSQLiteCLIPreview(t, db)
			}
			flags["dry-run"] = fmt.Sprint(mode == "preview")
			flags["allow-destructive"] = fmt.Sprint(mode == "force")
			_, err := executeMigration(t, dir, path, flags)
			return err
		}
		// Дата-момент с подписью и без неё. Отказ должен предшествовать
		// даже созданию другой таблицы, стоящей раньше в проекте.
		moment := func(typ, id string) {
			writeProcrunFixture(t, dir, "catalogs/Moments.yaml", "name: Moments\nfields:\n  - {name: Recorded, type: "+typ+id+"}\n")
		}
		moment("date", "")
		require.NoError(t, migrate("apply"))
		_, err := db.Exec(ctx, "INSERT INTO moments(id,recorded) VALUES ('00000000-0000-0000-0000-000000000099','2025-12-31T21:00:00Z')")
		require.NoError(t, err)
		readMoment := func() string {
			var value string
			require.NoError(t, db.QueryRow(ctx, "SELECT CAST(recorded AS TEXT) FROM moments").Scan(&value))
			return value
		}
		before := readMoment()
		for _, id := range []string{"", ", id: moment", ""} {
			moment("date", id)
			require.NoError(t, migrate("apply"))
			write("localdate", "", "")
			for _, newID := range []string{"", ", id: moment"} {
				moment("localdate", newID)
				for _, mode := range []string{"preview", "apply", "force"} {
					err := migrate(mode)
					require.ErrorContains(t, err, "moments.recorded")
					require.ErrorContains(t, err, "date → localdate(day)")
					require.Equal(t, before, readMoment())
					exists, err := db.TableExists(ctx, "calendar")
					require.NoError(t, err)
					require.False(t, exists)
				}
			}
			require.NoError(t, os.Remove(filepath.Join(dir, "catalogs/Calendar.yaml")))
		}
		_, err = db.Exec(ctx, "DELETE FROM _schema_fields WHERE table_name='moments'")
		require.NoError(t, err)
		_, err = db.Exec(ctx, "DELETE FROM _schema_temporal_types WHERE table_name='moments'")
		require.NoError(t, err)
		for _, mode := range []string{"preview", "apply", "force"} {
			require.ErrorContains(t, migrate(mode), "unknown → localdate(day)")
			require.Equal(t, before, readMoment())
		}
		moment("date", "")
		write("localdate", "", "")
		require.NoError(t, migrate("apply"))
		types := "SELECT type FROM pragma_table_info('calendar') WHERE name="
		expected := []string{"TEXT", "TEXT"}
		if db.IsPostgres() {
			types = "SELECT data_type FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='calendar' AND column_name="
			expected = []string{"date", "timestamp without time zone"}
		}
		for i, col := range []string{"birthday", "clockvalue"} {
			var typ string
			require.NoError(t, db.QueryRow(ctx, types+"'"+col+"'").Scan(&typ))
			require.Equal(t, expected[i], typ)
		}
		for i, offset := range []int{0, 180, -300, 345, 840} {
			zone := time.FixedZone("fixture", offset*60)
			stamp := time.Date(2026, 1, 1, 0, 15, 42, 0, zone)
			id := fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
			require.NoError(t, db.WithTxScope(ctx, func(tx context.Context) error {
				if db.IsPostgres() {
					if _, err := db.Exec(tx, fmt.Sprintf("SET LOCAL TIME ZONE INTERVAL '%d minutes'", offset)); err != nil {
						return err
					}
				}
				d := db.Dialect()
				insert := fmt.Sprintf("INSERT INTO calendar(id,birthday,clockvalue) VALUES (%s,%s,%s)", d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
				if _, err := db.Exec(tx, insert, id, "1985-03-14", stamp.Format("2006-01-02T15:04:05")); err != nil {
					return err
				}
				var day, clock string
				if err := db.QueryRow(tx, "SELECT CAST(birthday AS TEXT),CAST(clockvalue AS TEXT) FROM calendar WHERE id="+d.Placeholder(1), id).Scan(&day, &clock); err != nil {
					return err
				}
				require.Equal(t, "1985-03-14", day)
				require.Equal(t, "2026-01-01T00:15:42", strings.ReplaceAll(clock, " ", "T"))
				return nil
			}))
		}
		for _, id := range []string{"", ", id: birth", ""} {
			write("localdate", id, "")
			require.NoError(t, migrate("apply"))
			for _, target := range []string{"date", "localdate, precision: second"} {
				write(target, id, "  - {name: Earlier, type: string}\n")
				for _, mode := range []string{"preview", "apply", "force"} {
					err := migrate(mode)
					require.ErrorContains(t, err, "calendar.birthday")
					require.ErrorContains(t, err, "localdate(day)")
					var count int
					require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM calendar WHERE birthday='1985-03-14'").Scan(&count))
					require.Equal(t, 5, count)
					require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM _schema_temporal_types WHERE table_name='calendar' AND column_name='birthday' AND field_type='localdate(day)'").Scan(&count))
					require.Equal(t, 1, count)
					var typ string
					require.Error(t, db.QueryRow(ctx, types+"'earlier'").Scan(&typ))
				}
			}
		}
	})
}

func TestLocalDateUnsupportedDeclarations(t *testing.T) {
	for _, tc := range []struct{ file, body string }{
		{"accountregs/Ledger.yaml", "name: Ledger\nresources: [{name: Total, type: localdate}]"},
		{"accountregs/Account.yaml", "name: Account\nsubconto: [{name: Item, type: localdate}]"},
		{"constants/Values.yaml", "constants: [{name: Birthday, type: localdate}]"},
		{"processors/Test.yaml", "name: Test\nparams: [{name: Birthday, type: localdate}]"},
		{"forms/товар/main.form.yaml", "name: Main\nattributes: [{name: Birthday, type: localdate}]"},
		{"forms/товар/main.form.yaml", "name: Main\nattributes: [{name: Rows, type: ValueTable, columns: [{name: Birthday, type: 'localdate(second)'}]}]"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			dir := checkFixture(t, false)
			writeProcrunFixture(t, dir, tc.file, tc.body+"\n")
			out, err := runCheckCmd(t, runCheck, dir, nil)
			require.Error(t, err, out)
			require.Contains(t, out+err.Error(), "localdate")
		})
	}
	dir := cardCheckFixture(t, "{user_card: Сотрудник.Филиал}", false, "localdate")
	writeProcrunFixture(t, dir, "catalogs/Сотрудник.yaml", "name: Сотрудник\nfields:\n  - {name: Учётка, type: 'reference:_users'}\n  - {name: Филиал, type: localdate}\n")
	out, err := runCheckCmd(t, runCheck, dir, nil)
	require.Error(t, err, out)
	require.Contains(t, out, "localdate")
}

func TestLocalDateProcrunRefusesBeforeExecution(t *testing.T) {
	dir := checkFixture(t, false)
	writeProcrunFixture(t, dir, "catalogs/Calendar.yaml", "name: Calendar\nfields: [{name: Birthday, type: localdate}]\n")
	writeProcrunFixture(t, dir, "processors/Probe.yaml", "name: Probe\n")
	writeProcrunFixture(t, dir, "src/Probe.proc.os", "Процедура Выполнить()\n Сообщить(\"started\");\nКонецПроцедуры\n")
	cmd := procrunCommandFor(t, dir, filepath.Join(t.TempDir(), "probe.db"), "Probe")
	out, err := captureStdout(t, func() error { return runProcrun(cmd, nil) })
	require.ErrorContains(t, err, "localdate")
	require.NotContains(t, out, "started")
}

func TestRunWatchRejectsLocalDate(t *testing.T) {
	dir := t.TempDir()
	writeProcrunFixture(t, dir, "app.yaml", "name: CalendarApp\n")
	write := func(typ string) {
		writeProcrunFixture(t, dir, "catalogs/Calendar.yaml", "name: Calendar\nfields:\n  - {name: Birthday, type: "+typ+"}\n")
	}
	write("date")
	logFile, err := os.CreateTemp(t.TempDir(), "watch")
	require.NoError(t, err)
	defer func() { require.NoError(t, logFile.Close()) }()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logFile, nil)))
	defer slog.SetDefault(prev)
	watch := runCmd.Flags().Lookup("watch")
	before := watch.Value.String()
	require.NoError(t, watch.Value.Set("true"))
	defer func() { require.NoError(t, watch.Value.Set(before)) }()

	base, _, stop := bootSmokeServerProject(t, dir)
	defer stop(t)
	write("localdate")
	// Дожидаемся обработки события, чтобы не проверить старый реестр до reload.
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(logFile.Name())
		return err == nil && strings.Contains(string(b), "Calendar.Birthday: выполнение с localdate пока не поддерживается")
	}, 10*time.Second, 50*time.Millisecond)
	resp, err := http.Get(base + "/catalogs/Calendar")
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}
