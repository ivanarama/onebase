package interpreter_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func keywordAliasCatalog(t *testing.T, db *storage.DB) *metadata.Entity {
	t.Helper()
	ctx := context.Background()
	ent := &metadata.Entity{
		Name: "Товары",
		Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{ID: "f_name", Name: "Наименование", Type: metadata.FieldTypeString},
			{ID: "f_price", Name: "Цена", Type: metadata.FieldTypeNumber},
		},
	}
	require.NoError(t, db.Migrate(ctx, []*metadata.Entity{ent}))
	for _, row := range []struct {
		name  string
		price int
	}{{"Болт", 5}, {"Гайка", 1}} {
		require.NoError(t, db.Upsert(ctx, ent.Name, uuid.New(),
			map[string]any{"Наименование": row.name, "Цена": row.price}, ent))
	}
	return ent
}

// Однобуквенный псевдоним источника по первой букве объекта («Выпуск КАК В»)
// совпадает с ключевым словом языка запросов. Перед точкой и после КАК в
// разделе ИЗ такое слово — имя источника, а не оператор: раньше «В.Наименование»
// уходило в СУБД как «IN.наименование» и запрос падал синтаксической ошибкой.
// Проверяются все ключевые слова, у которых есть SQL-перевод, — и короткие
// операторы, и слова, размечающие разделы запроса.
func TestQueryKeywordSourceAliasQualifiesFields(t *testing.T) {
	words := []string{
		"В", "И", "ИЛИ", "НЕ", "КАК", "ПО", "ИЗ", "ГДЕ", "ВСЕ", "ЕСТЬ", "МЕЖДУ",
		"ВЫБОР", "КОГДА", "ТОГДА", "ИНАЧЕ", "КОНЕЦ", "УБЫВ", "ВОЗР", "ПУСТО",
		"ИМЕЯ", "ИМЕЮЩИЕ", "ЛЕВОЕ", "ПРАВОЕ", "ПОЛНОЕ", "СОЕДИНЕНИЕ",
		"ВНУТРЕННЕЕ", "РАЗЛИЧНЫЕ", "ВЫБРАТЬ", "ОБЪЕДИНИТЬ", "СГРУППИРОВАТЬ",
		"УПОРЯДОЧИТЬ", "в", "In", "AS", "ON", "OR", "AND", "NOT", "IS", "BY", "ALL",
	}
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ent := keywordAliasCatalog(t, db)
		for _, w := range words {
			t.Run(w, func(t *testing.T) {
				text := fmt.Sprintf("ВЫБРАТЬ %[1]s.Наименование КАК Н ИЗ Справочник.Товары КАК %[1]s "+
					"ГДЕ %[1]s.Цена > 2 УПОРЯДОЧИТЬ ПО %[1]s.Наименование", w)
				src := `Процедура Тест()
					З = Новый Запрос;
					З.Текст = "` + text + `";
					Р = З.Выполнить();
					Возврат Строка(Р.Количество()) + ":" + Р[0].Н;
				КонецПроцедуры`
				assert.Equal(t, "1:Болт", runOnDB(t, db, ent, src))
			})
		}
	})
}

// Тот же псевдоним стоит рядом с настоящими операторами: И/НЕ/В в условии
// остаются операторами, а И./ИЛИ. перед точкой — источниками соединения.
func TestQueryKeywordSourceAliasNextToOperators(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ent := keywordAliasCatalog(t, db)
		const src = `Процедура Тест()
			З = Новый Запрос;
			З.Текст = "ВЫБРАТЬ И.Наименование КАК Н, ИЛИ.Цена КАК Ц
				|ИЗ Справочник.Товары КАК И
				|ВНУТРЕННЕЕ СОЕДИНЕНИЕ Справочник.Товары КАК ИЛИ ПО ИЛИ.Ссылка = И.Ссылка
				|ГДЕ И.Цена > 0 И НЕ ИЛИ.Цена В (1)";
			Р = З.Выполнить();
			Возврат Строка(Р.Количество()) + ":" + Р[0].Н + ":" + Строка(Р[0].Ц);
		КонецПроцедуры`
		assert.Equal(t, "1:Болт:5", runOnDB(t, db, ent, src))
	})
}

// Английское ключевое слово уходит в SQL тем же словом, и псевдоним колонки
// вроде «КАК Desc» обе СУБД принимают именем: такой запрос работал до правки
// и обязан работать после неё.
func TestQueryEnglishKeywordColumnAliasStillWorks(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ent := keywordAliasCatalog(t, db)
		const src = `Процедура Тест()
			З = Новый Запрос;
			З.Текст = "ВЫБРАТЬ Т.Наименование КАК Desc, Т.Цена КАК Asc ИЗ Справочник.Товары КАК Т ГДЕ Т.Цена > 2";
			Р = З.Выполнить();
			Возврат Р[0].Desc + ":" + Строка(Р[0].Asc);
		КонецПроцедуры`
		assert.Equal(t, "Болт:5", runOnDB(t, db, ent, src))
	})
}

// Там, где русское ключевое слово именем не отличить от оператора, запрос
// отклоняется при разборе с объяснением, а не уходит в СУБД невалидным SQL.
// Псевдоним колонки результата упоминается и без точки (УПОРЯДОЧИТЬ ПО Конец,
// где КОНЕЦ закрывает и ВЫБОР), а «В.» без объявленного источника В — просто
// оператор перед точкой.
func TestQueryKeywordAliasAmbiguityExplained(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ent := keywordAliasCatalog(t, db)
		for _, tc := range []struct {
			name, text, want string
		}{
			{
				name: "output alias",
				text: "ВЫБРАТЬ Т.Наименование КАК Конец ИЗ Справочник.Товары КАК Т",
				want: "«Конец» — ключевое слово языка запросов",
			},
			{
				name: "output alias of derived table",
				text: "ВЫБРАТЬ П.В ИЗ (ВЫБРАТЬ Т.Наименование КАК В ИЗ Справочник.Товары КАК Т) КАК П",
				want: "«В» — ключевое слово языка запросов",
			},
			{
				name: "undeclared qualifier",
				text: "ВЫБРАТЬ В.Наименование ИЗ Справочник.Товары КАК Т",
				want: "«В» перед точкой — ключевое слово языка запросов",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := `Процедура Тест()
					З = Новый Запрос;
					З.Текст = "` + tc.text + `";
					Попытка
						З.Выполнить();
						Возврат "без ошибки";
					Исключение
						Возврат ОписаниеОшибки();
					КонецПопытки;
				КонецПроцедуры`
				got := fmt.Sprint(runOnDB(t, db, ent, src))
				assert.Contains(t, got, tc.want)
				assert.False(t, strings.Contains(got, "SQL"), "ошибка дошла до СУБД: %s", got)
			})
		}
	})
}
