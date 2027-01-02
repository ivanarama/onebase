package backup

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/encoding/charmap"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/extform"
	"github.com/ivantit66/onebase/internal/fsmode"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/secrets"
	"github.com/ivantit66/onebase/internal/storage"
)

// ErrLegacyFormat is returned by ImportUniversal when the archive is not in
// the universal v2 format.
var ErrLegacyFormat = errors.New("archive is not in universal format (use legacy restore)")

var errNoConfigEntries = errors.New("no configuration entries found")

// ImportReport summarises what was loaded during ImportUniversal.
type ImportReport struct {
	Tables map[string]int // table name → rows inserted
	Files  int            // attachment files restored
	// TOTPReset — учётные записи, которым при восстановлении погашен второй
	// фактор: их секрет зашифрован мастер-ключом другой установки.
	TOTPReset []string
	// SkippedTables — таблицы данных архива, которых нет в схеме
	// восстановленной конфигурации (метаданные убраны, а таблица осталась в
	// исходной базе): имя → строк в архиве. Их строки не переносятся — так
	// импорт поступал и раньше, — но теперь это видно, а сверка с манифестом
	// на таких таблицах не роняет восстановление.
	SkippedTables map[string]int
}

// disableUnreadableTOTP гасит второй фактор у учёток, чей секрет не
// разыменовывается текущим мастер-ключом. Возвращает их логины.
func disableUnreadableTOTP(ctx context.Context, db *storage.DB) ([]string, error) {
	rows, err := db.ListTOTPSecrets(ctx)
	if err != nil {
		return nil, err
	}
	var reset []string
	for _, row := range rows {
		if _, err := secrets.Default().Resolve(row.Value); err == nil {
			continue
		}
		if err := db.DisableTOTPRaw(ctx, row.UserID); err != nil {
			return nil, err
		}
		reset = append(reset, row.Login)
	}
	return reset, nil
}

// systemTables is the ordered list of portable system tables included in a
// universal backup. Besides core auth and application state, this must include
// DB-only artifacts and operational cursors whose loss could duplicate business
// operations after restore. Target-local credentials and derived indexes are
// deliberately excluded (see clearRestoreTables).
var systemTables = []string{
	"_users",
	// Резервные коды второго фактора (план 84). Без них восстановленная база
	// запирала учётку с 2FA намертво: пароль принимается, шаг второго фактора
	// обязателен, а пройти его нечем — секрет под чужим мастер-ключом,
	// резервных кодов ноль.
	"_auth_backup_codes",
	"_roles",
	"_user_roles",
	"_constants",
	"_numerators",
	"_sequences",
	"_schema_fields",
	"_blobs",
	"_attachments",
	// Публичные ссылки на файлы (план 127). Токен — единственный носитель
	// права доступа: без переноса все розданные ссылки после восстановления
	// молча умирают. Строго после _attachments — на них смотрит FK с каскадом.
	"_public_files",
	"_audit",
	"_ai_audit",
	// История переходов между этапами (план 121). Она не выводится из данных:
	// объект помнит только текущий этап, а «кто когда его двигал» и «сколько он
	// тут висит» живут исключительно здесь. Без выгрузки восстановленная база
	// показывала бы по всем объектам «неизвестно».
	"_stage_history",
	"_intake_log",
	"_intake_dlq",
	"_rollup",
	"_scheduled_runs",
	"_report_presets",
	"_config_versions",
	"_ext_printforms",
	"_ext_reports",
	"_ext_processors",
}

// preMigrationSystemTables influence how migrateSchema interprets the target's
// existing physical schema. They are restored before migration and skipped by
// the regular system-table pass. In particular, loading _schema_fields only
// after migration would let an unrelated target map rename/add the wrong
// columns and would then overwrite the source map too late.
var preMigrationSystemTables = map[string]bool{
	"_schema_fields": true,
}

// exchangeTables are exported separately so restore can distinguish a safe
// clone from disaster recovery of the same node.
var exchangeTables = []string{
	"_exchange_changes",
	"_exchange_peers",
	"_exchange_applied",
}

// safeSettingKeys are non-secret _settings values that may travel in a
// universal .obz. Do not add secret-bearing keys such as llm.config here.
var safeSettingKeys = map[string]bool{
	"ai.data_scope":            true,
	"ai.daily_token_cap":       true,
	storage.PostingLockSetting: true,
}

// scheduledEnabledPrefix — семейство ключей с административными решениями о
// включённости регламентных заданий (#991). Переезжает в .obz безусловно:
// состояние заданий — не идентичность базы (в отличие от exchange.this_node,
// который импортируется только при полном восстановлении), и копия должна
// вести задания так же, как источник, — иначе восстановленный «выключенный
// автобэкап» молча оживает.
const scheduledEnabledPrefix = "scheduled.enabled."

func isScheduledEnabledKey(key string) bool {
	return strings.HasPrefix(strings.ToLower(key), scheduledEnabledPrefix)
}

// byteColumns lists known binary columns in system tables.
// Key: "table.column", value: true.
var byteColumns = map[string]bool{
	"_users.password_hash": true,
}

// ----------------------------------------------------------------------------
// Export
// ----------------------------------------------------------------------------

// ExportUniversal writes a v2 universal .obz archive to w.
// configSource: "database" → read config from _onebase_config;
//
//	"file"     → read config from configDir on disk.
func ExportUniversal(
	ctx context.Context,
	db *storage.DB,
	configSource, configDir string,
	attachmentsDir string,
	baseName string,
	w io.Writer,
) (err error) {
	restoreOperationMu.Lock()
	defer restoreOperationMu.Unlock()
	if err := rejectSQLiteInsideConfigTree(db, configSource, configDir); err != nil {
		return err
	}
	if err := rejectSQLiteInsideRestoreTree(db, attachmentsDir, "attachment"); err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	// Close дописывает центральный каталог zip — без него архив нечитаем.
	// На успешном пути эта ошибка основная, на пути ошибки — вторичная, но
	// терять её нельзя: молча «успешный» бэкап хуже явно неудавшегося.
	defer func() {
		if cerr := zw.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()

	// Все чтения БД — на одном снимке (план 121): архив собирается из многих
	// таблиц, и без общего снимка объект мог попасть в него до перехода на
	// следующий этап, а его история — уже после. Восстановленная база показывала
	// бы состояние, которого никогда не было.
	manifest := make(map[string]int)
	hasExchangeState := false
	var externalObjects externalObjectSet
	if err := db.WithReadSnapshot(ctx, func(ctx context.Context) error {
		// Предпроверка внешних объектов — внутри снимка и первой: она собирает
		// список разрешённых файлов вложений из тех же таблиц, что уезжают в
		// архив. Прочитанная снаружи, она относилась бы к другому состоянию
		// базы, и появившаяся между двумя чтениями строка роняла бы выгрузку
		// («attachment file changed after external-object preflight») или
		// оставляла метаданные без байтов.
		var err error
		externalObjects, err = validateUniversalExportExternalObjects(ctx, db, attachmentsDir)
		if err != nil {
			return err
		}

		// --- 1. DATA tables -------------------------------------------------------
		appTables, err := listAppTables(ctx, db)
		if err != nil {
			return fmt.Errorf("export: list tables: %w", err)
		}
		for _, tbl := range appTables {
			entryName := "data/" + tbl + ".jsonl"
			if !canonicalManifestTableKey(entryName) {
				return fmt.Errorf("export: non-portable application table name %q", tbl)
			}
			fw, err := zw.Create(entryName)
			if err != nil {
				return err
			}
			n, err := dumpTableJSONL(ctx, db, tbl, fw)
			if err != nil {
				return fmt.Errorf("export table %s: %w", tbl, err)
			}
			manifest[entryName] = n
		}

		// --- 2. SYSTEM tables -----------------------------------------------------
		for _, tbl := range systemTables {
			exists, err := tableExistsChecked(ctx, db, tbl)
			if err != nil {
				return fmt.Errorf("export: inspect system table %s: %w", tbl, err)
			}
			if !exists {
				continue
			}
			entryName := "system/" + tbl + ".jsonl"
			fw, err := zw.Create(entryName)
			if err != nil {
				return err
			}
			n, err := dumpTableJSONL(ctx, db, tbl, fw)
			if err != nil {
				return fmt.Errorf("export table %s: %w", tbl, err)
			}
			manifest[entryName] = n
		}
		// Exchange queues/watermarks are non-secret and required for lossless DR.
		// Clone restore ignores this directory and resets its local node identity.
		for _, tbl := range exchangeTables {
			exists, err := tableExistsChecked(ctx, db, tbl)
			if err != nil {
				return fmt.Errorf("export: inspect exchange table %s: %w", tbl, err)
			}
			if !exists {
				continue
			}
			entryName := "exchange/" + tbl + ".jsonl"
			fw, err := zw.Create(entryName)
			if err != nil {
				return err
			}
			n, err := dumpTableJSONL(ctx, db, tbl, fw)
			if err != nil {
				return fmt.Errorf("export table %s: %w", tbl, err)
			}
			manifest[entryName] = n
			hasExchangeState = true
		}

		// --- 3. SAFE SETTINGS -----------------------------------------------------
		if n, err := exportSafeSettings(ctx, db, zw); err != nil {
			return fmt.Errorf("export settings: %w", err)
		} else if n > 0 {
			manifest["settings/safe.jsonl"] = n
		}

		// --- 4. CONFIG ------------------------------------------------------------
		if err := exportConfig(ctx, db, configSource, configDir, zw); err != nil {
			return fmt.Errorf("export config: %w", err)
		}

		return nil
	}); err != nil {
		return err
	}

	// --- 5. ATTACHMENTS (binary files) ----------------------------------------
	hasAttachments := false
	if attachmentsDir != "" {
		if _, err := os.Stat(attachmentsDir); err == nil {
			fileCount, ferr := exportAttachmentsExpected(attachmentsDir, zw, externalObjects)
			if ferr != nil {
				return fmt.Errorf("export attachments: %w", ferr)
			}
			if fileCount > 0 {
				hasAttachments = true
				manifest["attachments/"] = fileCount
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("export attachments: stat %s: %w", attachmentsDir, err)
		}
	}

	// --- 6. manifest.json ----------------------------------------------------
	// Манифест — не украшение: восстановление сверяет по нему число строк.
	// Раньше ошибка zw.Create игнорировалась, а возвращаемый ею nil сделал бы
	// mf.Write паникой. Перебор 858 сценариев обрыва записи такую комбинацию не
	// воспроизвёл, но полагаться на недостижимость nil-указателя незачем.
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("export: манифест: %w", err)
	}
	mf, err := zw.Create("manifest.json")
	if err != nil {
		return fmt.Errorf("export: манифест: %w", err)
	}
	if _, err := mf.Write(manifestJSON); err != nil {
		return fmt.Errorf("export: манифест: %w", err)
	}

	// --- 7. META.txt ----------------------------------------------------------
	dbType := db.Dialect().Name()
	meta := fmt.Sprintf(
		"onebase_full_export\nversion=2\nformat=universal\nsource_db_type=%s\nsource_base=%s\ndate=%s\nhas_attachments=%v\nhas_exchange_state=%v\nhas_rollup_settings=true\n",
		dbType, baseName, time.Now().UTC().Format(time.RFC3339), hasAttachments, hasExchangeState,
	)
	mfw, err := zw.Create("META.txt")
	if err != nil {
		return fmt.Errorf("export: META.txt: %w", err)
	}
	if _, err := mfw.Write([]byte(meta)); err != nil {
		return fmt.Errorf("export: META.txt: %w", err)
	}

	return nil
}

// listAppTables returns all non-system table names in the database, sorted.
// Интроспекция каталога фильтруется по current_schema(), а не по литералу
// 'public' — правило пакета storage (см. комментарий к ConnectWithSchema,
// #665). Универсальный бэкап его нарушал в семи местах, поэтому база, живущая в
// другой схеме (search_path), выгружалась и восстанавливалась МИМО своих
// таблиц: список таблиц приходил пустым или чужим, а типы колонок брались не
// оттуда, где лежат данные (#877).
func listAppTables(ctx context.Context, db *storage.DB) ([]string, error) {
	var q string
	if db.IsSQLite() {
		q = `SELECT name FROM sqlite_master
			 WHERE type='table'
			   AND name NOT LIKE '\_%' ESCAPE '\'
			   AND name NOT LIKE 'sqlite\_%' ESCAPE '\'
			 ORDER BY name`
	} else {
		q = `SELECT tablename FROM pg_tables WHERE schemaname=current_schema() AND tablename NOT LIKE '\_%' ESCAPE '\' ORDER BY tablename`
	}
	rows, err := db.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan application table name: %w", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate application table names: %w", err)
	}
	return tables, nil
}

