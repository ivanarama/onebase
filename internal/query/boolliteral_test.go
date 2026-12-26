package query_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
)

func boolLiteralEntity() *metadata.Entity {
	return &metadata.Entity{
		Name: "ПрофилиИзвлечения",
		Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "Наименование", Type: metadata.FieldTypeString},
			{Name: "Активен", Type: metadata.FieldTypeBool},
			{Name: "Создан", Type: metadata.FieldTypeDate},
		},
	}
}

// issue #704: Истина/Ложь в тексте запроса — литералы, а не имена колонок.
// Раньше они доезжали до SQL как идентификаторы («... = истина»), и запрос падал
// «no such column». Литерал диалектозависим: PostgreSQL хранит булево как
// BOOLEAN, SQLite — как INTEGER 0/1 (см. Dialect.TypeBool).
func TestBoolLiteral_SQLiteVsPostgres(t *testing.T) {
	ent := boolLiteralEntity()
	src := `ВЫБРАТЬ Наименование ИЗ Справочник.ПрофилиИзвлечения ГДЕ Активен = Истина ИЛИ Активен = Ложь`

	cases := []struct {
		name    string
		dialect storage.Dialect
		want    string
	}{
		{"sqlite", storage.SQLiteDialect{}, "WHERE активен = 1 OR активен = 0"},
		{"postgres", storage.PgDialect{}, "WHERE активен = TRUE OR активен = FALSE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := query.Compile(src, query.CompileOpts{
				Entities: []*metadata.Entity{ent},
				Dialect:  c.dialect,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.SQL, c.want) {
				t.Errorf("ожидалось %q в SQL:\n%s", c.want, r.SQL)
			}
			if strings.Contains(strings.ToLower(r.SQL), "истина") ||
				strings.Contains(strings.ToLower(r.SQL), "ложь") {
				t.Errorf("булев литерал уехал в SQL именем колонки:\n%s", r.SQL)
			}
		})
	}
}

// BoolColumns records proven boolean projections for SQLite result decoding.
func TestBoolColumns(t *testing.T) {
	ent := boolLiteralEntity()
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "поле под своим именем",
			src:  `ВЫБРАТЬ Активен ИЗ Справочник.ПрофилиИзвлечения`,
			want: []string{"активен"},
		},
		{
			name: "поле под алиасом",
			src:  `ВЫБРАТЬ Активен КАК А ИЗ Справочник.ПрофилиИзвлечения`,
			want: []string{"а"},
		},
		{
			name: "небулево поле не отмечается",
			src:  `ВЫБРАТЬ Наименование ИЗ Справочник.ПрофилиИзвлечения`,
			want: nil,
		},
		{
			name: "булевы литералы и альтернативы",
			src: `ВЫБРАТЬ
				ИСТИНА КАК Литерал,
				ВЫБОР КОГДА Активен ТОГДА ЛОЖЬ ИНАЧЕ ИСТИНА КОНЕЦ КАК Чат,
				ЕСТЬNULL(Активен, ЛОЖЬ) КАК Сообщение,
				ВЫБОР КОГДА Активен ТОГДА ЕСТЬNULL(Активен, ИСТИНА) ИНАЧЕ NULL КОНЕЦ КАК СПропуском,
				ВЫБОР КОГДА Активен ТОГДА 1 ИНАЧЕ 0 КОНЕЦ КАК Число,
				ЕСТЬNULL("false", "true") КАК Текст
				ИЗ Справочник.ПрофилиИзвлечения`,
			want: []string{"литерал", "чат", "сообщение", "спропуском"},
		},
		{
			name: "смешанные типы не преобразуются",
			src: `ВЫБРАТЬ ВЫБОР КОГДА Активен ТОГДА 1 ИНАЧЕ ЛОЖЬ КОНЕЦ КАК Код
				ИЗ Справочник.ПрофилиИзвлечения`,
		},
		{
			name: "агрегат — тип неизвестен",
			src:  `ВЫБРАТЬ КОЛИЧЕСТВО(Активен) КАК К ИЗ Справочник.ПрофилиИзвлечения`,
			want: nil,
		},
		{
			name: "ОБЪЕДИНИТЬ — проекция неоднозначна",
			src: `ВЫБРАТЬ Активен ИЗ Справочник.ПрофилиИзвлечения ` +
				`ОБЪЕДИНИТЬ ВСЕ ВЫБРАТЬ Активен ИЗ Справочник.ПрофилиИзвлечения`,
			want: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := query.Compile(c.src, query.CompileOpts{
				Entities: []*metadata.Entity{ent},
				Dialect:  storage.SQLiteDialect{},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.BoolColumns, c.want) {
				t.Errorf("BoolColumns = %v, ожидалось %v\nSQL: %s", r.BoolColumns, c.want, r.SQL)
			}
		})
	}
}

