package storage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"
)

// ListParams controls filtering, search, sorting and pagination for List queries.
type ListParams struct {
	Filters map[string]FilterValue
	// ChoicePredicates are trusted, metadata-derived choice_filter conditions.
	ChoicePredicates []ChoicePredicate
	RowFilter        *Predicate // additional SQL-side row-level access predicate
	// RowFilterEvaluated — строковый доступ был вычислен для этого списка (план
	// 79F): хендлер прошёл через applyRowFilter/rowFilterFor (даже если политика
	// неограничивающая — RowFilter при этом nil). Используется strict-RLS
	// чокпоинтом в List как признак «фильтр не забыли», иначе fail-closed.
	RowFilterEvaluated bool
	JournalRowFilters  map[string]*Predicate // per document name row-level predicates for journal UNIONs
	// Sort is a metadata field name. Empty selects the default: keyset by id ASC;
	// otherwise entity.OrderBy followed by id ASC (folders first for hierarchy),
	// folders then first string for hierarchical lists without OrderBy,
	// first document date DESC, flat catalog name/first string ASC, or id (using Dir).
	Sort           string
	Dir            string     // "asc" or "desc"
	ParentStr      string     // "" = no filter; "root" = parent IS NULL; "<uuid>" = parent = uuid
	Search         string     // full-text search: ILIKE across all string fields
	ActivityScope  string     // "", "active", "inactive", "all"; applied only for opt-in catalogs
	Limit          int        // 0 = no limit
	Offset         int        // for pagination
	AfterID        *uuid.UUID // exclusive keyset cursor; requires id ASC and Offset=0
	ThroughID      *uuid.UUID // inclusive keyset high-water mark; requires id ASC and Offset=0
	ExcludeFolders bool       // for hierarchical catalogs: only non-folder elements
	OnlyFolders    bool       // for hierarchical catalogs: only folder elements
	// IncludeFolders — явное согласие показать ГРУППЫ там, где подбор их всегда
	// прятал (choice_folders у элемента формы). Слой UI снимает по нему свой
	// ExcludeFolders; сам запрос дополнительных условий не получает.
	IncludeFolders bool
	// ExcludeMarked отбрасывает помеченные на удаление строки (план 153).
	// Нужен источнику дефолта `единственный`: помеченный элемент — кандидат
	// на исчезновение, подставлять его в новый документ нельзя. Обычные
	// списки его не задают и показывают пометку зачёркиванием, как раньше.
	// Учитывается и в CountList — иначе счётчик разошёлся бы с выдачей.
	ExcludeMarked bool
}

// FilterValue holds a filter for one field.
type FilterValue struct {
	Value string // used for string and reference equality
	From  string // used for date range start (inclusive)
	To    string // used for date range end (inclusive)
}

// Upsert inserts or updates the object fields.
func (db *DB) Upsert(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any, entity *metadata.Entity) error {
	return db.upsert(ctx, entityName, id, fields, entity, upsertWriteOptions{
		bumpVersion:      true,
		validateRequired: true,
		auditMode:        upsertAuditAuto,
	})
}

// UpsertProvisional inserts a transaction-local parent row without writing an
// audit event. entityservice uses it before a new-object hook so FK children can
// refer to the parent. The final UpsertPreserveVersion writes the single
// externally visible create event after the hook and all final fields succeed.
func (db *DB) UpsertProvisional(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any, entity *metadata.Entity) error {
	if !HasTx(ctx) {
		return errors.New("storage: UpsertProvisional requires an active transaction")
	}
	state, err := beginWriteLifecycle(ctx,
		entityWriteLifecycleKey(db, "provisional-create", entityName, id),
		"provisional create "+entityName+" "+id.String())
	if err != nil {
		return err
	}
	if err := db.upsert(ctx, entityName, id, fields, entity, upsertWriteOptions{
		bumpVersion:      true,
		validateRequired: false,
		auditMode:        upsertAuditSkip,
		transient:        true,
	}); err != nil {
		return err
	}
	return armWriteLifecycle(ctx, state)
}

// UpdateProvisional makes a new parent's post-OnWrite snapshot visible to
// OnPost without closing its create lifecycle, advancing the version or
// publishing durable effects. Only the final UpsertPreserveVersion may commit it.
func (db *DB) UpdateProvisional(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any, entity *metadata.Entity) error {
	if !HasTx(ctx) {
		return errors.New("storage: UpdateProvisional requires an active transaction")
	}
	if _, err := pendingWriteLifecycle(ctx, entityWriteLifecycleKey(db, "provisional-create", entityName, id)); err != nil {
		return err
	}
	return db.upsert(ctx, entityName, id, fields, entity, upsertWriteOptions{
		auditMode: upsertAuditSkip,
		transient: true,
	})
}

// UpsertPreserveVersion updates fields without advancing _version on conflict.
// It is intentionally narrow: entityservice uses it only for the final write of
// a new row provisionally inserted earlier in the SAME transaction so a hook can
// create FK children. It records one create event for the final object state;
// the provisional insert deliberately does not audit. The externally visible
// committed object still starts at version 1. Ordinary callers must use Upsert.
func (db *DB) UpsertPreserveVersion(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any, entity *metadata.Entity) error {
	if !HasTx(ctx) {
		return errors.New("storage: UpsertPreserveVersion requires an active transaction")
	}
	state, err := pendingWriteLifecycle(ctx,
		entityWriteLifecycleKey(db, "provisional-create", entityName, id))
	if err != nil {
		return err
	}
	if err := db.upsert(ctx, entityName, id, fields, entity, upsertWriteOptions{
		validateRequired: true,
		auditMode:        upsertAuditCreate,
	}); err != nil {
		return err
	}
	return finishWriteLifecycle(ctx, state)
}

// UpsertAfterVersionBump persists fields without advancing _version after the
// caller has already performed the one versioned write for the same logical
// operation in the same transaction. Unlike UpsertPreserveVersion, this is for
// an existing row and therefore records an ordinary update audit diff rather
// than a synthetic create event.
func (db *DB) UpsertAfterVersionBump(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any, entity *metadata.Entity) error {
	if !HasTx(ctx) {
		return errors.New("storage: UpsertAfterVersionBump requires an active transaction")
	}
	state, err := pendingWriteLifecycle(ctx,
		entityWriteLifecycleKey(db, "posting-prelude", entityName, id))
	if err != nil {
		return err
	}
	if err := db.upsert(ctx, entityName, id, fields, entity, upsertWriteOptions{
		validateRequired:  true,
		auditMode:         upsertAuditAuto,
		effectOldOverride: state.original,
	}); err != nil {
		return err
	}
	return finishWriteLifecycle(ctx, state)
}

type upsertAuditMode uint8

const (
	upsertAuditAuto upsertAuditMode = iota
	upsertAuditSkip
	upsertAuditCreate
)

type upsertWriteOptions struct {
	bumpVersion bool
	// transient writes are visible only to hooks in the active lifecycle.
	// Stage validation/history, FTS and audit belong to its final snapshot.
	transient bool
	// validateRequired is false only for an active provisional-create
	// lifecycle. Audit policy is deliberately independent of this invariant.
	validateRequired  bool
	auditMode         upsertAuditMode
	effectOldOverride map[string]any
}

func (db *DB) upsert(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any,
	entity *metadata.Entity, options upsertWriteOptions) error {
	if err := writeAllowed(ctx); err != nil {
		return err
	}
	if err := db.enumBackstop(ctx, entity, fields); err != nil {
		return err
	}
	// Сущность с объявленными этапами (план 121) пишется сериализованным циклом
	// «прочитать → проверить переход → записать → записать историю». Решение о
	// допустимости принимается по прочитанному значению, поэтому между чтением и
	// записью объект не должен меняться: иначе два запроса читают один и тот же
	// «Черновик» и оба выполняют разные переходы из него.
	//
	// Сущность БЕЗ этапов идёт прежним путём — без транзакции-обёртки, без
	// блокировки и с прежними ошибками. Это условие важно держать узким: цена
	// сериализации не должна доставаться тем, кто про этапы ничего не объявлял.
	if !stagedEntity(entity) {
		return db.upsertInTx(ctx, entityName, id, fields, entity, options)
	}
	return db.WithTxScope(ctx, func(txCtx context.Context) error {
		return db.upsertInTx(txCtx, entityName, id, fields, entity, options)
	})
}