// dumpTableJSONL streams all rows of tableName into w as JSONL.
// Line 1: schema header {"_schema":1,"btypes":["col1","col2"]}
// Lines 2+: data rows as JSON objects.
// Returns the number of data rows written.
func dumpTableJSONL(ctx context.Context, db *storage.DB, tableName string, w io.Writer) (int, error) {
	// Flush — финализация записи, а не уборка. Раньше ошибка уходила в
	// `defer bw.Flush()` и терялась здесь; наружу она всё же попадала, потому что
	// zip.Writer запоминает ошибку нижележащего писателя и отдаёт её на Close.
	// Полагаться на это не стоит: ошибка приходила без указания таблицы и на
	// другом этапе. Теперь сбой сброса виден там, где произошёл.
	bw := bufio.NewWriterSize(w, 256*1024)

	// Detect byte columns.
	byCols, err := detectByteCols(ctx, db, tableName)
	if err != nil {
		return 0, err
	}

	// Write schema line.
	schemaObj := map[string]any{"_schema": 1}
	if len(byCols) > 0 {
		list := make([]string, 0, len(byCols))
		for c := range byCols {
			list = append(list, c)
		}
		schemaObj["btypes"] = list
	}
	sl, err := json.Marshal(schemaObj)
	if err != nil {
		return 0, fmt.Errorf("dump %s: заголовок схемы: %w", tableName, err)
	}
	if err := writeJSONLine(bw, sl); err != nil {
		return 0, fmt.Errorf("dump %s: заголовок схемы: %w", tableName, err)
	}

	// Stream rows.
	rows, err := db.Query(ctx, "SELECT * FROM "+quotedIdent(db, tableName))
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	cols := rows.FieldNames()
	n := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return n, err
		}

		obj := make(map[string]any, len(cols))
		for i, col := range cols {
			if strings.HasPrefix(tableName, "инфо_") && col == storage.InfoRegEditRevisionColumn {
				continue // local concurrency state is never portable business data
			}
			obj[col] = marshalValue(vals[i], byCols[col])
		}
		line, err := json.Marshal(obj)
		if err != nil {
			return n, err
		}
		if len(line)+1 > maxUniversalJSONLLineBytes {
			return n, fmt.Errorf("dump %s: row %d exceeds the portable JSONL line limit of %d bytes", tableName, n+1, maxUniversalJSONLLineBytes)
		}
		if err := writeJSONLine(bw, line); err != nil {
			return n, fmt.Errorf("dump %s: строка %d: %w", tableName, n+1, err)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return n, err
	}
	// Сброс буфера — часть записи: без него хвост таблицы не попадёт в архив.
	if err := bw.Flush(); err != nil {
		return n, fmt.Errorf("dump %s: сброс буфера: %w", tableName, err)
	}
	return n, nil
}

// writeJSONLine пишет одну строку JSONL вместе с переводом строки. Ошибки
// bufio.Writer «залипают»: после первой все последующие записи возвращают её же,
// поэтому достаточно проверять результат — но проверять обязательно, иначе
// обрыв записи останется незамеченным до восстановления.
func writeJSONLine(bw *bufio.Writer, line []byte) error {
	if _, err := bw.Write(line); err != nil {
		return err
	}
	return bw.WriteByte('\n')
}

// schemaMetadataDB is the narrow database surface needed by schema metadata
// readers. Keeping it as an interface makes metadata failures testable without
// weakening the storage.DB abstraction used by the rest of the backup code.
type schemaMetadataDB interface {
	IsSQLite() bool
	Query(context.Context, string, ...any) (storage.Rows, error)
}

type tableExistenceDB interface {
	IsSQLite() bool
	QueryRow(context.Context, string, ...any) storage.Row
}

type safeSettingsDB interface {
	schemaMetadataDB
	tableExistenceDB
}

// detectByteCols returns the set of columns in tableName that store binary data.
func detectByteCols(ctx context.Context, db schemaMetadataDB, tableName string) (map[string]bool, error) {
	// Check our hardcoded list first.
	result := make(map[string]bool)
	for key := range byteColumns {
		parts := strings.SplitN(key, ".", 2)
		if len(parts) == 2 && parts[0] == tableName {
			result[parts[1]] = true
		}
	}

	// Supplement with DB schema metadata.
	if db.IsSQLite() {
		rows, err := db.Query(ctx, "PRAGMA table_info("+sqliteQuote(tableName)+")")
		if err != nil {
			return nil, fmt.Errorf("query binary columns for %s: %w", tableName, err)
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt any
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				return nil, fmt.Errorf("scan binary column for %s: %w", tableName, err)
			}
			if strings.ToUpper(ctype) == "BLOB" {
				result[name] = true
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate binary columns for %s: %w", tableName, err)
		}
	} else {
		rows, err := db.Query(ctx,
			`SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1 AND data_type='bytea'`,
			tableName)
		if err != nil {
			return nil, fmt.Errorf("query binary columns for %s: %w", tableName, err)
		}
		defer rows.Close()
		for rows.Next() {
			var col string
			if err := rows.Scan(&col); err != nil {
				return nil, fmt.Errorf("scan binary column for %s: %w", tableName, err)
			}
			result[col] = true
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate binary columns for %s: %w", tableName, err)
		}
	}
	return result, nil
}

// detectJSONCols returns the set of columns in tableName that have JSON/JSONB type.
func detectJSONCols(ctx context.Context, db schemaMetadataDB, tableName string) (map[string]bool, error) {
	result := make(map[string]bool)
	if db.IsSQLite() {
		return result, nil // SQLite doesn't enforce JSON types
	}
	rows, err := db.Query(ctx,
		`SELECT column_name FROM information_schema.columns
		 WHERE table_schema=current_schema() AND table_name=$1 AND data_type IN ('json','jsonb')`,
		tableName)
	if err != nil {
		return nil, fmt.Errorf("query JSON columns for %s: %w", tableName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, fmt.Errorf("scan JSON column for %s: %w", tableName, err)
		}
		result[col] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate JSON columns for %s: %w", tableName, err)
	}
	return result, nil
}

// detectBoolCols returns the set of columns with boolean type (PG bool / SQLite INTEGER affinity used as bool).
func detectBoolCols(ctx context.Context, db schemaMetadataDB, tableName string) (map[string]bool, error) {
	result := make(map[string]bool)
	if db.IsSQLite() {
		return result, nil
	}
	rows, err := db.Query(ctx,
		`SELECT column_name FROM information_schema.columns
		 WHERE table_schema=current_schema() AND table_name=$1 AND data_type='boolean'`,
		tableName)
	if err != nil {
		return nil, fmt.Errorf("query boolean columns for %s: %w", tableName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, fmt.Errorf("scan boolean column for %s: %w", tableName, err)
		}
		result[col] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate boolean columns for %s: %w", tableName, err)
	}
	return result, nil
}

// detectTypedCols — колонки PostgreSQL, в которых пустая строка недопустима:
// всё, кроме текстовых, JSON и bytea. На SQLite — пусто: там пустая строка
// принимается любой колонкой и переносится как есть.
func detectTypedCols(ctx context.Context, db schemaMetadataDB, tableName string) (map[string]bool, error) {
	result := make(map[string]bool)
	if db.IsSQLite() {
		return result, nil
	}
	rows, err := db.Query(ctx,
		`SELECT column_name FROM information_schema.columns
		 WHERE table_schema=current_schema() AND table_name=$1
		   AND data_type NOT IN ('text', 'character varying', 'character', 'json', 'jsonb', 'bytea')`,
		tableName)
	if err != nil {
		return nil, fmt.Errorf("query typed columns for %s: %w", tableName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, fmt.Errorf("scan typed column for %s: %w", tableName, err)
		}
		result[col] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate typed columns for %s: %w", tableName, err)
	}
	return result, nil
}

// pgTextCol — колонка PostgreSQL текстовая: не типизированная, не JSON, не
// bytea и не boolean. Сюда же попадают колонки, которые импорт добавил сам
// (AddColumnIfMissing с TEXT): их нет в наборах, снятых до загрузки. SQLite
// держит в TEXT-колонке и число, и в архив оно уходит числом — например,
// служебная колонка от прежней конфигурации (_is_predefined = 0). PostgreSQL
// такое значение в text не принимает («unable to encode 0 into text format
// for text»), и перенос базы падал. На SQLite значение остаётся как есть.
func pgTextCol(db *storage.DB, col string, typedCols, jsonCols, byteaCols, boolCols map[string]bool) bool {
	if db.IsSQLite() {
		return false
	}
	return !typedCols[col] && !jsonCols[col] && !byteaCols[col] && !boolCols[col]
}

// detectByteaCols returns the set of columns with bytea type in PostgreSQL.
// Used during import to decide whether to base64-decode btype values:
// only true bytea columns get decoded; text/jsonb columns keep the original string.
func detectByteaCols(ctx context.Context, db schemaMetadataDB, tableName string) (map[string]bool, error) {
	result := make(map[string]bool)
	if db.IsSQLite() {
		rows, err := db.Query(ctx, "PRAGMA table_info("+sqliteQuote(tableName)+")")
		if err != nil {
			return nil, fmt.Errorf("query bytea columns for %s: %w", tableName, err)
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt any
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				return nil, fmt.Errorf("scan bytea column for %s: %w", tableName, err)
			}
			if strings.ToUpper(ctype) == "BLOB" {
				result[name] = true
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate bytea columns for %s: %w", tableName, err)
		}
		return result, nil
	}
	rows, err := db.Query(ctx,
		`SELECT column_name FROM information_schema.columns
		 WHERE table_schema=current_schema() AND table_name=$1 AND data_type='bytea'`,
		tableName)
	if err != nil {
		return nil, fmt.Errorf("query bytea columns for %s: %w", tableName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, fmt.Errorf("scan bytea column for %s: %w", tableName, err)
		}
		result[col] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bytea columns for %s: %w", tableName, err)
	}
	return result, nil
}

// jsonColValue converts a json.RawMessage column value to a Go value suitable
// for a JSON/JSONB parameter in INSERT statements. The JSONL on disk may carry
// the value in one of two shapes:
//
//  1. Old (pre-fix) format — a JSON-escaped string. marshalValue used to
//     turn the []byte returned by a JSONB scan into a Go string, and
//     json.Marshal then wrapped it in quotes. The raw bytes look like
//     {\"x\":1} and have to be JSON-unmarshalled to recover the original
//     JSON text. Importing such a value via string(rawVal) would let
//     PostgreSQL store it as a JSON string-scalar, breaking consumers
//     (e.g. unmarshalPermissions in auth/roles.go) that expect an object.
//
//  2. New format — a nested JSON object/array/number/bool. The raw bytes
//     are already valid JSON and can be passed straight through as text.
//
// In both cases we end up with a Go value that pgx will send to PostgreSQL
// as text, where the ::jsonb cast parses it into a real jsonb value.
func jsonColValue(rawVal json.RawMessage) any {
	// Case 1: JSON-escaped string — unwrap to recover the original JSON text.
	var s string
	if err := json.Unmarshal(rawVal, &s); err == nil {
		return s
	}
	// Case 2: raw bytes are already a valid JSON value — pass through as text.
	return string(rawVal)
}

// marshalValue converts a scanned DB value to a JSON-safe Go value.
// For bytes columns, returns base64 string. For Numeric, returns exact decimal string.
func marshalValue(v any, isBytesCol bool) any {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case []byte:
		if isBytesCol {
			return base64.StdEncoding.EncodeToString(t)
		}
		// Non-bytes []byte (JSONB from PostgreSQL, JSON BLOB in SQLite).
		// Return as json.RawMessage so json.Marshal embeds the JSON
		// directly instead of encoding it as a JSON string — that
		// string-in-string wrapping is what used to break round-trip
		// imports of jsonb columns like _roles.permissions.
		return json.RawMessage(t)
	case [16]byte:
		// UUID from pgx
		s := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
			t[0:4], t[4:6], t[6:8], t[8:10], t[10:16])
		return s
	case pgtype.Numeric:
		if !t.Valid || t.NaN {
			return nil
		}
		return numericToString(t)
	case time.Time:
		return t.UTC().Format(time.RFC3339Nano)
	case bool:
		return t
	}
	return v
}

// numericToString converts a pgtype.Numeric to an exact decimal string.
func numericToString(n pgtype.Numeric) string {
	if n.Int == nil {
		return "0"
	}
	negative := n.Int.Sign() < 0
	abs := new(big.Int).Abs(n.Int)
	s := abs.String()

	var result string
	if n.Exp >= 0 {
		// Value = s * 10^Exp — append zeros.
		result = s + strings.Repeat("0", int(n.Exp))
	} else {
		exp := int(-n.Exp)
		for len(s) <= exp {
			s = "0" + s
		}
		intPart := s[:len(s)-exp]
		fracPart := s[len(s)-exp:]
		result = intPart + "." + strings.TrimRight(fracPart, "0")
		result = strings.TrimSuffix(result, ".")
	}
	if negative {
		result = "-" + result
	}
	return result
}

