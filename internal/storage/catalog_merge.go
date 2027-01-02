package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
)

type ReferenceSite struct {
	Kind     string   `json:"kind"`
	Owner    string   `json:"owner"`
	Part     string   `json:"part,omitempty"`
	Field    string   `json:"field"`
	Table    string   `json:"table"`
	Column   string   `json:"column"`
	Identity []string `json:"identity_columns"`
}

type MergeSite struct {
	ReferenceSite
	Count int `json:"count"`
	// A full information register key can contain restricted dimensions.
	Rows []map[string]any `json:"-"`
}

type MergeResolution struct {
	Use   string `json:"use"`
	Value any    `json:"value,omitempty"`
}

type CatalogMergeRequest struct {
	Target           uuid.UUID                  `json:"target_id"`
	Duplicate        uuid.UUID                  `json:"duplicate_id"`
	TargetVersion    int64                      `json:"expected_target_version"`
	DuplicateVersion int64                      `json:"expected_duplicate_version"`
	Resolution       map[string]MergeResolution `json:"field_resolution"`
}

type MergeConflict struct {
	Kind   string   `json:"kind"`
	Object string   `json:"object"`
	Key    []string `json:"key,omitempty"`
	Count  int      `json:"count"`
}

type MergeOwned struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type CatalogMergePreview struct {
	CatalogMergeRequest
	Sites      []MergeSite     `json:"sites"`
	Conflicts  []MergeConflict `json:"conflicts"`
	Owned      []MergeOwned    `json:"owned_data"`
	Hash       string          `json:"preview_hash"`
	CanExecute bool            `json:"can_execute"`
}

var (
	ErrMergeRequest  = errors.New("invalid catalog merge request")
	ErrMergeMissing  = errors.New("catalog merge object missing")
	ErrMergeConflict = errors.New("catalog merge conflict")
	ErrMergeDenied   = errors.New("catalog merge access denied")
)

// CatalogMergeSources includes the exchange policy even for a read-only preview.
type CatalogMergeSources interface {
	RefSources
	ExchangePlans() []*metadata.ExchangePlan
}

