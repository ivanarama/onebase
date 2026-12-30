package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// Дата в журнале сравнивается как момент, в каком бы виде она ни пришла:
// time.Time в любой зоне, указатель, строка REST. Зону задаёт сам тест — в UTC
// тексты старого и нового значения совпадают, и дефекта не видно.
func TestAuditDateDiff_Matrix(t *testing.T) {
	saved := time.Local
	t.Cleanup(func() { time.Local = saved })
	for _, zone := range []*time.Location{
		time.FixedZone("UTC+5", 5*60*60), time.FixedZone("UTC-5", -5*60*60),
	} {
		t.Run(zone.String(), func(t *testing.T) {
			time.Local = zone
			dbtest.ForEachDialect(t, checkAuditDateDiff)
		})
	}
}

// Булево значение хранится в SQLite числом 0/1, а форма, REST и DSL передают
// true/false: журнал сравнивает смысл, а не представление.
func TestAuditBoolDiff_Matrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		cases := []auditDiffCase{
			{"осталась истина", true, true, false},
			{"осталась ложь", false, false, false},
			{"осталась незаданной", nil, nil, false},
			{"истина строкой", true, "true", false},

			{"стала ложью", true, false, true},
			{"стала истиной", false, true, true},
			{"стала ложью строкой", true, "false", true},
			// Незаданное — не ложь: activity-отбор различает их.
			{"незаданная стала ложью", nil, false, true},
			{"ложь очищена", false, nil, true},
		}
		if db.IsSQLite() { // PostgreSQL число в булеву колонку не примет.
			cases = append(cases,
				auditDiffCase{"истина числом", true, float64(1), false},
				auditDiffCase{"стала ложью числом", true, float64(0), true},
			)
		}
		checkAuditDiff(t, db, metadata.Field{Name: "Оплачен", Type: metadata.FieldTypeBool}, cases)
	})
}

func checkAuditDateDiff(t *testing.T, db *storage.DB) {
	day := time.Date(2026, 12, 29, 0, 0, 0, 0, time.Local)
	withFraction := day.Add(123456789 * time.Nanosecond)
	nextDay := day.AddDate(0, 0, 1)
	var noDate *time.Time

	cases := []auditDiffCase{
		{"тот же момент", day, day, false},
		{"тот же момент в UTC", day, day.UTC(), false},
		{"указатель на тот же момент", day, &day, false},
		{"строка со смещением", day, day.Format(time.RFC3339), false},
		{"строка без зоны", day, "2026-12-29T00:00:00", false},
		{"строка-день", day, "2026-12-29", false},
		// ТекущаяДатаВремя() несёт наносекунды, а SQLite хранит секунды.
		{"доли секунды", withFraction, withFraction, false},
		{"осталась пустой", nil, nil, false},
		{"пустая и нулевая", nil, time.Time{}, false},
		{"пустая и пустой указатель", nil, noDate, false},

		{"другой день", day, nextDay, true},
		{"другой день указателем", day, &nextDay, true},
		{"другой день строкой", day, "2026-12-30", true},
		{"другая секунда", day, day.Add(time.Second), true},
		// Те же стенные часы в другой зоне — другой момент.
		{"те же часы в UTC", day, time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), true},
		{"заполнена", nil, day, true},
		{"очищена", day, nil, true},
		{"очищена пустым указателем", day, noDate, true},
	}
	if db.IsSQLite() { // PostgreSQL такие строки в колонку даты не примет.
		cases = append(cases,
			auditDiffCase{"пустая и пустая строка", nil, "", false},
			auditDiffCase{"нераспознанная строка та же", "позже", "позже", false},
			auditDiffCase{"нераспознанная строка другая", "позже", "скоро", true},
		)
	}

	checkAuditDiff(t, db, metadata.Field{Name: "Дата", Type: metadata.FieldTypeDate}, cases)
}

type auditDiffCase struct {
	name     string
	old, new any
	changed  bool
}

// checkAuditDiff создаёт документ с прежним значением реквизита, записывает
// новое и сверяет, появилась ли в журнале строка об изменении.
func checkAuditDiff(t *testing.T, db *storage.DB, field metadata.Field, cases []auditDiffCase) {
	t.Helper()
	ctx := context.Background()
	doc := &metadata.Entity{
		Name: "AuditDiffDoc", Kind: metadata.KindDocument, Fields: []metadata.Field{field},
	}
	if err := db.Migrate(ctx, []*metadata.Entity{doc}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		// Правки идут двумя путями: Upsert и запись с проверкой версии (форма, REST).
		for path, write := range map[string]func(id uuid.UUID) error{
			"Upsert": func(id uuid.UUID) error {
				return db.Upsert(ctx, doc.Name, id, map[string]any{field.Name: tc.new}, doc)
			},
			"UpsertVersioned": func(id uuid.UUID) error {
				version := int64(1)
				return db.UpsertVersioned(ctx, doc.Name, id, map[string]any{field.Name: tc.new}, doc, &version)
			},
		} {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				id := uuid.New()
				if err := db.Upsert(ctx, doc.Name, id, map[string]any{field.Name: tc.old}, doc); err != nil {
					t.Fatalf("создание: %v", err)
				}
				if err := write(id); err != nil {
					t.Fatalf("повторная запись: %v", err)
				}
				entries, err := db.AuditByRecord(ctx, doc.Name, id)
				if err != nil {
					t.Fatal(err)
				}
				var updates []*storage.AuditEntry
				for _, entry := range entries {
					if entry.Action == "update" {
						updates = append(updates, entry)
					}
				}
				if want := map[bool]int{true: 1}[tc.changed]; len(updates) != want {
					t.Fatalf("строк об изменении: %d, ожидалось %d", len(updates), want)
				}
			})
		}
	}
}