// stripMonoClock normalises timestamp strings produced by Go's time.Time.String().
// SQLite backups may contain values like
//
//	"2026-05-20 21:47:08.5675381 +0300 MSK m=+103.079963701"
//
// PostgreSQL rejects both the monotonic clock suffix ("m=+...") and the
// timezone abbreviation ("MSK"). We strip the monotonic part, then try to
// parse the Go layout and reformat as RFC 3339 which PG accepts natively.
// Non-timestamp strings are returned unchanged.
func stripMonoClock(s string) string {
	// Fast check: timestamp-like strings start with "YYYY-".
	if len(s) < 6 || s[4] != '-' {
		return s
	}

	// Step 1: strip monotonic clock suffix ("m=+N...") if present.
	cleaned := s
	if i := strings.LastIndex(s, " m="); i != -1 {
		cleaned = s[:i]
	}

	// Step 2: try Go time format with timezone abbreviation.
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05 -0700 MST",
	} {
		if t, err := time.Parse(layout, cleaned); err == nil {
			return t.Format(time.RFC3339Nano)
		}
	}

	// Not a timestamp we recognise — return with monotonic already stripped.
	return cleaned
}

// skipConfigPath reports whether a slash-separated relative path inside the
// configuration directory must be excluded from backup and restore. Version
// control metadata and the backups/ directory are not part of the
// configuration; in particular, read-only .git object files break a file-mode
// restore on Windows with "Access is denied" when restore tries to overwrite
// them. The check matches whole path segments so files like ".gitignore" are
// preserved while the ".git" directory tree is pruned.
func skipConfigPath(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		switch seg {
		case ".git", ".svn", ".hg":
			return true
		}
	}
	return rel == "backups" || strings.HasPrefix(rel, "backups/")
}

