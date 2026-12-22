package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/fsmode"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/userdata"
	sqlite "modernc.org/sqlite"
)

// SQLite's built-in case conversion only handles ASCII.
func registerSQLiteCaseFunction(name string, convert func(string) string) {
	sqlite.MustRegisterDeterministicScalarFunction(name, 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return convert(v), nil
		case []byte:
			return convert(string(v)), nil
		default:
			return v, nil
		}
	})
}

func init() {
	// Регистры допускают старые RFC3339-строки и штатную привязку time.Time.
	// Общий UTC-ключ нужен только для их сравнений с параметром-моментом.
	// Фиксированная дробная часть сохраняет порядок и точность; datetime() и
	// julianday() SQLite округляют дробные секунды.
	sqlite.MustRegisterDeterministicScalarFunction("ob_utc_datetime", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if len(args) != 1 || args[0] == nil {
			return nil, nil
		}
		var value string
		switch v := args[0].(type) {
		case string:
			value = v
		case []byte:
			value = string(v)
		default:
			return nil, nil
		}
		for _, layout := range []string{sqliteTimeLayout, time.RFC3339Nano} {
			if parsed, err := time.Parse(layout, value); err == nil {
				return parsed.UTC().Format("2006-01-02 15:04:05.000000000"), nil
			}
		}
		return nil, nil
	})
	// Internal migration/maintenance fallback for keyless tables whose business
	// fields shadow every rowid alias. Never mark this deterministic: SQLite
	// must invoke crypto/rand separately for every physical row.
	sqlite.MustRegisterScalarFunction("ob_inforeg_edit_revision", 0, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
		revision, err := uuid.NewRandom()
		if err != nil {
			return nil, fmt.Errorf("info register edit revision: %w", err)
		}
		return revision.String(), nil
	})
	registerSQLiteCaseFunction("ob_lower", strings.ToLower)
	registerSQLiteCaseFunction("ob_upper", strings.ToUpper)
	// date хранится в SQLite как UTC с явным offset. Календарные функции
	// прикладного запроса должны сначала увидеть те же локальные стенные часы,
	// что DSL/UI. Функция намеренно не deterministic: time.Local — настройка
	// процесса, и тесты проверяют несколько зон в одном запуске (#1243).
	sqlite.MustRegisterScalarFunction("ob_local_datetime", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if len(args) != 1 || args[0] == nil {
			return nil, nil
		}
		var value string
		switch v := args[0].(type) {
		case string:
			value = v
		case []byte:
			value = string(v)
		case time.Time:
			return v.In(time.Local).Format("2006-01-02 15:04:05.999999999"), nil
		default:
			return nil, nil
		}
		for _, layout := range []string{sqliteTimeLayout, time.RFC3339Nano, time.RFC3339} {
			if parsed, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
				return parsed.In(time.Local).Format("2006-01-02 15:04:05.999999999"), nil
			}
		}
		return nil, nil
	})
}

// ConnectSQLiteReadOnly opens an existing database without creation, write probes,
// journal changes or filesystem setup. Foreign-key mode is local to the reader.
func ConnectSQLiteReadOnly(ctx context.Context, path string) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", schemaRevisionSQLiteURI(abs, "mode=ro")+"&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("storage: SQLite read-only: %w", err)
	}
	return &DB{sqlDB: conn, dialect: SQLiteDialect{}, databaseFile: abs}, nil
}

// ConnectSQLite opens (or creates) a SQLite database file at the given path
// and applies pragmas that match the project's operational profile:
//   - WAL journal: concurrent readers don't block on a writer.
//   - synchronous=NORMAL: balance durability/perf.
//   - foreign_keys=ON: enforced FK constraints (SQLite default is off).
//   - busy_timeout=5000: short retry window for concurrent writes.
//   - cache_size=-64000: 64 MiB page cache.
//
// filesDir defaults to <home>/.onebase/files/<basename-without-ext>.
func ConnectSQLite(ctx context.Context, dbPath string) (*DB, error) {
	return ConnectSQLiteWithFilesDir(ctx, dbPath, "")
}