// PreviewCatalogMerge computes a snapshot, never a reservation. An optional
// access check runs on both unmodified objects inside the same snapshot.
func (db *DB) PreviewCatalogMerge(ctx context.Context, src CatalogMergeSources, name string, req CatalogMergeRequest, allowed func(context.Context, map[string]any) bool) (*CatalogMergePreview, error) {
	if src == nil || (reflect.ValueOf(src).Kind() == reflect.Pointer && reflect.ValueOf(src).IsNil()) || name == "" || req.Target == req.Duplicate || req.Target == uuid.Nil || req.Duplicate == uuid.Nil || req.TargetVersion < 1 || req.DuplicateVersion < 1 {
		return nil, ErrMergeRequest
	}
	var e *metadata.Entity
	for _, obj := range src.Entities() {
		if obj == nil || obj.Name == "" {
			return nil, errors.New("invalid entity metadata")
		}
		if obj.Name == name {
			if e != nil || obj.Kind != metadata.KindCatalog {
				return nil, ErrMergeRequest
			}
			e = obj
		}
	}
	if e == nil {
		return nil, ErrMergeMissing
	}
	for _, plan := range src.ExchangePlans() {
		if plan == nil {
			return nil, errors.New("invalid exchange metadata")
		}
		if plan.Includes(e) {
			return nil, fmt.Errorf("%w: %s участвует в плане обмена %s", ErrMergeConflict, name, plan.Name)
		}
	}
	tx, ctx, err := db.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if db.IsPostgres() {
		if _, err = db.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
			return nil, err
		}
	}
	table := metadata.TableName(name)
	cols, err := db.tableColumns(ctx, table)
	if err != nil {
		return nil, err
	}
	schema := map[string]map[string]string{table: cols}
	if len(e.Predefined) > 0 && cols["_is_predefined"] == "" {
		return nil, errors.New("missing predefined flag")
	}
	var pair [2]map[string]any
	for i, id := range []uuid.UUID{req.Target, req.Duplicate} {
		row, err := db.GetByID(ctx, name, id, e)
		if IsNotFound(err) {
			return nil, ErrMergeMissing
		}
		if err != nil {
			return nil, err
		}
		if allowed != nil && !allowed(ctx, row) {
			return nil, ErrMergeDenied
		}
		version, err := strconv.ParseInt(fmt.Sprint(row["_version"]), 10, 64)
		if err != nil {
			return nil, err
		}
		if version != []int64{req.TargetVersion, req.DuplicateVersion}[i] || normalizeBool(row["deletion_mark"]) {
			return nil, ErrMergeConflict
		}
		if cols["_is_predefined"] != "" {
			var flag any
			if err := db.QueryRow(ctx, "SELECT _is_predefined FROM "+table+" WHERE id="+db.dialect.Placeholder(1), idArg(db.dialect, id)).Scan(&flag); err != nil {
				return nil, err
			}
			if normalizeBool(flag) {
				return nil, ErrMergeConflict
			}
		}
		pair[i] = row
	}
	p := &CatalogMergePreview{CatalogMergeRequest: req, Sites: []MergeSite{}, Conflicts: []MergeConflict{}, Owned: []MergeOwned{}}
	p.Resolution = map[string]MergeResolution{}
	overrides := map[string]any{}
	for _, f := range e.Fields {
		choice, ok := req.Resolution[f.Name]
		if !ok {
			choice.Use = "keep_target"
		}
		if choice.Use != "value" && choice.Value != nil {
			return nil, ErrMergeRequest
		}
		switch choice.Use {
		case "keep_target":
		case "take_duplicate", "value":
			val := choice.Value
			if choice.Use == "take_duplicate" {
				val = pair[1][f.Name]
			} else if !validMergeValue(f, val) {
				return nil, ErrMergeRequest
			}
			v, err := fieldValueDialect(db.dialect, f, map[string]any{f.Name: val})
			if err != nil {
				return nil, ErrMergeRequest
			}
			// Match Upsert before binding the CASE arm. SQLite stores decimals as canonical text.
			v, err = canonicalNumberArg(f, v)
			if err != nil {
				return nil, ErrMergeRequest
			}
			overrides[metadata.ColumnName(f)] = v
		default:
			return nil, ErrMergeRequest
		}
		p.Resolution[f.Name] = choice
	}
	for k := range req.Resolution {
		if _, ok := p.Resolution[k]; !ok {
			return nil, ErrMergeRequest
		}
	}
	if e.Hierarchical {
		if err := db.mergeHierarchy(ctx, table, p, pair[0]); err != nil {
			return nil, err
		}
	}
	if err := db.mergeOwned(ctx, e, p); err != nil {
		return nil, err
	}
	sources, err := referenceSources(name, src)
	if err != nil {
		return nil, err
	}
	ids := make([][]map[string]any, 0, len(sources))
	replacements := map[string]map[string]bool{}
	for _, s := range sources {
		if (s.entity != nil && s.entity.Kind != metadata.KindDocument && s.entity.Kind != metadata.KindCatalog) || len(s.Identity) == 0 || s.Field == "" || s.Owner == "" {
			return nil, errors.New("unknown reference identity")
		}
		if schema[s.Table] == nil {
			if s.Kind == "inforeg" {
				if err := db.verifyMergePK(ctx, s.Table, s.Identity); err != nil {
					return nil, err
				}
			}

			schema[s.Table], err = db.tableColumns(ctx, s.Table)
			if err != nil {
				return nil, err
			}
		}
		if !strings.EqualFold(schema[s.Table][s.Column], db.dialect.TypeUUID()) {
			return nil, fmt.Errorf("invalid reference column %s.%s", s.Table, s.Column)
		}
		if replacements[s.Table] == nil {
			replacements[s.Table] = map[string]bool{}
		}
		if replacements[s.Table][s.Column] {
			return nil, errors.New("ambiguous reference column")
		}
		replacements[s.Table][s.Column] = true
		for _, key := range s.Identity {
			if schema[s.Table][key] == "" {
				return nil, fmt.Errorf("missing identity %s.%s", s.Table, key)
			}
		}
		keys := strings.Join(s.Identity, ",")
		q := "SELECT " + keys + " FROM " + s.Table + " WHERE " + s.Column + "=" + db.dialect.Placeholder(1)
		rows, err := db.QueryAll(ctx, q, idArg(db.dialect, req.Duplicate))
		if err != nil {
			return nil, err
		}
		// Sort encoded keys in Go, independent of the database collation.
		ordered := make([]string, 0, len(rows))
		byKey := make(map[string]map[string]any, len(rows))
		for _, row := range rows {
			for _, key := range s.Identity {
				if row[key] == nil {
					return nil, errors.New("incomplete reference identity")
				}
			}

			b, err := json.Marshal(row)
			if err != nil {
				return nil, err
			}
			key := string(b)
			if byKey[key] != nil {
				return nil, errors.New("ambiguous reference identity")
			}
			byKey[key] = row
			ordered = append(ordered, key)
		}
		sort.Strings(ordered)
		for i, key := range ordered {
			rows[i] = byKey[key]
		}
		p.Sites = append(p.Sites, MergeSite{s.ReferenceSite, len(rows), rows})
		ids = append(ids, rows)
	}
	physical := map[string][]string{}
	var extra []mergeKey
	for table := range schema {
		indexes, err := db.readTableIndexes(ctx, table, false)
		if err != nil {
			return nil, err
		}
		for _, idx := range indexes {
			if !idx.Unique {
				continue
			}
			if !idx.Plain || idx.Opaque {
				return nil, fmt.Errorf("unsupported unique index %s.%s", table, idx.Name)
			}
			physical[table] = append(physical[table], idx.Fingerprint())
			extra = append(extra, mergeKey{"unique", table, idx.Columns})
		}
	}
	keys, err := db.mergeKeys(ctx, p, e, sources, replacements, overrides, extra)
	if err != nil {
		return nil, err
	}
	p.CanExecute = len(p.Conflicts) == 0
	for _, item := range p.Owned {
		if item.Count > 0 {
			p.CanExecute = false
		}
	}
	data, err := json.Marshal([]any{"catalog-preview-v1", name, p, ids, schema, e.Fields, e.Indexes, keys, physical})
	if err != nil {
		return nil, err
	}
	p.Hash = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	return p, nil
}

