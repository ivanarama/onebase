package storage

import (
	"context"
	"crypto/sha1" //nolint:gosec // G505: SHA1 берётся для стабильного имени индекса, а не для защиты; смена алгоритма переименовала бы все индексы
	"fmt"
	"regexp"
	"strings"

	"github.com/ivantit66/onebase/internal/metadata"
)

// fieldType maps a metadata field to its SQL column type using the dialect.
func fieldType(d Dialect, f metadata.Field) string {
	if f.RefEntity != "" {
		return d.TypeUUID()
	}
	switch f.Type {
	case metadata.FieldTypeDate:
		return d.TypeTimestamp()
	case metadata.FieldTypeNumber:
		return d.TypeNumber(f.Length, f.Scale)
	case metadata.FieldTypeBool:
		return d.TypeBool()
	case metadata.FieldTypeRichText:
		// richtext хранится как HTML в TEXT-колонке (поведение совпадает с
		// default; ветка явная — для читаемости и явной привязки типа).
		return d.TypeText()
	case metadata.FieldTypeImage:
		// image хранит ссылку (UUID бинарника в blob-хранилище) в TEXT-колонке.
		return d.TypeText()
	default:
		return d.TypeText()
	}
}

// boolFalseLit returns the literal for "false" in DEFAULT clauses.
// PG: FALSE; SQLite (INTEGER 0/1): 0.
func boolFalseLit(d Dialect) string {
	if d.Name() == "sqlite" {
		return "0"
	}
	return "FALSE"
}

func boolTrueLit(d Dialect) string {
	if d.Name() == "sqlite" {
		return "1"
	}
	return "TRUE"
}

func CreateTablePartSQL(d Dialect, e *metadata.Entity, tp metadata.TablePart) string {
	var sb strings.Builder
	table := metadata.TablePartTableName(e.Name, tp.Name)
	parent := metadata.TableName(e.Name)
	uuidT := d.TypeUUID()
	sb.WriteString("CREATE TABLE IF NOT EXISTS ")
	sb.WriteString(table)
	sb.WriteString(" (\n    id ")
	sb.WriteString(uuidT)
	sb.WriteString(" PRIMARY KEY,\n    parent_id ")
	sb.WriteString(uuidT)
	sb.WriteString(" NOT NULL REFERENCES ")
	sb.WriteString(parent)
	sb.WriteString("(id) ON DELETE CASCADE,\n    строка INTEGER NOT NULL")
	for _, f := range tp.Fields {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.ColumnName(f))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, f))
	}
	sb.WriteString("\n)")
	return sb.String()
}

func CreateEntityIndexSQL(table string, cols []string, unique bool) string {
	prefix := "CREATE INDEX IF NOT EXISTS "
	if unique {
		prefix = "CREATE UNIQUE INDEX IF NOT EXISTS "
	}
	name := stableIndexName(table, cols, unique)
	return prefix + name + " ON " + table + " (" + strings.Join(cols, ", ") + ")"
}

func CreateTablePartParentIndexSQL(entityName, tpName string) string {
	table := metadata.TablePartTableName(entityName, tpName)
	return CreateEntityIndexSQL(table, []string{"parent_id", "строка"}, false)
}

func CreateRegisterPeriodIndexSQL(regName string) string {
	table := metadata.RegisterTableName(regName)
	return CreateEntityIndexSQL(table, []string{"period"}, false)
}

func CreateRegisterDimPeriodIndexSQL(reg *metadata.Register) string {
	table := metadata.RegisterTableName(reg.Name)
	cols := registerDimPeriodIndexColumns(reg)
	if len(cols) == 0 {
		return ""
	}
	return CreateEntityIndexSQL(table, cols, false)
}

func registerDimPeriodIndexColumns(reg *metadata.Register) []string {
	if reg == nil || len(reg.Dimensions) == 0 {
		return nil
	}
	limit := len(reg.Dimensions)
	if limit > 3 {
		limit = 3
	}
	cols := make([]string, 0, limit+1)
	for _, f := range reg.Dimensions[:limit] {
		cols = append(cols, metadata.ColumnName(f))
	}
	cols = append(cols, "period")
	return cols
}

// registerRecorderIndexColumns — ключ, по которому адресуются движения одного
// документа: DELETE при проведении, перепроведении, отмене проведения и
// удалении, чтение «Движений документа» и кортежей измерений для итогов.
var registerRecorderIndexColumns = []string{"recorder", "recorder_type"}

