package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
)

// toSnakeCase converts CamelCase (including Cyrillic) to snake_case.
// Used to detect and rename columns created by older schema versions.
func toSnakeCase(s string) string {
	runes := []rune(s)
	out := make([]rune, 0, len(runes)+4)
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) && unicode.IsLower(runes[i-1]) {
			out = append(out, '_')
		}
		out = append(out, unicode.ToLower(r))
	}
	return string(out)
}

// renameSnakeCols renames old snake_case columns (e.g. тип_контрагента)
// to the current lowercase style (типконтрагента) if they exist in the table.
// PG-only: uses information_schema. No-op on SQLite (legacy data isn't a concern there).
func (db *DB) renameSnakeCols(ctx context.Context, table string, fields []metadata.Field) error {
	if db.IsSQLite() {
		return nil
	}
	for _, f := range fields {
		newCol := metadata.ColumnName(f)
		oldCol := toSnakeCase(f.Name)
		if oldCol == newCol {
			continue
		}
		// Сбой пробы наличия колонки трактуем как «её нет» и пропускаем поле:
		// разрушительных действий при этом не выполняется.
		var oldExists bool
		if err := db.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2)`,
			table, oldCol).Scan(&oldExists); err != nil || !oldExists {
			continue
		}
		var newExists bool
		if err := db.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2)`,
			table, newCol).Scan(&newExists); err != nil {
			continue
		}
		if newExists {
			// Перенос данных и удаление старой колонки — одна операция по смыслу.
			// Раньше обе ошибки игнорировались: неудачный UPDATE с последующим
			// успешным DROP COLUMN уничтожал единственную копию данных молча.
			// Теперь сбой переноса прерывает миграцию до удаления.
			if _, err := db.Exec(ctx, fmt.Sprintf(
				"UPDATE %s SET %s = %s WHERE %s IS NOT NULL AND %s IS NULL",
				table, newCol, oldCol, oldCol, newCol)); err != nil {
				return fmt.Errorf("перенос данных %s.%s → %s: %w", table, oldCol, newCol, err)
			}
			if _, err := db.Exec(ctx, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", table, oldCol)); err != nil {
				return fmt.Errorf("удаление устаревшей колонки %s.%s: %w", table, oldCol, err)
			}
		} else {
			if _, err := db.Exec(ctx, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s",
				table, oldCol, newCol)); err != nil {
				return fmt.Errorf("переименование %s.%s → %s: %w", table, oldCol, newCol, err)
			}
		}
	}
	return nil
}

// MigrateRegisters creates register tables.
func (db *DB) MigrateRegisters(ctx context.Context, registers []*metadata.Register) error {
	if err := db.CheckLongIdents(ctx, nil, registers, nil, nil); err != nil {
		return err
	}
	d := db.dialect
	for _, reg := range registers {
		if err := db.renameLegacyTable(ctx, metadata.RegisterTableLogical(reg.Name)); err != nil {
			return fmt.Errorf("migrate register %s: %w", reg.Name, err)
		}
		if _, err := db.Exec(ctx, CreateRegisterSQL(d, reg)); err != nil {
			return fmt.Errorf("migrate register %s: %w", reg.Name, err)
		}
		table := metadata.RegisterTableName(reg.Name)
		if err := db.AddColumnIfMissing(ctx, table, "period", d.TypeTimestamp()); err != nil {
			return fmt.Errorf("migrate register %s.period: %w", reg.Name, err)
		}
		allFields := append(append([]metadata.Field{}, reg.Dimensions...), append(reg.Resources, reg.Attributes...)...)
		if err := db.renameLegacyColumns(ctx, table, logicalColumnNames(allFields)); err != nil {
			return fmt.Errorf("migrate register %s: %w", reg.Name, err)
		}
		if err := db.renameSnakeCols(ctx, table, allFields); err != nil {
			return fmt.Errorf("migrate register %s: %w", reg.Name, err)
		}
		if err := db.restructureTable(ctx, table, allFields); err != nil {
			return fmt.Errorf("migrate register %s: %w", reg.Name, err)
		}
		for _, f := range allFields {
			if err := db.AddColumnIfMissing(ctx, table, metadata.ColumnName(f), fieldType(d, f)); err != nil {
				return fmt.Errorf("migrate register %s.%s: %w", reg.Name, f.Name, err)
			}
		}
		if err := db.ensureRegisterIndexes(ctx, reg); err != nil {
			return fmt.Errorf("migrate register %s indexes: %w", reg.Name, err)
		}
		if err := db.syncRegisterTotals(ctx, reg); err != nil {
			return fmt.Errorf("migrate register %s totals: %w", reg.Name, err)
		}
	}
	return nil
}

func (db *DB) ensureRegisterIndexes(ctx context.Context, reg *metadata.Register) error {
	if err := db.ensureIndex(ctx, CreateRegisterPeriodIndexSQL(reg.Name)); err != nil {
		return err
	}
	if sql := CreateRegisterDimPeriodIndexSQL(reg); sql != "" {
		if err := db.ensureIndex(ctx, sql); err != nil {
			return err
		}
	}
	return db.ensureIndex(ctx, CreateRegisterRecorderIndexSQL(reg.Name))
}