func validMergeValue(f metadata.Field, v any) bool {
	if v == nil {
		return false
	}
	switch f.Type {
	case metadata.FieldTypeDate:
		text, ok := v.(string)
		if !ok {
			return false
		}
		_, dateErr := time.Parse(time.DateOnly, text)
		_, stampErr := time.Parse(time.RFC3339Nano, text)
		return dateErr == nil || stampErr == nil
	case metadata.FieldTypeBool:
		_, ok := v.(bool)
		return ok
	case metadata.FieldTypeNumber:
		switch v.(type) {
		case json.Number, int, int64, float64:
			return true
		}
		return false
	default:
		_, ok := v.(string)
		return ok
	}
}

func (db *DB) mergeHierarchy(ctx context.Context, table string, p *CatalogMergePreview, row map[string]any) error {
	seen := map[string]bool{p.Target.String(): true, p.Duplicate.String(): true}
	parent := row["parent_id"]
	for parent != nil && parent != "" {
		id, err := uuid.Parse(fmt.Sprint(parent))
		if err != nil {
			return err
		}
		if seen[id.String()] {
			p.Conflicts = append(p.Conflicts, MergeConflict{"hierarchy", table, nil, 1})
			break
		}
		seen[id.String()] = true
		var next any
		if err := db.QueryRow(ctx, "SELECT parent_id FROM "+table+" WHERE id="+db.dialect.Placeholder(1), idArg(db.dialect, id)).Scan(&next); err != nil {
			return err
		}
		parent = normalizeValue(next)
	}
	return nil
}

func (db *DB) mergeOwned(ctx context.Context, e *metadata.Entity, p *CatalogMergePreview) error {
	d := db.dialect
	var n int
	err := db.QueryRow(ctx, "SELECT COUNT(*) FROM _attachments WHERE owner_kind='catalog' AND owner_name="+d.Placeholder(1)+" AND owner_id="+d.Placeholder(2), e.Name, idArg(d, p.Duplicate)).Scan(&n)
	if err != nil {
		return err
	}
	p.Owned = append(p.Owned, MergeOwned{"attachments", n})
	for _, tp := range e.TableParts {
		if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM "+metadata.TablePartTableName(e.Name, tp.Name)+" WHERE parent_id="+d.Placeholder(1), idArg(d, p.Duplicate)).Scan(&n); err != nil {
			return err
		}
		p.Owned = append(p.Owned, MergeOwned{tp.Name, n})
	}
	sort.Slice(p.Owned, func(i, j int) bool { return p.Owned[i].Name < p.Owned[j].Name })
	return nil
}

