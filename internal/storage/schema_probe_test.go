package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
)

// Пробный прогон пропускает в базу чтение и запись строк, а команду, меняющую
// схему, не отправляет вовсе и отмечает, что изменение нужно (#2867).
func TestSchemaProbeStopsOnlySchemaChanges(t *testing.T) {
	ctx := context.Background()
	db, err := ConnectSQLite(ctx, filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(ctx, "CREATE TABLE probe_rows (id TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}

	probeCtx, probe := withSchemaProbe(ctx)
	for _, stmt := range []string{
		"INSERT INTO probe_rows (id) VALUES ('a')",
		"UPDATE probe_rows SET id = id",
		// Существующую таблицу CREATE TABLE IF NOT EXISTS не меняет.
		"CREATE TABLE IF NOT EXISTS probe_rows (id TEXT PRIMARY KEY)",
	} {
		if _, err := db.Exec(probeCtx, stmt); err != nil {
			t.Fatalf("probe refused %q: %v", stmt, err)
		}
	}
	if probe.changeNeeded {
		t.Fatal("probe reported a schema change for row writes and an existing table")
	}

	for _, stmt := range []string{
		"CREATE TABLE IF NOT EXISTS probe_new (id TEXT)",
		"ALTER TABLE probe_rows ADD COLUMN extra TEXT",
		"CREATE INDEX IF NOT EXISTS probe_idx ON probe_rows (id)",
		"  -- комментарий\n/* блок */ DROP TABLE probe_rows",
		"lock table probe_rows",
	} {
		probe.changeNeeded = false
		if _, err := db.Exec(probeCtx, stmt); !errors.Is(err, errSchemaChangeNeeded) || !probe.changeNeeded {
			t.Errorf("probe let %q through: err=%v changeNeeded=%v", stmt, err, probe.changeNeeded)
		}
	}

	// Ни одна из этих команд до базы не дошла.
	if exists, err := db.TableExists(ctx, "probe_new"); err != nil || exists {
		t.Errorf("probe_new created during the probe: exists=%v err=%v", exists, err)
	}
	if exists, err := db.TableExists(ctx, "probe_rows"); err != nil || !exists {
		t.Errorf("probe_rows dropped during the probe: exists=%v err=%v", exists, err)
	}
	if exists, err := db.dialect.ColumnExists(ctx, db, "probe_rows", "extra"); err != nil || exists {
		t.Errorf("column added during the probe: exists=%v err=%v", exists, err)
	}
	var indexes int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'probe_idx'").Scan(&indexes); err != nil || indexes != 0 {
		t.Errorf("index created during the probe: count=%d err=%v", indexes, err)
	}
}

// forEachProbeDialect — SQLite всегда, PostgreSQL — при заданном
// TEST_DATABASE_URL (эфемерная схема). В работе пробный прогон включён только
// на PostgreSQL, но тело миграции сущности у диалектов общее: на SQLite тест
// ловит скрытое изменение схемы там же, где оно сорвало бы пробный прогон на
// PostgreSQL и вернуло бы deploy к блокировке каждой таблицы.
func forEachProbeDialect(t *testing.T, body func(t *testing.T, db *DB)) {
	t.Helper()
	ctx := context.Background()
	t.Run("sqlite", func(t *testing.T) {
		db, err := ConnectSQLite(ctx, filepath.Join(t.TempDir(), "probe.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		if err := db.EnsureServiceSchema(ctx); err != nil {
			t.Fatal(err)
		}
		body(t, db)
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("TEST_DATABASE_URL")
		if dsn == "" {
			t.Skip("TEST_DATABASE_URL not set")
		}
		schema := NewEphemeralSchemaName()
		db, err := ConnectWithSchema(ctx, dsn, schema)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CreateSchema(ctx, schema); err != nil {
			db.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.DropSchemaCascade(context.Background(), schema); err != nil {
				t.Errorf("drop schema %s: %v", schema, err)
			}
			db.Close()
		})
		if err := db.EnsureServiceSchema(ctx); err != nil {
			t.Fatal(err)
		}
		body(t, db)
	})
}

func loadProbeEntity(t *testing.T, dir, name, body string, kind metadata.Kind) *metadata.Entity {
	t.Helper()
	path := filepath.Join(dir, name+".yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := metadata.LoadFile(path, kind)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

const (
	probeCatalogFields = "name: Товар\nhierarchical: true\nfields:\n  - id: tovar_name\n    name: Наименование\n    type: string\n" +
		"  - name: ЕдиницаИзмерения\n    type: string\n"
	probeCatalogPredefined = "predefined:\n  - name: Услуга\n    fields:\n      Наименование: Услуга\n"
	probeDocumentYAML      = "name: Приход\nfields:\n  - id: prihod_status\n    name: Статус\n    type: enum:Статус\n" +
		"  - name: Склад\n    type: string\n" +
		"stages:\n  field: Статус\n  order: [Черновик, Принят]\n  transitions:\n    - { from: Черновик, to: [Принят] }\n" +
		"tableparts:\n  - name: Товары\n    fields:\n      - id: prihod_tovar\n        name: Товар\n        type: reference:Товар\n" +
		"      - name: Количество\n        type: number\n"
)

// Миграция сущности, которой менять нечего, укладывается в пробный прогон: ни
// одна команда в ней не меняет схему, значит, таблицу незачем блокировать.
// Сущность с изменением пробный прогон отдаёт обычной миграции, ничего не
// применив сам, и та изменение доводит.
func TestUnchangedEntityMigratesWithoutSchemaChange(t *testing.T) {
	forEachProbeDialect(t, func(t *testing.T, db *DB) {
		ctx := context.Background()
		dir := t.TempDir()
		catalog := loadProbeEntity(t, dir, "Товар", probeCatalogFields+probeCatalogPredefined, metadata.KindCatalog)
		document := loadProbeEntity(t, dir, "Приход", probeDocumentYAML, metadata.KindDocument)
		entities := []*metadata.Entity{catalog, document}
		if err := db.Migrate(ctx, entities); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		probeAll := func(t *testing.T, entities ...*metadata.Entity) {
			t.Helper()
			for _, e := range entities {
				done, err := db.migrateEntityWithoutLocks(ctx, e, nil)
				if err != nil || !done {
					t.Errorf("%s: migration of an unchanged entity needs a schema change: done=%v err=%v", e.Name, done, err)
				}
			}
		}
		probeAll(t, entities...)

		// Новое поле шапки и новое поле табличной части: пробный прогон
		// отказывается, не оставив в базе ничего.
		catalog = loadProbeEntity(t, dir, "Товар", probeCatalogFields+"  - id: tovar_art\n    name: Артикул\n    type: string\n"+probeCatalogPredefined, metadata.KindCatalog)
		document = loadProbeEntity(t, dir, "Приход", probeDocumentYAML+"      - name: Цена\n        type: number\n", metadata.KindDocument)
		for _, e := range []*metadata.Entity{catalog, document} {
			done, err := db.migrateEntityWithoutLocks(ctx, e, nil)
			if err != nil || done {
				t.Errorf("%s: probe did not hand a real change over: done=%v err=%v", e.Name, done, err)
			}
		}
		tovar, tp := metadata.TableName("Товар"), metadata.TablePartTableName("Приход", "Товары")
		for table, col := range map[string]string{tovar: "артикул", tp: "цена"} {
			if exists, err := db.dialect.ColumnExists(ctx, db, table, col); err != nil || exists {
				t.Errorf("probe left %s.%s: exists=%v err=%v", table, col, exists, err)
			}
		}

		if err := db.Migrate(ctx, []*metadata.Entity{catalog, document}); err != nil {
			t.Fatalf("migrate changed entities: %v", err)
		}
		for table, col := range map[string]string{tovar: "артикул", tp: "цена"} {
			if exists, err := db.dialect.ColumnExists(ctx, db, table, col); err != nil || !exists {
				t.Errorf("migration did not add %s.%s: exists=%v err=%v", table, col, exists, err)
			}
		}
		probeAll(t, catalog, document)
	})
}
