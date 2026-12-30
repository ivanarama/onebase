package storage_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestListReferenceOperatorsMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		people := &metadata.Entity{Name: "RefPeople", Kind: metadata.KindCatalog}
		tasks := &metadata.Entity{Name: "RefTasks", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Person", Type: metadata.FieldType("reference:RefPeople"), RefEntity: people.Name},
		}}
		if err := db.Migrate(ctx, []*metadata.Entity{people, tasks}); err != nil {
			t.Fatal(err)
		}
		alice, boris, clara := uuid.New(), uuid.New(), uuid.New()
		for _, person := range []uuid.UUID{alice, boris, clara} {
			if err := db.Upsert(ctx, people.Name, person, map[string]any{}, people); err != nil {
				t.Fatal(err)
			}
		}
		for _, person := range []any{alice, boris, clara, nil} {
			if err := db.Upsert(ctx, tasks.Name, uuid.New(), map[string]any{"Person": person}, tasks); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			op     string
			values []string
			want   int
		}{
			{"eq", []string{alice.String()}, 1},
			{"ne", []string{alice.String()}, 3},
			{"in", []string{alice.String(), clara.String()}, 2},
			{"not_in", []string{alice.String(), clara.String()}, 2},
			{"eq", []string{storage.EmptyListReference}, 1},
			{"not_in", []string{alice.String(), storage.EmptyListReference}, 2},
			{"not_in", []string{"invalid reference"}, 0},
		} {
			params := storage.ListParams{Limit: 1, Filters: map[string]storage.FilterValue{
				"Person": {ReferenceOperator: tc.op, ReferenceValues: tc.values},
			}}
			count, err := db.CountList(ctx, tasks.Name, tasks, params)
			if err != nil || count != tc.want {
				t.Fatalf("%s %v: count=%d, want %d, err=%v", tc.op, tc.values, count, tc.want, err)
			}
			params.Limit = 10
			rows, err := db.List(ctx, tasks.Name, tasks, params)
			if err != nil || len(rows) != tc.want {
				t.Fatalf("%s %v: rows=%d, want %d, err=%v", tc.op, tc.values, len(rows), tc.want, err)
			}
		}
	})
}