// MigrateInfoRegisters creates tables for info registers and дотягивает схему
// существующих таблиц — добавляет недостающие колонки. Так регистры можно
// расширять (добавление periodic, новое измерение / ресурс) без ручной
// миграции БД.
//
// Все изменения одного регистра, включая реструктуризацию колонок и PRIMARY
// KEY, выполняются атомарно. SQLite пересоздаёт таблицу, PostgreSQL меняет
// constraint; разрушительное сужение ключа требует AllowDestructive.
func (db *DB) MigrateInfoRegisters(ctx context.Context, regs []*metadata.InfoRegister) error {
	if err := db.CheckLongIdents(ctx, nil, nil, regs, nil); err != nil {
		return err
	}
	for _, ir := range regs {
		if err := db.WithTxScope(ctx, func(txCtx context.Context) error {
			return db.migrateInfoRegister(txCtx, ir)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) migrateInfoRegister(ctx context.Context, ir *metadata.InfoRegister) error {
	if err := db.validateInfoRegEditRevisionSchema(ctx, ir); err != nil {
		return err
	}
	d := db.dialect
	if err := db.renameLegacyTable(ctx, metadata.InfoRegTableLogical(ir.Name)); err != nil {
		return fmt.Errorf("migrate info register %s: %w", ir.Name, err)
	}
	if _, err := db.Exec(ctx, CreateInfoRegisterSQL(d, ir)); err != nil {
		return fmt.Errorf("migrate info register %s: %w", ir.Name, err)
	}
	table := metadata.InfoRegTableName(ir.Name)
	if err := db.renameLegacyColumns(ctx, table, logicalColumnNames(append(append([]metadata.Field{}, ir.Dimensions...), ir.Resources...))); err != nil {
		return fmt.Errorf("migrate info register %s: %w", ir.Name, err)
	}
	// period колонка для periodic-регистров — может отсутствовать,
	// если в YAML только что добавили `periodic: true`. ALLOW NULL,
	// потому что existing rows иначе не вставить.
	if ir.Periodic {
		if err := db.AddColumnIfMissing(ctx, table, "period", d.TypeTimestamp()); err != nil {
			return fmt.Errorf("migrate info register %s.period: %w", ir.Name, err)
		}
	}
	// Реструктуризация измерений и ресурсов (план 81). Измерения входят в
	// первичный ключ: переименование безопасно, а вот удаление измерения
	// СУБД отклонит — и это правильнее, чем разрушить ключ регистра.
	if err := db.restructureTable(ctx, table, append(append([]metadata.Field{}, ir.Dimensions...), ir.Resources...)); err != nil {
		// Удаление измерения из ключа обычным DROP COLUMN на SQLite невозможно
		// (колонка входит в PRIMARY KEY). Это не сбой: удаление измерения меняет
		// ключ, и его доводит пересоздание таблицы в fixInfoRegPK ниже — с той же
		// защитой плана 81 (без --allow-destructive колонка и данные сохранены).
		if !errors.Is(err, ErrColumnInUniqueIndex) {
			return fmt.Errorf("migrate info register %s: %w", ir.Name, err)
		}
	}
	// Измерения и ресурсы — добавляем если их нет.
	for _, f := range ir.Dimensions {
		if err := db.AddColumnIfMissing(ctx, table, metadata.ColumnName(f), fieldType(d, f)); err != nil {
			return fmt.Errorf("migrate info register %s.%s: %w", ir.Name, f.Name, err)
		}
	}
	if err := db.AddColumnIfMissing(ctx, table, "updated_at", d.TypeTimestamp()); err != nil {
		return fmt.Errorf("migrate info register %s.updated_at: %w", ir.Name, err)
	}
	// recorder/recorder_type для записи из документа.
	if err := db.AddColumnIfMissing(ctx, table, "recorder", d.TypeUUID()); err != nil {
		return fmt.Errorf("migrate info register %s.recorder: %w", ir.Name, err)
	}
	if err := db.AddColumnIfMissing(ctx, table, "recorder_type", d.TypeText()); err != nil {
		return fmt.Errorf("migrate info register %s.recorder_type: %w", ir.Name, err)
	}
	for _, f := range ir.Resources {
		if err := db.AddColumnIfMissing(ctx, table, metadata.ColumnName(f), fieldType(d, f)); err != nil {
			return fmt.Errorf("migrate info register %s.%s: %w", ir.Name, f.Name, err)
		}
	}
	if err := db.AddColumnIfMissing(ctx, table, InfoRegEditRevisionColumn, d.TypeText()); err != nil {
		return fmt.Errorf("migrate info register %s edit revision: %w", ir.Name, err)
	}
	// Backfill before a SQLite PK rebuild so its intersection copy preserves
	// every revision. The enclosing scope rolls back DDL and backfill together.
	if err := db.fillInfoRegEditRevisions(ctx, ir, false); err != nil {
		return err
	}
	// фактический PK таблицы может не
	// совпадать с pkCols(ir) — наследие старого CREATE до того как
	// регистр стал periodic / добавили измерения. SQLite не позволяет
	// ALTER PK, поэтому при mismatch пересоздаём таблицу через
	// CREATE + INSERT SELECT + DROP + RENAME.
	if err := db.fixInfoRegPK(ctx, ir); err != nil {
		return fmt.Errorf("migrate info register %s PK: %w", ir.Name, err)
	}
	// Индекс по регистратору — после fixInfoRegPK: на SQLite смена ключа
	// пересоздаёт таблицу, и построенный раньше индекс ушёл бы вместе со старой.
	if err := db.ensureIndex(ctx, CreateInfoRegisterRecorderIndexSQL(ir.Name)); err != nil {
		return fmt.Errorf("migrate info register %s recorder index: %w", ir.Name, err)
	}
	// Индексы из indexes — тоже после fixInfoRegPK, по той же причине.
	for _, idx := range ir.Indexes {
		cols := make([]string, 0, len(idx.Fields))
		for _, name := range idx.Fields {
			col, ok := metadata.InfoRegisterIndexColumn(ir, name)
			if !ok {
				return fmt.Errorf("migrate info register %s: index references unknown field %s", ir.Name, name)
			}
			cols = append(cols, col)
		}
		if err := db.ensureIndex(ctx, CreateEntityIndexSQL(table, cols, false)); err != nil {
			return fmt.Errorf("migrate info register %s index: %w", ir.Name, err)
		}
	}
	return nil
}

// fixInfoRegPK сверяет фактический PRIMARY KEY таблицы регистра сведений
// с ожидаемым (pkCols(ir)). При несовпадении пересоздаёт таблицу с
// правильным PK, копируя данные. Безопасно если в существующих строках
// нет дубликатов по новому ключу — иначе INSERT упадёт с UNIQUE constraint,
// и пользователь должен будет разобраться с дубликатами.
func (db *DB) fixInfoRegPK(ctx context.Context, ir *metadata.InfoRegister) error {
	switch db.dialect.Name() {
	case "sqlite":
		return db.fixInfoRegPKSQLite(ctx, ir)
	case "postgres":
		return db.fixInfoRegPKPostgres(ctx, ir)
	default:
		return nil
	}
}

func (db *DB) fixInfoRegPKSQLite(ctx context.Context, ir *metadata.InfoRegister) error {
	table := metadata.InfoRegTableName(ir.Name)

	// Снимаем фактический PK.
	rows, err := db.Query(ctx, "PRAGMA table_info("+sqliteIdent(table)+")")
	if err != nil {
		return err
	}
	type pkCol struct {
		name string
		pos  int
	}
	var actual []pkCol
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if pk > 0 {
			actual = append(actual, pkCol{name: name, pos: pk})
		}
	}
	rows.Close()
	// Сортируем по pos
	for i := 1; i < len(actual); i++ {
		for j := i; j > 0 && actual[j-1].pos > actual[j].pos; j-- {
			actual[j-1], actual[j] = actual[j], actual[j-1]
		}
	}

	expected := pkCols(ir)
	if len(actual) == len(expected) {
		match := true
		for i := range actual {
			if actual[i].name != expected[i] {
				match = false
				break
			}
		}
		if match {
			return nil
		}
	}

	// PK mismatch — rebuild.
	d := db.dialect
	tmp := table + "_new"

	// CREATE + INSERT SELECT + DROP + RENAME — в одной транзакции: без неё обрыв
	// между DROP <table> и RENAME <tmp> оставлял базу вовсе без таблицы регистра,
	// и повторный прогон её не восстанавливал (#616). Тот же урок, что у
	// retypeSQLite. Пропуск пересоздания (нет разрешения на потерю колонки) тоже
	// проходит через откат транзакции — sentinel errSkipInfoRegRebuild.
	err = db.WithTxScope(ctx, func(ctx context.Context) error {
		if _, err := db.Exec(ctx, "DROP TABLE IF EXISTS "+sqliteIdent(tmp)); err != nil {
			return err
		}
		createSQL := CreateInfoRegisterSQL(d, ir)
		// Подменяем имя таблицы на _new
		createSQL = strings.Replace(createSQL, "CREATE TABLE IF NOT EXISTS "+table, "CREATE TABLE "+tmp, 1)
		if _, err := db.Exec(ctx, createSQL); err != nil {
			return err
		}

		oldCols, err := tableColumnNames(ctx, db, table)
		if err != nil {
			return err
		}
		newCols, err := tableColumnNames(ctx, db, tmp)
		if err != nil {
			return err
		}
		newSet := make(map[string]bool, len(newCols))
		for _, c := range newCols {
			newSet[c] = true
		}
		// Пересоздание копирует лишь пересечение колонок. Колонки, которых нет в
		// новой таблице (удалённое измерение), пропали бы вместе с данными. Для
		// регистра сведений измерения входят в PK, поэтому удаление измерения
		// ВСЕГДА даёт mismatch и попадало сюда, а restructureTable выше уже отложил
		// этот ChangeDrop как разрушительный — колонка осталась осиротевшей. Без
		// --allow-destructive пересоздание тихо доводило удаление до конца, теряя
		// данные. Поэтому: если rebuild уронил бы колонки, а разрешения нет, —
		// откатываемся и оставляем таблицу как есть (смена ключа тоже требует
		// --allow-destructive).
		var common, dropped []string
		for _, c := range oldCols {
			if newSet[c] {
				common = append(common, c)
			} else {
				dropped = append(dropped, c)
			}
		}
		if len(dropped) > 0 && !db.schemaOpts.AllowDestructive {
			return errSkipInfoRegRebuild
		}

		if len(common) > 0 {
			copySQL := fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s",
				sqliteIdent(tmp),
				strings.Join(common, ", "),
				strings.Join(common, ", "),
				sqliteIdent(table))
			if _, err := db.Exec(ctx, copySQL); err != nil {
				return i18nerr.Wrapf(err, "copy data (возможно дубликаты по новому PK)")
			}
		}
		if _, err := db.Exec(ctx, "DROP TABLE "+sqliteIdent(table)); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "ALTER TABLE "+sqliteIdent(tmp)+" RENAME TO "+sqliteIdent(table)); err != nil {
			return err
		}
		return nil
	})
	if errors.Is(err, errSkipInfoRegRebuild) {
		storageLog().Warn("смена ключа регистра сведений отложена: требует --allow-destructive; колонка и данные сохранены",
			"регистр", ir.Name)
		return nil
	}
	return err
}

