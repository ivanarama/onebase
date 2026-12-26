package resultfilter_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/resultfilter"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestSortReportBeforeLimitAndRejectUnprovenFields(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		entry := &metadata.Entity{Name: "Entries", Kind: metadata.KindCatalog, Fields: []metadata.Field{
			{Name: "Label", Type: "string"},
			{Name: "Section", Type: "string"},
			{Name: "Stamp", Type: "datetime"},
			{Name: "Secret", Type: "string"},
		}}
		if err := db.Migrate(ctx, []*metadata.Entity{entry}); err != nil {
			t.Fatal(err)
		}
		for _, row := range []struct {
			label, section string
			day            int
		}{
			{"A older", "A", 1}, {"B newest", "B", 8}, {"A newer", "A", 3},
		} {
			err := db.Upsert(ctx, entry.Name, uuid.New(), map[string]any{
				"Label": row.label, "Section": row.section, "Stamp": time.Date(2026, 12, row.day, 0, 0, 0, 0, time.UTC),
			}, entry)
			if err != nil {
				t.Fatal(err)
			}
		}
		source, err := query.Compile(
			"ВЫБРАТЬ П.Label КАК label, П.Section КАК section, П.Stamp КАК stamp, П.Secret КАК secret ИЗ Справочник.Entries КАК П УПОРЯДОЧИТЬ ПО label",
			query.CompileOpts{Entities: []*metadata.Entity{entry}, Dialect: db.Dialect()})
		if err != nil {
			t.Fatal(err)
		}
		fields := resultfilter.Schema(source, func(_, _ string) *metadata.Entity { return entry },
			func(_ query.SourceRef, _ *metadata.Entity, field string, _ bool) bool { return field != "Secret" })
		keys := []report.SortKey{{Field: "section", Dir: "asc"}, {Field: "stamp", Dir: "desc"}}
		ordered, err := resultfilter.OrderSource(source, fields, keys, db.IsSQLite())
		if err != nil {
			t.Fatal(err)
		}
		got, _, truncated, err := query.RunLimit(ctx, db, &ordered, 2)
		if err != nil {
			t.Fatal(err)
		}
		labels := make([]string, len(got))
		for i, row := range got {
			labels[i], _ = row["label"].(string)
		}
		if !truncated || !slices.Equal(labels, []string{"A newer", "A older"}) {
			t.Fatalf("bad ordered first page: %v, truncated %t", labels, truncated)
		}
		for _, invalid := range [][]report.SortKey{
			{{Field: "secret", Dir: "asc"}},
			{{Field: "section", Dir: "unexpected"}},
			{{Field: "stamp", Dir: "desc"}, {Field: "STAMP", Dir: "asc"}},
		} {
			if _, err := resultfilter.OrderSource(source, fields, invalid, db.IsSQLite()); err == nil {
				t.Fatalf("accepted invalid settings: %+v", invalid)
			}
		}
	})
}
