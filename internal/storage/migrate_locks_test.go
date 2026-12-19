package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
)

// Миграция конфигурации, которая уже совпадает со схемой, не берёт блокировок,
// мешающих работающему серверу (#2867). `onebase deploy` выполняет её внутри
// одной долгой транзакции, и PostgreSQL держит каждую взятую там блокировку
// до COMMIT: раньше это были ACCESS EXCLUSIVE и SHARE на каждую таблицу
// конфигурации и ключи итогов, которые берёт каждое проведение.
func TestMigrateUnchangedSchemaTakesNoBlockingLocks(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		if db.Dialect().Name() == "sqlite" {
			t.Skip("SQLite locks the whole database file, table locks are PostgreSQL-only")
		}
		ctx := context.Background()
		if err := auth.NewRepo(db).EnsureSchema(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.EnsureAccountsTable(ctx); err != nil {
			t.Fatal(err)
		}
		proj := loadLocksProject(t)
		migrate := func(ctx context.Context) error {
			for _, step := range []func() error{
				func() error { return db.Migrate(ctx, proj.Entities) },
				func() error { return db.MigrateRegisters(ctx, proj.Registers) },
				func() error { return db.MigrateInfoRegisters(ctx, proj.InfoRegisters) },
				func() error { return db.MigrateConstants(ctx, proj.Constants) },
				func() error { return db.SyncAccounts(ctx, proj.ChartsOfAccounts) },
				func() error { return db.MigrateAccountRegisters(ctx, proj.AccountRegisters) },
				func() error { return db.SyncAllPredefined(ctx, proj.Entities) },
			} {
				if err := step(); err != nil {
					return err
				}
			}
			return nil
		}
		if err := migrate(ctx); err != nil {
			t.Fatalf("first migration: %v", err)
		}

		// Проведение по регистрам с итогами держит их ключи на другом
		// соединении. Миграция без изменений обязана обойтись без них.
		posting := otherConnection(t, db)
		tx, txCtx, err := posting.BeginTx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if err := posting.AdvisoryXactLock(txCtx, []string{"register-totals|остаткиблокировок", "account-totals|хозрасчётныйблокировок"}); err != nil {
			t.Fatal(err)
		}

		err = db.WithTx(ctx, func(txCtx context.Context) error {
			if err := db.SetLockTimeout(txCtx, 2*time.Second); err != nil {
				return err
			}
			if err := migrate(txCtx); err != nil {
				return err
			}
			// Чтение (ACCESS SHARE, ROW SHARE) и запись строк (ROW EXCLUSIVE) не
			// мешают серверу ни читать, ни писать. Всё сильнее — мешает.
			rows, err := db.Query(txCtx, `SELECT c.relname, l.mode FROM pg_locks l
				JOIN pg_class c ON c.oid = l.relation JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE l.pid = pg_backend_pid() AND l.locktype = 'relation' AND n.nspname = current_schema()
				  AND l.mode NOT IN ('AccessShareLock', 'RowShareLock', 'RowExclusiveLock')
				ORDER BY 1, 2`)
			if err != nil {
				return err
			}
			defer rows.Close()
			var held []string
			for rows.Next() {
				var rel, mode string
				if err := rows.Scan(&rel, &mode); err != nil {
					return err
				}
				held = append(held, rel+": "+mode)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if len(held) > 0 {
				t.Errorf("migration without schema changes holds blocking locks until commit:\n%s", strings.Join(held, "\n"))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("migration without schema changes inside a transaction: %v", err)
		}
	})
}

// loadLocksProject — конфигурация со всеми видами мигрируемых объектов:
// иерархический справочник с предопределённым элементом, документ с этапами,
// табличной частью и ссылкой на пользователя, регистры накопления и
// бухгалтерии с итогами, периодический регистр сведений, константа. У части
// полей есть id — их миграция идёт через карту полей.
func loadLocksProject(t *testing.T) *project.Project {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"config/app.yaml":   "name: migrate-locks\n",
		"enums/Статус.yaml": "name: Статус\nvalues:\n  - Черновик\n  - Принят\n",
		"constants/к.yaml":  "constants:\n  - name: Ставка\n    type: number\n    default: 20\n",
		"catalogs/ТоварБлокировок.yaml": "name: ТоварБлокировок\nhierarchical: true\nfields:\n" +
			"  - id: tovar_name\n    name: Наименование\n    type: string\n" +
			"predefined:\n  - name: Услуга\n    fields:\n      Наименование: Услуга\n",
		"documents/ПриходБлокировок.yaml": "name: ПриходБлокировок\nfields:\n" +
			"  - id: prihod_status\n    name: Статус\n    type: enum:Статус\n" +
			"  - name: Ответственный\n    type: reference:_users\n" +
			"stages:\n  field: Статус\n  order: [Черновик, Принят]\n  transitions:\n    - { from: Черновик, to: [Принят] }\n" +
			"tableparts:\n  - name: Товары\n    fields:\n      - id: prihod_tovar\n        name: Товар\n        type: reference:ТоварБлокировок\n" +
			"      - name: Количество\n        type: number\n",
		"registers/ОстаткиБлокировок.yaml": "name: ОстаткиБлокировок\ndimensions:\n  - id: ost_sklad\n    name: Склад\n    type: string\n" +
			"resources:\n  - id: ost_kolvo\n    name: Количество\n    type: number\ntotals:\n  enabled: true\n",
		"inforegs/ЦеныБлокировок.yaml": "name: ЦеныБлокировок\nperiodic: true\ndimensions:\n  - name: Товар\n    type: reference:ТоварБлокировок\n" +
			"resources:\n  - name: Цена\n    type: number\n",
		"accounts/Основной.yaml": "name: Основной\naccounts:\n  - code: \"41\"\n    name: Товары\n    kind: active\n" +
			"  - code: \"60\"\n    name: Поставщики\n    kind: passive\n",
		"accountregs/ХозрасчётныйБлокировок.yaml": "name: ХозрасчётныйБлокировок\naccounts: Основной\nresources:\n  - name: Сумма\n    type: number\n" +
			"subconto:\n  - name: Товар\n    type: reference:ТоварБлокировок\ntotals:\n  enabled: true\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	proj, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proj.Close() })
	return proj
}

// otherConnection — второе подключение к той же схеме PostgreSQL: так ведёт
// себя работающий сервер рядом с миграцией.
func otherConnection(t *testing.T, db *storage.DB) *storage.DB {
	t.Helper()
	var schema string
	if err := db.QueryRow(context.Background(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	other, err := storage.ConnectWithSchema(context.Background(), os.Getenv("TEST_DATABASE_URL"), schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	return other
}
