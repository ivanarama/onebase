package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
)

type sqliteHeaderMaintenance struct{}

// Import owns FK suspension on its pinned connection. It may migrate headers
// in its transaction, but cannot start a nested table rebuild.
func (db *DB) sqliteImportTx(ctx context.Context) bool {
	s := durableSessionFromContext(ctx, db)
	return HasTx(ctx) && s != nil && s.sqliteConn != nil && s.sqliteImportFKDisabled.Load()
}

// Both the stable-ID planner and the legacy additive pass add nullable columns.
func (db *DB) headerColumnType(ctx context.Context, table string, f metadata.Field) string {
	typ := fieldType(db.dialect, f)
	if db.IsSQLite() && ctx.Value(entityDDLKey{}) == table && metadata.IsSystemRefTarget(f.RefEntity) {
		typ += " REFERENCES _users(id)"
	}
	return typ
}

func (db *DB) withHeaderScope(ctx context.Context, refs []UsersReference, fn func(context.Context) error) (err error) {
	if !db.IsSQLite() || len(refs) == 0 {
		return db.WithTxScope(ctx, fn)
	}
	table, err := db.sqliteHeaderRebuildTable(ctx, refs)
	if err != nil {
		return err
	}
	if table != "" {
		return db.withSQLiteHeaderMaintenance(ctx, table, fn)
	}
	return db.WithTxScope(ctx, fn)
}

func (db *DB) sqliteHeaderRebuildTable(ctx context.Context, refs []UsersReference) (string, error) {
	if len(refs) == 0 {
		return "", nil
	}
	var shadow bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_temp_schema WHERE type IN ('table','view','trigger') AND tbl_name COLLATE NOCASE IN (?, '_users', '_schema_fields'))", refs[0].Table).Scan(&shadow); err != nil {
		return "", err
	}
	if shadow {
		return "", fmt.Errorf("%s: временные объекты SQLite мешают проверке ссылок", refs[0].Table)
	}
	var enabled int
	if err := db.QueryRow(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		return "", err
	}
	if enabled != 1 && !db.sqliteImportTx(ctx) {
		return "", errors.New("SQLite: foreign_keys выключен перед миграцией ссылок на _users")
	}
	// This unlocked read selects the scope only. Recheck under the writer lock.
	plans, err := db.checkHeaderUsersReferences(ctx, refs)
	if err != nil {
		return "", err
	}
	for _, p := range plans {
		if p.State == "missing-fk" {
			if HasTx(ctx) {
				return "", fmt.Errorf("%s: перестройка SQLite требует миграции вне транзакции", p.Reference.Table)
			}
			return p.Reference.Table, nil
		}
	}
	return "", nil
}

// withMigrationLock owns the pinned connection and serializes migration calls.
// DROP TABLE with enforcement on could delete inbound CASCADE children.
func (db *DB) withSQLiteHeaderMaintenance(ctx context.Context, table string, fn func(context.Context) error) (err error) {
	session := durableSessionFromContext(ctx, db)
	if HasTx(ctx) || session == nil || session.sqliteConn == nil {
		return fmt.Errorf("%s: перестройка SQLite требует миграции вне транзакции", table)
	}
	set := func(c context.Context, mode int) error {
		if _, e := session.sqliteConn.ExecContext(c, fmt.Sprintf("PRAGMA foreign_keys=%d", mode)); e != nil {
			return e
		}
		var got int
		if e := session.sqliteConn.QueryRowContext(c, "PRAGMA foreign_keys").Scan(&got); e != nil {
			return e
		}
		if got != mode {
			return fmt.Errorf("SQLite: foreign_keys=%d, ожидалось %d", got, mode)
		}
		return nil
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), durableSessionCleanupTimeout)
		defer cancel()
		if e := set(cleanup, 1); e != nil {
			err = errors.Join(err, e, session.Discard(cleanup))
		}
	}()
	if err = set(ctx, 0); err != nil {
		return err
	}
	return db.WithTxScope(context.WithValue(ctx, sqliteHeaderMaintenance{}, table), func(tx context.Context) error {
		if err := db.lockEntityTable(tx, table); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		var broken int
		if err := db.QueryRow(tx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
			return err
		}
		if broken != 0 {
			return fmt.Errorf("%s: SQLite foreign_key_check обнаружил нарушение", table)
		}
		return tx.Err()
	})
}