func TestLegacyTypedColumns_JoinKeepsBoolAndDateContracts(t *testing.T) {
	ent := boolLiteralEntity()
	res, err := query.Compile(
		`ВЫБРАТЬ л.Активен, л.Создан ИЗ Справочник.ПрофилиИзвлечения КАК л `+
			`ЛЕВОЕ СОЕДИНЕНИЕ Справочник.ПрофилиИзвлечения КАК п ПО 1 = 1`,
		query.CompileOpts{Entities: []*metadata.Entity{ent}, Dialect: storage.SQLiteDialect{}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.BoolColumns, []string{"активен"}) {
		t.Errorf("BoolColumns = %v, ожидалось [активен]", res.BoolColumns)
	}
	if !slices.Equal(res.DateColumns, []string{"создан"}) {
		t.Errorf("DateColumns = %v, ожидалось [создан]", res.DateColumns)
	}
	if len(res.TypedColumns) != 0 {
		t.Errorf("TypedColumns при JOIN = %v, ожидалась fail-closed пустая карта", res.TypedColumns)
	}
}

// Слово остаётся именем там, где оно синтаксически имя: после точки (поле
// «Истина» у источника) и в позиции алиаса «КАК Истина». Иначе литерал сломал
// бы существующие конфигурации с таким полем.
func TestBoolLiteral_NotSubstitutedForNames(t *testing.T) {
	// Источник с одноимённым полем.
	withField := &metadata.Entity{
		Name: "Настройка",
		Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "Истина", Type: metadata.FieldTypeString},
		},
	}
	// Источник БЕЗ такого поля: здесь «Истина» защищена только алиасом вывода,
	// поэтому именно этот случай ловит подстановку литерала в ссылку на алиас.
	noField := &metadata.Entity{
		Name: "Товар",
		Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "Наименование", Type: metadata.FieldTypeString},
		},
	}
	cases := []struct {
		name string
		ent  *metadata.Entity
		src  string
		want string
	}{
		{
			name: "после точки и в алиасе",
			ent:  withField,
			src:  `ВЫБРАТЬ Н.Истина КАК Истина ИЗ Справочник.Настройка КАК Н`,
			want: "н.истина AS истина",
		},
		{
			// Поле источника важнее литерала: иначе конфигурация с таким полем
			// молча читала бы константу вместо колонки.
			name: "без префикса — поле источника",
			ent:  withField,
			src:  `ВЫБРАТЬ Истина ИЗ Справочник.Настройка`,
			want: "истина",
		},
		{
			// Ссылка на объявленный выше алиас вывода — это колонка результата,
			// а не литерал: иначе сортировка шла бы по константе.
			name: "ссылка на алиас в УПОРЯДОЧИТЬ",
			ent:  noField,
			src: `ВЫБРАТЬ Наименование КАК Истина ИЗ Справочник.Товар ` +
				`УПОРЯДОЧИТЬ ПО Истина`,
			want: "ORDER BY истина",
		},
		{
			name: "ссылка на алиас в СГРУППИРОВАТЬ",
			ent:  noField,
			src: `ВЫБРАТЬ Наименование КАК Истина ИЗ Справочник.Товар ` +
				`СГРУППИРОВАТЬ ПО Истина`,
			want: "GROUP BY истина",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := query.Compile(c.src, query.CompileOpts{
				Entities: []*metadata.Entity{c.ent},
				Dialect:  storage.SQLiteDialect{},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.SQL, c.want) {
				t.Errorf("имя поля заменено литералом, ожидалось %q:\n%s", c.want, r.SQL)
			}
		})
	}
}
