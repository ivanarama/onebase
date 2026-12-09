package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/jackc/pgx/v5/pgconn"
)

// Блокировки, которые держит транзакция deploy (#2867).
//
// Deploy публикует конфигурацию одной транзакцией: ошибка откатывает и
// конфигурацию, и схему. PostgreSQL держит взятые в ней блокировки до COMMIT,
// поэтому каждая лишняя блокировка таблицы — это таблица, недоступная
// работающему серверу всё время публикации.

type deployLockRun struct {
	done chan struct{}
	err  error
}

func startDeployLockRun(t *testing.T, args []string) *deployLockRun {
	t.Helper()
	run := &deployLockRun{done: make(chan struct{})}
	go func() {
		defer close(run.done)
		run.err = executeLongIdentCommand(t, args)
	}()
	return run
}

// finishedWithin сообщает, завершился ли deploy за отведённое время.
func (r *deployLockRun) finishedWithin(d time.Duration) bool {
	select {
	case <-r.done:
		return true
	case <-time.After(d):
		return false
	}
}

// deployLockProject — конфигурация со всеми видами объектов, которые
// мигрирует deploy: иерархический справочник с предопределённым элементом,
// документ с табличной частью, этапами и ссылкой на пользователя, регистры
// накопления и бухгалтерии с итогами, периодический регистр сведений. Часть
// полей с id — их миграция идёт через карту полей (план 81), как в рабочих
// конфигурациях.
func deployLockProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"config/app.yaml":   "name: deploy-locks\n",
		"enums/Статус.yaml": "name: Статус\nvalues:\n  - Черновик\n  - Принят\n",
		"constants/к.yaml":  "constants:\n  - name: Ставка\n    type: number\n    default: 20\n",
		"catalogs/Товар.yaml": "name: Товар\nhierarchical: true\nfields:\n  - id: tovar_name\n    name: Наименование\n    type: string\n" +
			"predefined:\n  - name: Услуга\n    fields:\n      Наименование: Услуга\n",
		"documents/Приход.yaml": "name: Приход\nfields:\n  - id: prihod_status\n    name: Статус\n    type: enum:Статус\n" +
			"  - name: Ответственный\n    type: reference:_users\n" +
			"stages:\n  field: Статус\n  order: [Черновик, Принят]\n  transitions:\n    - { from: Черновик, to: [Принят] }\n" +
			"tableparts:\n  - name: Товары\n    fields:\n      - id: prihod_tovar\n        name: Товар\n        type: reference:Товар\n" +
			"      - name: Количество\n        type: number\n",
		"registers/Остатки.yaml": deployLockRegister(false),
		"inforegs/Цены.yaml": "name: Цены\nperiodic: true\ndimensions:\n  - name: Товар\n    type: reference:Товар\n" +
			"resources:\n  - name: Цена\n    type: number\n",
		"accounts/Основной.yaml": "name: Основной\naccounts:\n  - code: \"41\"\n    name: Товары\n    kind: active\n" +
			"  - code: \"60\"\n    name: Поставщики\n    kind: passive\n",
		"accountregs/Хозрасчётный.yaml": "name: Хозрасчётный\naccounts: Основной\nresources:\n  - name: Сумма\n    type: number\n" +
			"subconto:\n  - name: Товар\n    type: reference:Товар\ntotals:\n  enabled: true\n",
	}
	for name, body := range files {
		writeProcrunFixture(t, dir, name, body)
	}
	return dir
}

// deployLockRegister — регистр Остатки; withSum добавляет ресурс Сумма, то
// есть настоящее изменение схемы рег_остатки.
func deployLockRegister(withSum bool) string {
	body := "name: Остатки\ndimensions:\n  - id: ost_sklad\n    name: Склад\n    type: string\n" +
		"resources:\n  - id: ost_kolvo\n    name: Количество\n    type: number\n"
	if withSum {
		body += "  - id: ost_summa\n    name: Сумма\n    type: number\n"
	}
	return body + "totals:\n  enabled: true\n"
}

func deployLockArgs(t *testing.T, db *storage.DB, dir string) []string {
	t.Helper()
	return append([]string{"deploy", "--project", dir}, longIdentDatabaseArgs(t, db)...)
}

// liveServerTransaction ведёт себя как работающий сервер посреди проведения:
// читает и пишет все прикладные и служебные таблицы (движения, объекты,
// индекс поиска, история этапов, пользователи) и держит блокировки итогов,
// которые берёт проведение. Не трогает только таблицы самой публикации —
// их сервер не пишет.
type liveServerTransaction struct {
	tx   storage.Tx
	ctx  context.Context
	open bool
}

