package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/shopspring/decimal"
)

// EnsureAccountsTable creates the _accounts table for storing chart of accounts data.
func (db *DB) EnsureAccountsTable(ctx context.Context) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS _accounts (
    plan   TEXT NOT NULL,
    code   TEXT NOT NULL,
    name   TEXT,
    kind   TEXT NOT NULL DEFAULT 'active_passive',
    parent TEXT,
    PRIMARY KEY (plan, code)
)`)
	if err != nil {
		return err
	}
	return db.AddColumnIfMissing(ctx, "_accounts", "off_balance", db.dialect.TypeBool()+" NOT NULL DEFAULT "+boolFalseLit(db.dialect))
}

// SyncAccounts upserts all accounts from a ChartOfAccounts into _accounts.
func (db *DB) SyncAccounts(ctx context.Context, charts []*metadata.ChartOfAccounts) error {
	for _, chart := range charts {
		for _, a := range chart.Accounts {
			_, err := db.Exec(ctx,
				`INSERT INTO _accounts (plan, code, name, kind, parent, off_balance)
				 VALUES ($1,$2,$3,$4,$5,$6)
				 ON CONFLICT (plan, code) DO UPDATE SET name=EXCLUDED.name, kind=EXCLUDED.kind, parent=EXCLUDED.parent, off_balance=EXCLUDED.off_balance`,
				chart.Name, a.Code, a.Name, a.Kind, nullStr(a.Parent), a.OffBalance,
			)
			if err != nil {
				return fmt.Errorf("sync accounts %s.%s: %w", chart.Name, a.Code, err)
			}
		}
	}
	return nil
}

// GetAccounts returns all accounts for a given plan, ordered by code.
func (db *DB) GetAccounts(ctx context.Context, plan string) ([]map[string]any, error) {
	rows, err := db.Query(ctx,
		`SELECT code, name, kind, parent, off_balance FROM _accounts WHERE plan=$1 ORDER BY code`,
		plan,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []map[string]any
	for rows.Next() {
		var code, name, kind string
		var parent *string
		var offBalance bool
		if err := rows.Scan(&code, &name, &kind, &parent, &offBalance); err != nil {
			return nil, err
		}
		row := map[string]any{"code": code, "name": name, "kind": kind, "off_balance": offBalance}
		if parent != nil {
			row["parent"] = *parent
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// MigrateAccountRegisters creates акк_<name> tables for all account registers.
func (db *DB) MigrateAccountRegisters(ctx context.Context, regs []*metadata.AccountRegister) error {
	if err := db.CheckLongIdents(ctx, nil, nil, nil, regs); err != nil {
		return err
	}
	for _, ar := range regs {
		if err := db.migrateAccountReg(ctx, ar); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) migrateAccountReg(ctx context.Context, ar *metadata.AccountRegister) error {
	d := db.dialect
	table := metadata.AccountRegTableName(ar.Name)
	if err := db.renameLegacyTable(ctx, metadata.AccountRegTableLogical(ar.Name)); err != nil {
		return fmt.Errorf("migrate account register %s: %w", ar.Name, err)
	}
	var sb strings.Builder
	sb.WriteString("CREATE TABLE IF NOT EXISTS ")
	sb.WriteString(table)
	sb.WriteString(" (\n    id ")
	sb.WriteString(d.TypeUUID())
	sb.WriteString(" PRIMARY KEY,\n    period ")
	sb.WriteString(d.TypeTimestamp())
	sb.WriteString(" NOT NULL,\n    регистратор ")
	sb.WriteString(d.TypeUUID())
	sb.WriteString(" NOT NULL,\n    регистратор_тип TEXT NOT NULL,\n    счётдт TEXT,\n    счёткт TEXT")
	for _, r := range ar.Resources {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.ColumnName(r))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, r))
	}
	for i, s := range ar.Subconto {
		sb.WriteString(",\n    ")
		sb.WriteString(metadata.SubcontoColumn(i + 1))
		sb.WriteString(" ")
		sb.WriteString(fieldType(d, s))
	}
	sb.WriteString("\n)")
	if _, err := db.Exec(ctx, sb.String()); err != nil {
		return fmt.Errorf("migrate account register %s: %w", ar.Name, err)
	}
	if err := db.allowEmptyAccountSide(ctx, table); err != nil {
		return fmt.Errorf("migrate account register %s debit/credit: %w", ar.Name, err)
	}
	if err := db.renameLegacyColumns(ctx, table, logicalColumnNames(ar.Resources)); err != nil {
		return fmt.Errorf("migrate account register %s: %w", ar.Name, err)
	}
	low := strings.ToLower(ar.Name)
	for _, ix := range []struct{ suffix, cols string }{
		{"_dt", "счётдт, period"},
		{"_kt", "счёткт, period"},
		{"_reg", "регистратор"},
	} {
		name, err := db.indexName(ctx, table, "idx_"+low+ix.suffix)
		if err != nil {
			return fmt.Errorf("migrate account register %s index: %w", ar.Name, err)
		}
		if _, err := db.Exec(ctx, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", name, table, ix.cols)); err != nil {
			return fmt.Errorf("migrate account register %s index: %w", ar.Name, err)
		}
	}
	for _, r := range ar.Resources {
		if err := db.AddColumnIfMissing(ctx, table, metadata.ColumnName(r), fieldType(d, r)); err != nil {
			return fmt.Errorf("migrate account register %s.%s: %w", ar.Name, r.Name, err)
		}
	}
	for i, s := range ar.Subconto {
		col := metadata.SubcontoColumn(i + 1)
		if err := db.AddColumnIfMissing(ctx, table, col, fieldType(d, s)); err != nil {
			return i18nerr.Wrapf(err, "migrate account register %s субконто %s", ar.Name, s.Name)
		}
	}
	// Индекс по первому субконто ускоряет разворот остатков/оборотов по аналитике.
	if len(ar.Subconto) > 0 {
		sb1 := metadata.SubcontoColumn(1)
		for _, ix := range []struct{ suffix, acc string }{{"_dt_сб1", "счётдт"}, {"_kt_сб1", "счёткт"}} {
			name, err := db.indexName(ctx, table, "idx_"+low+ix.suffix)
			if err != nil {
				return i18nerr.Wrapf(err, "migrate account register %s субконто index", ar.Name)
			}
			s := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s, %s, period)", name, table, ix.acc, sb1)
			if _, err := db.Exec(ctx, s); err != nil {
				return i18nerr.Wrapf(err, "migrate account register %s субконто index", ar.Name)
			}
		}
	}
	if err := db.syncAccountRegisterTotals(ctx, ar); err != nil {
		return fmt.Errorf("migrate account register %s totals: %w", ar.Name, err)
	}
	return nil
}

// Earlier versions required both columns on disk. Relax that constraint in place
// on existing registers; SQL NULL is the absent side of an off-balance entry.
func (db *DB) allowEmptyAccountSide(ctx context.Context, table string) error {
	query := `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1
		AND column_name IN ('счётдт', 'счёткт') AND is_nullable = 'NO')`
	if db.sqlDB != nil {
		query = `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?)
			WHERE name IN ('счётдт', 'счёткт') AND "notnull" = 1)`
	}
	var constrained bool
	if err := db.QueryRow(ctx, query, table).Scan(&constrained); err != nil || !constrained {
		return err
	}
	return db.WithTxScope(ctx, func(ctx context.Context) error {
		for _, side := range []string{"счётдт", "счёткт"} {
			if _, err := db.Exec(ctx, "ALTER TABLE "+quoteIdent(table)+" ALTER COLUMN "+quoteIdent(side)+" DROP NOT NULL"); err != nil {
				return err
			}
		}
		return nil
	})
}

// WriteAccountMovements inserts account register movements for a document.
// It first clears existing movements for this recorder. При включённых итогах
// (totals.enabled) правит итоги_акк_<name> в той же транзакции: снимает кортежи
// (счёт, субконто) старых проводок до удаления и пересчитывает их вместе с новыми
// (updateAccountTotalsForRecorder), поэтому итоги согласованы с проводками — в т.ч.
// при отмене проведения (rows=nil) и проведении задним числом.
func (db *DB) WriteAccountMovements(ctx context.Context, regName, docType string, docID uuid.UUID, rows []map[string]any, ar *metadata.AccountRegister, period *time.Time) error {
	return db.WithTxScope(ctx, func(ctx context.Context) error {
		if ar.TotalsUsable() {
			if err := db.AdvisoryXactLock(ctx, []string{"account-totals|" + strings.ToLower(ar.Name)}); err != nil {
				return err
			}
		}
		return db.writeAccountMovementsInTx(ctx, regName, docType, docID, rows, ar, period)
	})
}

func (db *DB) writeAccountMovementsInTx(ctx context.Context, regName, docType string, docID uuid.UUID, rows []map[string]any, ar *metadata.AccountRegister, period *time.Time) error {
	d := db.dialect
	table := metadata.AccountRegTableName(regName)

	// План 80: до удаления снимаем кортежи (счёт, субконто) регистратора —
	// после записи их итоги пересчитываются в этой же транзакции.
	var oldTuples [][]any
	if ar.TotalsUsable() {
		var err error
		if oldTuples, err = db.distinctAccountTuples(ctx, ar, idArg(d, docID)); err != nil {
			return fmt.Errorf("account totals %s: capture old tuples: %w", regName, err)
		}
	}

	if _, err := db.Exec(ctx,
		fmt.Sprintf("DELETE FROM %s WHERE регистратор=%s", table, d.Placeholder(1)),
		idArg(d, docID),
	); err != nil {
		return fmt.Errorf("clear account movements %s: %w", regName, err)
	}

	// Коды счетов плана регистра — один раз на вызов. Без проверки проводка на
	// код вне плана записывалась молча, а остатки (соединение с _accounts по
	// коду) теряли её половину: баланс не сходился, и никто не узнавал почему.
	var offBalance map[string]bool
	if len(rows) > 0 {
		var err error
		if offBalance, err = db.chartAccountOffBalance(ctx, ar.Accounts); err != nil {
			return fmt.Errorf("account movement %s: %w", regName, err)
		}
		if len(offBalance) == 0 {
			return i18nerr.Errorf("регистр бухгалтерии %s: план счетов «%s» не загружен в базу — в нём нет ни одного счёта (план счетов синхронизирует onebase migrate)",
				regName, ar.Accounts)
		}
	}

	for i, row := range rows {
		p := period
		if pv, ok := row["период"]; ok && pv != nil {
			if t, ok := pv.(time.Time); ok {
				p = &t
			}
		}
		if p == nil {
			now := time.Now()
			p = &now
		}

		dtCode, ktCode, err := movementAccountPair(row, offBalance, ar, i+1)
		if err != nil {
			return fmt.Errorf("account movement %s: %w", regName, err)
		}

		if err := validateSubconto(row, ar); err != nil {
			return fmt.Errorf("account movement %s: %w", regName, err)
		}

		var extraCols []string
		var extraArgs []any
		for _, r := range ar.Resources {
			col := metadata.ColumnName(r)
			extraCols = append(extraCols, col)
			value, err := regWriteRefValue(ctx, r, ciGet(row, r.Name))
			if err == nil {
				value, err = normalizeRegField(d, r, value)
			}
			if err != nil {
				return fmt.Errorf("account movement %s resource %s: %w", regName, r.Name, err)
			}
			extraArgs = append(extraArgs, value)
		}
		for i, s := range ar.Subconto {
			col := metadata.SubcontoColumn(i + 1)
			val := subcontoArg(row, i+1, s.Name)
			extraCols = append(extraCols, col)
			value, err := regWriteRefValue(ctx, s, val)
			if err == nil {
				value, err = normalizeRegField(d, s, value)
			}
			if err != nil {
				return fmt.Errorf("account movement %s subconto %s: %w", regName, s.Name, err)
			}
			extraArgs = append(extraArgs, value)
		}

		// id — собственный PK движения. Без него колонка оставалась NULL, из-за
		// чего .Обороты() (HAVING по r.id IS NOT NULL) всегда возвращала пусто.
		colList := "id, period, регистратор, регистратор_тип, счётдт, счёткт"
		phs := []string{d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6)}
		args := []any{idArg(d, uuid.New()), *p, idArg(d, docID), docType, nullStr(dtCode), nullStr(ktCode)}
		for i, ec := range extraCols {
			colList += ", " + ec
			phs = append(phs, d.Placeholder(7+i))
			args = append(args, extraArgs[i])
		}

		sql := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, colList, strings.Join(phs, ", "))
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			return fmt.Errorf("insert account movement %s: %w", regName, err)
		}
	}

	if ar.TotalsUsable() {
		if err := db.updateAccountTotalsForRecorder(ctx, ar, idArg(d, docID), oldTuples); err != nil {
			return fmt.Errorf("update account totals %s: %w", regName, err)
		}
	}
	return nil
}

// ClearAccountMovements removes all movements for a given document from the register.
func (db *DB) ClearAccountMovements(ctx context.Context, regName string, docID uuid.UUID) error {
	d := db.dialect
	table := metadata.AccountRegTableName(regName)
	_, err := db.Exec(ctx,
		fmt.Sprintf("DELETE FROM %s WHERE регистратор=%s", table, d.Placeholder(1)),
		idArg(d, docID),
	)
	return err
}

// GetAccountMovements returns all movements for a register, ordered by period desc.
func (db *DB) GetAccountMovements(ctx context.Context, regName string, ar *metadata.AccountRegister) ([]map[string]any, error) {
	table := metadata.AccountRegTableName(regName)

	var cols []string
	cols = append(cols, "id", "period", "регистратор", "регистратор_тип", "счётдт", "счёткт")
	for _, r := range ar.Resources {
		cols = append(cols, metadata.ColumnName(r))
	}
	for i := range ar.Subconto {
		cols = append(cols, metadata.SubcontoColumn(i+1))
	}

	sql := fmt.Sprintf("SELECT %s FROM %s ORDER BY period DESC LIMIT 500",
		strings.Join(cols, ", "), table)
	rows, err := db.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []map[string]any
	for rows.Next() {
		dests := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range dests {
			ptrs[i] = &dests[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			row[c] = dests[i]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// AccountBalances returns balance rows for all accounts in a plan as of a given date.
// Each row: code, name, kind, оборотдт, оборотkt, сальдо (+ resource-specific amounts).
// Если у регистра объявлены субконто, остатки разворачиваются по ним: строка =
// счёт × комбинация субконто, а каждый субконто попадает в row под ключом субконто<N>
// (UUID для reference — резолвится в наименование на уровне UI).
func (db *DB) AccountBalances(ctx context.Context, regName, planName string, asOf time.Time, resources, subconto []metadata.Field) ([]map[string]any, error) {
	table := metadata.AccountRegTableName(regName)

	var resourceCols []string
	for _, r := range resources {
		col := metadata.ColumnName(r)
		resourceCols = append(resourceCols,
			fmt.Sprintf("COALESCE(SUM(CASE WHEN r.счётдт = a.code THEN r.%s ELSE 0 END),0) AS %s_дт", col, col),
			fmt.Sprintf("COALESCE(SUM(CASE WHEN r.счёткт = a.code THEN r.%s ELSE 0 END),0) AS %s_кт", col, col),
		)
	}

	selectCols := "a.code, a.name, a.kind"
	if len(resourceCols) > 0 {
		selectCols += ", " + strings.Join(resourceCols, ", ")
	}
	// Субконто-колонки идут после ресурсов, чтобы индексация ресурсов в Scan не
	// сдвигалась.
	groupBy := "a.code, a.name, a.kind"
	for i := range subconto {
		col := metadata.SubcontoColumn(i + 1)
		selectCols += ", r." + col + " AS " + col
		groupBy += ", r." + col
	}

	d := db.dialect
	query := fmt.Sprintf(`