// sqlite_schema contains a parsed CREATE statement. Accept only an ordinary
// table with a known name and a closed list of table options. Keep the whole
// definition between the outer delimiters, including nested expressions.
var sqliteHeaderDDL = regexp.MustCompile(`(?is)^CREATE\s+TABLE\s+("[^"]+"|\[[^\]]+\]|[^\s(]+)\s*(\(.*)\)(\s*(?:(?:STRICT|WITHOUT\s+ROWID)(?:\s*,\s*(?:STRICT|WITHOUT\s+ROWID))?)?\s*)$`)

func (db *DB) rebuildUsersHeader(ctx context.Context, plans []UsersReferencePlan) error {
	var constraints []string
	table := plans[0].Reference.Table
	for _, p := range plans {
		if p.State == "missing-fk" {
			constraints = append(constraints, "FOREIGN KEY ("+quoteIdent(p.ActualColumn)+") REFERENCES _users(id)")
		}
	}
	if len(constraints) == 0 {
		return nil
	}
	if ctx.Value(sqliteHeaderMaintenance{}) != table {
		return fmt.Errorf("%s: структура изменилась, повторите миграцию SQLite вне транзакции", table)
	}
	ddl, err := db.tableCreateSQL(ctx, table)
	if err != nil {
		return err
	}
	parts := sqliteHeaderDDL.FindStringSubmatch(ddl)
	if parts == nil || unquoteIdent(parts[1]) != table || strings.Contains(strings.ToUpper(ddl), "AUTOINCREMENT") {
		return fmt.Errorf("%s: неподдерживаемое определение таблицы SQLite", table)
	}
	var cols []string
	rows, err := db.Query(ctx, "SELECT name,hidden FROM pragma_table_xinfo(?) ORDER BY cid", table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var hidden int
		if err := rows.Scan(&name, &hidden); err != nil {
			return err
		}
		if strings.EqualFold(name, "_rowid_") || hidden != 0 {
			return fmt.Errorf("%s.%s: неподдерживаемая колонка SQLite", table, name)
		}
		cols = append(cols, quoteIdent(name))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if !strings.Contains(strings.ToUpper(parts[3]), "WITHOUT") {
		cols = append(cols, "_rowid_")
	}
	objects, err := db.Query(ctx, "SELECT sql FROM sqlite_schema WHERE tbl_name=? AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY rowid", table)
	if err != nil {
		return err
	}
	defer objects.Close()
	var restore []string
	for objects.Next() {
		var sql string
		if err := objects.Scan(&sql); err != nil {
			return err
		}
		restore = append(restore, sql)
	}
	if err := objects.Err(); err != nil {
		return err
	}
	objects.Close()
	tmp := quoteIdent("ob_users_" + uuid.NewString())
	src := quoteIdent(table)
	columns := strings.Join(cols, ",")
	create := "CREATE TABLE " + tmp + " " + parts[2] + ", " + strings.Join(constraints, ", ") + ")" + parts[3]
	if _, err = db.Exec(ctx, create); err != nil {
		return err
	}
	if _, err = db.Exec(ctx, "INSERT INTO "+tmp+" ("+columns+") SELECT "+columns+" FROM "+src); err != nil {
		return err
	}
	// Compare storage classes and bytes, independently of column collations.
	var values []string
	for _, c := range cols {
		values = append(values, "typeof("+c+"), CAST("+c+" AS BLOB)")
	}
	projection := "SELECT " + strings.Join(values, ",") + " FROM "
	var ok bool
	if err = db.QueryRow(ctx, "SELECT (SELECT count(*) FROM "+src+")=(SELECT count(*) FROM "+tmp+") AND NOT EXISTS("+projection+src+" EXCEPT "+projection+tmp+")").Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s: копия строк SQLite отличается от источника", table)
	}
	for _, q := range append([]string{"DROP TABLE " + src, "ALTER TABLE " + tmp + " RENAME TO " + src}, restore...) {
		if _, err = db.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: перестройка SQLite: %w", table, err)
		}
	}
	return nil
}