func (db *DB) upsertInTx(ctx context.Context, entityName string, id uuid.UUID, fields map[string]any,
	entity *metadata.Entity, options upsertWriteOptions) error {
	d := db.dialect
	staged := stagedEntity(entity)
	if staged {
		// Блокировка записи ДО чтения. На PostgreSQL — advisory lock: обычный
		// FOR UPDATE не блокирует отсутствующую строку, а создание объекта —
		// такой же переход («» → начальный этап).
		if err := db.lockStageRecord(ctx, entityName, id); err != nil {
			return err
		}
	}
	// Read old value for audit diff (best-effort, ignore errors)
	var oldRow map[string]any
	isNew := false
	if existing, err := db.getByID(ctx, entityName, id, entity, staged); err != nil {
		// Для аудита чтение старого значения best-effort: не прочитали — считаем
		// объект новым, худшее последствие — неточная строка в журнале. Для гейта
		// этапов (план 121) так нельзя: сбой чтения означал бы «объекта нет», то
		// есть создание, а создание на начальном этапе разрешено всегда — ошибка
		// БД открывала бы проход мимо маршрута. Поэтому у сущности с этапами
		// «новый объект» — только настоящее отсутствие строки.
		if staged && !IsNotFound(errors.Unwrap(err)) && !IsNotFound(err) {
			return fmt.Errorf("upsert %s: чтение текущего этапа: %w", entityName, err)
		}
		// Для required-полей нельзя продолжать с неизвестным старым состоянием:
		// частичная запись должна либо сохранить заполненное значение, либо
		// честно отказаться. Ошибка чтения не вправе притвориться созданием.
		if options.validateRequired && stageModeFromCtx(ctx).Source != StageSourceExchange &&
			hasRequiredEntityFields(entity) && !IsNotFound(err) {
			return fmt.Errorf("upsert %s: чтение текущих значений required-реквизитов: %w", entityName, err)
		}
		isNew = true
	} else {
		oldRow = existing
	}
	effectOldRow := oldRow
	if options.auditMode == upsertAuditCreate {
		// A provisional create has no original logical row. Validate and record
		// the initial stage only once, using the final object.
		effectOldRow = nil
	}
	if options.effectOldOverride != nil {
		// A posting prelude already made the OnWrite snapshot visible inside the
		// transaction and bumped the version. Durable effects belong to the one
		// logical operation, so stage history and audit compare the original row
		// directly with the final OnPost state instead of recording the transient
		// (possibly incomplete) snapshot.
		effectOldRow = options.effectOldOverride
	}

	// Частичная запись сохраняет отсутствующие реквизиты. Проверяем итоговый
	// снимок, а не только входную map: direct create обязан передать все
	// required-поля, update — не стереть их пропущенным ключом. Провизорная
	// вставка перед OnWrite исключена; финальный UpsertPreserveVersion проверит
	// уже дополненный хуком объект в той же транзакции.
	effectiveFields := effectiveEntityValues(entity, oldRow, fields)
	if options.validateRequired {
		// effectiveFields is the complete persisted snapshot for both create and
		// update, so every required field must now be present. The only incomplete
		// state permitted is the explicit provisional row above.
		if err := db.requiredBackstop(ctx, entity, effectiveFields); err != nil {
			return err
		}
	}

	// Гейт переходов между этапами (план 121) — до построения запроса, на уже
	// прочитанном старом значении. Вторая точка записи — UpsertVersioned
	// (optimistic_lock.go), там стоит такая же пара вызовов: разъехаться им
	// нельзя, иначе правка объекта из формы пройдёт мимо проверки.
	// Compare against the persisted final snapshot, not just raw incoming keys.
	// A posting final may omit the stage and thereby retain the transient prelude
	// value; that retained value still has to pass the original-to-final route.
	var stageTr *stageTransition
	if !options.transient {
		var err error
		stageTr, err = db.checkStageTransition(ctx, entityName, entity, effectOldRow, effectiveFields)
		if err != nil {
			return err
		}
	}

	table := metadata.TableName(entityName)
	cols := []string{"id"}
	placeholders := []string{d.Placeholder(1)}
	args := []any{idArg(d, id)}
	updates := []string{}

	argIdx := 2
	for _, f := range entity.Fields {
		_, given := canonicalFieldValue(fields, f.Name)
		col := metadata.ColumnName(f)
		ph := d.Placeholder(argIdx)
		argIdx++
		raw, err := fieldValueForWrite(ctx, d, f, fields)
		if err != nil {
			return fmt.Errorf("%s: %w", entityName, err)
		}
		val, err := canonicalNumberArg(f, raw)
		if err != nil {
			return err
		}
		cols = append(cols, col)
		placeholders = append(placeholders, ph)
		args = append(args, val)
		if given {
			updates = append(updates, col+" = EXCLUDED."+col)
		}
	}

	if entity.Hierarchical {
		// Иерархия обновляется, ТОЛЬКО если о ней сказали. Раньше служебные
		// колонки писались всегда: отсутствие ключа означало false и NULL, а не
		// «не трогать». ПолучитьОбъект() эти поля не читает (их нет в
		// метаданных), поэтому любая правка группы из DSL — переименование,
		// простановка слага, обновление при повторном импорте — молча
		// превращала раздел в обычный элемент и обнуляла родителя (#1040).
		//
		// На INSERT значения по умолчанию прежние (не группа, без родителя):
		// колонка в списке остаётся, из UPDATE исключается только она.
		parentValue, parentGiven := hierarchyValue(fields, "parent_id", "родитель", "parent")
		folderValue, folderGiven := hierarchyValue(fields, "is_folder", "этогруппа", "isfolder")

		parentIDStr := ""
		if parentValue != nil {
			parentIDStr = refUUIDString(parentValue)
		}
		if pID, err := uuid.Parse(parentIDStr); err == nil {
			if pID != id {
				if cycle, _ := db.WouldCycle(ctx, table, id, pID); cycle {
					return i18nerr.New("нельзя переместить группу в её подчинённую группу")
				}
			}
			cols = append(cols, "parent_id")
			placeholders = append(placeholders, d.Placeholder(argIdx))
			args = append(args, idArg(d, pID))
			argIdx++
			updates = append(updates, "parent_id = EXCLUDED.parent_id")
		} else {
			cols = append(cols, "parent_id")
			placeholders = append(placeholders, "NULL")
			if parentGiven {
				// Родителя передали пустым — это «убрать родителя», а не
				// «не трогать».
				updates = append(updates, "parent_id = NULL")
			}
		}
		isFolder := false
		switch tv := folderValue.(type) {
		case bool:
			isFolder = tv
		case string:
			isFolder = tv == "true" || tv == "Истина"
		}
		cols = append(cols, "is_folder")
		placeholders = append(placeholders, d.Placeholder(argIdx))
		args = append(args, isFolder)
		argIdx++
		if folderGiven {
			updates = append(updates, "is_folder = EXCLUDED.is_folder")
		}
	}
	// Оптимистическая блокировка: на каждом UPDATE инкрементируем _version.
	// На INSERT — DEFAULT 1 из DDL. См. UpsertVersioned для проверки ожидаемой
	// ревизии перед записью.
	if options.bumpVersion {
		updates = append(updates, "_version = "+table+"._version + 1")
	}

	var sql string
	switch {
	case len(updates) == 0:
		sql = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (id) DO NOTHING",
			table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	case staged && isNew:
		// Создание объекта с этапами: строку вставляет ровно этот запрос. Если
		// её успел создать кто-то другой, DO NOTHING оставит ноль изменённых
		// строк — и запись отвергается, а не превращается молча в правку,
		// проверку перехода для которой никто не делал.
		sql = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (id) DO NOTHING",
			table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	case staged:
		// Правка объекта с этапами: сравнение с прочитанной ревизией (CAS).
		// На SQLite это единственная защита — advisory-локов там нет, а два
		// подключения к одному файлу читают каждый свой снимок.
		sql = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (id) DO UPDATE SET %s WHERE %s._version = %s",
			table, strings.Join(cols, ", "), strings.Join(placeholders, ", "), strings.Join(updates, ", "),
			table, d.Placeholder(argIdx))
		args = append(args, stageReadVersion(oldRow))
	default:
		sql = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (id) DO UPDATE SET %s",
			table, strings.Join(cols, ", "), strings.Join(placeholders, ", "), strings.Join(updates, ", "))
	}
	tag, err := db.execAllowingFKDiagnosis(ctx, sql, args...)
	if err != nil {
		if staged {
			if conflict := stageConcurrencyErr(err); errors.Is(conflict, ErrStageConcurrentWrite) {
				return conflict
			}
		}
		// Дубль кода/номера — ошибка пользователя, а не сбой: он ввёл занятое
		// значение. Текст драйвера («UNIQUE constraint failed: контрагенты.код»)
		// ему ничего не говорит, поэтому подменяем его на человеческий и не
		// оборачиваем в «upsert <объект>» (план 117E).
		if explained := ExplainUniqueViolation(err, entity, fields); errors.Is(explained, ErrCodeDuplicate) {
			return explained
		}
		classified := classifyConstraintErr(err)
		if errors.Is(classified, ErrForeignKeyViolation) {
			return fmt.Errorf("upsert %s: %w", entityName, db.explainFKViolation(ctx, entity, fields, classified))
		}
		return fmt.Errorf("upsert %s: %w", entityName, classified)
	}
	if staged && tag.RowsAffected != 1 {
		// Ноль изменённых строк на пути с этапами означает ровно одно: между
		// чтением и записью объект тронул кто-то ещё, и проверенный переход
		// относится к состоянию, которого уже нет.
		return ErrStageConcurrentWrite
	}

	// Only the final logical snapshot contributes FTS and stage history.
	if !options.transient {
		if err := db.IndexObject(ctx, entity, id, effectiveFields); err != nil {
			return err
		}
		if err := db.logStageTransition(ctx, entityName, id, stageTr); err != nil {
			return err
		}
	}

	// Audit (best-effort, non-blocking)
	kind := string(entity.Kind)
	switch {
	case options.auditMode == upsertAuditSkip:
		// A provisional row is not externally visible and is followed by the
		// final create audit in the same transaction.
	case options.auditMode == upsertAuditCreate:
		db.logCreate(ctx, kind, entityName, id)
	case isNew:
		db.logCreate(ctx, kind, entityName, id)
	case effectOldRow != nil:
		changes := AuditDiff(effectOldRow, effectiveFields, entity)
		if len(changes) > 0 {
			db.logUpdate(ctx, kind, entityName, id, changes)
		}
	}
	return nil
}

