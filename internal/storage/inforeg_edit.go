package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
)

var (
	ErrInfoRegConflict = errors.New("information register edit conflict")
	ErrInfoRegDenied   = errors.New("information register edit denied")
	ErrInfoRegMissing  = errors.New("information register record missing")
)

// InfoRegEdit describes a typed patch. Permissions and predicates must be
// derived from the current session, never from the submitted expectation.
type InfoRegEdit struct {
	Source, Target               InfoRegEditKey
	Revision                     string
	Resources                    map[string]any
	CanRead, CanWrite, CanDelete bool
	Read, Write, Delete          *Predicate
	Protected                    map[string]bool
	// Check runs on typed rows in addition to SQL predicates.
	Check func(context.Context, map[string]any, *Predicate) bool
}

// InfoRegPublish receives the DELETE RETURNING row (nil for an update) and
// the actual destination key. An error rolls back the entire edit scope.
type InfoRegPublish func(context.Context, map[string]any, InfoRegEditKey) error

func (db *DB) InfoRegEdit(ctx context.Context, ir *metadata.InfoRegister, e InfoRegEdit, publish InfoRegPublish) error {
	if ir == nil || ir.Recorder || !e.CanRead || !e.CanWrite || e.Revision == "" || len(e.Target.Dimensions) != len(ir.Dimensions) || (ir.Periodic && e.Protected["period"]) {
		return ErrInfoRegDenied
	}
	for _, f := range ir.Dimensions {
		if e.Target.Dimensions[f.Name] == nil || e.Protected[f.Name] {
			return ErrInfoRegDenied
		}
	}
	for name := range e.Resources {
		found := false
		for _, f := range ir.Resources {
			if f.Name == name {
				found = true
				break
			}
		}
		if !found || e.Protected[name] {
			return ErrInfoRegDenied
		}
	}
	return db.WithTxScope(ctx, func(tx context.Context) error {
		if err := db.LockInfoRegisterForPolicyWrite(tx, ir); err != nil {
			return err
		}
		rawResources := make(map[string]any, len(ir.Resources))
		src, err := db.infoRegReadForEdit(tx, ir, e.Source, e.Read, rawResources)
		if err != nil {
			return err
		}
		if src == nil {
			if e.Read != nil || e.Write != nil {
				return ErrInfoRegDenied
			}
			return ErrInfoRegMissing
		}
		if src.Revision != e.Revision {
			return ErrInfoRegConflict
		}
		if !e.allowed(tx, src.Row, e.Read) || !e.allowed(tx, src.Row, e.Write) {
			return ErrInfoRegDenied
		}
		target := e.Target
		if _, _, err = db.infoRegEditPeriodWhere(ir, target, 1); err != nil {
			return err
		}
		target.Dimensions, err = db.resolveInfoRegEditLookupKey(tx, ir, target)
		if err != nil {
			return err
		}
		// Ask the database whether the target identifies the locked source.
		// This also respects numeric scale, timestamp precision and UUID casts.
		where, args, err := db.editCondition(ir, src.Key, e.Revision, e.Write)
		if err != nil {
			return err
		}
		table := metadata.InfoRegTableName(ir.Name)
		var writable bool
		if err = db.QueryRow(tx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE "+where+")", args...).Scan(&writable); err != nil {
			return err
		}
		if !writable {
			return ErrInfoRegDenied
		}
		tw, ta, err := db.editCondition(ir, target, e.Revision, nil)
		if err != nil {
			return err
		}
		var same bool
		if err = db.QueryRow(tx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE "+tw+")", ta...).Scan(&same); err != nil {
			return err
		}
		var deleted map[string]any
		if same {
			target = src.Key
		} else {
			if !e.CanDelete || !e.allowed(tx, src.Row, e.Delete) {
				return ErrInfoRegDenied
			}
			if db.IsSQLite() && infoRegHasNumberDimension(ir) {
				conflict, err := db.equivalentNumberKey(tx, ir, target, true)
				if err != nil {
					return err
				}
				if conflict {
					if e.Read != nil || e.Write != nil {
						return ErrInfoRegDenied
					}
					return ErrInfoRegConflict
				}
			}
			dw, da, err := db.editCondition(ir, src.Key, e.Revision, e.Delete)
			if err != nil {
				return err
			}
			rows, err := db.infoRegDeleteReturning(tx, ir, dw, da, nil, "edit", true)
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return ErrInfoRegDenied
			}
			deleted = rows[0]
		}
		rev, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		if err = db.writeEdit(tx, ir, target, rawResources, e.Resources, rev.String(), same, where, args); err != nil {
			if errors.Is(err, ErrInfoRegConflict) && (e.Read != nil || e.Write != nil) {
				return ErrInfoRegDenied
			}
			return err
		}
		result, err := db.InfoRegReadForEdit(tx, ir, target, e.Write)
		if err != nil {
			return err
		}
		if result == nil || result.Revision != rev.String() || !e.allowed(tx, result.Row, e.Write) {
			return ErrInfoRegDenied
		}
		if publish != nil {
			if err = publish(tx, deleted, result.Key); err != nil {
				return err
			}
		}
		return tx.Err()
	})
}