// CreateRegisterRecorderIndexSQL — индекс по регистратору у таблицы движений
// регистра накопления.
//
// Без него каждое проведение удаляет прежние движения документа полным
// просмотром таблицы, и цена растёт вместе с регистром: на 500 тыс. движений
// SQLite тратил ~150 мс на один регистр и одно проведение против долей
// миллисекунды с индексом. Отмена проведения и удаление документа проходят так
// все регистры конфигурации подряд. У регистра бухгалтерии такой индекс был
// с самого начала (idx_<имя>_reg).
func CreateRegisterRecorderIndexSQL(regName string) string {
	return CreateEntityIndexSQL(metadata.RegisterTableName(regName), registerRecorderIndexColumns, false)
}

// CreateInfoRegisterRecorderIndexSQL — тот же индекс у регистра сведений, но
// частичный. У независимого регистра записей с регистратором нет вовсе
// (recorder IS NULL у всей таблицы), и полный индекс по ним был бы чистым
// расходом на каждую запись. Отмена проведения и удаление документа всё равно
// обходят все регистры сведений — по пустому частичному индексу такой обход
// ничего не стоит. Условие `recorder = ?` подразумевает IS NOT NULL, поэтому
// частичный индекс выбирают оба диалекта.
func CreateInfoRegisterRecorderIndexSQL(regName string) string {
	const where = "recorder IS NOT NULL"
	table := metadata.InfoRegTableName(regName)
	key := append(append([]string{}, registerRecorderIndexColumns...), "WHERE "+where)
	return "CREATE INDEX IF NOT EXISTS " + stableIndexName(table, key, false) +
		" ON " + table + " (" + strings.Join(registerRecorderIndexColumns, ", ") + ") WHERE " + where
}

// AddForeignKeySQL объявляет внешний ключ отдельным шагом — для ссылок, не
// поместившихся в CREATE TABLE (см. createTableSQL).
func AddForeignKeySQL(table, col, refTable string) string {
	return "ALTER TABLE " + table + " ADD CONSTRAINT " + ForeignKeyName(table, col, refTable) +
		" FOREIGN KEY (" + col + ") REFERENCES " + refTable + "(id)"
}

// ForeignKeyName — имя ключа, который добавляет AddForeignKeySQL. Имя обязано
// быть устойчивым: по нему проверяется «ключ уже стоит», и оно не должно
// зависеть от того, какая таблица круга создалась первой. Хеш, а не
// «таблица_колонка_fkey», потому что у PostgreSQL имя ограничено 63 БАЙТАМИ,
// а имена объектов конфигурации кириллические, то есть двухбайтовые.
func ForeignKeyName(table, col, refTable string) string {
	sum := sha1.Sum([]byte("fk|" + table + "|" + col + "|" + refTable)) //nolint:gosec // G401/G505: SHA1 берётся для СТАБИЛЬНОГО ИМЕНИ КЛЮЧА, а не для защиты — как в stableIndexName
	return "fk_ob_" + fmt.Sprintf("%x", sum[:6])
}

func stableIndexName(table string, cols []string, unique bool) string {
	return metadata.StableEntityIndexName(table, cols, unique)
}

func CreateTableSQL(d Dialect, e *metadata.Entity) string {
	return createTableSQL(d, e, nil)
}

// createTableSQL умеет ПРОПУСТИТЬ часть внешних ключей: перечисленные в
// deferFK колонки получат ключ отдельным ALTER-ом, когда таблица-цель уже
// создана. Иначе ссылочный круг («Обращение → Заявка → Обращение») не создать
// вовсе: какая-то из таблиц круга неизбежно создаётся первой, и её ключ
// ссылается на ещё не существующую таблицу. Ключи при этом не пропадают —
// откладывается только момент объявления.
func createTableSQL(d Dialect, e *metadata.Entity, deferFK map[string]bool) string {
	var sb strings.Builder
	table := metadata.TableName(e.Name)
	sb.WriteString("CREATE TABLE IF NOT EXISTS ")
	sb.WriteString(table)
	sb.WriteString(" (\n    id ")
	sb.WriteString(d.TypeUUID())
	sb.WriteString(" PRIMARY KEY")
	for _, f := range e.Fields {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.ColumnName(f))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, f))
	}
	// posted flag for documents
	if e.Kind == metadata.KindDocument {
		sb.WriteString(",\n    posted ")
		sb.WriteString(d.TypeBool())
		sb.WriteString(" NOT NULL DEFAULT ")
		sb.WriteString(boolFalseLit(d))
	}
	// foreign key constraints
	for _, f := range e.Fields {
		if f.RefEntity != "" && !deferFK[metadata.ColumnName(f)] {
			sb.WriteString(",\n    FOREIGN KEY (")
			sb.WriteString(metadata.ColumnName(f))
			sb.WriteString(") REFERENCES ")
			sb.WriteString(metadata.TableName(f.RefEntity))
			sb.WriteString("(id)")
		}
	}
	sb.WriteString("\n)")
	return sb.String()
}

