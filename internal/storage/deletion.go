package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/jackc/pgx/v5"
)

// ErrPostingDeletionMarked возвращается при попытке провести документ, помеченный
// на удаление. Проведённость и пометка на удаление взаимоисключающи (как в 1С).
var ErrPostingDeletionMarked = errors.New("документ помечен на удаление: проведение невозможно")

// IsMarkedForDeletion сообщает, выставлен ли deletion_mark у записи.
// Возвращает (false, nil), если записи нет.
func (db *DB) IsMarkedForDeletion(ctx context.Context, entityName string, id uuid.UUID) (bool, error) {
	d := db.dialect
	var mark bool
	err := db.QueryRow(ctx,
		fmt.Sprintf("SELECT deletion_mark FROM %s WHERE id = %s",
			metadata.TableName(entityName), d.Placeholder(1)),
		idArg(d, id),
	).Scan(&mark)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return mark, nil
}

// EnsureDeletionMark adds deletion_mark column to all entity tables if missing.
func (db *DB) EnsureDeletionMark(ctx context.Context, entities []*metadata.Entity) error {
	d := db.dialect
	typ := d.TypeBool() + " NOT NULL DEFAULT " + boolFalseLit(d)
	for _, e := range entities {
		table := metadata.TableName(e.Name)
		if err := db.AddColumnIfMissing(ctx, table, "deletion_mark", typ); err != nil {
			return fmt.Errorf("ensure deletion_mark %s: %w", e.Name, err)
		}
	}
	return nil
}

// MarkForDeletion sets or clears the deletion_mark flag for a record.
// Returns an error if the record is predefined (_is_predefined = TRUE).
func (db *DB) MarkForDeletion(ctx context.Context, entityName string, id uuid.UUID, mark bool) error {
	d := db.dialect
	table := metadata.TableName(entityName)
	if mark {
		isPredefined, err := db.isPredefinedRecord(ctx, table, id)
		if err != nil {
			return err
		}
		if isPredefined {
			return i18nerr.Errorf("нельзя пометить предопределённый элемент %s на удаление", entityName)
		}
	}
	// _version инкрементируем: пометка/снятие пометки — это изменение объекта,
	// и оптимистическая блокировка (и регистрация в планах обмена, план 86)
	// должны видеть новую ревизию.
	return db.exec(ctx,
		fmt.Sprintf("UPDATE %s SET deletion_mark = %s, _version = _version + 1 WHERE id = %s",
			table, d.Placeholder(1), d.Placeholder(2)),
		mark, idArg(d, id))
}

// MarkForDeletionWithAudit logs a state transition in the same transaction.
func (db *DB) MarkForDeletionWithAudit(ctx context.Context, entity *metadata.Entity, id uuid.UUID, mark bool) error {
	if settings := db.GetAuditSettings(ctx); !settings.Enabled || !settings.Update {
		return db.MarkForDeletion(ctx, entity.Name, id, mark)
	}
	return db.WithTxScope(ctx, func(txCtx context.Context) error {
		if err := db.LockMovementRecorder(txCtx, entity, id); err != nil {
			return err
		}
		d := db.dialect
		var previous bool
		err := db.QueryRow(txCtx, "SELECT deletion_mark FROM "+metadata.TableName(entity.Name)+" WHERE id = "+d.Placeholder(1),
			idArg(d, id)).Scan(&previous)
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
			return db.MarkForDeletion(txCtx, entity.Name, id, mark)
		}
		if err != nil {
			return err
		}
		if err := db.MarkForDeletion(txCtx, entity.Name, id, mark); err != nil {
			return err
		}
		if previous != mark {
			db.logUpdate(txCtx, string(entity.Kind), entity.Name, id,
				[]FieldChange{{Field: "deletion_mark", Old: previous, New: mark}})
		}
		return nil
	})
}

// RefInfo describes a referencing record.
type RefInfo struct {
	EntityName string
	FieldName  string
	Count      int
}

// RefSources — метаданные, в которых CheckRefs ищет ссылки на удаляемый объект.
//
// Интерфейс, а не набор срезов: до #855 сигнатура принимала только
// `[]*metadata.Entity`, и «полное покрытие», которое заявляли и комментарий в
// коде, и PR #801, физически не могло включать регистры — их просто некуда
// было передать. Через интерфейс вызывающий отдаёт весь реестр целиком, и
// «забыть» источник ссылок больше нельзя: под него нет параметра.
// *runtime.Registry реализует его как есть.
type RefSources interface {
	Entities() []*metadata.Entity
	Registers() []*metadata.Register
	InfoRegisters() []*metadata.InfoRegister
	AccountRegisters() []*metadata.AccountRegister
}

// CheckRefs returns all entities/fields that reference the given object.
//
// Это предохранитель перед удалением, поэтому он обязан быть fail-closed.
// Раньше ошибки Scan игнорировались: count оставался нулём, функция отвечала
// «ссылок нет», и объект удалялся, ломая ссылочную целостность. Теперь сбой
// любого подсчёта возвращается вызывающему коду, а тот отказывается удалять.
//
// Проверяются реквизиты сущностей, их табличные части И ссылочные поля всех
// трёх видов регистров (#855): измерения регистра накопления, измерения и
// ресурсы регистра сведений, субконто и ресурсы бухрегистра. Внешних ключей на
// уровне БД там нет, поэтому удалённый товар оставлял бы регистр с движениями
// по несуществующей ссылке — остатки и обороты «висели» бы на пустом месте.
func (db *DB) CheckRefs(ctx context.Context, entityName string, id uuid.UUID, src RefSources) ([]RefInfo, error) {
	var refs []RefInfo
	for _, s := range referenceSources(entityName, src) {
		var count int
		if err := db.QueryRow(ctx,
			fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = %s", s.table, s.column, db.dialect.Placeholder(1)),
			idArg(db.dialect, id)).Scan(&count); err != nil {
			return nil, fmt.Errorf("проверка ссылок %s.%s: %w", s.label, s.field.Name, err)
		}
		if count > 0 {
			refs = append(refs, RefInfo{EntityName: s.label, FieldName: s.field.Name, Count: count})
		}
	}
	return refs, nil
}

// ListMarked returns all records with deletion_mark=true for the given entity.
func (db *DB) ListMarked(ctx context.Context, entityName string, entity *metadata.Entity) ([]map[string]any, error) {
	table := metadata.TableName(entityName)
	cols := []string{"id"}
	for _, f := range entity.Fields {
		cols = append(cols, metadata.ColumnName(f))
	}
	boolTrue := "TRUE"
	if db.dialect.Name() == "sqlite" {
		boolTrue = "1"
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE deletion_mark = %s", strings.Join(cols, ", "), table, boolTrue)
	rows, err := db.Query(ctx, query)
	if err != nil {
		return nil, err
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
		result = append(result, row)
	}
	return result, rows.Err()
}
