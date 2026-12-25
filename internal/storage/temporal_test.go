package storage_test

import (
	"testing"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestLocalDateSchemaIdentity(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		f := metadata.Field{Name: "Birthday", Type: metadata.FieldTypeLocalDate, ID: "birth"}
		e := &metadata.Entity{Name: "People", Kind: metadata.KindCatalog, Fields: []metadata.Field{f}, TableParts: []metadata.TablePart{{Name: "Dates", Fields: []metadata.Field{f}}}}
		entities := []*metadata.Entity{e}
		require.NoError(t, db.Migrate(ctx, entities))
		e.Fields[0].Name = "Anniversary"
		require.NoError(t, db.Migrate(ctx, entities))
		var n int
		require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM _schema_temporal_types WHERE table_name='people' AND column_name='anniversary' AND field_type='localdate(day)'").Scan(&n))
		require.Equal(t, 1, n)
		require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM _schema_temporal_types WHERE table_name='people' AND column_name='birthday'").Scan(&n))
		require.Zero(t, n)
		e.TableParts[0].Fields[0].Type = metadata.FieldTypeDate
		e.Fields = append(e.Fields, metadata.Field{Name: "Extra", Type: metadata.FieldTypeString})
		before := physicalSchemaSnapshot(t, db)
		_, err := db.PlanMigration(ctx, entities, nil, nil)
		require.ErrorContains(t, err, "localdate(day) → date")
		require.ErrorContains(t, db.Migrate(ctx, entities), "localdate(day) → date")
		require.Equal(t, before, physicalSchemaSnapshot(t, db))
		e.TableParts[0].Fields[0] = f
		_, err = db.Exec(ctx, "UPDATE _schema_temporal_types SET field_type='date' WHERE table_name='people'")
		require.NoError(t, err)
		_, err = db.PlanMigration(ctx, entities, nil, nil)
		require.ErrorContains(t, err, "конфликт подписей")
		require.ErrorContains(t, db.Migrate(ctx, entities), "конфликт подписей")
		require.Equal(t, before, physicalSchemaSnapshot(t, db))
	})
}