func (e InfoRegEdit) allowed(ctx context.Context, row map[string]any, p *Predicate) bool {
	return p == nil || (e.Check != nil && e.Check(ctx, row, p))
}

func (db *DB) editCondition(ir *metadata.InfoRegister, key InfoRegEditKey, rev string, p *Predicate) (string, []any, error) {
	w, a := db.infoRegEditDimWhere(ir, key.Dimensions, 1)
	pw, pa, err := db.infoRegEditPeriodWhere(ir, key, len(a)+1)
	if err != nil {
		return "", nil, err
	}
	a = append(a, pa...)
	w += pw + " AND " + InfoRegEditRevisionColumn + " = " + db.dialect.Placeholder(len(a)+1)
	a = append(a, rev)
	if p != nil {
		cond, extra, _, err := PredicateSQLQualified(db.dialect, InfoRegisterPredicateEntity(ir), p, len(a)+1, metadata.InfoRegTableName(ir.Name))
		if err != nil {
			return "", nil, err
		}
		if cond == "" {
			return "", nil, ErrInfoRegDenied
		}
		w += " AND (" + cond + ")"
		a = append(a, extra...)
	}
	return w, a, nil
}

func (db *DB) writeEdit(ctx context.Context, ir *metadata.InfoRegister, key InfoRegEditKey, old, patch map[string]any, rev string, same bool, where string, args []any) error {
	table := metadata.InfoRegTableName(ir.Name)
	var cols, values, sets []string
	if !same {
		args = nil
	}
	add := func(col string, v any) {
		args = append(args, v)
		ph := db.dialect.Placeholder(len(args))
		cols = append(cols, col)
		values = append(values, ph)
		sets = append(sets, col+" = "+ph)
	}
	if !same {
		if ir.Periodic {
			var value any = *key.Period
			if db.IsSQLite() {
				value = key.Period.UTC().Format("2006-01-02 15:04:05.999999999-07:00")
				if key.PeriodText != "" {
					value = key.PeriodText
				}
			}
			add("period", value)
		}
		for _, f := range ir.Dimensions {
			v := physicalRegFieldArg(db.dialect, f, key.Dimensions[f.Name])
			add(metadata.ColumnName(f), db.editValue(v))
		}
	}
	for _, f := range ir.Resources {
		v, ok := patch[f.Name]
		if !ok {
			if !same {
				add(metadata.ColumnName(f), old[f.Name])
			}
			continue
		}
		v, err := normalizeRegField(db.dialect, f, v)
		if err != nil {
			return err
		}
		add(metadata.ColumnName(f), db.editValue(v))
	}
	add("updated_at", time.Now())
	add(InfoRegEditRevisionColumn, rev)
	q := "UPDATE " + table + " SET " + strings.Join(sets, ",") + " WHERE " + where
	if !same {
		q = "INSERT INTO " + table + " (" + strings.Join(cols, ",") + ") VALUES (" + strings.Join(values, ",") + ") ON CONFLICT DO NOTHING"
	}
	if same && db.IsSQLite() {
		args = append(args[len(args)-len(sets):], args[:len(args)-len(sets)]...)
	}
	tag, err := db.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected != 1 {
		return ErrInfoRegConflict
	}
	return nil
}

func (db *DB) editValue(v any) any {
	if t, ok := v.(time.Time); ok && db.IsSQLite() {
		return t.UTC().Format("2006-01-02 15:04:05.999999999-07:00")
	}
	return v
}