SELECT %s
FROM _accounts a
LEFT JOIN %s r ON (r.счётдт = a.code OR r.счёткт = a.code) AND r.period <= %s
WHERE a.plan = %s
GROUP BY %s
ORDER BY a.code`, selectCols, table, d.Placeholder(1), d.Placeholder(2), groupBy)

	rows, err := db.Query(ctx, query, asOf, planName)
	if err != nil {
		return nil, fmt.Errorf("account balances: %w", err)
	}
	defer rows.Close()

	var result []map[string]any
	for rows.Next() {
		var code, name, kind string
		dests := []any{&code, &name, &kind}
		// Деньги читаем в any и нормализуем в decimal (план 42): раньше здесь
		// стоял float64, из-за чего PostgreSQL терял точность NUMERIC уже на
		// стороне Go — сумма приходила округлённой в отчёт и, что хуже, в опорные
		// проводки свёртки (accountOpeningRows).
		// На SQLite SUM() тоже точный: встроенный sum() перекрыт десятичным
		// агрегатом (sqlite_sum.go), и сумма приходит как ближайший к точному
		// значению double — decimal здесь сохраняет её без второго округления.
		for range resourceCols {
			var v any
			dests = append(dests, &v)
		}
		subVals := make([]sql.NullString, len(subconto))
		for i := range subconto {
			dests = append(dests, &subVals[i])
		}
		if err := rows.Scan(dests...); err != nil {
			return nil, err
		}
		row := map[string]any{"code": code, "name": name, "kind": kind}
		// populate resource dt/kt pairs
		ei := 0
		for _, r := range resources {
			col := metadata.ColumnName(r)
			dtVal := scanDecimal(dests[3+ei*2])
			ktVal := scanDecimal(dests[3+ei*2+1])
			row[col+"_дт"] = dtVal
			row[col+"_кт"] = ktVal
			switch kind {
			case "active":
				row[col] = dtVal.Sub(ktVal)
			case "passive":
				row[col] = ktVal.Sub(dtVal)
			default: // active_passive
				row[col+"_сальдо_дт"] = max0Dec(dtVal.Sub(ktVal))
				row[col+"_сальдо_кт"] = max0Dec(ktVal.Sub(dtVal))
				row[col] = dtVal.Sub(ktVal)
			}
			ei++
		}
		for i := range subconto {
			col := metadata.SubcontoColumn(i + 1)
			if subVals[i].Valid {
				row[col] = subVals[i].String
			} else {
				row[col] = ""
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// AccountTurnovers returns turnover rows for all accounts in a plan within a period.
func (db *DB) AccountTurnovers(ctx context.Context, regName, planName string, from, to time.Time, resources []metadata.Field) ([]map[string]any, error) {
	table := metadata.AccountRegTableName(regName)

	var resourceCols []string
	for _, r := range resources {
		col := metadata.ColumnName(r)
		resourceCols = append(resourceCols,
			fmt.Sprintf("COALESCE(SUM(CASE WHEN r.счётдт = a.code THEN r.%s ELSE 0 END),0) AS %s_дт", col, col),
			fmt.Sprintf("COALESCE(SUM(CASE WHEN r.счёткт = a.code THEN r.%s ELSE 0 END),0) AS %s_кт", col, col),
		)
	}

	selectCols := "a.code, a.name, a.kind"
	if len(resourceCols) > 0 {
		selectCols += ", " + strings.Join(resourceCols, ", ")
	}

	d := db.dialect
	query := fmt.Sprintf(`