func openLiveServerTransaction(t *testing.T, db *storage.DB) *liveServerTransaction {
	t.Helper()
	ctx := context.Background()
	tx, txCtx, err := db.BeginTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live := &liveServerTransaction{tx: tx, ctx: txCtx, open: true}
	t.Cleanup(func() { live.rollback() })
	rows, err := db.Query(txCtx, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	locked := 0
	for _, table := range tables {
		if table == "_onebase_config" || table == "_config_versions" {
			continue
		}
		// ROW EXCLUSIVE — режим, который берут INSERT/UPDATE/DELETE. С ним
		// конфликтуют и запись таблицы (ACCESS EXCLUSIVE), и построение
		// индекса (SHARE), и блокировки строк по всей таблице.
		if _, err := db.Exec(txCtx, `LOCK TABLE "`+table+`" IN ROW EXCLUSIVE MODE`); err != nil {
			t.Fatalf("lock %s: %v", table, err)
		}
		locked++
	}
	if locked < 10 {
		t.Fatalf("live transaction holds only %d tables: %v", locked, tables)
	}
	// Проведение по регистрам с итогами сериализуется этими ключами.
	if err := db.AdvisoryXactLock(txCtx, []string{"register-totals|остатки", "account-totals|хозрасчётный"}); err != nil {
		t.Fatal(err)
	}
	return live
}

func (l *liveServerTransaction) rollback() {
	if l.open {
		l.open = false
		_ = l.tx.Rollback(l.ctx)
	}
}

func (l *liveServerTransaction) commit(t *testing.T) {
	t.Helper()
	l.open = false
	if err := l.tx.Commit(l.ctx); err != nil {
		t.Fatalf("live server transaction commit: %v", err)
	}
}

// Повторный deploy без изменений не берёт ни одной блокировки, мешающей
// серверу: он завершается, пока транзакция сервера пишет все таблицы, а сервер
// после этого продолжает работать с уже пройденными таблицами — без ожидания
// и без взаимоблокировки.
func TestDeployWithoutChangesLeavesLiveServerTablesAlone(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		if db.Dialect().Name() == "sqlite" {
			t.Skip("deploy supports PostgreSQL only")
		}
		dir := deployLockProject(t)
		args := deployLockArgs(t, db, dir)
		if err := executeLongIdentCommand(t, args); err != nil {
			t.Fatalf("first deploy: %v", err)
		}

		live := openLiveServerTransaction(t, db)
		run := startDeployLockRun(t, args)
		if !run.finishedWithin(20 * time.Second) {
			live.rollback()
			<-run.done
			t.Fatalf("deploy without changes waited for tables of the live server transaction (finished only after it ended: %v)", run.err)
		}
		if run.err != nil {
			t.Fatalf("deploy without changes next to a live server transaction: %v", run.err)
		}

		// Сервер продолжает работу с таблицами, которые deploy уже прошёл.
		for _, table := range []string{metadata.TableName("Товар"), metadata.RegisterTableName("Остатки"), "_fts"} {
			if _, err := db.Exec(live.ctx, "SET LOCAL lock_timeout = '2s'"); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := db.QueryRow(live.ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
				t.Fatalf("live server transaction cannot read %s after deploy: %v", table, err)
			}
		}
		live.commit(t)

		versions, err := configdb.New(db).ListVersions(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(versions) != 2 {
			t.Fatalf("want 2 configuration versions after two deploys, got %d", len(versions))
		}
	})
}