// stageReadVersion — ревизия, прочитанная перед проверкой перехода. Она уезжает
// в CAS-условие записи; отсутствие значения (старая строка без _version) даёт 0,
// и такая запись честно не пройдёт — лучше отказ, чем незамеченная гонка.
func stageReadVersion(oldRow map[string]any) int64 {
	if oldRow == nil {
		return 0
	}
	switch v := oldRow["_version"].(type) {
	case int64:
		return v
	case int32:
		return int64(v)
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}

// GetByID retrieves a single object by ID, returning fields as map[string]any.
// For documents, also returns "posted" bool.
func (db *DB) GetByID(ctx context.Context, entityName string, id uuid.UUID, entity *metadata.Entity) (map[string]any, error) {
	return db.getByID(ctx, entityName, id, entity, false)
}

// getByID — GetByID с опциональным FOR UPDATE: на PostgreSQL строка с этапами
// читается под блокировкой, чтобы между проверкой перехода и записью её никто
// не изменил. На SQLite блокировки строк нет, роль защиты играет CAS по
// _version при записи.
func (db *DB) getByID(ctx context.Context, entityName string, id uuid.UUID, entity *metadata.Entity, forUpdate bool) (map[string]any, error) {
	d := db.dialect
	table := metadata.TableName(entityName)
	cols := objectReadColumns(entity)

	sql := fmt.Sprintf("SELECT %s FROM %s WHERE id = %s", strings.Join(cols, ", "), table, d.Placeholder(1))
	if forUpdate && db.IsPostgres() && HasTx(ctx) {
		sql += " FOR UPDATE"
	}
	row := db.QueryRow(ctx, sql, idArg(d, id))

	dest := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range dest {
		ptrs[i] = &dest[i]
	}
	if err := row.Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("getbyid %s: %w", entityName, err)
	}

	return objectReadValues(entity, dest), nil
}

// objectReadColumns and objectReadValues keep single and batched object reads
// identical, including document, hierarchy and optimistic-lock fields.
func objectReadColumns(entity *metadata.Entity) []string {
	cols := []string{"id"}
	for _, f := range entity.Fields {
		cols = append(cols, metadata.ColumnName(f))
	}
	if entity.Kind == metadata.KindDocument {
		cols = append(cols, "posted")
	}
	cols = append(cols, "deletion_mark", "_version")
	if entity.Hierarchical {
		cols = append(cols, "is_folder", "parent_id")
	}
	return cols
}

func objectReadValues(entity *metadata.Entity, dest []any) map[string]any {
	result := make(map[string]any, len(dest))
	result["id"] = normalizeValue(dest[0])
	for i, f := range entity.Fields {
		result[f.Name] = normalizeFieldValue(f, dest[i+1])
	}
	off := len(entity.Fields) + 1
	if entity.Kind == metadata.KindDocument {
		result["posted"] = normalizeBool(dest[off])
		off++
	}
	result["deletion_mark"] = normalizeValue(dest[off])
	off++
	result["_version"] = normalizeValue(dest[off])
	off++
	if entity.Hierarchical {
		result["is_folder"] = normalizeValue(dest[off])
		off++
		result["parent_id"] = normalizeValue(dest[off])
	}
	return result
}

// normalizeValue converts pgx scan results to display-friendly Go types.
// pgtype.Numeric (PG NUMERIC) → decimal.Decimal без потери точности: значение
// строится из big.Int и экспоненты напрямую, минуя float64.
func normalizeValue(v any) any {
	switch t := v.(type) {
	case [16]byte:
		return uuid.UUID(t).String()
	case uuid.UUID:
		return t.String()
	case pgtype.Numeric:
		if !t.Valid || t.NaN || t.Int == nil {
			return nil
		}
		return decimal.NewFromBigInt(t.Int, t.Exp)
	case int64:
		return t
	}
	return v
}

// normalizeNumber приводит значение числового поля к decimal.Decimal независимо
// от движка: PG отдаёт pgtype.Numeric, SQLite — строку (колонка TEXT).
func normalizeNumber(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case decimal.Decimal:
		return t
	case pgtype.Numeric:
		if !t.Valid || t.NaN || t.Int == nil {
			return nil
		}
		return decimal.NewFromBigInt(t.Int, t.Exp)
	case string:
		if t == "" {
			return nil
		}
		if d, err := decimal.NewFromString(t); err == nil {
			return d
		}
		return nil
	case float64:
		return decimal.NewFromFloat(t)
	case int64:
		return decimal.NewFromInt(t)
	case int32:
		return decimal.NewFromInt(int64(t))
	case int:
		return decimal.NewFromInt(int64(t))
	}
	return v
}

// normalizeFieldValue нормализует значение с учётом типа поля. Числовые поля
// всегда возвращаются как decimal.Decimal, поля-даты — как time.Time — единая
// типизация на PG и SQLite.
func normalizeFieldValue(f metadata.Field, v any) any {
	if f.Type == metadata.FieldTypeNumber {
		return normalizeNumber(v)
	}
	if f.Type == metadata.FieldTypeDate {
		return normalizeDate(v)
	}
	return normalizeValue(v)
}

// normalizeDate приводит значение поля-даты к time.Time. На PostgreSQL драйвер
// уже отдаёт time.Time; на SQLite дата хранится строкой (RFC3339), и без
// приведения загруженный объект (Ссылка.ПолучитьОбъект) нёс бы Дату строкой —
// в отличие от свежесозданного (Создать), у которого это time.Time. Из-за
// этого арифметика дат (КонецДня, Дата + Число) и сравнения в проведении
// перезаписанного документа молча ломались. Нераспознанную строку и nil
// оставляем как есть (безопасный откат к прежнему поведению).
func normalizeDate(v any) any {
	switch t := v.(type) {
	case time.Time:
		return t
	case string:
		if parsed, ok := ParseRegPeriod(t); ok {
			return parsed
		}
	}
	return normalizeValue(v)
}

// normalizeBool converts any DB boolean representation (bool, int64 0/1) to bool.
// SQLite stores booleans as integers; PostgreSQL returns bool directly.
func normalizeBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case int64:
		return t != 0
	case int:
		return t != 0
	}
	return false
}

// List returns rows for an entity with optional filtering and sorting.
// For documents, also returns "posted" bool.
// dateUpperBound возвращает верхнюю границу фильтра по дате и оператор. Для
// суточного значения «2006-01-02» — следующий день и «<» (включить весь день,
// DST-устойчиво через AddDate). Если задано время — оставляет значение и «<=».
func dateUpperBound(to string) (string, string) {
	if t, err := time.Parse("2006-01-02", to); err == nil {
		return t.AddDate(0, 0, 1).Format("2006-01-02"), "<"
	}
	return to, "<="
}

// dateRangeWhere строит условия отбора «с/по» по колонке-дате. Граница без
// времени означает местные сутки: «с» — от полуночи, «по» — весь день; граница
// со временем — ровно этот момент. Код один на списки и журналы, иначе они
// находят разные документы.
//
// PostgreSQL разбирает границу сам: session TimeZone соединения равна зоне
// приложения (applyPostgresApplicationTimeZone).
func dateRangeWhere(d Dialect, column string, f FilterValue, argIdx int) (conds []string, args []any, next int) {
	if d.Name() == "sqlite" {
		conds, args = sqliteDateRangeWhere(d, column, f, argIdx)
		return conds, args, argIdx + len(args)
	}
	add := func(op, bound string) {
		conds = append(conds, fmt.Sprintf("%s %s %s", column, op, d.Placeholder(argIdx)))
		args = append(args, bound)
		argIdx++
	}
	if f.From != "" {
		add(">=", f.From)
	}
	if f.To != "" {
		bound, op := dateUpperBound(f.To)
		add(op, bound)
	}
	return conds, args, argIdx
}