// ConnectSQLiteWithFilesDir preserves the running server's root on recovery.
func ConnectSQLiteWithFilesDir(ctx context.Context, dbPath, root string) (*DB, error) {
	if root != "" && !filepath.IsAbs(root) {
		return nil, fmt.Errorf("storage: SQLite files root must be absolute")
	}
	if dbPath == "" {
		return nil, i18nerr.New("storage: sqlite: пустой путь к файлу базы данных")
	}

	// In-memory база (:memory: / file::memory:) — чистая БД на процесс, без
	// файла на диске. Нужна раннеру тестов (onebase test --sqlite :memory:) и
	// песочнице eval: каждый запуск стартует с пустой схемы, ничего не оседает
	// в рабочей папке. Пропускаем работу с ФС (Abs/MkdirAll/probe создали бы
	// мусорный файл с именем «:memory:»); вложения/файлы — во временную папку.
	// Один коннект в пуле (см. ниже) держит БД живой на всё время работы.
	inMemory := isInMemorySQLite(dbPath)

	var dsnPath, filesDir string
	if inMemory && root != "" {
		dsnPath = dbPath
	} else if inMemory {
		tmp, terr := os.MkdirTemp("", "onebase-mem-files-")
		if terr != nil {
			return nil, i18nerr.Wrapf(terr, "storage: sqlite: не удалось создать временную папку файлов")
		}
		dsnPath = dbPath
		filesDir = tmp
	} else {
		// Ensure absolute path — relative paths fail on Windows when the working
		// directory is restricted (e.g. Program Files).
		absPath, err := filepath.Abs(dbPath)
		if err != nil {
			return nil, i18nerr.Wrapf(err, "storage: sqlite: не удалось получить абсолютный путь %q", dbPath)
		}
		dbPath = absPath

		dir := filepath.Dir(dbPath)
		if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
			return nil, i18nerr.Wrapf(err, "storage: sqlite: не удалось создать папку %q", dir)
		}

		// Quick write-permission check before handing path to SQLite.
		probe := filepath.Join(dir, ".onebase_probe")
		if f, ferr := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY, 0o600); ferr != nil {
			return nil, i18nerr.Wrapf(ferr, "storage: sqlite: нет прав на запись в папку %q", dir)
		} else {
			discardPartial(f, probe)
		}

		// modernc.org/sqlite uses "sqlite" driver name (not "sqlite3").
		// On Windows use forward slashes — the transpiled SQLite C code handles
		// them better than backslashes in some path formats.
		dsnPath = filepath.ToSlash(dbPath)
		filesDir = defaultFilesDirForSQLite(dbPath)
	}

	// Configure every physical connection, not only the first one. Normally the
	// pool stays at one connection, but database/sql must be free to replace a
	// connection after driver.ErrBadConn or an ambiguous commit without silently
	// losing foreign-key enforcement and the operational PRAGMAs.
	dsnPath = sqliteDSNWithOperationalPragmas(dsnPath)
	conn, err := sql.Open("sqlite", dsnPath)
	if err != nil {
		return nil, fmt.Errorf("storage: sqlite: open %q: %w", dbPath, err)
	}

	// Один коннект в пуле — критично для SQLite. PRAGMA настройки
	// (busy_timeout, journal_mode и т.п.) применяются per-connection, а
	// database/sql ленивo открывает дополнительные коннекты при параллельной
	// нагрузке: они не получают прагмы и сразу падают с SQLITE_BUSY. SQLite
	// всё равно single-writer на запись, а на чтение в WAL-режиме одного
	// коннекта достаточно (внутри SQLite читатели не блокируют друг друга).
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)

	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("storage: sqlite: ping %q: %w", dbPath, err)
	}

	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
		"PRAGMA cache_size=-64000",
	}
	for _, p := range pragmas {
		if _, err := conn.ExecContext(ctx, p); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("storage: sqlite: %s: %w", p, err)
		}
	}

	if root != "" {
		filesDir = filepath.Clean(root)
	}
	return &DB{
		sqlDB: conn,
		databaseFile: func() string {
			if inMemory {
				return ""
			}
			return dbPath
		}(),
		filesDir: filesDir,
		dialect:  SQLiteDialect{},
	}, nil
}

func sqliteDSNWithOperationalPragmas(dsn string) string {
	values := url.Values{}
	for _, pragma := range []string{
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
		"foreign_keys(ON)",
		"busy_timeout(5000)",
		"cache_size(-64000)",
	} {
		values.Add("_pragma", pragma)
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	return dsn + separator + values.Encode()
}

// isInMemorySQLite распознаёт in-memory формы пути SQLite: канонический
// «:memory:» и DSN-формы, где имя файла пустое, а память задана параметром
// (file::memory:… / …mode=memory…).
func isInMemorySQLite(dbPath string) bool {
	if dbPath == ":memory:" {
		return true
	}
	low := strings.ToLower(dbPath)
	if strings.HasPrefix(low, "file::memory:") {
		return true
	}
	return strings.HasPrefix(low, "file:") && strings.Contains(low, "mode=memory")
}

// ValidateQuery компилирует (PREPARE) SQL без исполнения — для статической
// валидации запросов против схемы (onebase check, п.45). Ловит то, что пропускает
// компиляция DSL→SQL: no such table (VT без скобок), ambiguous column (авто-JOIN),
// неизвестные ключевые слова (near "…": syntax error). Только SQLite; на других
// бэкендах возвращает nil (валидация не выполняется).
func (db *DB) ValidateQuery(ctx context.Context, sqlText string) error {
	if db.sqlDB == nil {
		return nil
	}
	stmt, err := db.sqlDB.PrepareContext(ctx, sqlText)
	if err != nil {
		return err
	}
	return stmt.Close()
}

func defaultFilesDirForSQLite(dbPath string) string {
	base := filepath.Base(dbPath)
	// strip .db / .sqlite / .sqlite3 if present
	for _, ext := range []string{".db", ".sqlite", ".sqlite3"} {
		if len(base) > len(ext) && base[len(base)-len(ext):] == ext {
			base = base[:len(base)-len(ext)]
			break
		}
	}
	dir, _ := userdata.Path("files", base)
	return dir
}