// Настоящее изменение схемы таблицы, которую держит долгая транзакция сервера
// (отчёт по регистру), не замораживает базу: deploy отказывает за отведённое
// ожидание блокировки, называет занятую таблицу и откатывает всё — активной
// остаётся прежняя версия конфигурации и прежняя схема. Когда таблица
// освободилась, тот же deploy проходит.
func TestDeployRefusesBusyTableChangeWithoutFreezing(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		if db.Dialect().Name() == "sqlite" {
			t.Skip("deploy supports PostgreSQL only")
		}
		ctx := context.Background()
		dir := deployLockProject(t)
		args := deployLockArgs(t, db, dir)
		if err := executeLongIdentCommand(t, args); err != nil {
			t.Fatalf("first deploy: %v", err)
		}
		repo := configdb.New(db)
		before, err := repo.ListVersions(ctx, 0)
		if err != nil || len(before) != 1 {
			t.Fatalf("versions after first deploy: %v %v", before, err)
		}
		register := metadata.RegisterTableName("Остатки")

		// Долгий отчёт работающего сервера читает регистр.
		report, reportCtx, err := db.BeginTx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		reportOpen := true
		defer func() {
			if reportOpen {
				_ = report.Rollback(reportCtx)
			}
		}()
		var n int
		if err := db.QueryRow(reportCtx, "SELECT count(*) FROM "+register).Scan(&n); err != nil {
			t.Fatal(err)
		}

		writeProcrunFixture(t, dir, "registers/Остатки.yaml", deployLockRegister(true))
		started := time.Now()
		run := startDeployLockRun(t, args)
		if !run.finishedWithin(30 * time.Second) {
			reportOpen = false
			_ = report.Rollback(reportCtx)
			<-run.done
			t.Fatalf("deploy kept waiting for busy %s instead of refusing (finished only after the report ended: %v)", register, run.err)
		}
		elapsed := time.Since(started)
		if run.err == nil {
			t.Fatalf("deploy changed %s while a server transaction was reading it", register)
		}
		for _, want := range []string{register, "--lock-timeout"} {
			if !strings.Contains(run.err.Error(), want) {
				t.Errorf("deploy error does not mention %q: %v", want, run.err)
			}
		}
		t.Logf("deploy refused after %s: %v", elapsed.Round(time.Millisecond), run.err)

		// Отчёт сервера не пострадал.
		if err := db.QueryRow(reportCtx, "SELECT count(*) FROM "+metadata.TableName("Товар")).Scan(&n); err != nil {
			t.Fatalf("server transaction broken by refused deploy: %v", err)
		}
		reportOpen = false
		if err := report.Commit(reportCtx); err != nil {
			t.Fatal(err)
		}

		// Активна прежняя версия: ни версии, ни колонки, ни нового ресурса.
		after, err := repo.ListVersions(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(after) != 1 || after[0].ID != before[0].ID {
			t.Fatalf("refused deploy changed configuration versions: before=%v after=%v", before, after)
		}
		if exists, err := db.Dialect().ColumnExists(ctx, db, register, "сумма"); err != nil || exists {
			t.Fatalf("refused deploy left column %s.сумма: exists=%v err=%v", register, exists, err)
		}
		active, err := project.LoadFromDB(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		for _, reg := range active.Registers {
			if reg.Name == "Остатки" && len(reg.Resources) != 1 {
				t.Errorf("refused deploy published register resources %v", reg.Resources)
			}
		}
		active.Close()

		// Таблица освободилась — тот же deploy проходит.
		if err := executeLongIdentCommand(t, args); err != nil {
			t.Fatalf("deploy after the server released %s: %v", register, err)
		}
		if exists, err := db.Dialect().ColumnExists(ctx, db, register, "сумма"); err != nil || !exists {
			t.Fatalf("deploy did not add %s.сумма: exists=%v err=%v", register, exists, err)
		}
	})
}

// Отказ по блокировке объясняет оператору, что занято, что ничего не
// изменилось и что делать дальше, и не теряет причину; прочие ошибки deploy
// не переписывает. Сам отказ на PostgreSQL проверяет
// TestDeployRefusesBusyTableChangeWithoutFreezing.
func TestDeployLockErrorTellsOperatorWhatToDo(t *testing.T) {
	timeout := &pgconn.PgError{Code: "55P03", Message: "canceling statement due to lock timeout"}
	deadlock := &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"busy table", fmt.Errorf("migrate registers: %w", &storage.TableLockTimeoutError{Table: "рег_остатки", Err: timeout}),
			[]string{"таблицу рег_остатки", "дольше 5s", "активна прежняя версия", "--lock-timeout", "migrate registers"}},
		{"lock timeout", fmt.Errorf("sync predefined: %w", timeout),
			[]string{"не получена за 5s", "активна прежняя версия", "--lock-timeout", "sync predefined"}},
		{"deadlock", fmt.Errorf("migrate entities: %w", deadlock),
			[]string{"взаимоблокировка", "активна прежняя версия", "migrate entities"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := deployLockError(tc.err, defaultDeployLockTimeout)
			if !errors.Is(got, tc.err) {
				t.Errorf("operator message lost the cause: %v", got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got.Error(), want) {
					t.Errorf("operator message does not mention %q: %v", want, got)
				}
			}
		})
	}
	other := errors.New("load project: bad yaml")
	if got := deployLockError(other, defaultDeployLockTimeout); got != other {
		t.Errorf("unrelated deploy error rewritten: %v", got)
	}
}