// sqliteDateRangeWhere сравнивает моменты, а не текст: SQLite хранит дату
// строкой в UTC, и «2026-12-29» по тексту больше, чем «2026-12-28T19:00:00Z» —
// полночь 29 декабря в UTC+5. Старые значения без зоны ob_utc_datetime считает
// местными стенными часами, как и чтение объекта.
//
// День в тексте значения отличается от дня в UTC не больше чем на сутки, поэтому
// функция нужна только рядом с границей. Дальше хватает сравнения текста: оно
// идёт по индексу и на широком периоде не вызывает функцию для каждой строки.
func sqliteDateRangeWhere(d Dialect, column string, f FilterValue, argIdx int) (conds []string, args []any) {
	param := func(t time.Time, text string) string {
		if t.Year() > 9999 {
			text = ":" // символ после «9»: «10000» по тексту меньше «2026»
		}
		args = append(args, text)
		return d.Placeholder(argIdx + len(args) - 1)
	}
	compare := func(op string, moment time.Time) {
		moment = moment.UTC()
		outer, inner, textOp := moment.AddDate(0, 0, -1), moment.AddDate(0, 0, 2), ">="
		if op != ">=" {
			outer, inner, textOp = inner, outer, "<"
		}
		conds = append(conds, fmt.Sprintf("%[1]s %[2]s %[3]s AND (%[1]s %[2]s %[4]s OR ob_utc_datetime(%[1]s) %[5]s %[6]s)",
			column, textOp, param(outer, outer.Format("2006-01-02")), param(inner, inner.Format("2006-01-02")),
			op, param(moment, SQLiteDateComparisonKey(moment))))
	}
	// Непонятная граница не открывает весь список.
	if f.From != "" {
		if from, ok := ParseRegPeriod(f.From); ok {
			compare(">=", from)
		} else {
			conds = append(conds, "1 = 0")
		}
	}
	if f.To != "" {
		if day, err := time.ParseInLocation("2006-01-02", f.To, time.Local); err == nil {
			compare("<", day.AddDate(0, 0, 1))
		} else if to, ok := ParseRegPeriod(f.To); ok {
			compare("<=", to)
		} else {
			conds = append(conds, "1 = 0")
		}
	}
	return conds, args
}

func activityWhere(d Dialect, entity *metadata.Entity, scope string) string {
	if entity == nil || entity.Activity == nil || scope == "" || scope == metadata.ActivityScopeAll {
		return ""
	}
	col := metadata.ColumnName(metadata.Field{Name: entity.Activity.Field})
	falseLit := boolFalseLit(d)
	switch scope {
	case metadata.ActivityScopeActive:
		return fmt.Sprintf("(%s IS NULL OR %s <> %s)", col, col, falseLit)
	case metadata.ActivityScopeInactive:
		return fmt.Sprintf("%s = %s", col, falseLit)
	default:
		return ""
	}
}

func folderScopeWhere(d Dialect, entity *metadata.Entity, onlyFolders, excludeFolders bool) string {
	if entity == nil || !entity.Hierarchical {
		return ""
	}
	if onlyFolders {
		return fmt.Sprintf("is_folder = %s", boolTrueLit(d))
	}
	if !excludeFolders {
		return ""
	}
	return fmt.Sprintf("(is_folder IS NULL OR is_folder = %s)", boolFalseLit(d))
}

// deletionMarkWhere отбрасывает помеченные на удаление строки. NULL — не
// пометка: строки, записанные до появления колонки, помеченными не считаются.
func deletionMarkWhere(d Dialect, exclude bool) string {
	if !exclude {
		return ""
	}
	return fmt.Sprintf("(deletion_mark IS NULL OR deletion_mark = %s)", boolFalseLit(d))
}

// ListEntityColumns returns every physical column selected by DB.List, in the
// same order in which List decodes the row. Keep the column contract in one
// place: callers which check whether an entity can be listed must not forget
// optional service columns when metadata enables documents, predefined items
// or hierarchy.
func ListEntityColumns(entity *metadata.Entity) []string {
	cols := make([]string, 0, len(entity.Fields)+6)
	cols = append(cols, "id")
	for _, f := range entity.Fields {
		cols = append(cols, metadata.ColumnName(f))
	}
	if entity.Kind == metadata.KindDocument {
		cols = append(cols, "posted")
	}
	cols = append(cols, "deletion_mark")
	if entity.Kind == metadata.KindCatalog && len(entity.Predefined) > 0 {
		cols = append(cols, "_is_predefined")
	}
	if entity.Hierarchical {
		cols = append(cols, "is_folder", "parent_id")
	}
	return cols
}

// listWhere builds the complete predicate shared by List and CountList. Count
// deliberately omits keyset cursors because its public contract reports the
// total before pagination; every other filter must be byte-for-byte identical.
func (db *DB) listWhere(entityName string, entity *metadata.Entity, params ListParams, includeKeyset bool) (string, []any, error) {
	d := db.dialect
	var whereParts []string
	var args []any
	argIdx := 1

	if entity.Hierarchical && params.ParentStr != "" {
		if params.ParentStr == "root" {
			whereParts = append(whereParts, "parent_id IS NULL")
		} else if parentID, err := uuid.Parse(params.ParentStr); err == nil {
			whereParts = append(whereParts, fmt.Sprintf("parent_id = %s", d.Placeholder(argIdx)))
			args = append(args, idArg(d, parentID))
			argIdx++
		}
	}
	if cond := activityWhere(d, entity, params.ActivityScope); cond != "" {
		whereParts = append(whereParts, cond)
	}
	// An explicit is_folder choice condition replaces the picker's implicit
	// ExcludeFolders/OnlyFolders scope. Applying both could make a valid request
	// contradictory (notably is_folder:true plus ExcludeFolders:true).
	if !hasExplicitChoiceFolderScope(params.ChoicePredicates) {
		if cond := folderScopeWhere(d, entity, params.OnlyFolders, params.ExcludeFolders); cond != "" {
			whereParts = append(whereParts, cond)
		}
	}
	if cond := deletionMarkWhere(d, params.ExcludeMarked); cond != "" {
		whereParts = append(whereParts, cond)
	}

	for _, field := range entity.Fields {
		filter, ok := params.Filters[field.Name]
		if !ok {
			continue
		}
		column := metadata.ColumnName(field)
		switch {
		case field.Type == metadata.FieldTypeDate:
			conds, condArgs, next := dateRangeWhere(d, column, filter, argIdx)
			whereParts = append(whereParts, conds...)
			args = append(args, condArgs...)
			argIdx = next
		case field.Type == metadata.FieldTypeBool:
			// Булево — точное сравнение, а не подстрока: на SQLite значение
			// хранится как 0/1, и «%Да%» не совпадал ни с одной записью. «Нет»
			// включает незаполненное (NULL) — в карточке оно и показывается как
			// «Нет». Непонятное значение не открывает весь список.
			if filter.Value != "" {
				b, ok := parseAnyBool(filter.Value)
				switch {
				case !ok:
					whereParts = append(whereParts, "1 = 0")
				case b:
					whereParts = append(whereParts, fmt.Sprintf("%s = %s", column, d.Placeholder(argIdx)))
					args = append(args, true)
					argIdx++
				default:
					whereParts = append(whereParts, fmt.Sprintf("(%s = %s OR %s IS NULL)", column, d.Placeholder(argIdx), column))
					args = append(args, false)
					argIdx++
				}
			}
		case field.RefEntity != "":
			if filter.Value != "" {
				whereParts = append(whereParts, fmt.Sprintf("%s = %s", column, d.Placeholder(argIdx)))
				if id, err := uuid.Parse(filter.Value); err == nil {
					args = append(args, idArg(d, id))
				} else {
					args = append(args, filter.Value)
				}
				argIdx++
			}
		default:
			if filter.Value != "" {
				whereParts = append(whereParts, d.LowerLike(column)+" LIKE "+d.LowerLike(d.Placeholder(argIdx)))
				args = append(args, "%"+filter.Value+"%")
				argIdx++
			}
		}
	}

	if params.Search != "" {
		var searchParts []string
		pattern := "%" + params.Search + "%"
		paths, err := metadata.SearchFieldPaths(entity)
		if err != nil {
			return "", nil, err
		}
		// Group each table part into one correlated EXISTS. Bind every LIKE
		// separately because SQLite placeholders are positional.
		type tableSearch struct {
			name    string
			columns []string
		}
		var tables []tableSearch
		tableIndex := make(map[string]int)
		for _, path := range paths {
			if path.TablePart == nil {
				column := metadata.ColumnName(path.Field)
				searchParts = append(searchParts, d.LowerLike(column)+" LIKE "+d.LowerLike(d.Placeholder(argIdx)))
				args = append(args, pattern)
				argIdx++
				continue
			}
			name := path.TablePart.Name
			index, ok := tableIndex[name]
			if !ok {
				index = len(tables)
				tableIndex[name] = index
				tables = append(tables, tableSearch{name: name})
			}
			tables[index].columns = append(tables[index].columns, metadata.ColumnName(path.Field))
		}
		for i, tp := range tables {
			alias := fmt.Sprintf("ob_search_tp_%d", i)
			for strings.EqualFold(alias, metadata.TableName(entityName)) {
				alias += "_"
			}
			var matches []string
			for _, column := range tp.columns {
				matches = append(matches, d.LowerLike(alias+"."+column)+" LIKE "+d.LowerLike(d.Placeholder(argIdx)))
				args = append(args, pattern)
				argIdx++
			}
			searchParts = append(searchParts, fmt.Sprintf("EXISTS (SELECT 1 FROM %s AS %s WHERE %s.parent_id = %s.id AND (%s))",
				metadata.TablePartTableName(entityName, tp.name), alias, alias, metadata.TableName(entityName), strings.Join(matches, " OR ")))
		}
		if len(searchParts) > 0 {
			whereParts = append(whereParts, "("+strings.Join(searchParts, " OR ")+")")
		} else {
			// A non-empty search with no searchable fields is an empty result,
			// not an accidental unfiltered list.
			whereParts = append(whereParts, "1=0")
		}
	}

	if cond, condArgs, next, err := choicePredicateSQL(d, entity, params.ChoicePredicates, argIdx); err != nil {
		return "", nil, fmt.Errorf("choice filter: %w", err)
	} else if cond != "" {
		whereParts = append(whereParts, cond)
		args = append(args, condArgs...)
		argIdx = next
	}
	if cond, condArgs, next, err := PredicateSQL(d, entity, params.RowFilter, argIdx); err != nil {
		return "", nil, fmt.Errorf("row filter: %w", err)
	} else if cond != "" {
		whereParts = append(whereParts, cond)
		args = append(args, condArgs...)
		argIdx = next
	}
	if includeKeyset {
		if params.AfterID != nil {
			whereParts = append(whereParts, fmt.Sprintf("id > %s", d.Placeholder(argIdx)))
			args = append(args, idArg(d, *params.AfterID))
			argIdx++
		}
		if params.ThroughID != nil {
			whereParts = append(whereParts, fmt.Sprintf("id <= %s", d.Placeholder(argIdx)))
			args = append(args, idArg(d, *params.ThroughID))
		}
	}

	if len(whereParts) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(whereParts, " AND "), args, nil
}

