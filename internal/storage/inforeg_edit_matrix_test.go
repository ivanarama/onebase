package storage_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestInfoRegEditMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		ir := revisionRegister("EditAtomic")
		require.NoError(t, db.MigrateInfoRegisters(ctx, []*metadata.InfoRegister{ir}))
		var peer *storage.DB
		var err error
		if db.IsSQLite() {
			peer, err = storage.ConnectSQLite(ctx, db.SQLitePath())
		} else {
			var schema string
			require.NoError(t, db.QueryRow(ctx, "SELECT current_schema()").Scan(&schema))
			peer, err = storage.ConnectWithSchema(ctx, os.Getenv("TEST_DATABASE_URL"), schema)
		}
		require.NoError(t, err)
		defer peer.Close()
		a := storage.InfoRegEditKey{Dimensions: map[string]any{"Key": ""}}
		b := storage.InfoRegEditKey{Dimensions: map[string]any{"Key": "B"}}
		put := func(k storage.InfoRegEditKey, v string) {
			t.Helper()
			require.NoError(t, peer.InfoRegSet(ctx, ir, k.Dimensions, map[string]any{"Value": v}, nil))
		}
		put(a, "A")
		e := storage.InfoRegEdit{Source: a, Target: a, CanRead: true, CanWrite: true, Revision: readRevision(t, db, ir, a).Revision, Resources: map[string]any{"Value": "new"}}
		apply := func() error { return db.InfoRegEdit(ctx, ir, e, nil) }
		put(a, "B")
		put(a, "A")
		require.ErrorIs(t, apply(), storage.ErrInfoRegConflict)
		e.Revision = readRevision(t, db, ir, a).Revision
		require.NoError(t, peer.InfoRegDelete(ctx, ir, a.Dimensions, nil))
		require.ErrorIs(t, apply(), storage.ErrInfoRegMissing)
		put(a, "A")
		require.ErrorIs(t, apply(), storage.ErrInfoRegConflict)
		e.Revision = readRevision(t, db, ir, a).Revision
		e.Check = func(context.Context, map[string]any, *storage.Predicate) bool { return true }
		deny := &storage.Predicate{Field: "Value", Op: "eq", Value: "other"}
		e.Read = deny
		require.ErrorIs(t, apply(), storage.ErrInfoRegDenied)
		e.Read = nil
		e.Write = &storage.Predicate{Field: "Value", Op: "eq", Value: "A"}
		require.ErrorIs(t, apply(), storage.ErrInfoRegDenied)
		e.Write = nil
		e.Protected = map[string]bool{"Value": true}
		require.ErrorIs(t, apply(), storage.ErrInfoRegDenied)
		e.Protected = nil
		e.Target = b
		require.ErrorIs(t, apply(), storage.ErrInfoRegDenied)
		e.CanDelete = true
		e.Delete = deny
		require.ErrorIs(t, apply(), storage.ErrInfoRegDenied)
		e.Delete = nil
		// Let an ordinary writer insert the destination in an uncommitted
		// transaction, then start the move on a separate connection.
		inserting := make(chan struct{})
		moved := make(chan error, 1)
		require.NoError(t, peer.WithTx(ctx, func(tx context.Context) error {
			if err := peer.InfoRegSet(tx, ir, b.Dimensions, map[string]any{"Value": "occupied"}, nil); err != nil {
				return err
			}
			go func() { close(inserting); moved <- apply() }()
			<-inserting
			return nil
		}))
		require.ErrorIs(t, <-moved, storage.ErrInfoRegConflict)
		require.NoError(t, db.WithTx(ctx, func(tx context.Context) error {
			err := db.InfoRegEdit(tx, ir, e, nil)
			if !errors.Is(err, storage.ErrInfoRegConflict) {
				return errors.New("expected occupied target conflict")
			}
			return db.QueryRow(tx, "SELECT 1").Scan(new(int))
		}))
		require.Equal(t, e.Revision, readRevision(t, db, ir, a).Revision)
		require.Equal(t, "occupied", readRevision(t, peer, ir, b).Row["Value"])
		require.NoError(t, peer.InfoRegDelete(ctx, ir, b.Dimensions, nil))
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		require.ErrorIs(t, db.InfoRegEdit(cancelCtx, ir, e, func(context.Context, map[string]any, storage.InfoRegEditKey) error { cancel(); return nil }), context.Canceled)
		require.Equal(t, e.Revision, readRevision(t, db, ir, a).Revision)
		e.Target = a
		e.CanDelete = false
		started := make(chan struct{})
		done := make(chan error, 1)
		require.NoError(t, db.InfoRegEdit(ctx, ir, e, func(context.Context, map[string]any, storage.InfoRegEditKey) error {
			go func() { close(started); done <- peer.InfoRegEdit(ctx, ir, e, nil) }()
			<-started
			return nil
		}))
		require.ErrorIs(t, <-done, storage.ErrInfoRegConflict)
		require.ErrorIs(t, apply(), storage.ErrInfoRegConflict)
		e.Revision = readRevision(t, db, ir, a).Revision
		e.Target = b
		e.CanDelete = true
		e.Protected = map[string]bool{"Value": true}
		e.Resources = nil
		require.NoError(t, apply())
		require.Equal(t, "new", readRevision(t, peer, ir, b).Row["Value"])
	})
}

func TestInfoRegEditTypedMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		ir := revisionRegister("EditTyped")
		ir.Periodic = true
		ir.Dimensions = append(ir.Dimensions, metadata.Field{Name: "Amount", Type: "number", Length: 10, Scale: 2}, metadata.Field{Name: "Flag", Type: metadata.FieldTypeBool}, metadata.Field{Name: "Ref", Type: "reference", RefEntity: "Catalog"}, metadata.Field{Name: "Moment", Type: "date"})
		require.NoError(t, db.MigrateInfoRegisters(ctx, []*metadata.InfoRegister{ir}))
		p := time.Date(2026, 10, 25, 1, 30, 5, 0, time.UTC)
		k := storage.InfoRegEditKey{Period: &p, Dimensions: map[string]any{"Key": "", "Amount": "1.00", "Flag": true, "Ref": uuid.New(), "Moment": p}}
		require.NoError(t, db.InfoRegSet(ctx, ir, k.Dimensions, map[string]any{"Value": "A"}, &p))
		src := readRevision(t, db, ir, k)
		k.Dimensions["Amount"] = "1.001"
		local := p.In(time.FixedZone("other", 3600))
		k.Period = &local
		e := storage.InfoRegEdit{Source: src.Key, Target: k, Revision: src.Revision, CanRead: true, CanWrite: true}
		require.NoError(t, db.InfoRegEdit(ctx, ir, e, nil))
		e.Revision = readRevision(t, db, ir, k).Revision
		next := p.Add(123456 * time.Microsecond)
		e.Target.Period = &next
		e.CanDelete = true
		require.NoError(t, db.InfoRegEdit(ctx, ir, e, nil))
		require.Equal(t, "A", readRevision(t, db, ir, e.Target).Row["Value"])
		dims := e.Target.Dimensions
		check := func(period time.Time, want string) {
			t.Helper()
			row, err := db.InfoRegGetExact(ctx, ir, dims, &period)
			require.NoError(t, err)
			require.Equal(t, want, row["Value"])
		}
		check(next, "A")
		require.NoError(t, db.InfoRegSet(ctx, ir, dims, map[string]any{"Value": "sibling"}, &p))
		require.NoError(t, db.InfoRegSet(ctx, ir, dims, map[string]any{"Value": "updated"}, &next))
		check(next, "updated")
		check(p, "sibling")
		require.NoError(t, db.InfoRegDelete(ctx, ir, dims, &next))
		row, err := db.InfoRegGetExact(ctx, ir, dims, &next)
		require.NoError(t, err)
		require.Nil(t, row)
		check(p, "sibling")
	})
}

func TestInfoRegEditMovePreservesProtectedNumber(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		ir := revisionRegister("EditProtectedNumber")
		ir.Resources[0] = metadata.Field{ID: "value", Name: "Value", Type: metadata.FieldTypeNumber, Length: 10, Scale: 3}
		require.NoError(t, db.MigrateInfoRegisters(ctx, []*metadata.InfoRegister{ir}))
		a := storage.InfoRegEditKey{Dimensions: map[string]any{"Key": "A"}}
		b := storage.InfoRegEditKey{Dimensions: map[string]any{"Key": "B"}}
		require.NoError(t, db.InfoRegSet(ctx, ir, a.Dimensions, map[string]any{"Value": "1.235"}, nil))
		ir.Resources[0].Scale = 2
		require.NoError(t, db.MigrateInfoRegisters(ctx, []*metadata.InfoRegister{ir}))
		src := readRevision(t, db, ir, a)
		if db.IsSQLite() {
			require.Equal(t, "1.235", fmt.Sprint(src.Row["Value"]))
		}
		require.NoError(t, db.InfoRegEdit(ctx, ir, storage.InfoRegEdit{
			Source: a, Target: b, Revision: src.Revision,
			CanRead: true, CanWrite: true, CanDelete: true,
			Protected: map[string]bool{"Value": true},
		}, nil))
		require.Equal(t, src.Row["Value"], readRevision(t, db, ir, b).Row["Value"])
	})
}