func CreateRegisterSQL(d Dialect, reg *metadata.Register) string {
	var sb strings.Builder
	table := metadata.RegisterTableName(reg.Name)
	uuidT := d.TypeUUID()
	sb.WriteString("CREATE TABLE IF NOT EXISTS ")
	sb.WriteString(table)
	sb.WriteString(" (\n    id ")
	sb.WriteString(uuidT)
	sb.WriteString(" PRIMARY KEY,\n    recorder ")
	sb.WriteString(uuidT)
	sb.WriteString(" NOT NULL,\n    recorder_type TEXT NOT NULL,\n    line_number INTEGER NOT NULL DEFAULT 0,\n    period ")
	sb.WriteString(d.TypeTimestamp())
	sb.WriteString(",\n    вид_движения TEXT NOT NULL DEFAULT 'Приход'")
	for _, f := range reg.Dimensions {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.ColumnName(f))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, f))
	}
	for _, f := range reg.Resources {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.ColumnName(f))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, f))
	}
	for _, f := range reg.Attributes {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.ColumnName(f))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, f))
	}
	sb.WriteString("\n)")
	return sb.String()
}

func CreateInfoRegisterSQL(d Dialect, ir *metadata.InfoRegister) string {
	var cols, pkParts []string
	if ir.Periodic {
		cols = append(cols, "period "+d.TypeTimestamp()+" NOT NULL")
		pkParts = append(pkParts, "period")
	}
	for _, f := range ir.Dimensions {
		col := metadata.ColumnName(f)
		cols = append(cols, col+" "+fieldType(d, f)+" NOT NULL")
		pkParts = append(pkParts, col)
	}
	for _, f := range ir.Resources {
		cols = append(cols, metadata.ColumnName(f)+" "+fieldType(d, f))
	}
	// recorder/recorder_type — для записи из проведения документа.
	// без этих колонок Движения.X.Добавить() в info-регистр
	// негде «зацепиться» при перепроведении. NULL допускается — записи
	// могут быть и не от документа (миграция, seed, ручной ввод).
	cols = append(cols, "recorder "+d.TypeUUID(), "recorder_type "+d.TypeText())
	cols = append(cols, "updated_at "+d.TypeTimestamp())
	cols = append(cols, InfoRegEditRevisionColumn+" "+d.TypeText())
	if len(pkParts) > 0 {
		cols = append(cols, "PRIMARY KEY ("+strings.Join(pkParts, ", ")+")")
	}
	return "CREATE TABLE IF NOT EXISTS " + metadata.InfoRegTableName(ir.Name) +
		" (\n    " + strings.Join(cols, ",\n    ") + "\n)"
}

// AddColumnIfMissing adds the column to the table if it doesn't already exist.
//
// The catalog is checked first on both dialects. SQLite has no native "ADD
// COLUMN IF NOT EXISTS". PostgreSQL has, but takes ACCESS EXCLUSIVE on the
// table before it looks at the column: inside `onebase deploy`'s single
// transaction a no-op kept every reader and writer of the table waiting until
// COMMIT, and itself waited for any open transaction of the server (#2867).
// IF NOT EXISTS stays in the ALTER as the guard against a concurrent add.
func (db *DB) AddColumnIfMissing(ctx context.Context, table, col, typ string) error {
	exists, err := db.dialect.ColumnExists(ctx, db, table, col)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if db.sqlDB != nil {
		_, err = db.Exec(ctx, "ALTER TABLE "+quoteIdent(table)+" ADD COLUMN "+quoteIdent(col)+" "+typ)
		return err
	}
	_, err = db.Exec(ctx, "ALTER TABLE "+quoteIdent(table)+" ADD COLUMN IF NOT EXISTS "+quoteIdent(col)+" "+typ)
	return tableLockError(table, err)
}