func (db *DB) List(ctx context.Context, entityName string, entity *metadata.Entity, params ListParams) ([]map[string]any, error) {
	// План 79F (defense-in-depth, по умолчанию выключен): если у сущности есть
	// строковая политика, но список запрошен без вычисления строкового доступа
	// (хендлер не прошёл applyRowFilter/rowFilterFor), отклоняем fail-closed —
	// чтобы обход RLS новым list-хендлером всплывал сразу, а не тихо.
	if db.rlsGuard != nil && !params.RowFilterEvaluated && db.rlsGuard(strings.ToLower(entityName)) {
		return nil, fmt.Errorf("strict RLS: список %q запрошен без вычисления строкового доступа (fail-closed, план 79F)", entityName)
	}
	keyset := params.AfterID != nil || params.ThroughID != nil
	if keyset {
		if params.Offset != 0 {
			return nil, fmt.Errorf("list %s: keyset pagination cannot be combined with offset", entityName)
		}
		if params.Sort != "" && !strings.EqualFold(params.Sort, "id") {
			return nil, fmt.Errorf("list %s: keyset pagination requires sort by id", entityName)
		}
		if params.Dir != "" && !strings.EqualFold(params.Dir, "asc") {
			return nil, fmt.Errorf("list %s: keyset pagination requires ascending order", entityName)
		}
	}
	table := metadata.TableName(entityName)
	cols := ListEntityColumns(entity)
	hasPredefined := entity.Kind == metadata.KindCatalog && len(entity.Predefined) > 0
	whereClause, args, err := db.listWhere(entityName, entity, params, true)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", entityName, err)
	}
	baseSelect := fmt.Sprintf("SELECT %s FROM %s", strings.Join(cols, ", "), table)
	query := baseSelect + whereClause
	// split — порядок по умолчанию «пустые в конце», который этот диалект сам
	// не даёт (см. ниже): тогда непустые и пустые читаются двумя запросами.
	var split *nullsLastOrder

	// sorting
	// Папки впереди — только когда они перемешаны с элементами. Если отбор
	// оставил одни элементы (выбор значения ссылки) или одни папки, is_folder
	// у всех строк одинаков, а ключ сортировки по нему лишь мешает индексу:
	// «первые 50 по коду» превращались в сортировку всего справочника (иерархия
	// адресов 615 тыс. строк — 0,2–0,4 с на каждое ссылочное поле формы).
	foldersFirst := entity.Hierarchical && !params.OnlyFolders && !params.ExcludeFolders
	if keyset {
		query += " ORDER BY id ASC"
	} else if params.Sort == "" && len(entity.OrderBy) > 0 {
		// Порядок по умолчанию из метаданных (order_by): у значений бывает свой
		// порядок, не алфавитный, — «порядок в отчётах» у направлений. Папки
		// по-прежнему идут первыми: перемешать их с элементами значило бы сломать
		// дерево.
		d := db.dialect
		parts := make([]string, 0, len(entity.OrderBy)+1)
		if foldersFirst {
			parts = append(parts, "is_folder DESC")
		}
		for _, spec := range entity.OrderBy {
			name, desc := metadata.SplitOrderSpec(spec)
			col := ""
			var field metadata.Field
			for _, f := range entity.Fields {
				if strings.EqualFold(f.Name, name) {
					col = metadata.ColumnName(f)
					field = f
					break
				}
			}
			if col == "" {
				// Имя проверено metadata.Validate; сюда попадает только устаревшая
				// конфигурация из БД — молча пропускаем, а не роняем список.
				continue
			}
			// Незаполненное — В КОНЕЦ, независимо от направления: «порядок не
			// задан» это не «идёт первым». В SQLite NULL при ASC оказывается
			// сверху, в PostgreSQL при DESC — тоже; поэтому признак пустоты
			// выносим отдельным ключом сортировки.
			empty := col + " IS NULL"
			emptyHasBlank := false
			if field.RefEntity == "" && (field.Type == metadata.FieldTypeString ||
				field.Type == metadata.FieldTypeRichText || field.Type == metadata.FieldTypeImage ||
				field.EnumName != "") {
				empty = "(" + empty + " OR " + col + " = '')"
				emptyHasBlank = true
			}
			parts = append(parts, "CASE WHEN "+empty+" THEN 1 ELSE 0 END ASC")
			expr := col
			// Число на SQLite лежит ТЕКСТОМ (десятичная точность — decimal на
			// стороне Go), и без приведения «100» сортируется раньше «20».
			if field.Type == metadata.FieldTypeNumber && d.Name() == "sqlite" {
				expr = "CAST(" + col + " AS NUMERIC)"
			}
			// «Незаполнено» — один класс, а не два. Без этого внутри группы
			// порядок задаёт само значение: на SQLite NULL при ASC идёт раньше
			// '', и следующий ключ order_by до сравнения не доходит. Для
			// однобранчевого IS NULL группа и так вся NULL, поэтому нормализуем
			// только там, где '' считается пустым наравне с NULL.
			if emptyHasBlank {
				expr = "CASE WHEN " + empty + " THEN NULL ELSE " + expr + " END"
			}
			dir := "ASC"
			if desc {
				dir = "DESC"
			}
			parts = append(parts, expr+" "+dir)
		}
		// Уникальный последний ключ задаёт полный порядок равных значений
		// order_by, в том числе у папок и при устаревших именах полей.
		parts = append(parts, "id ASC")
		query += " ORDER BY " + strings.Join(parts, ", ")
	} else if entity.Hierarchical && params.Sort == "" {
		firstStrCol := "id"
		for _, f := range entity.Fields {
			if f.Type == metadata.FieldTypeString {
				firstStrCol = metadata.ColumnName(f)
				break
			}
		}
		if foldersFirst {
			query += fmt.Sprintf(" ORDER BY is_folder DESC, %s ASC", firstStrCol)
		} else {
			query += fmt.Sprintf(" ORDER BY %s ASC", firstStrCol)
		}
	} else {
		orderCol := "id"
		orderDir := "ASC"
		if strings.EqualFold(params.Dir, "desc") {
			orderDir = "DESC"
		}
		if params.Sort != "" {
			for _, f := range entity.Fields {
				if f.Name == params.Sort {
					orderCol = metadata.ColumnName(f)
					break
				}
			}
		} else {
			// Без заданной сортировки показываем документы по дате, а плоские
			// справочники — по Наименованию либо первому строковому реквизиту.
			// Если подходящего поля нет, сохраняем прежний fallback по id.
			switch entity.Kind {
			case metadata.KindDocument:
				for _, f := range entity.Fields {
					if f.Type == metadata.FieldTypeDate {
						orderCol = metadata.ColumnName(f)
						orderDir = "DESC"
						break
					}
				}
			case metadata.KindCatalog:
				// Код может быть синтезирован нумератором перед Наименованием.
				// Список должен идти по видимому имени, а не по коду.
				for _, f := range entity.Fields {
					if f.Type == metadata.FieldTypeString && strings.EqualFold(f.Name, "Наименование") {
						orderCol = metadata.ColumnName(f)
						orderDir = "ASC"
						break
					}
				}
				if orderCol == "id" {
					for _, f := range entity.Fields {
						if f.Type == metadata.FieldTypeString {
							orderCol = metadata.ColumnName(f)
							orderDir = "ASC"
							break
						}
					}
				}
			}
		}
		if params.Sort == "" && orderCol != "id" {
			// PostgreSQL и SQLite по-разному располагают NULL при ASC/DESC, а
			// пустые значения обязаны идти в конце на обоих. Выражение
			// «CASE WHEN col IS NULL …» в ORDER BY это давало, но запрещало
			// индекс: справочник на 2 млн строк сортировался целиком на каждое
			// открытие списка (24 с при индексе по наименованию). Где диалект
			// сам ставит NULL в конец, хватает обычного ORDER BY; где нет —
			// непустые и пустые читаются раздельно, каждые по индексу.
			if db.dialect.Name() == "postgres" && orderDir == "ASC" || db.dialect.Name() != "postgres" && orderDir == "DESC" {
				query += fmt.Sprintf(" ORDER BY %s %s, id ASC", orderCol, orderDir)
			} else {
				split = &nullsLastOrder{col: orderCol, dir: orderDir}
			}
		} else {
			query += fmt.Sprintf(" ORDER BY %s %s", orderCol, orderDir)
		}
	}

	scan := func(query string, args []any) ([]map[string]any, error) {
		return db.scanListRows(ctx, entityName, entity, cols, hasPredefined, query, args)
	}
	if split != nil {
		if HasTx(ctx) {
			// A borrowed PostgreSQL transaction may be READ COMMITTED and
			// already in use: neither sharing it nor a savepoint fixes the
			// snapshot across statements. Read this List in one statement,
			// retaining the caller's own writes and transaction settings.
			query += fmt.Sprintf(" ORDER BY %s %s NULLS LAST, id ASC", split.col, split.dir)
		} else {
			var result []map[string]any
			err := db.WithReadSnapshot(ctx, func(readCtx context.Context) error {
				readScan := func(query string, args []any) ([]map[string]any, error) {
					return db.scanListRows(readCtx, entityName, entity, cols, hasPredefined, query, args)
				}
				var err error
				result, err = db.listNullsLast(readCtx, entityName, table, baseSelect, whereClause, args, split, params, readScan)
				return err
			})
			return result, err
		}
	}
	if params.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d OFFSET %d", params.Limit, params.Offset)
	}
	return scan(query, args)
}

