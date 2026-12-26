package resultfilter_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/resultfilter"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestReportReferenceFilterKeepsIdentityPrivate(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		catalog := &metadata.Entity{Name: "Channel", Kind: metadata.KindCatalog, Fields: []metadata.Field{{Name: "Наименование", Type: "string"}}}
		entity := &metadata.Entity{Name: "Entries", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Label", Type: "string"},
			{Name: "Channel", Type: "reference:Channel", RefEntity: "Channel"},
		}}
		entities := []*metadata.Entity{catalog, entity}
		if err := db.Migrate(ctx, entities); err != nil {
			t.Fatal(err)
		}
		ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		for i, id := range ids {
			if err := db.Upsert(ctx, catalog.Name, id, map[string]any{"Наименование": "Same presentation"}, catalog); err != nil {
				t.Fatal(err)
			}
			if err := db.Upsert(ctx, entity.Name, uuid.New(), map[string]any{"Label": string(rune('a' + i)), "Channel": id}, entity); err != nil {
				t.Fatal(err)
			}
		}
		text := "ВЫБРАТЬ П.Label КАК label, П.Channel КАК channel ИЗ Справочник.Entries КАК П УПОРЯДОЧИТЬ ПО П.Label"
		opts := query.CompileOpts{Entities: entities, Dialect: db.Dialect()}
		base, err := query.Compile(text, opts)
		if err != nil {
			t.Fatal(err)
		}
		baseline, _, err := query.Run(ctx, db, &base)
		if err != nil || len(baseline) != 3 {
			t.Fatalf("baseline rows: %+v, %v", baseline, err)
		}
		lookup := func(_, name string) *metadata.Entity {
			if name == entity.Name {
				return entity
			}
			return nil
		}
		allowed := func(query.SourceRef, *metadata.Entity, string, bool) bool { return true }
		filters := []report.Filter{{Field: "channel", Op: "in", Values: []string{ids[1].String(), ids[2].String()}}}
		opts.ReportFilterPaths = resultfilter.KeyPaths(resultfilter.Schema(base, lookup, allowed), filters)
		if len(opts.ReportFilterPaths) != 1 {
			t.Fatalf("reference projection was not proven: %+v", base.Projection)
		}
		compiled, err := query.Compile(text, opts)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := resultfilter.New(resultfilter.Schema(compiled, lookup, allowed), filters, nil,
			func(_ resultfilter.Field, op string, values []string) ([]uuid.UUID, error) {
				if op != "in" || len(values) != 2 {
					t.Fatalf("unexpected selection %s %v", op, values)
				}
				return ids[1:], nil
			})
		if err != nil {
			t.Fatal(err)
		}
		got, err := resultfilter.Run(ctx, db, &compiled, plan, resultfilter.Options{MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Rows) != 2 || got.Rows[0]["label"] != "b" || got.Rows[1]["label"] != "c" || got.Rows[0]["channel"] != baseline[1]["channel"] || got.Rows[1]["channel"] != baseline[2]["channel"] {
			t.Fatalf("matched a presentation instead of the selected identities: %+v", got)
		}
		if !slices.Equal(got.Columns, []string{"label", "channel"}) || len(got.Rows[0]) != 2 {
			t.Fatalf("private identity escaped the filter: %+v", got)
		}
	})
}

func TestReportSchemaUsesExplicitSingleSource(t *testing.T) {
	channel := &metadata.Entity{Name: "Channel", Kind: metadata.KindCatalog, Fields: []metadata.Field{
		{Name: "Наименование", Type: "string"},
	}}
	entry := &metadata.Entity{Name: "Entries", Kind: metadata.KindCatalog, Fields: []metadata.Field{
		{Name: "Channel", Type: "reference:Channel", RefEntity: "Channel"},
		{Name: "Amount", Type: "number"},
	}}
	result, err := query.Compile("ВЫБРАТЬ Channel, Amount ИЗ Справочник.Entries", query.CompileOpts{
		Entities: []*metadata.Entity{entry, channel},
	})
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(_, name string) *metadata.Entity {
		if name == entry.Name {
			return entry
		}
		return nil
	}
	allow := func(query.SourceRef, *metadata.Entity, string, bool) bool { return true }
	fields := resultfilter.Schema(result, lookup, allow)
	if len(fields) != 2 || fields[0].RefEntity != channel.Name || fields[1].Name != "amount" || fields[1].Type != "number" {
		t.Fatalf("single explicit source with a label join: %+v", fields)
	}
	denyAmount := func(_ query.SourceRef, _ *metadata.Entity, field string, _ bool) bool { return field != "Amount" }
	if fields := resultfilter.Schema(result, lookup, denyAmount); len(fields) != 1 || fields[0].Name != "channel" {
		t.Fatalf("closed field must not be offered: %+v", fields)
	}
	result.SourceOccurrences = append(result.SourceOccurrences, query.SourceOccurrence{
		SourceRef: query.SourceRef{Kind: "catalog", Name: entry.Name}, Qualifier: "second",
	})
	if fields := resultfilter.Schema(result, lookup, allow); len(fields) != 0 {
		t.Fatalf("unqualified fields with two explicit sources: %+v", fields)
	}
}
