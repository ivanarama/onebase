package query_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestTypedColumns_FailClosed(t *testing.T) {
	left := &metadata.Entity{
		Name: "Левая", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "УникальноеЧисло", Type: metadata.FieldTypeNumber},
			{Name: "Конфликт", Type: metadata.FieldTypeNumber},
		},
	}
	right := &metadata.Entity{
		Name: "Правая", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "УникальнаяСтрока", Type: metadata.FieldTypeString},
			{Name: "Конфликт", Type: metadata.FieldTypeString},
		},
	}
	opts := query.CompileOpts{Entities: []*metadata.Entity{left, right}, Dialect: storage.SQLiteDialect{}}

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "уникальное поле второго источника",
			src:  `ВЫБРАТЬ п.УникальнаяСтрока ИЗ Справочник.Левая КАК л ЛЕВОЕ СОЕДИНЕНИЕ Справочник.Правая КАК п ПО 1 = 1`,
		},
		{
			name: "одно имя разных типов",
			src:  `ВЫБРАТЬ л.Конфликт, п.Конфликт ИЗ Справочник.Левая КАК л ЛЕВОЕ СОЕДИНЕНИЕ Справочник.Правая КАК п ПО 1 = 1`,
		},
		{
			name: "выражение",
			src:  `ВЫБРАТЬ УникальноеЧисло + 1 КАК Итог ИЗ Справочник.Левая`,
		},
		{
			name: "объединение",
			src:  `ВЫБРАТЬ УникальноеЧисло ИЗ Справочник.Левая ОБЪЕДИНИТЬ ВСЕ ВЫБРАТЬ Конфликт ИЗ Справочник.Левая`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := query.Compile(tc.src, opts)
			require.NoError(t, err)
			assert.Empty(t, res.TypedColumns)
			assert.Empty(t, res.JoinNumbers)
		})
	}
}

func TestTypedColumns_RegisterSystemFieldsAreExplicit(t *testing.T) {
	reg := &metadata.Register{Name: "Остатки"}
	res, err := query.Compile(
		`ВЫБРАТЬ Период, ВидДвижения ИЗ РегистрНакопления.Остатки`,
		query.CompileOpts{Registers: []*metadata.Register{reg}, Dialect: storage.SQLiteDialect{}},
	)
	require.NoError(t, err)
	require.Equal(t, metadata.FieldTypeDate, res.TypedColumns["period"].Type)
	require.Equal(t, metadata.FieldTypeString, res.TypedColumns["вид_движения"].Type)
	require.Equal(t, "period", res.DSLColumnAliases["период"])
	require.Equal(t, "вид_движения", res.DSLColumnAliases["виддвижения"])

	entity := &metadata.Entity{
		Name: "Произвольное", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{{Name: "Период", Type: metadata.FieldTypeNumber}},
	}
	res, err = query.Compile(
		`ВЫБРАТЬ Период ИЗ Справочник.Произвольное`,
		query.CompileOpts{Entities: []*metadata.Entity{entity}, Dialect: storage.SQLiteDialect{}},
	)
	require.NoError(t, err)
	require.Equal(t, metadata.FieldTypeNumber, res.TypedColumns["период"].Type)
}

func TestJoinNumberOutputKeys(t *testing.T) {
	entity := &metadata.Entity{Name: "Товар", Kind: metadata.KindCatalog, Fields: []metadata.Field{{Name: "Цена", Type: metadata.FieldTypeNumber}}}
	for _, dialect := range []storage.Dialect{storage.SQLiteDialect{}, storage.PgDialect{}} {
		opts := query.CompileOpts{Entities: []*metadata.Entity{entity}, Dialect: dialect}
		for _, tc := range []struct {
			columns string
			want    []string
		}{
			{"а.Цена, 1, 'цена', NULL", []string{"цена"}},
			{"а.Цена, 1 КАК Цена", nil},
			{"а.Цена КАК id, б.Цена КАК Ссылка", nil},
			{"а.Цена, б.*", nil},
			{"а.Цена, 1 + 2", nil},
			{"а.Цена, Цел(1) + (2)", nil},
			{"а.Цена, Неизвестная(1)", nil},
			{"а.Цена КАК trunc, Цел(1.25)", map[string][]string{"sqlite": {"trunc"}}[dialect.Name()]},
			{"а.Цена КАК extract, Год(б.Дата)", map[string][]string{"sqlite": {"extract"}}[dialect.Name()]},
			{"а.Цена КАК date_trunc, НачалоДня(б.Дата)", map[string][]string{"sqlite": {"date_trunc"}}[dialect.Name()]},
			{"а.Цена, АБС(1) КАК Цена", nil},
			{"а.Цена КАК abs, АБС(1)", map[string][]string{"sqlite": {"abs"}}[dialect.Name()]},
		} {
			res, err := query.Compile("ВЫБРАТЬ "+tc.columns+" ИЗ Справочник.Товар КАК а ЛЕВОЕ СОЕДИНЕНИЕ Справочник.Товар КАК б ПО а.Ссылка = б.Ссылка", opts)
			require.NoError(t, err)
			assert.Equal(t, tc.want, res.JoinNumbers, "%s: %s", dialect.Name(), tc.columns)
		}
	}
}