// nullsLastOrder — порядок «col dir, id», при котором строки с пустым col идут
// последними, а диалект без CASE в ORDER BY ставит их первыми.
type nullsLastOrder struct {
	col string
	dir string
}

// listNullsLast читает страницу в порядке «непустые по col, затем пустые по id»
// двумя запросами, каждый из которых может идти по индексу: сначала непустые
// (ORDER BY col, id + LIMIT/OFFSET страницы), и только если страница ими не
// заполнилась — пустые с остатком смещения. Счёт непустых нужен лишь на
// последних страницах. Результат совпадает с прежним
// «ORDER BY CASE WHEN col IS NULL THEN 1 ELSE 0 END, col, id».
func (db *DB) listNullsLast(ctx context.Context, entityName, table, baseSelect, whereClause string, args []any,
	order *nullsLastOrder, params ListParams,
	scan func(string, []any) ([]map[string]any, error)) ([]map[string]any, error) {
	where := func(cond string) string {
		if strings.TrimSpace(whereClause) == "" {
			return " WHERE " + cond
		}
		return whereClause + " AND " + cond
	}
	notNull := baseSelect + where(order.col+" IS NOT NULL") + fmt.Sprintf(" ORDER BY %s %s, id ASC", order.col, order.dir)
	isNull := baseSelect + where(order.col+" IS NULL") + " ORDER BY id ASC"
	if params.Limit <= 0 {
		head, err := scan(notNull, args)
		if err != nil {
			return nil, err
		}
		tail, err := scan(isNull, args)
		if err != nil {
			return nil, err
		}
		return append(head, tail...), nil
	}
	head, err := scan(notNull+fmt.Sprintf(" LIMIT %d OFFSET %d", params.Limit, params.Offset), args)
	if err != nil {
		return nil, err
	}
	if len(head) >= params.Limit {
		return head, nil
	}
	// Страница добирается пустыми: смещение среди них — за вычетом всех
	// непустых строк выборки.
	var nonNull int
	countSQL := "SELECT COUNT(*) FROM " + table + where(order.col+" IS NOT NULL")
	if err := db.QueryRow(ctx, countSQL, args...).Scan(&nonNull); err != nil {
		return nil, fmt.Errorf("list %s: %w", entityName, err)
	}
	offset := params.Offset - nonNull
	if offset < 0 {
		offset = 0
	}
	tail, err := scan(isNull+fmt.Sprintf(" LIMIT %d OFFSET %d", params.Limit-len(head), offset), args)
	if err != nil {
		return nil, err
	}
	return append(head, tail...), nil
}