// exportConfig writes config files into the config/ directory inside zw.
func exportConfig(ctx context.Context, db *storage.DB, configSource, configDir string, zw *zip.Writer) error {
	if configSource == "database" {
		rows, err := db.Query(ctx, `SELECT path, content FROM _onebase_config ORDER BY path`)
		if err != nil {
			return err
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			var path string
			var content []byte
			if err := rows.Scan(&path, &content); err != nil {
				return fmt.Errorf("scan config row: %w", err)
			}
			if err := configdb.ValidatePath(path); err != nil {
				return fmt.Errorf("unsafe config path %q: %w", path, err)
			}
			entryPath := "config/" + path
			if _, err := portableArchivePath(entryPath, false); err != nil {
				return fmt.Errorf("non-portable config path %q: %w", path, err)
			}
			fw, err := zw.Create(entryPath)
			if err != nil {
				return err
			}
			// Ошибку записи конфигурации сообщаем с именем файла: без этого она
			// всплывала бы позже и безадресно — на Close всего архива.
			if _, err := fw.Write(content); err != nil {
				return fmt.Errorf("export config %s: %w", entryPath, err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if count == 0 {
			return errNoConfigEntries
		}
		return nil
	}

	// File source: walk configDir.
	count := 0
	err := filepath.WalkDir(configDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk config %s: %w", path, err)
		}
		rel, err := filepath.Rel(configDir, path)
		if err != nil {
			return fmt.Errorf("resolve config path %s: %w", path, err)
		}
		rel = strings.ReplaceAll(rel, `\`, "/")
		if skipConfigPath(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("inspect config %s: %w", rel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported config file type: %s", rel)
		}
		entryPath := "config/" + rel
		if _, err := portableArchivePath(entryPath, false); err != nil {
			return fmt.Errorf("non-portable config path %q: %w", rel, err)
		}
		content, err := os.ReadFile(path) //nolint:gosec // G122: обход идёт по каталогу проекта или по временному каталогу, который мы сами распаковали; переход на os.Root — отдельная задача, он меняет поведение
		if err != nil {
			return fmt.Errorf("read config %s: %w", rel, err)
		}
		fw, err := zw.Create(entryPath)
		if err != nil {
			return err
		}
		if _, err := fw.Write(content); err != nil {
			return fmt.Errorf("export config %s: %w", rel, err)
		}
		count++
		return nil
	})
	if err != nil {
		return err
	}
	if count == 0 {
		return errNoConfigEntries
	}
	return nil
}

func exportSafeSettings(ctx context.Context, db safeSettingsDB, zw *zip.Writer) (int, error) {
	exists, err := tableExistsChecked(ctx, db, "_settings")
	if err != nil {
		return 0, fmt.Errorf("inspect _settings table: %w", err)
	}
	if !exists {
		return 0, nil
	}
	rows, err := db.Query(ctx, `SELECT key, value FROM _settings ORDER BY key`)
	if err != nil {
		return 0, fmt.Errorf("query safe settings: %w", err)
	}
	defer rows.Close()

	var selected []map[string]string
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return 0, fmt.Errorf("scan safe setting: %w", err)
		}
		if safeSettingKeys[key] || strings.HasPrefix(strings.ToLower(key), "exchange.this_node.") || isScheduledEnabledKey(key) || storage.IsNavigationSettingsKey(key) {
			selected = append(selected, map[string]string{"key": key, "value": value})
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate safe settings: %w", err)
	}
	if len(selected) == 0 {
		return 0, nil
	}

	fw, err := zw.Create("settings/safe.jsonl")
	if err != nil {
		return 0, err
	}
	if _, err := fw.Write([]byte(`{"_schema":1}` + "\n")); err != nil {
		return 0, err
	}
	for _, row := range selected {
		line, err := json.Marshal(row)
		if err != nil {
			return 0, err
		}
		if _, err := fw.Write(append(line, '\n')); err != nil {
			return 0, err
		}
	}
	return len(selected), nil
}

// exportAttachments copies attachment binary files into attachments/ in the ZIP.
func exportAttachments(attachmentsDir string, zw *zip.Writer) (int, error) {
	return exportAttachmentsExpected(attachmentsDir, zw, nil)
}

func exportAttachmentsExpected(attachmentsDir string, zw *zip.Writer, expected externalObjectSet) (int, error) {
	count := 0
	err := filepath.WalkDir(attachmentsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(attachmentsDir, path)
		if err != nil {
			return fmt.Errorf("resolve attachment path %s: %w", path, err)
		}
		rel = strings.ReplaceAll(rel, `\`, "/")
		if d.IsDir() && strings.EqualFold(rel, "_attach_tmp") {
			return fs.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("inspect attachment %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported attachment file type: %s", path)
		}
		entryPath := "attachments/" + rel
		if _, err := portableArchivePath(entryPath, false); err != nil {
			return fmt.Errorf("non-portable attachment path %q: %w", rel, err)
		}
		fw, err := zw.Create(entryPath)
		if err != nil {
			return err
		}
		f, err := os.Open(path) //nolint:gosec // G122: обход идёт по каталогу проекта или по временному каталогу, который мы сами распаковали; переход на os.Root — отдельная задача, он меняет поведение
		if err != nil {
			return err
		}
		written, copyErr := io.Copy(fw, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if expected != nil {
			wanted, ok := expected[strings.ToLower(rel)]
			if !ok || wanted.rel != rel {
				return fmt.Errorf("attachment file %q changed after external-object preflight", rel)
			}
			if written != wanted.size {
				return fmt.Errorf("attachment file %q changed size during export: wrote %d, expected %d", rel, written, wanted.size)
			}
		}
		count++
		return nil
	})
	return count, err
}

// quotedIdent returns a safely quoted table name for SELECT * FROM.
func quotedIdent(db *storage.DB, name string) string {
	if db.IsSQLite() {
		return sqliteQuote(name)
	}
	safe := strings.ReplaceAll(name, `"`, `""`)
	return `"` + safe + `"`
}

// sqliteQuote returns a double-quoted SQLite identifier.
func sqliteQuote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// ----------------------------------------------------------------------------
// Import
// ----------------------------------------------------------------------------

// ExchangeRestoreMode controls whether a universal archive restores the local
// replication identity/state or creates an isolated clone.
type ExchangeRestoreMode string

const (
	ExchangeRestoreClone            ExchangeRestoreMode = "clone"
	ExchangeRestoreDisasterRecovery ExchangeRestoreMode = "disaster_recovery"
)

type ImportOptions struct {
	ExchangeMode ExchangeRestoreMode
}

// ImportUniversal restores an isolated clone. It is the safe compatibility
// default for programmatic callers: exchange node identity, tokens and queues
// are cleared. Use ImportUniversalWithOptions for same-node disaster recovery.
func ImportUniversal(
	ctx context.Context,
	db *storage.DB,
	configDest, cfgFileDir string,
	attachmentsDir string,
	r io.ReaderAt,
	size int64,
) (*ImportReport, error) {
	return ImportUniversalWithOptions(ctx, db, configDest, cfgFileDir, attachmentsDir, r, size, ImportOptions{ExchangeMode: ExchangeRestoreClone})
}

// ImportUniversalWithOptions restores a universal v2 .obz archive into db.
// configDest: "database" → store config in _onebase_config table;
//
//	"file"     → write config YAML files to cfgFileDir on disk.
func ImportUniversalWithOptions(
	ctx context.Context,
	db *storage.DB,
	configDest, cfgFileDir string,
	attachmentsDir string,
	r io.ReaderAt,
	size int64,
	opts ImportOptions,
) (*ImportReport, error) {
	restoreOperationMu.Lock()
	defer restoreOperationMu.Unlock()
	if err := rejectSQLiteInsideConfigTree(db, configDest, cfgFileDir); err != nil {
		return nil, err
	}
	if err := rejectSQLiteInsideRestoreTree(db, attachmentsDir, "attachment"); err != nil {
		return nil, err
	}
	opCtx, cancelOperation := detachedRestoreContext(ctx)
	defer cancelOperation()
	durableSession, err := db.BeginDurableSession(opCtx)
	if err != nil {
		return nil, fmt.Errorf("import: begin durable database session: %w", err)
	}
	opCtx = durableSession.Context()
	defer func() {
		if err := durableSession.Close(); err != nil {
			backupLog().Warn("import: failed to restore database durability mode", "err", err)
		}
	}()
	var recoveryDestinations []string
	switch configDest {
	case "file":
		recoveryDestinations = append(recoveryDestinations, cfgFileDir)
	case "database":
	default:
		return nil, fmt.Errorf("import: unknown configuration destination %q", configDest)
	}
	if attachmentsDir != "" {
		recoveryDestinations = append(recoveryDestinations, attachmentsDir)
	}
	if err := recoverPendingRestoreLocked(opCtx, db, recoveryDestinations...); err != nil {
		return nil, fmt.Errorf("import: recover previous restore: %w", err)
	}
	if opts.ExchangeMode == "" {
		opts.ExchangeMode = ExchangeRestoreClone
	}
	if opts.ExchangeMode != ExchangeRestoreClone && opts.ExchangeMode != ExchangeRestoreDisasterRecovery {
		return nil, fmt.Errorf("import: неизвестный режим восстановления обмена %q", opts.ExchangeMode)
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("import: open zip: %w", err)
	}
	if err := validateUniversalArchive(zr); err != nil {
		return nil, err
	}

	// --- 1. Read and validate META.txt ----------------------------------------
	meta, err := readMeta(zr)
	if err != nil {
		return nil, err
	}
	if meta["format"] != "universal" {
		return nil, ErrLegacyFormat
	}
	archiveHasExchangeState := strings.EqualFold(meta["has_exchange_state"], "true")

	// --- 2. Extract all entries to a temp directory ---------------------------
	tmpDir, err := os.MkdirTemp("", "onebase-univ-import-*")
	if err != nil {
		return nil, err
	}
	defer removeTemp(tmpDir)

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		outPath := filepath.Join(tmpDir, filepath.FromSlash(f.Name))
		// Zip-slip guard: ensure the resolved path stays within tmpDir.
		if rel, err := filepath.Rel(tmpDir, outPath); err != nil ||
			rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("недопустимый путь в архиве: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(outPath), fsmode.Dir); err != nil {
			return nil, err
		}
		if err := extractFile(f, outPath); err != nil {
			return nil, err
		}
	}
	if err := validateUniversalManifest(tmpDir); err != nil {
		return nil, err
	}
	if _, err := validateUniversalArchiveExternalObjects(tmpDir, attachmentsDir); err != nil {
		return nil, err
	}

	// --- 3. Prepare filesystem snapshots without touching live paths ----------
	configDir := filepath.Join(tmpDir, "config")
	if err := validateExtractedConfig(configDir); err != nil {
		return nil, fmt.Errorf("import config: %w", err)
	}
	manifest, err := readUniversalManifest(filepath.Join(tmpDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("import: manifest: %w", err)
	}

	var swaps []*directorySwap
	if configDest == "file" {
		configSwap, err := prepareDirectorySwap(ctx, configDir, cfgFileDir, fsmode.File,
			[]string{".git", ".svn", ".hg", "backups"})
		if err != nil {
			return nil, fmt.Errorf("import: prepare config snapshot: %w", err)
		}
		swaps = append(swaps, configSwap)
	}

	if attachmentsDir != "" {
		if configDest == "file" && directoriesOverlap(cfgFileDir, attachmentsDir) {
			_ = rollbackDirectorySwaps(swaps)
			return nil, fmt.Errorf("import: config and attachment destinations overlap")
		}
		attachSrc := filepath.Join(tmpDir, "attachments")
		if _, statErr := os.Stat(attachSrc); os.IsNotExist(statErr) {
			attachSrc = "" // an empty snapshot must remove old attachment files
		} else if statErr != nil {
			_ = rollbackDirectorySwaps(swaps)
			return nil, fmt.Errorf("import: inspect attachments: %w", statErr)
		}
		attachmentSwap, err := prepareDirectorySwap(ctx, attachSrc, attachmentsDir, fsmode.SecretFile, nil)
		if err != nil {
			_ = rollbackDirectorySwaps(swaps)
			return nil, fmt.Errorf("import: prepare attachment snapshot: %w", err)
		}
		swaps = append(swaps, attachmentSwap)
	}
	unownedSwaps := true
	defer func() {
		if unownedSwaps {
			_ = rollbackDirectorySwaps(swaps)
		}
	}()

	var intent *restoreIntent
	if len(swaps) != 0 {
		intent, err = newRestoreIntent(db, swaps)
		if err != nil {
			return nil, err
		}
		if err := intent.Begin(opCtx); err != nil {
			return nil, err
		}
		// From here the durable intent owns the staged trees. A panic or
		// process exit must leave them intact for the next recovery pass.
		unownedSwaps = false
	}
	intentCleanupNeeded := intent != nil
	defer func() {
		if intentCleanupNeeded {
			_ = intent.Rollback(opCtx, swaps)
		}
	}()
	rollbackFiles := func() error {
		if intent != nil {
			err := intent.Rollback(opCtx, swaps)
			if err == nil {
				intentCleanupNeeded = false
			}
			return err
		}
		return rollbackDirectorySwaps(swaps)
	}

	// --- 4. One database transaction for config, schema, data and safeguards --
	report := &ImportReport{Tables: make(map[string]int)}
	fkTransactional := !db.IsSQLite()
	var fkCleanup func() error
	fkDisabled := false
	cleanupFK := func() error {
		if !fkDisabled {
			return nil
		}
		fkDisabled = false
		return fkCleanup()
	}
	if !fkTransactional {
		fkCleanup, err = db.DisableFKForImport(opCtx)
		if err != nil {
			return report, errors.Join(fmt.Errorf("import: disable FK: %w", err), rollbackFiles())
		}
		fkDisabled = true
		defer func() {
			if fkDisabled {
				_ = fkCleanup()
			}
		}()
	}

	// The committed restore marker and imported rows must reach stable storage
	// before durable filesystem snapshots can be finalized. The SQLite durable
	// session has been pinned since before recovery and intent.Begin.
	tx, txCtx, err := db.BeginTx(opCtx)
	if err != nil {
		return report, errors.Join(err, cleanupFK(), rollbackFiles())
	}
	txOpen := true
	defer func() {
		if txOpen {
			_ = tx.Rollback(txCtx)
		}
	}()
	rollbackDB := func(cause error) error {
		txOpen = false
		rollbackErr := tx.Rollback(txCtx)
		if fkTransactional {
			// PostgreSQL FK DDL belongs to this transaction; Rollback restored
			// the original constraints even when cleanupFK was never reached.
			fkDisabled = false
		}
		return errors.Join(cause, rollbackErr, cleanupFK())
	}

	schemaConfigDir := cfgFileDir
	if configDest == "file" {
		// Migrate and rebuild against the validated snapshot, before it becomes
		// visible at the live project path.
		schemaConfigDir = configDir
	}
	importErr := func() error {
		if configDest == "database" {
			if err := importConfig(txCtx, db, configDest, cfgFileDir, configDir); err != nil {
				return fmt.Errorf("import config: %w", err)
			}
		}
		if err := restorePreMigrationSystemTables(txCtx, db, filepath.Join(tmpDir, "system"), report); err != nil {
			return fmt.Errorf("import: pre-migration system state: %w", err)
		}
		if err := migrateSchema(txCtx, db, configDest, schemaConfigDir); err != nil {
			return fmt.Errorf("import: schema migration: %w", err)
		}
		if fkTransactional {
			// Migration can create ordinary and cyclic-reference constraints,
			// even on an existing schema. Suspend the final FK set before
			// clearing/loading rows, then restore and validate it before commit.
			fkCleanup, err = db.DisableFKForImport(txCtx)
			if err != nil {
				return fmt.Errorf("import: disable FK: %w", err)
			}
			fkDisabled = true
		}
		idents, err := loadLegacyImportIdents(txCtx, db, configDest, schemaConfigDir)
		if err != nil {
			return fmt.Errorf("import: identifier inventory: %w", err)
		}
		if err := clearRestoreTables(txCtx, db, opts.ExchangeMode, archiveHasExchangeState); err != nil {
			return err
		}

		for _, item := range []struct {
			dir, label string
			skip       map[string]bool
		}{
			{filepath.Join(tmpDir, "data"), "data", nil},
			{filepath.Join(tmpDir, "system"), "system", preMigrationSystemTables},
		} {
			if _, err := os.Stat(item.dir); err == nil {
				if err := importDirWithIdents(txCtx, db, item.dir, report, item.skip, idents); err != nil {
					return fmt.Errorf("import %s: %w", item.label, err)
				}
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		if opts.ExchangeMode == ExchangeRestoreDisasterRecovery && archiveHasExchangeState {
			exchangeDir := filepath.Join(tmpDir, "exchange")
			if _, err := os.Stat(exchangeDir); err == nil {
				if err := importDirWithIdents(txCtx, db, exchangeDir, report, nil, idents); err != nil {
					return fmt.Errorf("import exchange state: %w", err)
				}
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		if err := verifyImportedTableCounts(manifest, report, opts.ExchangeMode, archiveHasExchangeState); err != nil {
			return err
		}

		if err := clearPortableSettings(txCtx, db); err != nil {
			return fmt.Errorf("import settings: clear old portable values: %w", err)
		}
		settingsFile := filepath.Join(tmpDir, "settings", "safe.jsonl")
		if _, err := os.Stat(settingsFile); err == nil {
			n, err := importSafeSettings(txCtx, db, settingsFile,
				opts.ExchangeMode == ExchangeRestoreDisasterRecovery && archiveHasExchangeState)
			if err != nil {
				return fmt.Errorf("import settings: %w", err)
			}
			if n > 0 {
				report.Tables["_settings"] = n
			}
		} else if !os.IsNotExist(err) {
			return err
		}

		// Old .obz files preserve the rollup journal but omit the posting lock.
		// Newly exported files also distinguish a deliberately cleared date.
		if meta["has_rollup_settings"] != "true" && report.Tables["_rollup"] > 0 {
			var latest string
			if err := db.QueryRow(txCtx, "SELECT MAX(cutoff) FROM _rollup").Scan(&latest); err != nil {
				return fmt.Errorf("import rollup journal: %w", err)
			}
			cutoff, err := time.Parse("2006-01-02", latest)
			if err != nil {
				return fmt.Errorf("import rollup cutoff: %w", err)
			}
			if err := db.SavePostingLockDate(txCtx, cutoff); err != nil {
				return fmt.Errorf("import rollup posting lock: %w", err)
			}
		}

		effectiveExchangeMode := opts.ExchangeMode
		if effectiveExchangeMode == ExchangeRestoreDisasterRecovery && !archiveHasExchangeState {
			effectiveExchangeMode = ExchangeRestoreClone
		}
		if err := resetExchangeSecretsAndCloneState(txCtx, db, effectiveExchangeMode); err != nil {
			return fmt.Errorf("import: сброс состояния обмена: %w", err)
		}
		if err := db.SaveNetworkEnabled(txCtx, false); err != nil {
			return fmt.Errorf("import: сброс предохранителя сети: %w", err)
		}
		if err := db.SaveExecEnabled(txCtx, false); err != nil {
			return fmt.Errorf("import: сброс переключателя команд ОС: %w", err)
		}

		reset, err := disableUnreadableTOTP(txCtx, db)
		if err != nil {
			return fmt.Errorf("import: гашение нечитаемого второго фактора: %w", err)
		}
		report.TOTPReset = reset
		// SQLite does not retroactively validate rows when enforcement resumes.
		// Check user references after all archive tables have been loaded.
		if db.IsSQLite() {
			var broken bool
			if err := db.QueryRow(txCtx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check WHERE parent = '_users' COLLATE NOCASE)").Scan(&broken); err != nil {
				return fmt.Errorf("import: check user references: %w", err)
			}
			if broken {
				return errors.New("import: SQLite foreign_key_check: нарушена ссылка на _users")
			}
		}
		if err := rebuildSearchIndex(txCtx, db, configDest, schemaConfigDir); err != nil {
			return fmt.Errorf("import: пересборка полнотекстового индекса: %w", err)
		}
		return nil
	}()
	if importErr != nil {
		return report, errors.Join(rollbackDB(importErr), rollbackFiles())
	}
	if fkTransactional {
		if err := cleanupFK(); err != nil {
			return report, errors.Join(rollbackDB(fmt.Errorf("import: restore and validate FK constraints: %w", err)),
				rollbackFiles())
		}
	}
	if _, err := db.RaiseSchemaRevision(txCtx); err != nil {
		return report, errors.Join(rollbackDB(fmt.Errorf("import: publish schema revision: %w", err)), rollbackFiles())
	}
	if intent != nil {
		if err := intent.MarkCommitted(txCtx); err != nil {
			return report, errors.Join(rollbackDB(err), rollbackFiles())
		}
	}

	for _, swap := range swaps {
		if err := swap.Publish(); err != nil {
			return report, errors.Join(fmt.Errorf("import: publish filesystem snapshot: %w", err),
				rollbackDB(nil), rollbackFiles())
		}
	}
	if err := tx.Commit(txCtx); err != nil {
		txOpen = false
		commitErr := fmt.Errorf("import: commit database snapshot: %w", err)
		if intent != nil {
			// The outcome is unknown; never let an ordinary deferred rollback
			// choose a file direction after this boundary.
			intentCleanupNeeded = false
			commitErr = intent.ResolveCommitError(opCtx, swaps, commitErr)
		}
		return report, errors.Join(commitErr, cleanupFK())
	}
	txOpen = false
	fkErr := cleanupFK()
	var finalizeErr error
	if intent != nil {
		// The database committed. If finalization fails, leave the committed
		// marker and trees for startup recovery; rolling them back is unsafe.
		intentCleanupNeeded = false
		finalizeErr = intent.Finalize(opCtx, swaps)
	} else {
		finalizeErr = commitDirectorySwaps(swaps)
	}
	if err := errors.Join(fkErr, finalizeErr); err != nil {
		return report, fmt.Errorf("import: finalize restored snapshot: %w", err)
	}
	if n, ok := manifest["attachments/"]; ok {
		report.Files = n
	}
	return report, nil
}

// validateExtractedConfig rejects an empty or non-regular configuration tree
// before any database or live-filesystem mutation. Reserved project metadata
// is preserved from the target and therefore must never also come from the
// archive.
func validateExtractedConfig(configDir string) error {
	rootInfo, err := os.Lstat(configDir)
	if err != nil {
		return err
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("configuration root is not a real directory")
	}

	files := 0
	err = filepath.WalkDir(configDir, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(configDir, filePath)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if skipConfigPath(rel) {
			return fmt.Errorf("archive contains reserved configuration path %q", rel)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link is not allowed: %s", rel)
		}
		if entry.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported configuration file type: %s", rel)
		}
		files++
		return nil
	})
	if err != nil {
		return err
	}
	if files == 0 {
		return errNoConfigEntries
	}
	return nil
}

func canonicalDirectoryPath(raw string) string {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return filepath.Clean(raw)
	}
	abs = filepath.Clean(abs)
	current := abs
	var missing []string
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

func directoriesOverlap(a, b string) bool {
	a = canonicalDirectoryPath(a)
	b = canonicalDirectoryPath(b)
	contains := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
	}
	return contains(a, b) || contains(b, a)
}

func rejectSQLiteInsideConfigTree(db *storage.DB, configMode, configDir string) error {
	if configMode != "file" {
		return nil
	}
	return rejectSQLiteInsideRestoreTree(db, configDir, "file configuration")
}

func rejectSQLiteInsideRestoreTree(db *storage.DB, treeDir, treeLabel string) error {
	if db == nil || treeDir == "" || db.SQLitePath() == "" {
		return nil
	}
	root := canonicalDirectoryPath(treeDir)
	databaseFile := canonicalDirectoryPath(db.SQLitePath())
	rel, err := filepath.Rel(root, databaseFile)
	if err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
		return fmt.Errorf("universal backup: SQLite database %s is inside the %s tree %s", databaseFile, treeLabel, root)
	}
	return nil
}

// restorePreMigrationSystemTables replaces state that participates in schema
// planning before migrateSchema sees the target database. The replacement is
// intentionally performed even for an old archive without the table: stale
// target metadata must never steer restoration of an unrelated snapshot.
func restorePreMigrationSystemTables(ctx context.Context, db *storage.DB, systemDir string, report *ImportReport) error {
	if err := db.EnsureSchemaMapSchema(ctx); err != nil {
		return fmt.Errorf("ensure _schema_fields: %w", err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM _schema_fields`); err != nil {
		return fmt.Errorf("clear _schema_fields: %w", err)
	}

	filePath := filepath.Join(systemDir, "_schema_fields.jsonl")
	if _, err := os.Stat(filePath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("inspect _schema_fields archive: %w", err)
	}
	n, err := importTableJSONL(ctx, db, "_schema_fields", filePath)
	if err != nil {
		return fmt.Errorf("restore _schema_fields: %w", err)
	}
	report.Tables["_schema_fields"] = n
	return nil
}

// clearRestoreTables gives full restore replacement semantics: rows that are
// absent from the archive must not survive from the previous target. Runtime
// credentials are deliberately invalidated rather than exported.
func clearRestoreTables(ctx context.Context, db *storage.DB, mode ExchangeRestoreMode, archiveHasExchange bool) error {
	appTables, err := listAppTables(ctx, db)
	if err != nil {
		return fmt.Errorf("import: list application tables: %w", err)
	}
	for _, tableName := range appTables {
		if _, err := db.Exec(ctx, "DELETE FROM "+quotedIdent(db, tableName)); err != nil {
			return fmt.Errorf("import: clear application table %s: %w", tableName, err)
		}
	}

	// These tables contain target-local credentials or potentially secret-bearing
	// delivery diagnostics and are never portable across a full restore.
	// Configuration history is portable and is restored through systemTables;
	// live sessions, bearer/binding tokens, and webhook logs are not.
	for _, tableName := range []string{"_sessions", "_api_tokens", "_auth_bind_tickets", "_webhook_log"} {
		exists, err := tableExistsChecked(ctx, db, tableName)
		if err != nil {
			return fmt.Errorf("import: inspect runtime table %s: %w", tableName, err)
		}
		if exists {
			if _, err := db.Exec(ctx, "DELETE FROM "+quotedIdent(db, tableName)); err != nil {
				return fmt.Errorf("import: clear runtime table %s: %w", tableName, err)
			}
		}
	}

	for _, tableName := range systemTables {
		if preMigrationSystemTables[tableName] {
			continue
		}
		exists, err := tableExistsChecked(ctx, db, tableName)
		if err != nil {
			return fmt.Errorf("import: inspect system table %s: %w", tableName, err)
		}
		if exists {
			if _, err := db.Exec(ctx, "DELETE FROM "+quotedIdent(db, tableName)); err != nil {
				return fmt.Errorf("import: clear system table %s: %w", tableName, err)
			}
		}
	}

	if mode == ExchangeRestoreDisasterRecovery && archiveHasExchange {
		for _, tableName := range exchangeTables {
			exists, err := tableExistsChecked(ctx, db, tableName)
			if err != nil {
				return fmt.Errorf("import: inspect exchange table %s: %w", tableName, err)
			}
			if exists {
				if _, err := db.Exec(ctx, "DELETE FROM "+quotedIdent(db, tableName)); err != nil {
					return fmt.Errorf("import: clear exchange table %s: %w", tableName, err)
				}
			}
		}
	}
	return nil
}

func verifyImportedTableCounts(manifest map[string]int, report *ImportReport, mode ExchangeRestoreMode, archiveHasExchange bool) error {
	keys := make([]string, 0, len(manifest))
	for key := range manifest {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		shouldVerify := strings.HasPrefix(key, "data/") || strings.HasPrefix(key, "system/")
		if strings.HasPrefix(key, "exchange/") {
			shouldVerify = mode == ExchangeRestoreDisasterRecovery && archiveHasExchange
		}
		if !shouldVerify {
			continue
		}
		tableName := strings.TrimSuffix(path.Base(key), ".jsonl")
		// Таблица данных, которой нет в схеме конфигурации, сверке не подлежит:
		// её строки некуда записать. Служебная (system/) — обязана быть.
		if _, skipped := report.SkippedTables[tableName]; skipped && strings.HasPrefix(key, "data/") {
			report.SkippedTables[tableName] = manifest[key]
			continue
		}
		actual, ok := report.Tables[tableName]
		if !ok {
			return fmt.Errorf("import: manifest table %s was not imported", tableName)
		}
		if expected := manifest[key]; actual != expected {
			return fmt.Errorf("import: table %s: imported %d rows, manifest requires %d", tableName, actual, expected)
		}
	}
	return nil
}

func clearPortableSettings(ctx context.Context, db *storage.DB) error {
	exists, err := tableExistsChecked(ctx, db, "_settings")
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	d := db.Dialect()
	for key := range safeSettingKeys {
		if _, err := db.Exec(ctx, "DELETE FROM _settings WHERE key = "+d.Placeholder(1), key); err != nil {
			return err
		}
	}
	if _, err = db.Exec(ctx, "DELETE FROM _settings WHERE LOWER(key) LIKE "+d.Placeholder(1), "exchange.this_node.%"); err != nil {
		return err
	}
	// Use the same complete key validator as export/import. A reserved prefix
	// alone does not make a malformed key portable; keep such local values.
	rows, err := db.Query(ctx, "SELECT key FROM _settings")
	if err != nil {
		return err
	}
	defer rows.Close()
	var navigationKeys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		if storage.IsNavigationSettingsKey(key) {
			navigationKeys = append(navigationKeys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Finish reading before issuing writes on the same restore transaction.
	rows.Close()
	for _, key := range navigationKeys {
		if _, err := db.Exec(ctx, "DELETE FROM _settings WHERE key = "+d.Placeholder(1), key); err != nil {
			return err
		}
	}
	_, err = db.Exec(ctx, "DELETE FROM _settings WHERE LOWER(key) LIKE "+d.Placeholder(1), scheduledEnabledPrefix+"%")
	return err
}

const (
	maxUniversalArchiveEntries = 100_000
	// MaxUniversalArchiveExpanded is shared with launcher pre-validation so a
	// universal archive accepted here cannot be rejected earlier by the UI.
	MaxUniversalArchiveExpanded = uint64(64 << 30)
	maxUniversalArchiveExpanded = MaxUniversalArchiveExpanded
	maxUniversalMetaBytes       = int64(1 << 20)
	maxUniversalManifestBytes   = int64(16 << 20)
	// A DB-backed blob is base64-encoded inside one JSONL row. The default
	// upload limit is 50 MiB, so the old 4 MiB scanner limit let export create
	// archives which its own importer could never read. Keep the bound finite
	// while leaving room for base64 and row metadata.
	maxUniversalJSONLLineBytes = 128 << 20
)

func validateUniversalArchive(zr *zip.Reader) error {
	if len(zr.File) > maxUniversalArchiveEntries {
		return fmt.Errorf("import: слишком много записей в архиве: %d", len(zr.File))
	}
	seen := make(map[string]struct{}, len(zr.File))
	var expanded uint64
	for _, f := range zr.File {
		name, pathErr := portableArchivePath(f.Name, f.FileInfo().IsDir())
		if pathErr != nil {
			return fmt.Errorf("недопустимый путь в архиве: %s", f.Name)
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("повторяющаяся запись в архиве: %s", f.Name)
		}
		seen[key] = struct{}{}
		mode := f.Mode()
		if mode&os.ModeType != 0 && !mode.IsDir() {
			return fmt.Errorf("недопустимый тип записи архива: %s", f.Name)
		}
		if f.UncompressedSize64 > maxUniversalArchiveExpanded-expanded {
			return fmt.Errorf("распакованный архив превышает допустимый размер")
		}
		expanded += f.UncompressedSize64
	}
	return nil
}

// portableArchivePath accepts only canonical, cross-platform ZIP paths. This
// prevents aliases such as backslashes, dot segments, NTFS alternate streams
// and Windows device names from escaping duplicate checks or extraction rules.
func portableArchivePath(raw string, isDir bool) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.Contains(raw, `\`) || strings.HasPrefix(raw, "/") {
		return "", errors.New("non-portable archive path")
	}
	name := raw
	if isDir {
		name = strings.TrimSuffix(name, "/")
		if name == "" || strings.HasSuffix(name, "/") {
			return "", errors.New("non-canonical directory path")
		}
	} else if strings.HasSuffix(name, "/") {
		return "", errors.New("file path has a directory suffix")
	}
	if path.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return "", errors.New("non-canonical archive path")
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") || strings.Contains(segment, ":") {
			return "", errors.New("non-portable archive path segment")
		}
		for _, r := range segment {
			if r < 0x20 || r == 0x7f {
				return "", errors.New("control character in archive path")
			}
		}
		device := strings.ToLower(segment)
		if dot := strings.IndexByte(device, '.'); dot >= 0 {
			device = device[:dot]
		}
		if device == "con" || device == "prn" || device == "aux" || device == "nul" ||
			(len(device) == 4 && (strings.HasPrefix(device, "com") || strings.HasPrefix(device, "lpt")) && device[3] >= '1' && device[3] <= '9') {
			return "", errors.New("reserved device name in archive path")
		}
	}
	return name, nil
}

// validateUniversalManifest verifies the complete extracted payload before the
// importer writes configuration, migrates schemas, clears tables or publishes
// attachments. The manifest is an allow-list: every listed JSONL file must be
// present and valid, and every actual JSONL/attachment payload must be listed.
func validateUniversalManifest(tmpDir string) error {
	manifest, err := readUniversalManifest(filepath.Join(tmpDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("import: manifest: %w", err)
	}

	listedJSONL := make(map[string]int)
	attachmentsExpected, attachmentsListed := 0, false
	for key, count := range manifest {
		switch {
		case key == "attachments/":
			attachmentsExpected, attachmentsListed = count, true
		case key == "settings/safe.jsonl" || canonicalManifestTableKey(key):
			listedJSONL[key] = count
		default:
			return fmt.Errorf("import: manifest: недопустимый ключ %q", key)
		}
	}

	actualJSONL := make(map[string]struct{}, len(listedJSONL))
	attachmentsActual := 0
	if err := filepath.WalkDir(tmpDir, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("обход %s: %w", filePath, walkErr)
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(tmpDir, filePath)
		if err != nil {
			return fmt.Errorf("относительный путь %s: %w", filePath, err)
		}
		rel = filepath.ToSlash(rel)
		portableRel := strings.ReplaceAll(rel, `\`, "/")
		lowerRel := strings.ToLower(portableRel)
		if lowerRel == "attachments" || strings.HasPrefix(lowerRel, "attachments/") {
			if !strings.HasPrefix(rel, "attachments/") {
				return fmt.Errorf("неканонический путь attachment %q", rel)
			}
			attachmentsActual++
			return nil
		}
		if manifestJSONLPath(rel) {
			if !canonicalManifestJSONLKey(rel) {
				return fmt.Errorf("неканонический JSONL-путь %q", rel)
			}
			actualJSONL[rel] = struct{}{}
			if _, ok := listedJSONL[rel]; !ok {
				return fmt.Errorf("JSONL-файл %q отсутствует в manifest.json", rel)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("import: manifest: %w", err)
	}

	if attachmentsActual > 0 && !attachmentsListed {
		return fmt.Errorf("import: manifest: %d файлов attachments не перечислены", attachmentsActual)
	}
	if attachmentsListed && attachmentsExpected != attachmentsActual {
		return fmt.Errorf("import: manifest: файлов attachments: указано %d, найдено %d", attachmentsExpected, attachmentsActual)
	}

	for key, expected := range listedJSONL {
		if _, ok := actualJSONL[key]; !ok {
			return fmt.Errorf("import: manifest: перечисленный файл %q отсутствует", key)
		}
		got, err := validateJSONLPayload(filepath.Join(tmpDir, filepath.FromSlash(key)))
		if err != nil {
			return fmt.Errorf("import: manifest: %s: %w", key, err)
		}
		if got != expected {
			return fmt.Errorf("import: manifest: %s: строк данных %d, ожидалось %d", key, got, expected)
		}
	}
	return nil
}

func canonicalManifestTableKey(key string) bool {
	if key == "" || strings.ContainsRune(key, 0) || strings.Contains(key, `\`) {
		return false
	}
	for _, prefix := range []string{"data/", "system/", "exchange/"} {
		if strings.HasPrefix(key, prefix) {
			name := strings.TrimPrefix(key, prefix)
			if name == "" || strings.Contains(name, "/") || !strings.HasSuffix(name, ".jsonl") || name == ".jsonl" || path.Clean(key) != key {
				return false
			}
			tableName := strings.TrimSuffix(name, ".jsonl")
			switch prefix {
			case "data/":
				// Application tables never start with the platform-reserved
				// underscore and SQLite reserves its own sqlite_ namespace.
				return !strings.HasPrefix(tableName, "_") && !strings.HasPrefix(strings.ToLower(tableName), "sqlite_")
			case "system/":
				return stringInSlice(systemTables, tableName)
			case "exchange/":
				return stringInSlice(exchangeTables, tableName)
			}
		}
	}
	return false
}

func stringInSlice(items []string, wanted string) bool {
	for _, item := range items {
		if item == wanted {
			return true
		}
	}
	return false
}

func canonicalManifestJSONLKey(key string) bool {
	return key == "settings/safe.jsonl" || canonicalManifestTableKey(key)
}

func manifestJSONLPath(rel string) bool {
	lowerRel := strings.ToLower(strings.ReplaceAll(rel, `\`, "/"))
	if !strings.HasSuffix(lowerRel, ".jsonl") {
		return false
	}
	for _, prefix := range []string{"data/", "system/", "exchange/", "settings/"} {
		if strings.HasPrefix(lowerRel, prefix) {
			return true
		}
	}
	return false
}

func readUniversalManifest(filePath string) (map[string]int, error) {
	f, err := os.Open(filePath) //nolint:gosec // G304: fixed manifest path below the private extraction directory
	if err != nil {
		return nil, err
	}
	defer closeRead("manifest.json", f)
	data, err := io.ReadAll(io.LimitReader(f, maxUniversalManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxUniversalManifestBytes {
		return nil, fmt.Errorf("manifest.json превышает допустимый размер")
	}

	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("разбор JSON: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("ожидался JSON-объект")
	}
	manifest := make(map[string]int)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("разбор ключа: %w", err)
		}
		key, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("ключ manifest.json не является строкой")
		}
		if _, duplicate := manifest[key]; duplicate {
			return nil, fmt.Errorf("повторяющийся ключ %q", key)
		}
		var number json.Number
		if err := dec.Decode(&number); err != nil {
			return nil, fmt.Errorf("значение %q должно быть целым числом: %w", key, err)
		}
		value, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil || value < 0 || value > int64(int(^uint(0)>>1)) {
			return nil, fmt.Errorf("значение %q должно быть неотрицательным целым числом", key)
		}
		manifest[key] = int(value)
	}
	if tok, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("завершение JSON-объекта: %w", err)
	} else if delim, ok := tok.(json.Delim); !ok || delim != '}' {
		return nil, fmt.Errorf("некорректное завершение JSON-объекта")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("после JSON-объекта есть лишние данные")
		}
		return nil, fmt.Errorf("после JSON-объекта есть лишние данные: %w", err)
	}
	return manifest, nil
}

func validateJSONLPayload(filePath string) (int, error) {
	f, err := os.Open(filePath) //nolint:gosec // G304: path comes from a canonical manifest key below the private extraction directory
	if err != nil {
		return 0, err
	}
	defer closeRead("JSONL-файл", f)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxUniversalJSONLLineBytes)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("пустой JSONL-файл")
	}
	var schema struct {
		Schema int      `json:"_schema"`
		Btypes []string `json:"btypes,omitempty"`
	}
	if err := decodeStrictJSONObject(scanner.Bytes(), &schema); err != nil {
		return 0, fmt.Errorf("строка схемы: %w", err)
	}
	if schema.Schema != 1 {
		return 0, fmt.Errorf("неподдерживаемая схема %d", schema.Schema)
	}
	rows := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			return rows, fmt.Errorf("пустая строка данных %d", rows+1)
		}
		var row map[string]json.RawMessage
		if err := decodeStrictJSONObject(line, &row); err != nil {
			return rows, fmt.Errorf("строка данных %d: %w", rows+1, err)
		}
		if row == nil {
			return rows, fmt.Errorf("строка данных %d не является JSON-объектом", rows+1)
		}
		if len(row) == 0 {
			return rows, fmt.Errorf("строка данных %d не содержит ни одной колонки", rows+1)
		}
		rows++
	}
	if err := scanner.Err(); err != nil {
		return rows, err
	}
	return rows, nil
}

func decodeStrictJSONObject(data []byte, dst any) error {
	if err := rejectDuplicateJSONObjectKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("лишние JSON-данные")
		}
		return fmt.Errorf("лишние JSON-данные: %w", err)
	}
	return nil
}

// rejectDuplicateJSONObjectKeys rejects ambiguous top-level object members.
// encoding/json otherwise keeps the last value, so an archive row such as
// {"id":"first","id":"second"} would validate and then silently change
// identity during import.
func rejectDuplicateJSONObjectKeys(data []byte) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("ожидался JSON-объект")
	}
	seen := make(map[string]struct{})
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := tok.(string)
		if !ok {
			return fmt.Errorf("ключ JSON-объекта не является строкой")
		}
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("повторяющийся ключ JSON-объекта %q", key)
		}
		seen[key] = struct{}{}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
	}
	if tok, err := dec.Token(); err != nil {
		return err
	} else if delim, ok := tok.(json.Delim); !ok || delim != '}' {
		return fmt.Errorf("некорректное завершение JSON-объекта")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("после JSON-объекта есть лишние данные")
		}
		return err
	}
	return nil
}

func importSafeSettings(ctx context.Context, db *storage.DB, filePath string, includeExchangeNode bool) (int, error) {
	if err := db.EnsureSettingsSchema(ctx); err != nil {
		return 0, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return 0, err
	}
	defer closeRead("файл резервной копии", f)

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	if !scanner.Scan() {
		return 0, nil
	}
	var header struct {
		Schema int `json:"_schema"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
		return 0, fmt.Errorf("schema line: %w", err)
	}

	d := db.Dialect()
	q := fmt.Sprintf(
		`INSERT INTO _settings (key, value) VALUES (%s, %s)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
		d.Placeholder(1), d.Placeholder(2))
	n := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var row struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return n, fmt.Errorf("parse row %d: %w", n+1, err)
		}
		isExchangeNode := strings.HasPrefix(strings.ToLower(row.Key), "exchange.this_node.")
		// Решения о заданиях импортируются в любом режиме восстановления.
		if !safeSettingKeys[row.Key] && !isScheduledEnabledKey(row.Key) && !storage.IsNavigationSettingsKey(row.Key) && (!includeExchangeNode || !isExchangeNode) {
			continue
		}
		if _, err := db.Exec(ctx, q, row.Key, row.Value); err != nil {
			return n, fmt.Errorf("upsert setting %s: %w", row.Key, err)
		}
		n++
	}
	return n, scanner.Err()
}

func resetExchangeSecretsAndCloneState(ctx context.Context, db *storage.DB, mode ExchangeRestoreMode) error {
	settingsExist, err := tableExistsChecked(ctx, db, "_settings")
	if err != nil {
		return fmt.Errorf("inspect _settings before resetting exchange state: %w", err)
	}
	if settingsExist {
		// Tokens are intentionally never exported and an old target token must not
		// survive either restore mode.
		if _, err := db.Exec(ctx, `DELETE FROM _settings WHERE LOWER(key) LIKE 'exchange.token.%'`); err != nil {
			return err
		}
		if mode == ExchangeRestoreClone {
			if _, err := db.Exec(ctx, `DELETE FROM _settings WHERE LOWER(key) LIKE 'exchange.this_node.%'`); err != nil {
				return err
			}
		}
	}
	if mode == ExchangeRestoreClone {
		for _, table := range exchangeTables {
			exists, err := tableExistsChecked(ctx, db, table)
			if err != nil {
				return fmt.Errorf("inspect %s before resetting exchange state: %w", table, err)
			}
			if !exists {
				continue
			}
			if _, err := db.Exec(ctx, "DELETE FROM "+quotedIdent(db, table)); err != nil {
				return err
			}
		}
	}
	return nil
}

// readMeta parses META.txt from the ZIP and returns key→value map.
func readMeta(zr *zip.Reader) (map[string]string, error) {
	for _, f := range zr.File {
		if f.Name != "META.txt" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxUniversalMetaBytes+1))
		closeErr := rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if int64(len(data)) > maxUniversalMetaBytes {
			return nil, fmt.Errorf("META.txt превышает допустимый размер")
		}

		m := make(map[string]string)
		for _, line := range strings.Split(string(data), "\n") {
			if idx := strings.IndexByte(line, '='); idx > 0 {
				m[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
			}
		}
		return m, nil
	}
	return map[string]string{}, nil // no META.txt → legacy format
}

// extractFile extracts one ZIP entry to outPath.
func extractFile(f *zip.File, outPath string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer closeRead("поток записи архива", rc)
	out, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, rc) //nolint:gosec // G110: суммарный распакованный объём проверяется до первой записи (validateArchiveEntries/validateUniversalArchive), а после копирования сверяется с UncompressedSize64
	if err != nil {
		_ = out.Close()
		return err
	}
	if uint64(n) != f.UncompressedSize64 { //nolint:gosec // G115: n — результат io.Copy, он неотрицателен по контракту
		_ = out.Close()
		return fmt.Errorf("неполная запись архива: %s", f.Name)
	}
	return out.Close()
}

// importConfig imports config files into the database or filesystem.
func importConfig(ctx context.Context, db *storage.DB, configDest, cfgFileDir, configDir string) error {
	if configDest == "database" {
		repo := configdb.New(db)
		return repo.ImportFromDir(ctx, configDir)
	}
	// File destination: copy YAML files to cfgFileDir.
	if err := os.MkdirAll(cfgFileDir, fsmode.Dir); err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(cfgFileDir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(configDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(configDir, path)
		if err != nil {
			return err
		}
		// Defensive: older archives may have bundled the project's .git tree.
		// Skip it so restore does not try to overwrite read-only git objects.
		if skipConfigPath(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		dst, err := safeConfigDestination(root, rel)
		if err != nil {
			return err
		}
		return copyFilePublished(ctx, path, dst, 0o644)
	})
}

func safeConfigDestination(root, rel string) (string, error) {
	rel = filepath.Clean(rel)
	if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("import config: unsafe destination %q", rel)
	}
	current := root
	parts := strings.Split(filepath.Dir(rel), string(filepath.Separator))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if os.IsNotExist(err) {
			if err := os.Mkdir(next, fsmode.Dir); err != nil {
				return "", err
			}
			current = next
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("import config: destination component is not a real directory: %s", next)
		}
		current = next
	}
	return filepath.Join(current, filepath.Base(rel)), nil
}

func copyFilePublished(ctx context.Context, srcPath, dst string, perm os.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer closeRead("исходный файл", src)
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".onebase-config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		_ = tmp.Close()
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := io.Copy(tmp, contextReader{ctx: ctx, r: src}); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := publishRestoredFile(tmpName, dst); err != nil {
		return err
	}
	committed = true
	return nil
}

// migrateSchema creates all required tables in the target database by loading
// the project configuration and running all Migrate* calls.
// configDest: "database" → load from _onebase_config; "file" → load from cfgFileDir.
// loadProjectForImport поднимает конфигурацию восстановленной базы — из файлов
// или из _onebase_config, как указано в configDest. Вызывающий обязан закрыть
// проект.
func loadProjectForImport(ctx context.Context, db *storage.DB, configDest, cfgFileDir string) (*project.Project, error) {
	if configDest == "file" && cfgFileDir != "" {
		proj, err := project.Load(cfgFileDir)
		if err != nil {
			return nil, fmt.Errorf("load project from files: %w", err)
		}
		return proj, nil
	}
	repo := configdb.New(db)
	if err := repo.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	proj, err := project.LoadFromDB(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("load project for migration: %w", err)
	}
	return proj, nil
}

// rebuildSearchIndex пересобирает полнотекстовый индекс (план 82) после
// восстановления. Импорт заливает строки прямым INSERT мимо upsert, поэтому
// хук индексации не срабатывает: без пересборки поиск в восстановленной базе
// не находил бы ничего, а поверх существующей — держал бы в выдаче исчезнувшие
// объекты (очищаются только таблицы из архива). Возить индекс в архиве нельзя:
// над ним стоят надстройки диалекта (FTS5-триггеры в SQLite, генерируемая
// колонка в PostgreSQL), и сырые строки оставили бы их рассогласованными.
func rebuildSearchIndex(ctx context.Context, db *storage.DB, configDest, cfgFileDir string) error {
	proj, err := loadProjectForImport(ctx, db, configDest, cfgFileDir)
	if err != nil {
		return err
	}
	defer proj.Close()
	if _, err := db.RebuildFullTextIndex(ctx, proj.Entities, 0, nil); err != nil {
		return err
	}
	return nil
}

func migrateSchema(ctx context.Context, db *storage.DB, configDest, cfgFileDir string) error {
	var proj *project.Project
	var err error

	if configDest == "file" && cfgFileDir != "" {
		proj, err = project.Load(cfgFileDir)
		if err != nil {
			return fmt.Errorf("load project from files: %w", err)
		}
	} else {
		repo := configdb.New(db)
		if err := repo.EnsureSchema(ctx); err != nil {
			return err
		}
		proj, err = project.LoadFromDB(ctx, repo)
		if err != nil {
			return fmt.Errorf("load project for migration: %w", err)
		}
	}
	defer proj.Close()

	if err := db.CheckLongIdents(ctx, proj.Entities, proj.Registers, proj.InfoRegisters, proj.AccountRegisters); err != nil {
		return err
	}

	if err := db.Migrate(ctx, proj.Entities); err != nil {
		return fmt.Errorf("migrate entities: %w", err)
	}
	if err := db.MigrateRegisters(ctx, proj.Registers); err != nil {
		return fmt.Errorf("migrate registers: %w", err)
	}
	if err := db.MigrateInfoRegisters(ctx, proj.InfoRegisters); err != nil {
		return fmt.Errorf("migrate info registers: %w", err)
	}
	if err := db.MigrateConstants(ctx, proj.Constants); err != nil {
		return fmt.Errorf("migrate constants: %w", err)
	}
	// _accounts не экспортируется (ни в data/, ни в system/) — таблицу нужно
	// создать здесь, иначе SyncAccounts падает с "no such table: _accounts" на
	// конфигурациях с планом счетов. Остальные пути (run/migrate/deploy/dev)
	// вызывают EnsureAccountsTable явно — импорт обязан делать то же самое.
	if err := db.EnsureAccountsTable(ctx); err != nil {
		return fmt.Errorf("ensure accounts table: %w", err)
	}
	// _accounts is derived entirely from the restored configuration. Upsert-only
	// synchronization would otherwise leave plans/accounts from the old target.
	if _, err := db.Exec(ctx, `DELETE FROM _accounts`); err != nil {
		return fmt.Errorf("clear derived accounts: %w", err)
	}
	if err := db.SyncAccounts(ctx, proj.ChartsOfAccounts); err != nil {
		return fmt.Errorf("sync accounts: %w", err)
	}
	if err := db.MigrateAccountRegisters(ctx, proj.AccountRegisters); err != nil {
		return fmt.Errorf("migrate account registers: %w", err)
	}
	if err := db.EnsureAuditSchema(ctx); err != nil {
		return fmt.Errorf("ensure audit schema: %w", err)
	}
	// _stage_history тоже приезжает в system/: без явного создания импорт
	// истории переходов падал бы на «no such table» ровно так же, как _accounts.
	if err := db.EnsureStageHistorySchema(ctx); err != nil {
		return fmt.Errorf("ensure stage history schema: %w", err)
	}
	if err := db.EnsureScheduledRunsTable(ctx); err != nil {
		return fmt.Errorf("ensure scheduled runs: %w", err)
	}
	if err := db.EnsureReportPresetSchema(ctx); err != nil {
		return fmt.Errorf("ensure report presets: %w", err)
	}
	if err := db.EnsureAttachmentTable(ctx); err != nil {
		return fmt.Errorf("ensure attachments: %w", err)
	}
	if err := db.EnsureBlobTable(ctx); err != nil {
		return fmt.Errorf("ensure blobs: %w", err)
	}
	// Публичные ссылки приезжают в system/: без явного создания импорт падал
	// бы на «no such table: _public_files». После вложений — FK с каскадом.
	if err := db.EnsurePublicFilesSchema(ctx); err != nil {
		return fmt.Errorf("ensure public files: %w", err)
	}
	// Migrate currently creates these tables as a side effect, but universal
	// restore treats them as first-class portable state. Keep the contract
	// explicit so an empty project or a future migration refactor cannot make a
	// valid archive fail midway through import.
	if err := db.EnsureSeqTable(ctx); err != nil {
		return fmt.Errorf("ensure sequences: %w", err)
	}
	if err := db.EnsureSchemaMapSchema(ctx); err != nil {
		return fmt.Errorf("ensure schema field map: %w", err)
	}
	if err := db.EnsureIntakeSchema(ctx); err != nil {
		return fmt.Errorf("ensure intake state: %w", err)
	}
	if err := db.EnsureAIAuditSchema(ctx); err != nil {
		return fmt.Errorf("ensure AI audit: %w", err)
	}
	if err := db.EnsureRollupTable(ctx); err != nil {
		return fmt.Errorf("ensure rollup history: %w", err)
	}
	if err := configdb.New(db).EnsureVersionSchema(ctx); err != nil {
		return fmt.Errorf("ensure configuration history: %w", err)
	}
	if err := extform.New(db).EnsureSchema(ctx); err != nil {
		return fmt.Errorf("ensure external print forms: %w", err)
	}
	if err := extform.NewReports(db).EnsureSchema(ctx); err != nil {
		return fmt.Errorf("ensure external reports: %w", err)
	}
	if err := extform.NewProcessors(db).EnsureSchema(ctx); err != nil {
		return fmt.Errorf("ensure external processors: %w", err)
	}
	if err := db.EnsureExchangeSchema(ctx); err != nil {
		return fmt.Errorf("ensure exchange schema: %w", err)
	}
	authRepo := auth.NewRepo(db)
	if err := authRepo.EnsureSchema(ctx); err != nil {
		return fmt.Errorf("ensure auth schema: %w", err)
	}
	return nil
}

// importDirWithIdents walks .jsonl files and resolves proven legacy identifiers.
func importDirWithIdents(ctx context.Context, db *storage.DB, dir string, report *ImportReport, skip map[string]bool, idents *legacyImportIdents, extraSkip ...[]string) error {
	// Build combined skip set from skip + optional extraSkip.
	allSkip := make(map[string]bool, len(skip))
	for k, v := range skip {
		allSkip[k] = v
	}
	if len(extraSkip) > 0 {
		for _, tbl := range extraSkip[0] {
			allSkip[strings.ToLower(tbl)] = true
		}
	}

	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		// Derive table name from filename: "Номенклатура.jsonl" → "номенклатура"
		base := filepath.Base(path)
		tableName := strings.TrimSuffix(base, ".jsonl")

		if allSkip[strings.ToLower(tableName)] {
			return nil
		}
		// Таблицы нет в схеме конфигурации — данные убранных метаданных.
		// importTableJSONL её и так пропускает; отмечаем пропуск, чтобы сверка
		// с манифестом отличила его от потерянных строк существующей таблицы.
		_, exists, err := resolveImportTable(ctx, db, tableName, idents)
		if err != nil {
			return fmt.Errorf("inspect table %s: %w", tableName, err)
		}
		if !exists {
			if report.SkippedTables == nil {
				report.SkippedTables = map[string]int{}
			}
			report.SkippedTables[tableName] = 0
			return nil
		}

		n, err := importTableJSONL(ctx, db, tableName, path, idents)
		if err != nil {
			return fmt.Errorf("import table %s: %w", tableName, err)
		}
		report.Tables[tableName] = n
		return nil
	})
}

// resolveImportTable translates a complete legacy name before deciding whether
// metadata was removed. A truncated PostgreSQL name remains an error.
func resolveImportTable(ctx context.Context, db *storage.DB, tableName string, idents *legacyImportIdents) (string, bool, error) {
	exists, err := tableExistsChecked(ctx, db, tableName)
	if err != nil {
		return tableName, false, fmt.Errorf("inspect table %s: %w", tableName, err)
	}
	if !exists && len(tableName) > metadata.MaxSQLIdentBytes {
		// Архив снят с базы до #1946: таблица с длинным именем лежит в нём под
		// полным именем, а у текущей платформы она короткая. Без перевода она
		// пропускалась как «таблица другой конфигурации», и импорт отказывал
		// на сверке с манифестом — базу с длинными именами было не перенести.
		short := metadata.SQLIdent(strings.ToLower(tableName))
		if exists, err = tableExistsChecked(ctx, db, short); err != nil {
			return tableName, false, fmt.Errorf("inspect table %s: %w", short, err)
		}
		tableName = short
	}
	if !exists {
		// Имя таблицы из архива PostgreSQL до #1946 — обрезанное: полного нет,
		// пропуск выглядел бы как «таблица другой конфигурации».
		if idents != nil && idents.tables[tableName] {
			l := len(tableName)
			return tableName, false, fmt.Errorf("import: таблица %q в архиве — имя, обрезанное PostgreSQL до %d байт (архив снят до #1946); "+
				"однозначно сопоставить её нельзя — снимите архив заново после `onebase migrate` новой платформой (docs/long-identifiers.md)", tableName, l)
		}
		return tableName, false, nil
	}

	return tableName, true, nil
}

// importTableJSONL reads a JSONL file and inserts all rows into tableName.
// The first line must be a schema header ({"_schema":1,"btypes":[...]}).
func importTableJSONL(ctx context.Context, db *storage.DB, tableName, filePath string, legacy ...*legacyImportIdents) (int, error) {
	var idents *legacyImportIdents
	if len(legacy) > 0 {
		idents = legacy[0]
	}
	f, err := os.Open(filePath)
	if err != nil {
		return 0, err
	}
	defer closeRead("файл резервной копии", f)

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxUniversalJSONLLineBytes)

	// Read schema line.
	if !scanner.Scan() {
		return 0, nil // empty file
	}
	type schemaLine struct {
		Schema int      `json:"_schema"`
		Btypes []string `json:"btypes"`
	}
	var schema schemaLine
	if err := json.Unmarshal(scanner.Bytes(), &schema); err != nil {
		return 0, fmt.Errorf("schema line: %w", err)
	}
	btypes := make(map[string]bool)
	for _, c := range schema.Btypes {
		btypes[c] = true
		if len(c) > metadata.MaxSQLIdentBytes {
			btypes[metadata.SQLIdent(strings.ToLower(c))] = true // см. перевод колонок ниже (#1946)
		}
	}

	// Use the same translation and fail-closed inventory as skipped-table reporting.
	tableName, exists, err := resolveImportTable(ctx, db, tableName, idents)
	if err != nil || !exists {
		return 0, err
	}

	// Get the columns that actually exist in the target table.
	existingCols, err := getTableCols(ctx, db, tableName)
	if err != nil {
		return 0, fmt.Errorf("get columns for %s: %w", tableName, err)
	}

	// Detect JSON/JSONB columns so we can cast values on insert. This must
	// succeed before clearing the table: guessing column types after a metadata
	// failure can corrupt values and would make the restore unnecessarily
	// destructive.
	jsonCols, err := detectJSONCols(ctx, db, tableName)
	if err != nil {
		return 0, fmt.Errorf("detect JSON columns for %s: %w", tableName, err)
	}

	// Detect boolean columns so we can convert numeric 0/1 → bool (PG OID 16).
	boolCols, err := detectBoolCols(ctx, db, tableName)
	if err != nil {
		return 0, fmt.Errorf("detect boolean columns for %s: %w", tableName, err)
	}
	// Нетекстовые колонки PostgreSQL: пустая строка из архива становится в них
	// NULL (см. insertRow).
	typedCols, err := detectTypedCols(ctx, db, tableName)
	if err != nil {
		return 0, fmt.Errorf("detect typed columns for %s: %w", tableName, err)
	}

	// Detect bytea columns so we only base64-decode btypes for actual binary columns.
	byteaCols, err := detectByteaCols(ctx, db, tableName)
	if err != nil {
		return 0, fmt.Errorf("detect bytea columns for %s: %w", tableName, err)
	}

	// Clear existing data — we do a full replace.
	if _, err := db.Exec(ctx, "DELETE FROM "+quotedIdent(db, tableName)); err != nil {
		return 0, fmt.Errorf("clear table %s: %w", tableName, err)
	}

	n := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		// json.Unmarshal replaces invalid UTF-8 inside JSON string
		// literals with U+FFFD, which then survives all the way to
		// PostgreSQL and triggers SQLSTATE 22021. We have to fix the
		// encoding BEFORE the parser sees the line, so transcode
		// from Windows-1251 (the legacy single-byte encoding used by
		// older OneBase builds and most pre-Unicode Russian tools)
		// up-front when the raw line isn't already valid UTF-8.
		if !utf8.Valid(line) {
			if decoded, err := charmap.Windows1251.NewDecoder().Bytes(line); err == nil {
				line = decoded
			}
		}
		if len(line) == 0 {
			continue
		}

		var raw map[string]json.RawMessage
		if err := json.Unmarshal(line, &raw); err != nil {
			return n, fmt.Errorf("parse row %d: %w", n+1, err)
		}
		// Колонки с длинными именами из архива до #1946 — под текущее
		// физическое имя. Иначе ниже они завелись бы заново текстовыми (на
		// PostgreSQL — ещё и обрезанными), а данные ушли бы мимо реквизита.
		for col, v := range raw {
			if len(col) <= metadata.MaxSQLIdentBytes {
				continue
			}
			short := metadata.SQLIdent(strings.ToLower(col))
			if _, taken := raw[short]; !taken {
				delete(raw, col)
				raw[short] = v
			}
		}

		if strings.HasPrefix(tableName, "инфо_") {
			delete(raw, storage.InfoRegEditRevisionColumn)
		}

		// Discover columns on every row. Older exporters did not guarantee that
		// the first row populated every column, so checking only that row could
		// silently discard a column that first appeared later in the archive.
		missing := make([]string, 0)
		for col := range raw {
			if !existingCols[col] {
				missing = append(missing, col)
			}
		}
		sort.Strings(missing)
		for _, col := range missing {
			// Архив PostgreSQL-базы до #1946: длинное имя там уже обрезано до
			// 62–63 байт, полного нет — к реквизиту его не привести. Новая
			// текстовая колонка под обрезанным именем увела бы данные мимо
			// реквизита; отказ вместо угадывания (решение владельца по #1946).
			if idents != nil && idents.columns[tableName][col] {
				l := len(col)
				return n, fmt.Errorf("import %s: колонка %q в архиве — имя, обрезанное PostgreSQL до %d байт (архив снят до #1946); "+
					"однозначно сопоставить её реквизиту нельзя — снимите архив заново после `onebase migrate` новой платформой (docs/long-identifiers.md)", tableName, col, l)
			}
			if err := db.AddColumnIfMissing(ctx, tableName, col, db.Dialect().TypeText()); err != nil {
				return n, fmt.Errorf("add archive column %s.%s: %w", tableName, col, err)
			}
			existingCols[col] = true
		}

		if err := insertRow(ctx, db, tableName, raw, btypes, existingCols, jsonCols, boolCols, byteaCols, typedCols); err != nil {
			return n, fmt.Errorf("insert row %d into %s: %w", n+1, tableName, err)
		}
		n++
	}
	return n, scanner.Err()
}

// insertRow builds and executes an INSERT statement for one JSON row.
// existingCols is the set of column names that exist in the target table;
// columns not in this set are skipped (handles source/target schema differences).
// jsonCols is the set of JSON/JSONB columns — their raw string value is passed
// directly so PostgreSQL can parse it as JSON.
// boolCols is the set of boolean columns — numeric 0/1 values are converted to bool
// so that the PG driver does not fail with "cannot find encode plan for bool (OID 16)".
func insertRow(ctx context.Context, db *storage.DB, tableName string, raw map[string]json.RawMessage, btypes map[string]bool, existingCols map[string]bool, jsonCols map[string]bool, boolCols map[string]bool, byteaCols map[string]bool, typedCols map[string]bool) error {
	d := db.Dialect()
	if strings.HasPrefix(tableName, "инфо_") && existingCols[storage.InfoRegEditRevisionColumn] {
		// Ignore any supplied revision, including from a native/older exporter.
		// Every restored row starts a new local lifetime.
		revision, err := uuid.NewRandom()
		if err != nil {
			return fmt.Errorf("restore info register edit revision: %w", err)
		}
		raw[storage.InfoRegEditRevisionColumn] = json.RawMessage(strconv.Quote(revision.String()))
	}

	cols := make([]string, 0, len(raw))
	args := make([]any, 0, len(raw))
	placeholders := make([]string, 0, len(raw))
	idx := 1

	for col, rawVal := range raw {
		if len(existingCols) > 0 && !existingCols[col] {
			continue // column absent in target table — skip
		}
		var goVal any

		if string(rawVal) == "null" {
			goVal = nil
		} else if btypes[col] && byteaCols[col] {
			// Column is in btypes AND is bytea in target PG — decode base64 → raw bytes.
			var b64 string
			if err := json.Unmarshal(rawVal, &b64); err != nil {
				return fmt.Errorf("col %s: base64 unmarshal: %w", col, err)
			}
			decoded, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				goVal = b64
			} else {
				goVal = decoded
			}
		} else if btypes[col] {
			// Column is in btypes but target is NOT bytea (text/jsonb).
			// The source side stored a binary value as base64, so the JSONL
			// holds a JSON-escaped string containing the base64 text. Try
			// to base64-decode; if the value isn't base64 at all (e.g. it
			// is the literal string "null"/"true" written by export as a
			// JSON string, or any other valid JSON snippet), pass it
			// through — PostgreSQL's ::jsonb cast will then parse it.
			var s string
			if err := json.Unmarshal(rawVal, &s); err != nil {
				return fmt.Errorf("col %s: string unmarshal: %w", col, err)
			}
			if jsonCols[col] {
				if decoded, err := base64.StdEncoding.DecodeString(s); err == nil {
					// The base64 payload may carry Windows-1251 text
					// from legacy OneBase builds (PostgreSQL rejects
					// non-UTF-8 bytes with SQLSTATE 22021, e.g. 0x9E
					// for "О"). Transcode to UTF-8 when needed; if
					// the bytes are already UTF-8, keep them as-is.
					var utf8bytes []byte
					if utf8.Valid(decoded) {
						utf8bytes = decoded
					} else if cp1251, err2 := charmap.Windows1251.NewDecoder().Bytes(decoded); err2 == nil {
						utf8bytes = cp1251
					} else {
						utf8bytes = decoded
					}
					// PostgreSQL's ::jsonb cast requires a valid JSON
					// value. The legacy BLOB may hold plain text (e.g.
					// Python repr) rather than a JSON document, so
					// validate the payload. If it's already valid JSON
					// (object, array, number, bool, null, or quoted
					// string), pass it through. Otherwise wrap it as a
					// JSON string so the value is always well-formed.
					if json.Valid(utf8bytes) {
						goVal = string(utf8bytes)
					} else if wrapped, err3 := json.Marshal(string(utf8bytes)); err3 == nil {
						goVal = string(wrapped)
					} else {
						goVal = string(utf8bytes)
					}
				} else {
					goVal = s
				}
			} else {
				goVal = stripMonoClock(s)
			}
		} else if jsonCols[col] {
			// JSON/JSONB column: pass raw JSON object directly (unwrap if stringified).
			goVal = jsonColValue(rawVal)
		} else {
			// Decode without routing integers through float64. Universal
			// snapshots may contain BIGINT values above 2^53, which the default
			// encoding/json conversion would silently round.
			// Strings cover UUIDs, timestamps, numeric amounts.
			// Booleans and numbers are decoded natively.
			// PG handles implicit TEXT→UUID/TIMESTAMPTZ/NUMERIC casts.
			var v any
			dec := json.NewDecoder(strings.NewReader(string(rawVal)))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return fmt.Errorf("col %s: unmarshal: %w", col, err)
			}
			switch tv := v.(type) {
			case json.Number:
				if iv, err := tv.Int64(); err == nil {
					goVal = iv
				} else {
					// Keep decimals, exponents and integers outside int64 as their
					// exact lexical value. Both dialects coerce this into the target
					// numeric affinity/type; converting to float64 here would lose
					// precision before the database ever sees it.
					goVal = tv.String()
				}
				// Boolean columns: numeric 0/1 must become Go bool,
				// otherwise the PG driver rejects int64 for OID 16.
				if boolCols[col] {
					switch iv := goVal.(type) {
					case int64:
						goVal = iv != 0
					}
				}
				// Число в текстовой колонке PostgreSQL — строкой (см. pgTextCol).
				if pgTextCol(db, col, typedCols, jsonCols, byteaCols, boolCols) {
					goVal = tv.String()
				}
			case string:
				// Raw bytes are already valid UTF-8 here — the line-level
				// transcode in importTableJSONL has already converted
				// any Windows-1251 source to UTF-8.
				goVal = stripMonoClock(tv)
				// SQLite хранит что угодно в колонке любого типа, и пустая
				// строка в поле даты, числа или булева там — обычное «не
				// заполнено» (так его пишут загрузчики мимо платформы).
				// PostgreSQL такое значение отвергает («invalid input syntax for
				// type timestamp with time zone: ""»), и перенос базы падал на
				// первой же такой строке. Незаполненное значение — NULL.
				if tv == "" && typedCols[col] {
					goVal = nil
				}
			case bool:
				goVal = tv
				if pgTextCol(db, col, typedCols, jsonCols, byteaCols, boolCols) {
					goVal = strconv.FormatBool(tv)
				}
			default:
				goVal = v
			}
		}

		cols = append(cols, quotedIdent(db, col))
		args = append(args, goVal)
		ph := d.Placeholder(idx)
		if jsonCols[col] && !db.IsSQLite() {
			ph += "::jsonb"
		}
		placeholders = append(placeholders, ph)
		idx++
	}

	if len(cols) == 0 {
		return errors.New("row has no columns")
	}

	// A universal backup is a complete snapshot. Conflicting keys therefore
	// mean that the archive is internally inconsistent; silently ignoring them
	// would make the reported row count differ from the restored database.
	sql := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quotedIdent(db, tableName),
		strings.Join(cols, ", "),
		strings.Join(placeholders, ", "),
	)
	_, err := db.Exec(ctx, sql, args...)
	return err
}

// getTableCols returns the set of column names that exist in tableName.
func getTableCols(ctx context.Context, db *storage.DB, tableName string) (map[string]bool, error) {
	cols := make(map[string]bool)
	if db.IsSQLite() {
		rows, err := db.Query(ctx, "PRAGMA table_info("+sqliteQuote(tableName)+")")
		if err != nil {
			return cols, err
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt any
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				return nil, fmt.Errorf("scan column for %s: %w", tableName, err)
			}
			cols[name] = true
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate columns for %s: %w", tableName, err)
		}
	} else {
		rows, err := db.Query(ctx,
			`SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1`,
			tableName)
		if err != nil {
			return cols, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, fmt.Errorf("scan column for %s: %w", tableName, err)
			}
			cols[name] = true
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate columns for %s: %w", tableName, err)
		}
	}
	return cols, nil
}

func tableExistsChecked(ctx context.Context, db tableExistenceDB, tableName string) (bool, error) {
	var exists bool
	if db.IsSQLite() {
		err := db.QueryRow(ctx,
			`SELECT COUNT(*)>0 FROM sqlite_master WHERE type='table' AND name=?`, tableName,
		).Scan(&exists)
		return exists, err
	} else {
		err := db.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname=current_schema() AND tablename=$1)`, tableName,
		).Scan(&exists)
		return exists, err
	}
}

// restoreAttachments copies attachment binary files from srcDir to dstDir.
// File structure in srcDir: owner/uuid or flat uuid.
func restoreAttachments(srcDir, dstDir string) (int, error) {
	if dstDir == "" {
		return 0, nil
	}
	count := 0
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		rel = filepath.FromSlash(rel)
		dst := filepath.Join(dstDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), fsmode.Dir); err != nil {
			return err
		}
		src, err := os.Open(path) //nolint:gosec // G122: обход идёт по каталогу проекта или по временному каталогу, который мы сами распаковали; переход на os.Root — отдельная задача, он меняет поведение
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(dst), ".onebase-restore-*")
		if err != nil {
			closeRead("исходный файл", src)
			return err
		}
		tmpName := tmp.Name()
		defer removeTemp(tmpName)
		if err := tmp.Chmod(0o600); err != nil {
			// Файл ещё пуст — закрытие тут действительно вторично, основная
			// ошибка уже есть. Ниже, на пути записи, closeErr наоборот
			// проверяется: там Close сбрасывает буфер.
			closeRead("временный файл", tmp)
			closeRead("исходный файл", src)
			return err
		}
		_, copyErr := io.Copy(tmp, src)
		syncErr := tmp.Sync()
		closeErr := tmp.Close()
		srcErr := src.Close()
		if copyErr != nil {
			return copyErr
		}
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
		if srcErr != nil {
			return srcErr
		}
		if err := publishRestoredFile(tmpName, dst); err != nil {
			return err
		}
		count++
		return nil
	})
	return count, err
}

func publishRestoredFile(tmpName, dst string) error {
	if err := os.Rename(tmpName, dst); err == nil {
		syncParentDir(dst)
		return nil
	} else if _, statErr := os.Stat(dst); statErr != nil {
		return err
	}
	// Windows cannot rename over an existing file. Move the old file aside
	// first, and restore it if publishing the new one fails.
	backup, err := os.CreateTemp(filepath.Dir(dst), ".onebase-previous-*")
	if err != nil {
		return err
	}
	backupName := backup.Name()
	if err := backup.Close(); err != nil {
		_ = os.Remove(backupName)
		return err
	}
	_ = os.Remove(backupName)
	if err := os.Rename(dst, backupName); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		restoreErr := os.Rename(backupName, dst)
		return errors.Join(err, restoreErr)
	}
	_ = os.Remove(backupName)
	syncParentDir(dst)
	return nil
}

func syncParentDir(path string) {
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
}
