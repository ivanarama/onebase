package storage

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ivantit66/onebase/internal/metadata"
)

// Сам отбор проверяет TestListDateBounds_LocalDay в internal/ui — через HTTP и
// на обоих диалектах. Здесь то, чего на страницах не видно.

func TestDateRangeWhere_PostgresPlaceholders(t *testing.T) {
	conds, args, next := dateRangeWhere(PgDialect{}, "дата", FilterValue{From: "2026-12-29", To: "2026-12-31"}, 3)
	if want := []string{"дата >= $3", "дата < $4"}; !reflect.DeepEqual(conds, want) {
		t.Errorf("условия %q, ожидалось %q", conds, want)
	}
	if want := []any{"2026-12-29", "2027-01-01"}; !reflect.DeepEqual(args, want) || next != 5 {
		t.Errorf("параметры %q, следующий номер %d; ожидалось %q и 5", args, next, want)
	}
}

func TestDateRangeWhere_SQLiteStoredForms(t *testing.T) {
	saved := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = saved })

	ctx := context.Background()
	db, err := ConnectSQLite(ctx, filepath.Join(t.TempDir(), "range.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	doc := &metadata.Entity{Name: "ГраницыДат", Kind: metadata.KindDocument, Fields: []metadata.Field{
		{Name: "Номер", Type: metadata.FieldTypeString}, {Name: "Дата", Type: metadata.FieldTypeDate}}}
	if err := db.Migrate(ctx, []*metadata.Entity{doc}); err != nil {
		t.Fatal(err)
	}
	// 11:59 и 12:00 UTC 29 декабря в крайних зонах: день в тексте — 28-е и 30-е.
	for number, date := range map[string]string{
		"запад":  "2026-12-28T23:59:00-12:00",
		"восток": "2026-12-30T02:00:00+14:00",
		"предел": "9999-12-31",
	} {
		if err := db.Upsert(ctx, doc.Name, uuid.New(), map[string]any{"Номер": number, "Дата": date}, doc); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		f    FilterValue
		want int
	}{
		{"весь день", FilterValue{From: "2026-12-29", To: "2026-12-29"}, 2},
		{"до полудня включительно", FilterValue{To: "2026-12-29T12:00:00Z"}, 2},
		{"с полудня", FilterValue{From: "2026-12-29T12:00:00Z", To: "2027-01-31"}, 1},
		{"последний год: по", FilterValue{To: "9999-12-31"}, 3},
		{"последний год: с", FilterValue{From: "9999-12-31"}, 1},
		{"непонятное начало", FilterValue{From: "когда-нибудь"}, 0},
		{"непонятный конец", FilterValue{From: "2026-12-29", To: "когда-нибудь"}, 0},
	} {
		params := ListParams{Filters: map[string]FilterValue{"Дата": tc.f}}
		rows, err := db.List(ctx, doc.Name, doc, params)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		total, err := db.CountList(ctx, doc.Name, doc, params)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(rows) != tc.want || total != tc.want {
			t.Errorf("%s: строк %d, счётчик %d, ожидалось %d", tc.name, len(rows), total, tc.want)
		}
	}
}

// Функция от колонки индекс не использует — его берёт грубое сравнение.
func TestDateRangeWhere_SQLiteUsesIndex(t *testing.T) {
	ctx := context.Background()
	db, err := ConnectSQLite(ctx, filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	for _, q := range []string{"CREATE TABLE док (id TEXT, дата TEXT)", "CREATE INDEX док_дата ON док (дата)"} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	conds, args, _ := dateRangeWhere(db.dialect, "дата", FilterValue{From: "2026-12-29", To: "2026-12-29"}, 1)
	var id, parent, unused int
	var plan string
	err = db.QueryRow(ctx, "EXPLAIN QUERY PLAN SELECT id FROM док WHERE "+strings.Join(conds, " AND "), args...).
		Scan(&id, &parent, &unused, &plan)
	if err != nil {
		t.Fatal(err)
	}
	if want := "SEARCH док USING INDEX док_дата (дата>? AND дата<?)"; plan != want {
		t.Errorf("план %q, ожидался %q", plan, want)
	}
}