// createIndexIfNotExists разбирает индексный DDL, который платформа строит
// сама: CREATE [UNIQUE] INDEX IF NOT EXISTS <индекс> ON <таблица> ….
var createIndexIfNotExists = regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+("(?:[^"]|"")+"|[^\s"(]+)\s+ON\s+("(?:[^"]|"")+"|[^\s"(]+)`)

// ensureIndex выполняет CREATE [UNIQUE] INDEX IF NOT EXISTS, только если
// индекса ещё нет.
//
// PostgreSQL берёт SHARE-блокировку таблицы раньше, чем проверяет IF NOT
// EXISTS: даже без изменений команда ждёт каждую открытую транзакцию, которая
// пишет в таблицу, а в транзакции deploy ещё и не пускает писателей до COMMIT
// (#2867). Поэтому сначала каталог. Пропуск ровно повторяет IF NOT EXISTS: на
// PostgreSQL таблица найдена в current_schema() — значит, её же нашёл бы и
// search_path, — и там же есть отношение с именем индекса; на SQLite есть
// индекс с этим именем. Иначе команда выполняется как есть.
func (db *DB) ensureIndex(ctx context.Context, ddl string) error {
	m := createIndexIfNotExists.FindStringSubmatch(ddl)
	if m == nil {
		_, err := db.Exec(ctx, ddl)
		return err
	}
	index, table := catalogIdentName(m[1]), catalogIdentName(m[2])
	var exists bool
	var err error
	if db.IsSQLite() {
		err = db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'index' AND name = ?)`, index).Scan(&exists)
	} else {
		err = db.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			        WHERE n.nspname = current_schema() AND c.relname = $2)
			AND EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			        WHERE n.nspname = current_schema() AND c.relname = $1)`, index, table).Scan(&exists)
	}
	if err != nil {
		return fmt.Errorf("индекс %s: проверка наличия: %w", index, err)
	}
	if exists {
		return nil
	}
	_, err = db.Exec(ctx, ddl)
	return tableLockError(table, err)
}

// EnsureIndex — ensureIndex для служебных схем других пакетов (auth, configdb):
// их проверяет каждый запуск и каждый deploy, а таблицы этих схем пишет
// работающий сервер.
func (db *DB) EnsureIndex(ctx context.Context, ddl string) error {
	return db.ensureIndex(ctx, ddl)
}

// catalogIdentName — имя, под которым идентификатор из текста команды лежит в
// каталоге: кавычки снимаются, без кавычек латиница приводится к нижнему
// регистру, как это делает PostgreSQL (кириллицу он в UTF8 не трогает). Имена,
// которые строит платформа, и так в нижнем регистре; при расхождении проверка
// лишь не найдёт объект, и команда выполнится как раньше.
func catalogIdentName(token string) string {
	if len(token) >= 2 && token[0] == '"' && token[len(token)-1] == '"' {
		return strings.ReplaceAll(token[1:len(token)-1], `""`, `"`)
	}
	b := []byte(token)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// HierarchyColumnsSQL adds parent_id/is_folder columns and an index.
// Now executes against db directly (was returning raw SQL); use db.AddColumnIfMissing.
// logicalTable — логическое имя таблицы (metadata.TableLogical): от него, а не
// от сокращённого tableName, строится имя индекса, чтобы найти индекс, заведённый
// до #1946 под длинным именем.
func (db *DB) AddHierarchyColumns(ctx context.Context, tableName, logicalTable string) error {
	d := db.dialect
	if err := db.AddColumnIfMissing(ctx, tableName, "parent_id", d.TypeUUID()); err != nil {
		return err
	}
	if err := db.AddColumnIfMissing(ctx, tableName, "is_folder", d.TypeBool()+" NOT NULL DEFAULT "+boolFalseLit(d)); err != nil {
		return err
	}
	idx, err := db.indexName(ctx, tableName, "idx_"+logicalTable+"_parent")
	if err != nil {
		return err
	}
	return db.ensureIndex(ctx, "CREATE INDEX IF NOT EXISTS "+idx+" ON "+tableName+" (parent_id)")
}