SELECT %s
FROM _accounts a
LEFT JOIN %s r ON (r.счётдт = a.code OR r.счёткт = a.code) AND r.period >= %s AND r.period <= %s
WHERE a.plan = %s
GROUP BY a.code, a.name, a.kind
HAVING SUM(CASE WHEN r.счётдт = a.code THEN 1 ELSE 0 END) > 0
    OR SUM(CASE WHEN r.счёткт = a.code THEN 1 ELSE 0 END) > 0
ORDER BY a.code`, selectCols, table, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))

	rows, err := db.Query(ctx, query, from, to, planName)
	if err != nil {
		return nil, fmt.Errorf("account turnovers: %w", err)
	}
	defer rows.Close()

	var result []map[string]any
	for rows.Next() {
		var code, name, kind string
		dests := []any{&code, &name, &kind}
		for range resourceCols {
			var v any
			dests = append(dests, &v)
		}
		if err := rows.Scan(dests...); err != nil {
			return nil, err
		}
		row := map[string]any{"code": code, "name": name, "kind": kind}
		ei := 0
		for _, r := range resources {
			col := metadata.ColumnName(r)
			row[col+"_дт"] = scanDecimal(dests[3+ei*2])
			row[col+"_кт"] = scanDecimal(dests[3+ei*2+1])
			ei++
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// subcontoArg извлекает значение субконто из строки движения. Поддерживает обе
// формы адресации из DSL: краткую по номеру (Дв.СубконтоN → ключ субконто<N>) и
// именованную (Дв.Субконто.<Имя> → ключ субконто_<имя>).
func subcontoArg(row map[string]any, idx int, name string) any {
	if v := ciGet(row, metadata.SubcontoColumn(idx)); v != nil {
		return v
	}
	if v := ciGet(row, "субконто_"+strings.ToLower(name)); v != nil {
		return v
	}
	return nil
}

// validateSubconto проверяет, что в строке движения нет присваиваний несуществующим
// субконто. Главный урок аудита (Plans/44): неизвестное субконто — ошибка проведения,
// а не молчаливая потеря данных.
func validateSubconto(row map[string]any, ar *metadata.AccountRegister) error {
	declared := make(map[string]bool, len(ar.Subconto))
	for _, s := range ar.Subconto {
		declared[strings.ToLower(s.Name)] = true
	}
	n := len(ar.Subconto)
	for k := range row {
		lk := strings.ToLower(k)
		switch {
		case strings.HasPrefix(lk, "субконто_"):
			nm := strings.TrimPrefix(lk, "субконто_")
			if !declared[nm] {
				return i18nerr.Errorf("неизвестное субконто %q (объявлены: %s)", nm, declaredSubcontoNames(ar))
			}
		case strings.HasPrefix(lk, "субконто"):
			numPart := strings.TrimPrefix(lk, "субконто")
			idx, err := strconv.Atoi(numPart)
			if err != nil {
				continue // не нумерованное субконто (напр. опечатка) — пропускаем
			}
			if idx < 1 || idx > n {
				return i18nerr.Errorf("субконто%d не существует (объявлено субконто: %d)", idx, n)
			}
		}
	}
	return nil
}

// chartAccountOffBalance maps every account in the chart to its off-balance flag.
func (db *DB) chartAccountOffBalance(ctx context.Context, plan string) (map[string]bool, error) {
	rows, err := db.Query(ctx, "SELECT code, off_balance FROM _accounts WHERE plan = "+db.dialect.Placeholder(1), plan)
	if err != nil {
		return nil, fmt.Errorf("чтение плана счетов %s: %w", plan, err)
	}
	defer rows.Close()
	offBalance := map[string]bool{}
	for rows.Next() {
		var code string
		var flag bool
		if err := rows.Scan(&code, &flag); err != nil {
			return nil, fmt.Errorf("чтение плана счетов %s: %w", plan, err)
		}
		offBalance[code] = flag
	}
	return offBalance, rows.Err()
}

// Off-balance accounts admit exactly one side. Balance-sheet accounts retain
// double entry, including self-postings and the historical error on an empty side.
func movementAccountPair(row map[string]any, offBalance map[string]bool, ar *metadata.AccountRegister, line int) (string, string, error) {
	dt, err := movementAccountCode(row, "дт", offBalance, ar, line)
	if err != nil {
		return "", "", err
	}
	kt, err := movementAccountCode(row, "кт", offBalance, ar, line)
	if err != nil {
		return "", "", err
	}
	if offBalance[dt] || offBalance[kt] {
		if dt != "" && kt != "" {
			return "", "", i18nerr.Errorf("проводка %d: для забалансового счёта заполняется только одна сторона (Дт «%s», Кт «%s»)", line, dt, kt)
		}
	} else if dt == "" {
		return "", "", i18nerr.Errorf("проводка %d: не указан счёт %s", line, "Дт")
	} else if kt == "" {
		return "", "", i18nerr.Errorf("проводка %d: не указан счёт %s", line, "Кт")
	}
	return dt, kt, nil
}

// movementAccountCode — код счёта стороны side («дт»/«кт») проводки line.
//
// Свойство принимается в обоих написаниях: СчётДт (как в документации
// платформы) и СчетДт (как его пишут в коде 1С). Коллектор движений кладёт в
// строку ровно то имя, которое написал модуль, а storage читал только «счётдт»:
// СчетДт терялся, и в колонку уходила строка «<nil>». Код обязан быть в плане
// счетов регистра — счёт с тем же кодом в другом плане не подходит.
func movementAccountCode(row map[string]any, side string, offBalance map[string]bool, ar *metadata.AccountRegister, line int) (string, error) {
	sideTitle := "Дт"
	if side == "кт" {
		sideTitle = "Кт"
	}
	code, given := "", false
	for _, key := range []string{"счёт" + side, "счет" + side} {
		raw := ciGet(row, key)
		if raw == nil {
			continue
		}
		c := strings.TrimSpace(fmt.Sprintf("%v", raw))
		if given && c != code {
			return "", i18nerr.Errorf("проводка %d: СчётДт и СчетДт (СчётКт и СчетКт) — одно свойство, а для %s заданы разные счета: «%s» и «%s»",
				line, sideTitle, code, c)
		}
		code, given = c, true
	}
	if _, ok := offBalance[code]; code != "" && !ok {
		return "", i18nerr.Errorf("проводка %d: счёта «%s» (%s) нет в плане счетов «%s» регистра %s",
			line, code, sideTitle, ar.Accounts, ar.Name)
	}
	return code, nil
}

func declaredSubcontoNames(ar *metadata.AccountRegister) string {
	names := make([]string, len(ar.Subconto))
	for i, s := range ar.Subconto {
		names[i] = s.Name
	}
	return strings.Join(names, ", ")
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// scanDecimal достаёт денежное значение из приёмника Scan (*any) и приводит его
// к decimal.Decimal: PG отдаёт pgtype.Numeric, SQLite — строку. NULL/непонятный
// тип → 0, как и COALESCE(...,0) в самом запросе.
func scanDecimal(dest any) decimal.Decimal {
	p, ok := dest.(*any)
	if !ok || p == nil {
		return decimal.Zero
	}
	if d, ok := normalizeNumber(*p).(decimal.Decimal); ok {
		return d
	}
	return decimal.Zero
}

// max0Dec схлопывает отрицательное сальдо в ноль (развёрнутое сальдо
// активно-пассивного счёта).
func max0Dec(v decimal.Decimal) decimal.Decimal {
	if v.IsNegative() {
		return decimal.Zero
	}
	return v
}
