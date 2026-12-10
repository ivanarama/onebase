package interpreter_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dsl/lexer"
	"github.com/ivantit66/onebase/internal/dsl/parser"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
)

func evalJSON(t *testing.T, src string) any {
	t.Helper()
	l := lexer.New(src, "test.os")
	p := parser.New(l)
	prog, err := p.ParseProgram()
	require.NoError(t, err)
	require.NotEmpty(t, prog.Procedures)

	interp := interpreter.New()
	obj := runtime.NewObject("Test", metadata.KindDocument)
	var result any
	err = interp.RunWithResult(prog.Procedures[0], obj, &result)
	require.NoError(t, err)
	return result
}

func TestReadJSON_Object(t *testing.T) {
	src := `Процедура Тест()
		м = ПрочитатьJSON("{""a"":1,""b"":""two""}");
		Возврат м.Получить("a") = 1 И м.Получить("b") = "two";
	КонецПроцедуры`
	assert.Equal(t, true, evalJSON(t, src))
}

func TestReadJSON_Array(t *testing.T) {
	src := `Процедура Тест()
		arr = ПрочитатьJSON("[10,20,30]");
		Возврат arr.Количество() = 3 И arr[0] + arr[2] = 40;
	КонецПроцедуры`
	assert.Equal(t, true, evalJSON(t, src))
}

func TestReadJSON_Nested(t *testing.T) {
	src := `Процедура Тест()
		с = ПрочитатьJSON("{""товары"":[{""имя"":""A""}]}");
		товар = с.Получить("товары")[0];
		Возврат товар.Получить("имя");
	КонецПроцедуры`
	assert.Equal(t, "A", evalJSON(t, src))
}

func TestWriteJSON_Roundtrip(t *testing.T) {
	src := `Процедура Тест()
		исх = "{""a"":1,""b"":[2,3]}";
		м = ПрочитатьJSON(исх);
		Возврат ЗаписатьJSON(м);
	КонецПроцедуры`
	out, ok := evalJSON(t, src).(string)
	require.True(t, ok)

	var v1, v2 any
	require.NoError(t, json.Unmarshal([]byte(`{"a":1,"b":[2,3]}`), &v1))
	require.NoError(t, json.Unmarshal([]byte(out), &v2))
	assert.Equal(t, v1, v2)
}

func TestReadJSON_InvalidJSON_Error(t *testing.T) {
	src := `Процедура Тест()
		Попытка
			ПрочитатьJSON("{bad json}");
			Возврат "no error";
		Исключение
			Возврат "caught: " + ОписаниеОшибки();
		КонецПопытки;
	КонецПроцедуры`
	result, ok := evalJSON(t, src).(string)
	require.True(t, ok)
	assert.Contains(t, result, "caught:")
}

func TestWriteJSON_Struct(t *testing.T) {
	src := `Процедура Тест()
		с = Новый Структура("имя, возраст", "Иван", 30);
		Возврат ЗаписатьJSON(с);
	КонецПроцедуры`
	out, ok := evalJSON(t, src).(string)
	require.True(t, ok)

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, "Иван", got["имя"])
	assert.Equal(t, float64(30), got["возраст"])
}

func TestReadJSON_Aliases(t *testing.T) {
	src := `Процедура Тест()
		м = ReadJSON("{""x"":5}");
		Возврат WriteJSON(м);
	КонецПроцедуры`
	out, ok := evalJSON(t, src).(string)
	require.True(t, ok)
	assert.JSONEq(t, `{"x":5}`, out)
}

func TestReadJSONExactNumbers(t *testing.T) {
	const input = `{"amount":999999999999999.99,"ids":[9007199254740993,9223372036854775807,9223372036854775808,-9223372036854775808],"rate":1.25e-2}`
	src := `Процедура Тест()
 Возврат ЗаписатьJSON(ПрочитатьJSON("` + strings.ReplaceAll(input, `"`, `""`) + `"));
 КонецПроцедуры`
	assert.Equal(t, strings.ReplaceAll(input, "1.25e-2", "0.0125"), evalJSON(t, src))
}
func TestReadJSONRejectsTrailingData(t *testing.T) {
	result := evalJSON(t, `Процедура Тест()
 Попытка
 ПрочитатьJSON("1 2");
 Возврат Ложь;
 Исключение
 Возврат Истина;
 КонецПопытки;
 КонецПроцедуры`)
	assert.Equal(t, true, result)
}

// readJSONKeysDSL разбирает текст через ПрочитатьJSON и собирает ключи верхнего
// уровня обходом Для Каждого — так, как это делает прикладной код.
func readJSONKeysDSL(t *testing.T, text string) string {
	t.Helper()
	out, ok := evalJSON(t, `Процедура Тест()
 С = ПрочитатьJSON("`+strings.ReplaceAll(text, `"`, `""`)+`");
 Ключи = "";
 Для Каждого КЗ Из С Цикл
  Ключи = Ключи + КЗ.Ключ + ",";
 КонецЦикла;
 Возврат Ключи;
 КонецПроцедуры`).(string)
	require.True(t, ok)
	return out
}

// Объект JSON читается в Соответствие с ключами в порядке документа (#2887).
// Раньше Соответствие наполнялось обходом Go-map, и Для Каждого по одному и
// тому же тексту давал разный порядок от запуска к запуску. Пять ключей из
// заявки случайный обход повторяет примерно в половине запусков, поэтому
// прогонов двадцать; сорок ключей в обратном порядке он не повторяет вовсе.
func TestReadJSONKeepsDocumentKeyOrder(t *testing.T) {
	const small = `{"первый":1,"второй":2,"третий":3,"четвёртый":4,"пятый":5}`
	var big, bigKeys strings.Builder
	big.WriteString("{")
	for i := 39; i >= 0; i-- {
		if i != 39 {
			big.WriteString(",")
		}
		fmt.Fprintf(&big, `"k%02d":%d`, i, i)
		fmt.Fprintf(&bigKeys, "k%02d,", i)
	}
	big.WriteString("}")
	for run := 1; run <= 20; run++ {
		require.Equal(t, "первый,второй,третий,четвёртый,пятый,", readJSONKeysDSL(t, small), "прогон %d", run)
		require.Equal(t, bigKeys.String(), readJSONKeysDSL(t, big.String()), "прогон %d", run)
	}
}

// Вложенный объект сохраняет свой порядок. Повторный ключ ведёт себя как
// Соответствие.Вставить: значение заменяется последним, место остаётся за
// первым вхождением (последнее значение брал и прежний разбор через Go-map).
func TestReadJSONNestedOrderAndRepeatedKey(t *testing.T) {
	src := `Процедура Тест()
 С = ПрочитатьJSON("{""внешний"":{""я"":1,""а"":2,""м"":3},""б"":1,""а"":2,""б"":3}");
 Ключи = "";
 Для Каждого КЗ Из С.Получить("внешний") Цикл
  Ключи = Ключи + КЗ.Ключ + ",";
 КонецЦикла;
 Ключи = Ключи + "|";
 Для Каждого КЗ Из С Цикл
  Ключи = Ключи + КЗ.Ключ + ",";
 КонецЦикла;
 Возврат Ключи + Строка(С.Получить("б")) + "," + Строка(С.Количество());
 КонецПроцедуры`
	for run := 1; run <= 20; run++ {
		require.Equal(t, "я,а,м,|внешний,б,а,3,3", evalJSON(t, src), "прогон %d", run)
	}
}