type mergeKey struct {
	Kind    string
	Table   string
	Columns []string
}

// Project all columns of one future key together. Two changed rows can
// collide even when neither key currently contains the target alone.
func (db *DB) mergeKeys(ctx context.Context, p *CatalogMergePreview, e *metadata.Entity, sources []referenceSource, refs map[string]map[string]bool, overrides map[string]any, keys []mergeKey) ([]mergeKey, error) {
	tables := map[string]*metadata.Entity{metadata.TableName(e.Name): e}
	info := map[string][]string{}
	for _, s := range sources {
		if s.entity != nil && s.Part == "" {
			tables[s.Table] = s.entity
		}
		if s.Kind == "inforeg" {
			info[s.Table] = s.Identity
		}
	}
	check := func(table, kind string, key []string) error {
		if len(key) == 0 {
			return errors.New("empty merge key")
		}
		var args []any
		bind := func(v any) string { args = append(args, v); return db.dialect.Placeholder(len(args)) }
		var expr, names, nonNull []string
		changed := false
		for i, col := range key {
			x := quoteIdent(col)
			var cases string
			if v, ok := overrides[col]; ok && table == metadata.TableName(e.Name) {
				if refs[table][col] && fmt.Sprint(v) == p.Duplicate.String() {
					v = idArg(db.dialect, p.Target)
				}
				cases = " WHEN id=" + bind(idArg(db.dialect, p.Target)) + " THEN " + bind(v)
			}
			if refs[table][col] {
				cases += " WHEN " + quoteIdent(col) + "=" + bind(idArg(db.dialect, p.Duplicate)) + " THEN " + bind(idArg(db.dialect, p.Target))
			}
			if cases != "" {
				x = "CASE" + cases + " ELSE " + quoteIdent(col) + " END"
				changed = true
			}
			alias := fmt.Sprintf("k%d", i)
			expr = append(expr, x+" AS "+alias)
			names = append(names, alias)
			nonNull = append(nonNull, alias+" IS NOT NULL")
		}
		if !changed {
			return nil
		}
		q := "SELECT COUNT(*) FROM (SELECT 1 FROM (SELECT " + strings.Join(expr, ",") + " FROM " + table + ") projected WHERE " + strings.Join(nonNull, " AND ") + " GROUP BY " + strings.Join(names, ",") + " HAVING COUNT(*)>1) collisions"
		var n int
		if err := db.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			p.Conflicts = append(p.Conflicts, MergeConflict{kind, table, key, n})
		}
		return nil
	}
	for table, obj := range tables {
		indexes, err := desiredEntityIndexes(obj)
		if err != nil {
			return nil, err
		}
		for _, idx := range indexes {
			if idx.Unique {
				keys = append(keys, mergeKey{"unique", table, idx.Columns})
			}
		}
	}
	for table, key := range info {
		keys = append(keys, mergeKey{"info_pk", table, key})
	}
	// Use the same ordered keys for collision checks and the schema fingerprint.
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Table != b.Table {
			return a.Table < b.Table
		}
		return slices.Compare(a.Columns, b.Columns) < 0
	})
	// Managed indexes usually occur in both metadata and the live catalog.
	keys = slices.CompactFunc(keys, func(a, b mergeKey) bool {
		return a.Table == b.Table && a.Kind == b.Kind && slices.Equal(a.Columns, b.Columns)
	})
	for _, k := range keys {
		if err := check(k.Table, k.Kind, k.Columns); err != nil {
			return nil, err
		}
	}
	sort.Slice(p.Conflicts, func(i, j int) bool {
		a, b := p.Conflicts[i], p.Conflicts[j]
		return a.Kind+"."+a.Object+"."+strings.Join(a.Key, ",") < b.Kind+"."+b.Object+"."+strings.Join(b.Key, ",")
	})
	return keys, nil
}

func (db *DB) verifyMergePK(ctx context.Context, table string, expected []string) error {
	var actual []string
	if db.IsPostgres() {
		cols, _, err := db.pgPrimaryKey(ctx, table)
		if err != nil {
			return err
		}
		actual = cols
	} else {
		rows, err := db.Query(ctx, "SELECT name FROM pragma_table_info(?) WHERE pk>0 ORDER BY pk", table)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			actual = append(actual, name)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if !stringSlicesEqual(actual, expected) {
		return fmt.Errorf("unexpected primary key for %s", table)
	}
	return nil
}