// errSkipInfoRegRebuild — внутренний сигнал: пересоздание таблицы регистра
// сведений уронило бы колонку с данными, а --allow-destructive не задан.
// Пробрасывается наружу транзакции, чтобы её откатить, и там гасится.
var errSkipInfoRegRebuild = errors.New("info register rebuild skipped: destructive")

// tableColumnNames возвращает имена колонок таблицы в порядке их объявления.
func tableColumnNames(ctx context.Context, db *DB, table string) ([]string, error) {
	rows, err := db.Query(ctx, "PRAGMA table_info("+sqliteIdent(table)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func (db *DB) fixInfoRegPKPostgres(ctx context.Context, ir *metadata.InfoRegister) error {
	table := metadata.InfoRegTableName(ir.Name)
	expected := pkCols(ir)
	actual, _, err := db.pgPrimaryKey(ctx, table)
	if err != nil {
		return err
	}
	if stringSlicesEqual(actual, expected) {
		return nil
	}

	return db.WithTxScope(ctx, func(txCtx context.Context) error {
		actual, constraint, err := db.pgPrimaryKey(txCtx, table)
		if err != nil {
			return err
		}
		if stringSlicesEqual(actual, expected) {
			return nil
		}
		// Removing a column from the primary key is part of removing an info
		// register dimension (or periodicity). restructureTable deliberately
		// keeps the physical column when destructive changes are not allowed;
		// keep the old key as well. Otherwise PostgreSQL would silently narrow
		// the key while the column and its data stayed behind, so two rows that
		// differ only by the retained dimension could no longer be stored.
		if !db.schemaOpts.AllowDestructive && primaryKeyDropsColumns(actual, expected) {
			storageLog().Warn("смена ключа регистра сведений отложена: требует --allow-destructive; колонка и данные сохранены",
				"регистр", ir.Name)
			return nil
		}
		if len(expected) > 0 {
			if err := db.pgEnsurePKColumnsUsable(txCtx, table, expected); err != nil {
				return err
			}
		}
		if constraint != "" {
			if _, err := db.Exec(txCtx, "ALTER TABLE "+pgQuoteIdent(table)+" DROP CONSTRAINT "+pgQuoteIdent(constraint)); err != nil {
				return err
			}
		}
		if len(expected) == 0 {
			return nil
		}
		for _, col := range expected {
			if _, err := db.Exec(txCtx, "ALTER TABLE "+pgQuoteIdent(table)+" ALTER COLUMN "+pgQuoteIdent(col)+" SET NOT NULL"); err != nil {
				return err
			}
		}
		_, err = db.Exec(txCtx, "ALTER TABLE "+pgQuoteIdent(table)+" ADD CONSTRAINT "+
			pgQuoteIdent(metadata.SQLIdent(table+"_pkey"))+" PRIMARY KEY ("+pgIdentList(expected)+")")
		return err
	})
}

func primaryKeyDropsColumns(actual, expected []string) bool {
	wanted := make(map[string]struct{}, len(expected))
	for _, col := range expected {
		wanted[col] = struct{}{}
	}
	for _, col := range actual {
		if _, ok := wanted[col]; !ok {
			return true
		}
	}
	return false
}

func (db *DB) pgPrimaryKey(ctx context.Context, table string) ([]string, string, error) {
	rows, err := db.Query(ctx, `
		SELECT c.conname, a.attname
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		JOIN unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE
		JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = k.attnum
		WHERE c.contype = 'p' AND n.nspname = current_schema() AND t.relname = $1
		ORDER BY k.ord`, table)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var cols []string
	var constraint string
	for rows.Next() {
		var name, col string
		if err := rows.Scan(&name, &col); err != nil {
			return nil, "", err
		}
		if constraint == "" {
			constraint = name
		}
		cols = append(cols, col)
	}
	return cols, constraint, rows.Err()
}

func (db *DB) pgEnsurePKColumnsUsable(ctx context.Context, table string, cols []string) error {
	qtable := pgQuoteIdent(table)
	nullChecks := make([]string, len(cols))
	for i, col := range cols {
		nullChecks[i] = pgQuoteIdent(col) + " IS NULL"
	}
	var hasNull bool
	if err := db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+qtable+" WHERE "+strings.Join(nullChecks, " OR ")+")").Scan(&hasNull); err != nil {
		return err
	}
	if hasNull {
		return i18nerr.Errorf("existing rows contain NULL in new primary key columns (%s)", strings.Join(cols, ", "))
	}

	pkColsSQL := pgIdentList(cols)
	var hasDuplicates bool
	dupSQL := "SELECT EXISTS (SELECT 1 FROM (SELECT " + pkColsSQL + " FROM " + qtable +
		" GROUP BY " + pkColsSQL + " HAVING COUNT(*) > 1 LIMIT 1) d)"
	if err := db.QueryRow(ctx, dupSQL).Scan(&hasDuplicates); err != nil {
		return err
	}
	if hasDuplicates {
		return i18nerr.Errorf("existing rows contain duplicates by new primary key (%s)", strings.Join(cols, ", "))
	}
	return nil
}

func pgIdentList(cols []string) string {
	out := make([]string, len(cols))
	for i, col := range cols {
		out[i] = pgQuoteIdent(col)
	}
	return strings.Join(out, ", ")
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Migrate applies CREATE TABLE and ADD COLUMN IF NOT EXISTS for all entities.
func (db *DB) Migrate(ctx context.Context, entities []*metadata.Entity) error {
	return db.withMigrationLock(ctx, func(ctx context.Context) error { return db.migrateEntities(ctx, entities) })
}

func (db *DB) migrateEntities(ctx context.Context, entities []*metadata.Entity) error {
	// Read-only preflight precedes every service table, DDL and field-map write.
	if err := db.CheckLongIdents(ctx, entities, nil, nil, nil); err != nil {
		return err
	}
	if err := db.CheckEntityIndexIdentity(ctx, entities); err != nil {
		return err
	}
	for _, e := range entities {
		if _, err := desiredEntityIndexes(e); err != nil {
			return err
		}
		if err := db.guardEntityColumnChanges(ctx, e); err != nil {
			return err
		}
	}
	// A malformed adoption must fail before any migration writes as well.
	if len(db.schemaOpts.AdoptIndexes) > 0 {
		if _, _, err := db.planEntityIndexes(ctx, entities, db.schemaOpts.AdoptIndexes); err != nil {
			return err
		}
	}
	// PostgreSQL headers referencing _users prepare their legacy names inside
	// the per-source transaction below, so FK refusal rolls those changes back.
	legacyEntities := entities
	if db.IsPostgres() {
		legacyEntities = make([]*metadata.Entity, 0, len(entities))
		for _, e := range entities {
			if len(headerUsersReferences(e)) == 0 {
				legacyEntities = append(legacyEntities, e)
			}
		}
	}
	// Repeat under writer/table locks, before any rename or setup DDL.
	if err := db.prepareEntityLegacyIdents(ctx, legacyEntities); err != nil {
		return err
	}
	d := db.dialect
	if err := db.EnsureSeqTable(ctx); err != nil {
		return fmt.Errorf("migrate: sequences table: %w", err)
	}
	if err := db.EnsureNumeratorSchema(ctx); err != nil {
		return fmt.Errorf("migrate: numerators table: %w", err)
	}
	needFTSBackfill, err := db.EnsureFullTextSchema(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// История переходов между этапами (план 121). Стоит здесь, а не только
	// поимённо в командах: от этой таблицы зависит запись объекта, у которого
	// объявлен блок `stages`, — ровно как от таблицы нумераторов и от FTS.
	// Список ручных вызовов Ensure*Schema по командам пополнять забывают, и
	// компилятор об этом молчит; путь через Migrate забыть нельзя.
	if err := db.EnsureStageHistorySchema(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	ordered, cyclicFK := orderByDependency(entities)
	// В SQLite ссылка на ещё не созданную таблицу в CREATE TABLE допустима:
	// внешние ключи там проверяются при изменении данных, а к тому моменту
	// созданы уже все таблицы. PostgreSQL требует цель немедленно — там ключ,
	// замыкающий круг, объявляется отдельным ALTER-ом ниже.
	if d.Name() == "sqlite" {
		cyclicFK = nil
	}
	deferFK := deferredFKColumns(cyclicFK)
	// Отказы преконтроля уникальности КОПЯТСЯ, а не прерывают цикл (#1080, #1105).
	//
	// Раньше первый же объект с пустыми кодами уносил всю миграцию: `Контрагент`
	// стоит в порядке зависимостей раньше документов, и после выхода из цикла ни
	// одна таблица за ним схему не получала. Дальше начиналось то, ради чего эта
	// проверка и существует: `onebase renumber` не мог прочитать отставшие
	// объекты и пропускал их, лечение шло кругами «дозаполнили → перезапустили →
	// догнали → дозаполнили», а пользователь лаунчера видел девять «нельзя
	// обработать» на объектах, с которыми всё в порядке.
	//
	// Отсрочка меняет ровно это: схема доводится до конца по всем объектам, а
	// отказ возвращается один раз и сразу со всеми виновниками. Ошибкой миграция
	// быть не перестаёт — база с невыполненным предусловием по-прежнему не
	// стартует, но один прогон renumber теперь видит всё и лечит всё.
	for _, e := range ordered {
		if err := db.migrateEntityTables(ctx, e, deferFK[e.Name]); err != nil {
			return err
		}
	}
	// Ключи круга создаются только после всех таблиц.
	if err := db.ensureCycleFKs(ctx, cyclicFK); err != nil {
		return err
	}

	// Отказ возвращается здесь: схема уже приведена к конфигурации целиком —
	// ровно то, что нужно renumber, — но данных мы больше не касаемся. Идти
	// дальше и заводить предопределённые элементы на базе, которая всё равно не
	// стартует, незачем: это сделает первая же удачная миграция.
	if err := db.reconcileEntityIndexes(ctx, entities); err != nil {
		return err
	}
	if err := db.SyncAllPredefined(ctx, entities); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Первичное наполнение полнотекстового индекса (план 82). Схема заводится в
	// начале Migrate, но наполнять её можно только сейчас — таблицы объектов
	// созданы. Инкрементально индекс пишется при каждой записи, поэтому backfill
	// нужен ровно один раз: при обновлении платформы на базе, где данные уже
	// есть. Без него строка поиска работает, но не находит ничего, и понять
	// это можно только догадавшись выполнить `onebase reindex`.
	//
	// Признак берётся из отметки в _settings, а не из «таблицы не было»:
	// наполнение идёт вне транзакции, и обрыв посреди него оставлял пустую
	// таблицу, которая при следующем запуске выглядела как уже наполненная
	// (#615, см. ftsBackfillDoneKey). Отметку ставит сама RebuildFullTextIndex,
	// и только дойдя до конца.
	if needFTSBackfill {
		if _, err := db.RebuildFullTextIndex(ctx, entities, 0, nil); err != nil {
			return fmt.Errorf("migrate: первичное наполнение полнотекстового индекса: %w", err)
		}
	}
	return nil
}

// migrateEntityTables приводит таблицу сущности и её табличных частей к
// конфигурации одной транзакцией (savepoint'ом внутри чужой).
//
// На PostgreSQL сначала идёт пробный прогон без блокировок (schema_probe.go).
// Сущности, которой менять нечего, его достаточно: её таблицы остаются
// доступны работающему серверу, даже когда миграция — часть долгой транзакции
// deploy (#2867). Встретив изменение схемы, пробный прогон откатывается, и
// миграция идёт прежним порядком: блокировка таблицы, повтор проверок под ней,
// DDL. Поэтому ни одна команда, меняющая схему сущности, не выполняется без
// этой блокировки — как и раньше.
func (db *DB) migrateEntityTables(ctx context.Context, e *metadata.Entity, deferFK map[string]bool) error {
	if db.IsPostgres() {
		if done, err := db.migrateEntityWithoutLocks(ctx, e, deferFK); done {
			return err
		}
	}
	return db.WithTxScope(ctx, func(ctx context.Context) error {
		return db.migrateEntityScope(ctx, e, deferFK, true)
	})
}

// migrateEntityWithoutLocks — пробный прогон миграции сущности. done=true —
// результат окончательный: сущности менять было нечего (err=nil) или миграция
// отказала (err). done=false — нужно изменение схемы; прогон откатан целиком.
func (db *DB) migrateEntityWithoutLocks(ctx context.Context, e *metadata.Entity, deferFK map[string]bool) (bool, error) {
	probeCtx, probe := withSchemaProbe(ctx)
	err := db.WithTxScope(probeCtx, func(ctx context.Context) error {
		if err := db.migrateEntityScope(ctx, e, deferFK, false); err != nil {
			return err
		}
		if probe.changeNeeded {
			return errSchemaChangeNeeded
		}
		return nil
	})
	if probe.changeNeeded {
		return false, nil
	}
	if err == nil {
		for _, fn := range probe.kept {
			fn()
		}
	}
	return true, err
}

// migrateEntityScope — миграция одной сущности. lock=false — пробный прогон:
// таблицы не блокируются заранее, а первая же команда, меняющая схему,
// прерывает прогон (см. migrateEntityTables).
func (db *DB) migrateEntityScope(ctx context.Context, e *metadata.Entity, deferFK map[string]bool, lock bool) error {
	d := db.dialect
	table := metadata.TableName(e.Name)
	var usersRefs []UsersReference
	if db.IsPostgres() {
		usersRefs = headerUsersReferences(e)
		if lock {
			if err := db.lockHeaderUsersTarget(ctx, usersRefs); err != nil {
				return err
			}
		}
		if len(usersRefs) > 0 {
			// Nested preparation retains its locks in this header scope.
			// Both legacy DDL/map writes and FK DDL commit together.
			if err := db.prepareEntityLegacyIdents(ctx, []*metadata.Entity{e}); err != nil {
				return err
			}
		}
	}
	exists, err := db.TableExists(ctx, table)
	if err != nil {
		return err
	}
	var before []EntityIndexDefinition
	if exists {
		if lock {
			if err := db.lockEntityTable(ctx, table); err != nil {
				return err
			}
		}
		if err := db.CheckEntityIndexIdentity(ctx, []*metadata.Entity{e}); err != nil {
			return err
		}
		if err := db.guardEntityColumnChanges(ctx, e); err != nil {
			return err
		}
		before, err = db.readEntityIndexes(ctx, table)
		if err != nil {
			return err
		}
	}
	if len(usersRefs) > 0 {
		// Validate legacy values before rename/retype can expose them in a
		// driver conversion error. No data repair is implicit in migration.
		if _, err := db.checkHeaderUsersReferences(ctx, usersRefs); err != nil {
			return err
		}
	}
	ctx = context.WithValue(ctx, entityDDLKey{}, table)
	if _, err := db.Exec(ctx, createTableSQL(d, e, deferFK)); err != nil {
		return fmt.Errorf("migrate %s: %w", e.Name, err)
	}
	if err := db.EnsurePredefinedColumns(ctx, []*metadata.Entity{e}); err != nil {
		return fmt.Errorf("migrate: predefined columns: %w", err)
	}
	if e.Kind == metadata.KindDocument {
		if err := db.AddColumnIfMissing(ctx, table, "posted", d.TypeBool()+" NOT NULL DEFAULT "+boolFalseLit(d)); err != nil {
			return fmt.Errorf("migrate %s.posted: %w", e.Name, err)
		}
	}
	if err := db.renameSnakeCols(ctx, table, e.Fields); err != nil {
		return fmt.Errorf("migrate %s: %w", e.Name, err)
	}
	// Реструктуризация (план 81) идёт ДО добавления колонок: иначе
	// переименованное поле успело бы завести новую пустую колонку, и
	// переименовывать было бы уже не во что.
	if err := db.restructureEntityTable(ctx, e); err != nil {
		return fmt.Errorf("migrate %s: %w", e.Name, err)
	}
	for _, f := range e.Fields {
		if err := db.AddColumnIfMissing(ctx, table, metadata.ColumnName(f), fieldType(d, f)); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", e.Name, f.Name, err)
		}
	}
	if len(usersRefs) > 0 {
		if err := db.ensureHeaderUsersReferences(ctx, usersRefs); err != nil {
			return err
		}
	}
	if err := db.AddColumnIfMissing(ctx, table, "deletion_mark", d.TypeBool()+" NOT NULL DEFAULT "+boolFalseLit(d)); err != nil {
		return fmt.Errorf("migrate %s.deletion_mark: %w", e.Name, err)
	}
	// _version — счётчик ревизий для оптимистических блокировок.
	// Инкрементируется в Upsert при каждом UPDATE. UpsertVersioned
	// сравнивает с ожидаемым значением и возвращает ErrVersionConflict,
	// если кто-то опередил. BIGINT работает на обоих диалектах: в PG —
	// нативный, в SQLite — через INTEGER affinity.
	if err := db.AddColumnIfMissing(ctx, table, "_version", "BIGINT NOT NULL DEFAULT 1"); err != nil {
		return fmt.Errorf("migrate %s._version: %w", e.Name, err)
	}
	if e.Hierarchical {
		if err := db.AddHierarchyColumns(ctx, table, metadata.TableLogical(e.Name)); err != nil {
			return fmt.Errorf("migrate %s hierarchy: %w", e.Name, err)
		}
	}
	if err := db.checkPreservedEntityIndexes(ctx, table, before); err != nil {
		return err
	}
	if err := db.ensureStageIndex(ctx, e); err != nil {
		return err
	}
	for _, tp := range e.TableParts {
		if _, err := db.Exec(ctx, CreateTablePartSQL(d, e, tp)); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", e.Name, tp.Name, err)
		}
		tpTable := metadata.TablePartTableName(e.Name, tp.Name)
		if err := db.restructureTable(ctx, tpTable, tp.Fields); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", e.Name, tp.Name, err)
		}
		for _, f := range tp.Fields {
			if err := db.AddColumnIfMissing(ctx, tpTable, metadata.ColumnName(f), fieldType(d, f)); err != nil {
				return fmt.Errorf("migrate %s.%s.%s: %w", e.Name, tp.Name, f.Name, err)
			}
		}
		if err := db.ensureIndex(ctx, CreateTablePartParentIndexSQL(e.Name, tp.Name)); err != nil {
			return fmt.Errorf("migrate %s.%s parent index: %w", e.Name, tp.Name, err)
		}
	}
	return nil
}

func entityIndexColumns(e *metadata.Entity, idx metadata.IndexSpec) ([]string, error) {
	cols := make([]string, 0, len(idx.Fields))
	for _, name := range idx.Fields {
		var found *metadata.Field
		for i := range e.Fields {
			if e.Fields[i].Name == name {
				found = &e.Fields[i]
				break
			}
		}
		if found == nil {
			return nil, fmt.Errorf("index references unknown field %s", name)
		}
		cols = append(cols, metadata.ColumnName(*found))
	}
	return cols, nil
}

// refCycleFK — ссылка, которую нельзя объявить прямо в CREATE TABLE: она
// замыкает круг, и таблица-цель к моменту создания таблицы-источника ещё не
// существует.
type refCycleFK struct {
	Entity string
	Column string
	Ref    string
}

// orderByDependency sorts entities so referenced entities come before referencing ones.
//
// Вторым значением возвращает ссылки, которые порядком закрыть НЕЛЬЗЯ. В круге
// «Обращение ссылается на Заявку, Заявка на Обращение» какая-то из таблиц
// создаётся первой, и её внешний ключ указывает на ещё не созданную. Прежний
// обход помечал сущность посещённой ДО спуска в её ссылки, поэтому круг молча
// давал неверный порядок: на PostgreSQL миграция падала на первой же таблице
// круга («relation "заявка" does not exist»), на SQLite проходила — там ссылка
// на несуществующую таблицу в CREATE TABLE допустима. Теперь круг не
// скрывается, а называется: порядок верен для всего остального, а ключи круга
// Migrate доводит отдельным ALTER-ом.
func orderByDependency(entities []*metadata.Entity) ([]*metadata.Entity, []refCycleFK) {
	byName := make(map[string]*metadata.Entity, len(entities))
	for _, e := range entities {
		byName[e.Name] = e
	}
	// inProgress — сущности текущей ветки обхода: ссылка в такую и есть круг.
	inProgress := make(map[string]bool, len(entities))
	done := make(map[string]bool, len(entities))
	var result []*metadata.Entity
	var cycles []refCycleFK
	var visit func(e *metadata.Entity)
	visit = func(e *metadata.Entity) {
		inProgress[e.Name] = true
		for _, f := range e.Fields {
			if f.RefEntity == "" || f.RefEntity == e.Name {
				// Ссылка на себя (иерархия, «родитель») допустима в CREATE TABLE
				// на обоих диалектах — откладывать нечего.
				continue
			}
			target := byName[f.RefEntity]
			if target == nil {
				// Цель мигрирует не здесь (служебные таблицы вроде _users):
				// порядком сущностей она не управляется.
				continue
			}
			if done[f.RefEntity] {
				continue
			}
			if inProgress[f.RefEntity] {
				// Ссылка в сущность текущей ветки обхода — круг.
				cycles = append(cycles, refCycleFK{Entity: e.Name, Column: metadata.ColumnName(f), Ref: f.RefEntity})
				continue
			}
			visit(target)
		}
		inProgress[e.Name] = false
		done[e.Name] = true
		result = append(result, e)
	}
	for _, e := range entities {
		if !done[e.Name] {
			visit(e)
		}
	}
	return result, cycles
}

// deferredFKColumns группирует отложенные ключи по сущности: createTableSQL
// спрашивает про колонки одной таблицы.
func deferredFKColumns(fks []refCycleFK) map[string]map[string]bool {
	if len(fks) == 0 {
		return nil
	}
	byEntity := make(map[string]map[string]bool, len(fks))
	for _, fk := range fks {
		cols := byEntity[fk.Entity]
		if cols == nil {
			cols = make(map[string]bool, 1)
			byEntity[fk.Entity] = cols
		}
		cols[fk.Column] = true
	}
	return byEntity
}

// ensureCycleFKs доводит отложенные ключи до базы. Идемпотентно: миграция идёт
// при каждом запуске, а ADD CONSTRAINT IF NOT EXISTS в PostgreSQL нет.
func (db *DB) ensureCycleFKs(ctx context.Context, fks []refCycleFK) error {
	if len(fks) == 0 {
		return nil
	}
	// Проверка и ALTER принадлежат одной транзакции и одной блокировке.
	// Блокируем все участвующие таблицы в едином порядке (AdvisoryXactLock
	// сортирует ключи), в том числе цели: другой обход того же круга может
	// отложить противоположную ссылку. Блокировки освобождаются после commit.
	return db.WithTxScope(ctx, func(txCtx context.Context) error {
		var schema string
		if err := db.QueryRow(txCtx, "SELECT current_schema()").Scan(&schema); err != nil {
			return err
		}
		keys := make([]string, 0, 2*len(fks))
		for _, fk := range fks {
			for _, table := range []string{metadata.TableName(fk.Entity), metadata.TableName(fk.Ref)} {
				keys = append(keys, fmt.Sprintf("migrate-cycle-fk:%q.%q", schema, table))
			}
		}
		if err := db.AdvisoryXactLock(txCtx, keys); err != nil {
			return err
		}
		for _, fk := range fks {
			table := metadata.TableName(fk.Entity)
			ref := metadata.TableName(fk.Ref)
			exists, err := db.foreignKeyExists(txCtx, table, ForeignKeyName(table, fk.Column, ref))
			if err != nil {
				return fmt.Errorf("migrate %s.%s: %w", fk.Entity, fk.Column, err)
			}
			if exists {
				continue
			}
			if _, err := db.Exec(txCtx, AddForeignKeySQL(table, fk.Column, ref)); err != nil {
				return fmt.Errorf("migrate %s.%s: %w", fk.Entity, fk.Column, err)
			}
		}
		return nil
	})
}

// foreignKeyExists — запрос PostgreSQL: откладывать ключи приходится только
// там (см. Migrate), на SQLite эта ветка не выполняется.
func (db *DB) foreignKeyExists(ctx context.Context, table, name string) (bool, error) {
	var exists bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.table_constraints
		   WHERE constraint_schema = current_schema() AND table_name = $1 AND constraint_name = $2)`,
		table, name).Scan(&exists)
	return exists, err
}
