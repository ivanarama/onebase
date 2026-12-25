package storage

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/ivantit66/onebase/internal/metadata"
)

// CheckTemporalTypes проверяет весь проект до первого изменения схемы.
// TEXT на SQLite не отличает момент от календарной даты.
func (db *DB) CheckTemporalTypes(ctx context.Context, entities []*metadata.Entity, regs []*metadata.Register, infos []*metadata.InfoRegister) error {
	check := func(logical string, fields []metadata.Field) error {
		for _, legacy := range db.physicalLegacyNames(metadata.LegacySQLIdents(logical)) {
			if err := db.temporalTable(ctx, legacy, fields, false); err != nil {
				return err
			}
		}
		return db.temporalTable(ctx, metadata.SQLIdent(logical), fields, false)
	}
	for _, e := range entities {
		if err := check(metadata.TableLogical(e.Name), e.Fields); err != nil {
			return err
		}
		for _, tp := range e.TableParts {
			if err := check(metadata.TablePartTableLogical(e.Name, tp.Name), tp.Fields); err != nil {
				return err
			}
		}
	}
	for _, r := range regs {
		fields := append(append(append([]metadata.Field{}, r.Dimensions...), r.Resources...), r.Attributes...)
		if err := check(metadata.RegisterTableLogical(r.Name), fields); err != nil {
			return err
		}
	}
	for _, r := range infos {
		if err := check(metadata.InfoRegTableLogical(r.Name), append(append([]metadata.Field{}, r.Dimensions...), r.Resources...)); err != nil {
			return err
		}
	}
	return nil
}

func localSignature(s string) bool { return strings.HasPrefix(s, "localdate") }

// При apply проверка и регистрация выполняются внутри транзакции DDL,
// до CREATE: после него новую колонку уже не отличить от неподписанной.
func (db *DB) temporalTable(ctx context.Context, table string, fields []metadata.Field, apply bool) error {
	exists, err := db.TableExists(ctx, "_schema_temporal_types")
	if err != nil {
		return err
	}
	d := db.dialect
	prev := map[string]string{}
	if exists {
		rows, err := db.Query(ctx, "SELECT column_name,field_type FROM _schema_temporal_types WHERE table_name="+d.Placeholder(1), table)
		if err != nil {
			return err
		}
		for rows.Next() {
			var col, sig string
			if err := rows.Scan(&col, &sig); err != nil {
				rows.Close()
				return err
			}
			if sig != "date" && sig != "localdate(day)" && sig != "localdate(second)" {
				rows.Close()
				return fmt.Errorf("%s.%s: неизвестная временная подпись %q", table, col, sig)
			}
			prev[col] = sig
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	stored, err := db.loadSchemaMap(ctx, table)
	if err != nil {
		return err
	}
	actual, err := db.tableColumns(ctx, table)
	if err != nil {
		return err
	}
	known := maps.Clone(prev)
	original := maps.Clone(prev)
	for _, st := range stored {
		if old, ok := known[st.Column]; ok && old != st.Type && (prev[st.Column] != "" || localSignature(old) || localSignature(st.Type)) {
			return fmt.Errorf("%s.%s: конфликт подписей %s и %s", table, st.Column, old, st.Type)
		}
		known[st.Column] = st.Type
	}
	next := map[string]string{}
	for _, f := range fields {
		col := metadata.ColumnName(f)
		source := col
		if st, ok := stored[f.ID]; ok && f.ID != "" && actual[st.Column] != "" {
			source = st.Column
		}
		want := metadata.FieldSignature(f)
		old := known[source]
		if f.Type == metadata.FieldTypeLocalDate {
			if want != "localdate(day)" && want != "localdate(second)" {
				return fmt.Errorf("%s.%s: неверная precision %q", table, col, f.Precision)
			}
			if _, present := actual[source]; old == "" && present {
				old = "unknown"
			}
			for _, legacy := range db.physicalLegacyNames(metadata.LegacySQLIdents(metadata.LogicalColumnName(f))) {
				if _, ok := actual[legacy]; ok && legacy != source {
					return fmt.Errorf("%s.%s: unknown → %s (legacy %s)", table, col, want, legacy)
				}
			}
			if snake := toSnakeCase(f.Name); db.IsPostgres() && snake != col && snake != source && actual[snake] != "" {
				return fmt.Errorf("%s.%s: unknown → %s (legacy %s)", table, col, want, snake)
			}
		}
		if old == want && localSignature(want) {
			if typ, ok := actual[source]; ok && !strings.EqualFold(typ, fieldType(d, f)) {
				return fmt.Errorf("%s.%s: физический тип %s не соответствует %s", table, col, typ, want)
			}
		}
		if (localSignature(old) || localSignature(want)) && old != "" && old != want {
			return fmt.Errorf("%s.%s: смена типа %s → %s запрещена", table, col, old, want)
		}
		if source != col && known[col] != "" && known[col] != want && (localSignature(known[col]) || localSignature(want)) {
			return fmt.Errorf("%s.%s: смена типа %s → %s запрещена", table, col, known[col], want)
		}
		if f.Type == metadata.FieldTypeDate || f.Type == metadata.FieldTypeLocalDate {
			next[col] = want
		}
		if source != col {
			delete(prev, source)
		}
		delete(prev, col)
	}
	if !apply {
		return nil
	}
	if !exists && len(next) == 0 {
		return nil
	}
	if !exists {
		if _, err := db.Exec(ctx, "CREATE TABLE IF NOT EXISTS _schema_temporal_types (table_name TEXT NOT NULL, column_name TEXT NOT NULL, field_type TEXT NOT NULL, PRIMARY KEY(table_name,column_name))"); err != nil {
			return err
		}
	}
	// Сохраняем подписи осиротевших колонок до их физического удаления.
	for col, sig := range prev {
		if actual[col] != "" {
			next[col] = sig
		}
	}
	if maps.Equal(original, next) {
		return nil
	}
	if _, err := db.Exec(ctx, "DELETE FROM _schema_temporal_types WHERE table_name="+d.Placeholder(1), table); err != nil {
		return err
	}
	for col, sig := range next {
		q := fmt.Sprintf("INSERT INTO _schema_temporal_types(table_name,column_name,field_type) VALUES (%s,%s,%s)", d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		if _, err := db.Exec(ctx, q, table, col, sig); err != nil {
			return err
		}
	}
	return nil
}