// scanListRows выполняет запрос списка и разбирает строки в map по полям
// сущности (общая часть List для одного и двух запросов).
func (db *DB) scanListRows(ctx context.Context, entityName string, entity *metadata.Entity, cols []string,
	hasPredefined bool, query string, args []any) ([]map[string]any, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", entityName, err)
	}
	defer rows.Close()

	var result []map[string]any
	for rows.Next() {
		dest := make([]any, len(cols))
		ptrs := make([]any, len(dest))
		for i := range dest {
			ptrs[i] = &dest[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(cols))
		row["id"] = normalizeValue(dest[0])
		for i, f := range entity.Fields {
			row[f.Name] = normalizeFieldValue(f, dest[i+1])
		}
		off := len(entity.Fields) + 1
		if entity.Kind == metadata.KindDocument {
			row["posted"] = normalizeBool(dest[off])
			off++
		}
		row["deletion_mark"] = normalizeValue(dest[off])
		off++
		if hasPredefined {
			row["_is_predefined"] = normalizeValue(dest[off])
			off++
		}
		if entity.Hierarchical {
			row["is_folder"] = normalizeValue(dest[off])
			off++
			row["parent_id"] = normalizeValue(dest[off])
			// off++
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// CountList returns the total number of rows matching the given params
// (ignoring pagination: Limit, Offset, AfterID and ThroughID).
func (db *DB) CountList(ctx context.Context, entityName string, entity *metadata.Entity, params ListParams) (int, error) {
	table := metadata.TableName(entityName)
	whereClause, args, err := db.listWhere(entityName, entity, params, false)
	if err != nil {
		return 0, fmt.Errorf("count %s: %w", entityName, err)
	}
	q := fmt.Sprintf("SELECT COUNT(*) FROM %s%s", table, whereClause)
	var count int
	if err := db.QueryRow(ctx, q, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("count %s: %w", entityName, err)
	}
	return count, nil
}

// ListContainsID reports whether id belongs to the same filtered set as List
// and CountList. It deliberately ignores search and pagination at the caller's
// discretion; the method itself applies every predicate present in params,
// including choice_filter and row-level access, through the shared WHERE
// builder. Reference pickers use it to validate a selected value without
// inferring membership from the current page.
func (db *DB) ListContainsID(ctx context.Context, entityName string, entity *metadata.Entity, id uuid.UUID, params ListParams) (bool, error) {
	if db.rlsGuard != nil && !params.RowFilterEvaluated && db.rlsGuard(strings.ToLower(entityName)) {
		return false, fmt.Errorf("strict RLS: membership of %q requested without row access evaluation (fail-closed, plan 79F)", entityName)
	}
	table := metadata.TableName(entityName)
	whereClause, args, err := db.listWhere(entityName, entity, params, false)
	if err != nil {
		return false, fmt.Errorf("list contains %s: %w", entityName, err)
	}
	idCondition := fmt.Sprintf("id = %s", db.dialect.Placeholder(len(args)+1))
	if whereClause == "" {
		whereClause = " WHERE " + idCondition
	} else {
		whereClause += " AND " + idCondition
	}
	args = append(args, idArg(db.dialect, id))
	var exists bool
	query := fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM %s%s)", table, whereClause)
	if err := db.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
		return false, fmt.Errorf("list contains %s: %w", entityName, err)
	}
	return exists, nil
}

// GetTablePartRows returns rows of a tablepart for a given parent id, ordered by строка.
func (db *DB) GetTablePartRows(ctx context.Context, entityName, tpName string, parentID uuid.UUID, tp metadata.TablePart) ([]map[string]any, error) {
	d := db.dialect
	table := metadata.TablePartTableName(entityName, tpName)
	cols := []string{"строка"}
	for _, f := range tp.Fields {
		cols = append(cols, metadata.ColumnName(f))
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE parent_id = %s ORDER BY строка",
		strings.Join(cols, ", "), table, d.Placeholder(1))
	rows, err := db.Query(ctx, query, idArg(d, parentID))
	if err != nil {
		return nil, fmt.Errorf("get tablepart %s.%s: %w", entityName, tpName, err)
	}
	defer rows.Close()

	var result []map[string]any
	for rows.Next() {
		dest := make([]any, len(cols))
		ptrs := make([]any, len(dest))
		for i := range dest {
			ptrs[i] = &dest[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(cols))
		row["строка"] = dest[0]
		for i, f := range tp.Fields {
			row[f.Name] = normalizeFieldValue(f, dest[i+1])
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// UpsertTablePartRows replaces all rows for the given parent with the provided rows.
func (db *DB) UpsertTablePartRows(ctx context.Context, entityName, tpName string, parentID uuid.UUID, rows []map[string]any, tp metadata.TablePart) error {
	return db.upsertTablePartRows(ctx, entityName, tpName, parentID, rows, tp, true)
}

// UpsertPostingPreludeTablePartRows persists the table-part snapshot which
// OnPost must observe after OnWrite. Like the versioned header prelude it is
// transaction-only and suppresses required validation for this call alone;
// FinalizePostingPreludeTablePartRows must consume the matching lifecycle in
// the same transaction. Nested writes made by either hook are never exempt.
func (db *DB) UpsertPostingPreludeTablePartRows(ctx context.Context, entityName, tpName string,
	parentID uuid.UUID, rows []map[string]any, tp metadata.TablePart) error {
	if !HasTx(ctx) {
		return errors.New("storage: UpsertPostingPreludeTablePartRows requires an active transaction")
	}
	original, err := db.GetTablePartRows(ctx, entityName, tpName, parentID, tp)
	if err != nil {
		return fmt.Errorf("read tablepart %s.%s before posting prelude: %w", entityName, tpName, err)
	}
	state, err := beginWriteLifecycle(ctx,
		tablePartWriteLifecycleKey(db, entityName, tpName, parentID),
		"posting prelude table part "+entityName+"."+tpName+" "+parentID.String())
	if err != nil {
		return err
	}
	state.tablePartRows = original
	if err := db.upsertTablePartRows(ctx, entityName, tpName, parentID, rows, tp, false); err != nil {
		return err
	}
	return armWriteLifecycle(ctx, state)
}

// FinalizePostingPreludeTablePartRows applies the final OnPost snapshot and
// consumes a matching table-part prelude. When provided is false, omission
// means a partial object and the rows from before the logical operation are
// restored. If OnPost introduces a table part which had no prelude, this falls
// back to the ordinary validated writer.
func (db *DB) FinalizePostingPreludeTablePartRows(ctx context.Context, entityName, tpName string,
	parentID uuid.UUID, rows []map[string]any, provided bool, tp metadata.TablePart) error {
	if !HasTx(ctx) {
		return errors.New("storage: FinalizePostingPreludeTablePartRows requires an active transaction")
	}
	state := lookupWriteLifecycle(ctx, tablePartWriteLifecycleKey(db, entityName, tpName, parentID))
	if state == nil {
		if !provided {
			return nil
		}
		return db.UpsertTablePartRows(ctx, entityName, tpName, parentID, rows, tp)
	}
	if !state.armed.Load() {
		return fmt.Errorf("%w: table-part posting prelude did not complete: %s.%s %s",
			ErrIncompleteWriteLifecycle, entityName, tpName, parentID)
	}

	validateRequired := true
	if !provided {
		rows = state.tablePartRows
		// Omission preserves an already persisted snapshot, including legacy or
		// replicated rows which may predate the local required invariant.
		validateRequired = false
	}
	if err := db.upsertTablePartRows(ctx, entityName, tpName, parentID, rows, tp, validateRequired); err != nil {
		return err
	}
	return finishWriteLifecycle(ctx, state)
}

func (db *DB) upsertTablePartRows(ctx context.Context, entityName, tpName string, parentID uuid.UUID,
	rows []map[string]any, tp metadata.TablePart, validateRequired bool) error {
	// Страховка значений перечислений в строках (#962, Н3): шапочная проверка
	// сюда не достаёт — строки пишутся отдельным вызовом.
	if err := db.enumBackstopRows(ctx, entityName, tp, rows); err != nil {
		return err
	}
	if validateRequired {
		if err := db.requiredBackstopRows(ctx, entityName, tp, rows); err != nil {
			return err
		}
	}
	d := db.dialect
	table := metadata.TablePartTableName(entityName, tpName)

	// Prepare every row before deleting the previous snapshot. In particular,
	// an invalid reference in a later row must not turn a failed replacement
	// into an empty table part when this low-level writer is used without an
	// outer transaction.
	type preparedTablePartRow struct {
		sql  string
		args []any
	}
	prepared := make([]preparedTablePartRow, 0, len(rows))
	for i, row := range rows {
		cols := []string{"id", "parent_id", "строка"}
		placeholders := []string{d.Placeholder(1), d.Placeholder(2), d.Placeholder(3)}
		args := []any{idArg(d, uuid.New()), idArg(d, parentID), i + 1}
		for j, f := range tp.Fields {
			raw, err := fieldValueForWrite(ctx, d, f, row)
			if err != nil {
				return fmt.Errorf("%s.%s[%d]: %w", entityName, tpName, i+1, err)
			}
			val, err := canonicalNumberArg(f, raw)
			if err != nil {
				return fmt.Errorf("%s.%s[%d]: %w", entityName, tpName, i+1, err)
			}
			cols = append(cols, metadata.ColumnName(f))
			placeholders = append(placeholders, d.Placeholder(j+4))
			args = append(args, val)
		}
		prepared = append(prepared, preparedTablePartRow{
			sql: fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
				table, strings.Join(cols, ", "), strings.Join(placeholders, ", ")),
			args: args,
		})
	}

	if err := db.exec(ctx,
		fmt.Sprintf("DELETE FROM %s WHERE parent_id = %s", table, d.Placeholder(1)),
		idArg(d, parentID)); err != nil {
		return fmt.Errorf("delete tablepart %s.%s: %w", entityName, tpName, err)
	}

	for i, row := range prepared {
		if _, err := db.execAllowingFKDiagnosis(ctx, row.sql, row.args...); err != nil {
			classified := classifyConstraintErr(err)
			if errors.Is(classified, ErrForeignKeyViolation) {
				classified = db.explainFKViolation(ctx, &metadata.Entity{Fields: tp.Fields}, rows[i], classified)
			}
			return fmt.Errorf("insert tablepart %s.%s row %d: %w", entityName, tpName, i+1, classified)
		}
	}
	return nil
}

// Delete removes an entity record by id. Tablepart rows cascade automatically.
// Returns an error if the record is a predefined item (_is_predefined = TRUE).
func (db *DB) Delete(ctx context.Context, entityName string, id uuid.UUID) error {
	return db.deleteEntity(ctx, entityName, id, nil)
}

// DeleteVersioned removes an entity record only while its revision still
// matches expectedVersion. This is the delete-side counterpart of
// UpsertVersioned: callers that made a decision from a loaded object can avoid
// deleting a newer state that appeared between that read and the DELETE.
func (db *DB) DeleteVersioned(ctx context.Context, entityName string, id uuid.UUID, expectedVersion int64) error {
	return db.deleteEntity(ctx, entityName, id, &expectedVersion)
}

func (db *DB) deleteEntity(ctx context.Context, entityName string, id uuid.UUID, expectedVersion *int64) error {
	if err := writeAllowed(ctx); err != nil {
		return err
	}
	d := db.dialect
	tbl := metadata.TableName(entityName)
	isPredefined, err := db.isPredefinedRecord(ctx, tbl, id)
	if err != nil {
		return err
	}
	if isPredefined {
		return i18nerr.Errorf("нельзя удалить предопределённый элемент %s", entityName)
	}

	// Only hierarchical catalogs have parent_id. Probing the optional column
	// with a failing SELECT would abort a PostgreSQL transaction.
	hasParent, err := d.ColumnExists(ctx, db, tbl, "parent_id")
	if err != nil {
		return fmt.Errorf("check %s.parent_id: %w", tbl, err)
	}
	if hasParent {
		var childCount int
		if err := db.QueryRow(ctx,
			fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE parent_id = %s AND deletion_mark = %s",
				tbl, d.Placeholder(1), boolFalseLit(d)),
			idArg(d, id),
		).Scan(&childCount); err != nil {
			return fmt.Errorf("count children of %s: %w", entityName, err)
		} else if childCount > 0 {
			return i18nerr.Errorf("нельзя удалить группу: в ней есть элементы (%d шт.)", childCount)
		}
	}

	deleteSQL := fmt.Sprintf("DELETE FROM %s WHERE id = %s", tbl, d.Placeholder(1))
	args := []any{idArg(d, id)}
	if expectedVersion != nil {
		deleteSQL += " AND _version = " + d.Placeholder(2)
		args = append(args, *expectedVersion)
	}
	tag, err := db.Exec(ctx, deleteSQL, args...)
	if err == nil && expectedVersion != nil && tag.RowsAffected != 1 {
		return ErrVersionConflict
	}
	if err == nil {
		// План 82: удалённый объект уходит и из полнотекстового индекса, иначе
		// глобальный поиск отдавал бы битые ссылки на несуществующие карточки.
		if ftsErr := db.DeleteFromFullTextIndex(ctx, entityName, id); ftsErr != nil {
			return ftsErr
		}
		if s := db.GetAuditSettings(ctx); s.Enabled && s.Delete {
			u, _ := auditUserFromCtx(ctx)
			_ = db.Log(ctx, &AuditEntry{
				UserID:     u.UserID,
				UserLogin:  u.UserLogin,
				Action:     "delete",
				EntityName: entityName,
				RecordID:   id.String(),
			})
		}
	}
	return err
}

// SetPosted sets the posted flag on a document.
func (db *DB) SetPosted(ctx context.Context, entityName string, id uuid.UUID, posted bool) error {
	d := db.dialect
	if posted {
		// Инвариант: помеченный на удаление документ нельзя провести. Backstop —
		// точки входа проведения сторожат раньше, это страховка от будущих путей.
		if marked, mErr := db.IsMarkedForDeletion(ctx, entityName, id); mErr != nil {
			return mErr
		} else if marked {
			return ErrPostingDeletionMarked
		}
	}
	err := db.exec(ctx,
		fmt.Sprintf("UPDATE %s SET posted = %s WHERE id = %s",
			metadata.TableName(entityName), d.Placeholder(1), d.Placeholder(2)),
		posted, idArg(d, id))
	if err == nil {
		if s := db.GetAuditSettings(ctx); s.Enabled && s.Post {
			u, _ := auditUserFromCtx(ctx)
			action := "post"
			if !posted {
				action = "unpost"
			}
			_ = db.Log(ctx, &AuditEntry{
				UserID:     u.UserID,
				UserLogin:  u.UserLogin,
				Action:     action,
				EntityKind: "document",
				EntityName: entityName,
				RecordID:   id.String(),
			})
		}
	}
	return err
}

// uuidProvider is implemented by *interpreter.Ref to expose its UUID without
// creating an import cycle between storage and interpreter packages.
type uuidProvider interface{ GetRefUUID() string }

// ErrReferenceTypeMismatch means that a non-empty value cannot be represented
// by a reference column. It is typed so callers can distinguish bad application
// data from a database or driver failure.
var ErrReferenceTypeMismatch = errors.New("несоответствие типов")

// fieldValueDialect extracts a field value and normalizes UUIDs:
// PG accepts uuid.UUID directly; SQLite stores them as TEXT strings.
// refValueAsPointer возвращает указатель на копию значения, если интерфейс
// uuidProvider реализован НА УКАЗАТЕЛЕ (как у interpreter.Ref), а в поле лежит
// сама структура. Так ссылка, скопированная по значению, всё равно доезжает до
// SQL как uuid, а не как непонятная драйверу структура.
func refValueAsPointer(v any) (uuidProvider, bool) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Kind() != reflect.Struct {
		return nil, false
	}
	ptr := reflect.New(rv.Type())
	ptr.Elem().Set(rv)
	p, ok := ptr.Interface().(uuidProvider)
	return p, ok
}

func fieldValueDialect(d Dialect, f metadata.Field, fields map[string]any) (any, error) {
	v, _ := canonicalFieldValue(fields, f.Name)
	if f.RefEntity != "" {
		original := v
		if isNilReferenceValue(v) {
			return nil, nil
		}
		if id, ok := v.(uuid.UUID); ok {
			return idArg(d, id), nil
		}
		// Ссылка могла прийти ЗНАЧЕНИЕМ, а не указателем: GetRefUUID объявлен на
		// указателе, поэтому такая копия не проходила проверку ниже и уезжала в
		// драйвер как есть — «unsupported type interpreter.Ref, a struct», причём
		// в момент записи документа и без подсказки, какое поле виновато.
		if p, ok := refValueAsPointer(v); ok {
			v = p
		}
		if rv, ok := v.(uuidProvider); ok {
			s := rv.GetRefUUID()
			if s == "" {
				return nil, nil
			}
			if id, err := uuid.Parse(s); err == nil {
				return idArg(d, id), nil
			}
			return nil, referenceTypeMismatch(f, original)
		}
		if s, ok := v.(string); ok {
			if s == "" {
				return nil, nil
			}
			if id, err := uuid.Parse(s); err == nil {
				return idArg(d, id), nil
			}
			return nil, referenceTypeMismatch(f, original)
		}
		return nil, referenceTypeMismatch(f, original)
	}
	// Ссылка в НЕссылочной колонке (поле объявлено строкой, а DSL положил ссылку —
	// например копированием реквизита между документами). Пишем представление, как
	// это давно делает регистр (normalizeRegArg): раньше сюда доезжала структура и
	// драйвер падал с «unsupported type», хотя терять было нечего.
	if f.RefEntity == "" && v != nil {
		if p, ok := refValueAsPointer(v); ok {
			v = p
		}
		if _, isRef := v.(uuidProvider); isRef {
			if s, ok := v.(interface{ String() string }); ok {
				v = s.String()
			}
		}
	}
	// SQLite stores time.Time as its .String() representation ("2006-01-02 15:04:05 -0700 MST")
	// which is unreadable by modernc. Normalize to RFC3339 for reliable round-trip.
	if f.Type == metadata.FieldTypeDate && d.Name() == "sqlite" {
		if t, ok := v.(time.Time); ok {
			return t.UTC().Format(time.RFC3339), nil
		}
	}
	return v, nil
}

// fieldValueForWrite keeps exchange compatibility deliberately narrower than
// the normal application path. Replicated data historically coerced malformed
// references to NULL, because the remote node may run a different schema. A
// local/DSL write must instead surface ErrReferenceTypeMismatch to its caller.
func fieldValueForWrite(ctx context.Context, d Dialect, f metadata.Field, fields map[string]any) (any, error) {
	value, err := fieldValueDialect(d, f, fields)
	if err != nil && stageModeFromCtx(ctx).Source == StageSourceExchange {
		return nil, nil
	}
	return value, err
}

func isNilReferenceValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func referenceTypeMismatch(f metadata.Field, value any) error {
	return fmt.Errorf("%w: для реквизита «%s» типа reference:%s передано значение типа «%s»",
		ErrReferenceTypeMismatch, f.Name, f.RefEntity, referenceValueTypeName(value))
}

func referenceValueTypeName(v any) string {
	switch v.(type) {
	case string:
		return "Строка"
	case uuid.UUID:
		return "UUID"
	case uuidProvider:
		return "Ссылка"
	}
	if _, ok := refValueAsPointer(v); ok {
		return "Ссылка"
	}
	return fmt.Sprintf("%T", v)
}

// idArg encodes a UUID for the active backend: PG → uuid.UUID, SQLite → string.
func idArg(d Dialect, id uuid.UUID) any {
	if d.Name() == "sqlite" {
		return id.String()
	}
	return id
}
