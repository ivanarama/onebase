package interpreter_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dsl/lexer"
	"github.com/ivantit66/onebase/internal/dsl/parser"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

// Строка() целого обязана печатать его точно — так же, как конкатенация,
// СтрШаблон и ЗаписатьJSON. Раньше целое шло через float64: разряды за 2^53
// терялись, а 9223372036854775807 переполнял int64(f) и менял знак. Типичный
// «Объект.ВнешнийИД = Строка(Данные.id)» после ПрочитатьJSON молча портил
// идентификатор (#2871).
func TestStringOfJSONIntegerIsExact(t *testing.T) {
	got := evalJSON(t, `Процедура Тест()
	Д = ПрочитатьJSON("{""d"":9007199254740993,""m"":9223372036854775807,""n"":-9223372036854775808}");
	Отчёт = "";
	Для Каждого Имя Из СтрРазделить("d,m,n", ",") Цикл
		Ч = Д.Получить(Имя);
		Отчёт = Отчёт + Имя + "=" + Строка(Ч) + "/равно=" + Строка(Строка(Ч) = "" + Ч) + ";";
	КонецЦикла;
	Возврат Отчёт;
КонецПроцедуры`)
	assert.Equal(t,
		"d=9007199254740993/равно=true;"+
			"m=9223372036854775807/равно=true;"+
			"n=-9223372036854775808/равно=true;",
		got)
}

// Тот же int64 приходит из запроса: целое выражение без таблицы оба диалекта
// отдают как int64. Литерал за пределами int64 SQLite хранит как REAL, а
// PostgreSQL — как numeric; Строка() обязана дать одинаковый точный текст,
// а не переполненный int64(f) с обратным знаком.
func TestStringOfQueryIntegerIsExact(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		got := runQueryModule(t, db, `Процедура Тест()
	Запрос = Новый Запрос;
	Запрос.Текст = "ВЫБРАТЬ 9007199254740993 КАК Ч, 9223372036854775807 КАК М, 9223372036854775808 КАК Б";
	Стр = Запрос.Выполнить().Выгрузить().Получить(0);
	Возврат Строка(Стр.Ч) + "/равно=" + Строка(Строка(Стр.Ч) = "" + Стр.Ч) + ";"
		+ Строка(Стр.М) + "/равно=" + Строка(Строка(Стр.М) = "" + Стр.М) + ";"
		+ Строка(Стр.Б) + ";";
КонецПроцедуры`)
		assert.Equal(t,
			"9007199254740993/равно=true;"+
				"9223372036854775807/равно=true;"+
				"9223372036854775808;",
			got)
	})
}

// runQueryModule исполняет модуль с настоящим Запрос поверх базы — так же, как
// его подключают eval и procrun.
func runQueryModule(t *testing.T, db *storage.DB, src string) any {
	t.Helper()
	prog, err := parser.New(lexer.New(src, "test.os")).ParseProgram()
	require.NoError(t, err)
	require.NotEmpty(t, prog.Procedures)
	factory := interpreter.NewQueryFactory(context.Background(), db, &entityReg{})
	extra := map[string]any{
		"__factory_Запрос": factory,
		"__factory_Query":  factory,
	}
	var result any
	require.NoError(t, interpreter.New().RunWithResult(prog.Procedures[0], runtime.NewObject("Test", metadata.KindDocument), &result, extra))
	return result
}
