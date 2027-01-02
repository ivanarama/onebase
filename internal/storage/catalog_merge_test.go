package storage_test

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func (s graphSources) ExchangePlans() []*metadata.ExchangePlan { return nil }

func TestPreviewCatalogMergeMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		cat := &metadata.Entity{Name: "Каталог", Kind: metadata.KindCatalog, Hierarchical: true, Fields: []metadata.Field{graphString("Название"), graphString("Описание")}}
		ref := graphRef("Ссылка", cat.Name)
		obj := &metadata.Entity{Name: "Объект", Kind: metadata.KindCatalog, Fields: []metadata.Field{ref}, Indexes: []metadata.IndexSpec{{Unique: true, Fields: []string{ref.Name}}}}
		info := &metadata.InfoRegister{Name: "Цены", Dimensions: []metadata.Field{ref}}
		src := graphSources{entities: []*metadata.Entity{cat, obj}, info: []*metadata.InfoRegister{info}}
		graphMust(t, db.Migrate(ctx, src.entities))
		graphMust(t, db.MigrateInfoRegisters(ctx, src.info))
		a, b := graphID(1), graphID(2)
		for i := 1; i <= 4; i++ {
			graphMust(t, db.Upsert(ctx, cat.Name, graphID(i), map[string]any{"Название": "элемент"}, cat))
		}
		req := storage.CatalogMergeRequest{Target: a, Duplicate: b, TargetVersion: 1, DuplicateVersion: 1}
		preview := func() *storage.CatalogMergePreview {
			p, err := db.PreviewCatalogMerge(ctx, src, cat.Name, req, nil)
			graphMust(t, err)
			return p
		}
		first := preview()
		if !first.CanExecute || len(first.Sites) != 3 || !reflect.DeepEqual(first, preview()) {
			t.Fatalf("unexpected preview %+v", first)
		}
		req.Resolution = map[string]storage.MergeResolution{"Название": {Use: "take_duplicate"}, "Описание": {Use: "keep_target"}}
		changed := preview()
		req.Resolution = map[string]storage.MergeResolution{"Описание": {Use: "keep_target"}, "Название": {Use: "take_duplicate"}}
		if first.Hash == changed.Hash || preview().Hash != changed.Hash {
			t.Fatal("resolution hash")
		}
		for i := 1; i <= 2; i++ {
			graphMust(t, db.Upsert(ctx, obj.Name, graphID(i+10), map[string]any{ref.Name: graphID(i)}, obj))
			graphMust(t, db.InfoRegSet(ctx, info, map[string]any{ref.Name: graphID(i)}, nil, nil))
		}
		parent := func(i, j int) {
			_, err := db.Exec(ctx, "UPDATE "+metadata.TableName(cat.Name)+" SET parent_id="+db.Dialect().Placeholder(1)+" WHERE id="+db.Dialect().Placeholder(2), graphID(j).String(), graphID(i).String())
			graphMust(t, err)
		}
		parent(1, 2)
		conflict := preview()
		if conflict.CanExecute || len(conflict.Conflicts) != 3 || conflict.Conflicts[0].Kind != "hierarchy" || conflict.Conflicts[1].Kind != "info_pk" || conflict.Conflicts[2].Kind != "unique" {
			t.Fatalf("%+v", conflict)
		}
		parent(1, 3)
		parent(3, 4)
		parent(4, 2)
		long := preview()
		if len(long.Conflicts) != 3 || long.Hash == conflict.Hash {
			t.Fatal("long hierarchy or changed identity")
		}
		refs, err := db.CheckRefs(ctx, cat.Name, b, src)
		graphMust(t, err)
		if len(refs) != 3 {
			t.Fatalf("refs: %+v", refs)
		}
		for _, s := range long.Sites {
			if s.Count != 1 {
				t.Fatal(s)
			}
		}
		_, err = db.Exec(ctx, "UPDATE "+metadata.TableName(obj.Name)+" SET _version=_version+1")
		graphMust(t, err)
		version := preview()
		if version.Hash == long.Hash {
			t.Fatal("stale version")
		}
		_, err = db.Exec(ctx, "ALTER TABLE "+metadata.TableName(obj.Name)+" ADD COLUMN extra TEXT")
		graphMust(t, err)
		if version.Hash == preview().Hash {
			t.Fatal("stale schema")
		}
		reg := &metadata.Register{Name: "Остатки", Dimensions: []metadata.Field{ref}, Resources: []metadata.Field{{Name: "Количество", Type: metadata.FieldTypeNumber}}, Totals: metadata.RegisterTotals{Enabled: true}}
		src.regs = []*metadata.Register{reg}
		graphMust(t, db.MigrateRegisters(ctx, src.regs))
		graphMust(t, db.WriteMovements(ctx, reg.Name, "Док", graphID(33), []map[string]any{{"ВидДвижения": "Приход", "Количество": float64(12), ref.Name: b}}, reg, nil))
		tables := []string{metadata.RegisterTotalsTableName(reg.Name), metadata.RegisterTableName(reg.Name)}
		before := mergeSnapshot(t, db, tables)
		if len(before[tables[0]]) == 0 || len(preview().Sites) != 4 || !reflect.DeepEqual(before, mergeSnapshot(t, db, tables)) {
			t.Fatal("register totals changed or missing")
		}
		if _, err := db.PreviewCatalogMerge(ctx, nil, cat.Name, req, nil); err == nil {
			t.Fatal("nil registry")
		}
		for _, q := range []string{"ALTER TABLE " + metadata.TableName(obj.Name) + " RENAME COLUMN " + metadata.ColumnName(ref) + " TO broken", "DROP TABLE " + metadata.InfoRegTableName(info.Name)} {
			if q == "DROP TABLE "+metadata.InfoRegTableName(info.Name) {
				_, err = db.Exec(ctx, "ALTER TABLE "+metadata.TableName(obj.Name)+" RENAME COLUMN broken TO "+metadata.ColumnName(ref))
				graphMust(t, err)
			}
			_, err = db.Exec(ctx, q)
			graphMust(t, err)
			if _, err = db.PreviewCatalogMerge(ctx, src, cat.Name, req, nil); err == nil {
				t.Fatal(q)
			}
			if _, err = db.CheckRefs(ctx, cat.Name, b, src); err == nil {
				t.Fatal(q)
			}
		}
	})
}

func mergeSnapshot(t *testing.T, db *storage.DB, tables []string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range tables {
		rows, err := db.QueryAll(context.Background(), "SELECT * FROM "+table)
		graphMust(t, err)
		for _, r := range rows {
			b, err := json.Marshal(r)
			graphMust(t, err)
			out[table] = append(out[table], string(b))
		}
		sort.Strings(out[table])
	}
	return out
}
