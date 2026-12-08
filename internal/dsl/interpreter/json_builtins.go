package interpreter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/shopspring/decimal"
)

// maxJSONReadDepth — предел вложенности разбираемого JSON, тот же, что у
// encoding/json: что читалось раньше, читается и теперь, а рекурсия разбора
// не растёт без границы на враждебном тексте.
const maxJSONReadDepth = 10000

var (
	errJSONTrailingData = errors.New("лишние данные после JSON-значения")
	errJSONNumberRange  = errors.New("число вне поддерживаемого диапазона")
	errJSONTooDeep      = errors.New("превышена допустимая вложенность JSON")
)

func builtinReadJSON(args []any, file string, line int) (any, error) {
	if len(args) == 0 {
		panic(userError{Msg: "ПрочитатьJSON: ожидается 1 аргумент"})
	}
	v, err := DecodeJSON([]byte(fmt.Sprintf("%v", args[0])))
	if err != nil {
		panic(userError{Msg: "ПрочитатьJSON: " + err.Error()})
	}
	return v, nil
}

// DecodeJSON разбирает ровно одно JSON-значение в значение DSL. Это общий
// разбор ПрочитатьJSON, Запрос.ТелоJSON() HTTP-сервиса и конверта входного
// шлюза (план 90): один и тот же текст обязан давать в них одно и то же.
//
//   - Объект — Соответствие с ключами в порядке документа. Повторный ключ
//     заменяет значение, место остаётся за первым вхождением, как у Вставить.
//     Обход Go-map здесь не годится: его порядок случаен (#2887).
//   - Число — без float64 (#2869): целое в пределах int64 — int64, остальное —
//     десятичное в безопасных пределах, вне их — ошибка.
//   - Лишние данные после значения — ошибка.
func DecodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	v, err := decodeJSONToken(dec, tok, 0)
	if err != nil {
		return nil, err
	}
	if len(bytes.Trim(data[dec.InputOffset():], " \t\r\n")) != 0 {
		return nil, errJSONTrailingData
	}
	return v, nil
}

// decodeJSONToken достраивает значение, начатое токеном tok. depth — число уже
// открытых объектов и массивов.
func decodeJSONToken(dec *json.Decoder, tok json.Token, depth int) (any, error) {
	switch t := tok.(type) {
	case json.Delim:
		if depth >= maxJSONReadDepth {
			return nil, errJSONTooDeep
		}
		switch t {
		case '{':
			return decodeJSONObject(dec, depth+1)
		case '[':
			return decodeJSONArray(dec, depth+1)
		}
		// Закрывающий разделитель без пары Token отвергает сам.
		return nil, fmt.Errorf("неожиданный разделитель %q", rune(t))
	case json.Number:
		return jsonNumberValue(t)
	case string, bool:
		return t, nil
	default:
		return nil, nil // null → Неопределено
	}
}

func decodeJSONObject(dec *json.Decoder, depth int) (any, error) {
	m := &Map{}
	index := make(map[string]int)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, jsonTruncated(err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("ключ объекта не строка: %v", keyTok)
		}
		valTok, err := dec.Token()
		if err != nil {
			return nil, jsonTruncated(err)
		}
		val, err := decodeJSONToken(dec, valTok, depth)
		if err != nil {
			return nil, err
		}
		if i, seen := index[key]; seen {
			m.vals[i] = val
			continue
		}
		index[key] = len(m.keys)
		m.keys = append(m.keys, key)
		m.vals = append(m.vals, val)
	}
	if _, err := dec.Token(); err != nil { // «}»
		return nil, jsonTruncated(err)
	}
	return m, nil
}

func decodeJSONArray(dec *json.Decoder, depth int) (any, error) {
	a := &Array{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, jsonTruncated(err)
		}
		val, err := decodeJSONToken(dec, tok, depth)
		if err != nil {
			return nil, err
		}
		a.items = append(a.items, val)
	}
	if _, err := dec.Token(); err != nil { // «]»
		return nil, jsonTruncated(err)
	}
	return a, nil
}

// jsonTruncated: конец текста внутри объекта или массива — оборванный
// документ, а не пустой ввод; encoding/json сообщает его так же.
func jsonTruncated(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// jsonNumberValue переводит литерал числа JSON в число DSL без float64.
func jsonNumberValue(n json.Number) (any, error) {
	if i, err := n.Int64(); err == nil {
		return i, nil
	}
	if len(n) <= maxSandboxDecimalTextBytes {
		if d, err := decimal.NewFromString(n.String()); err == nil && decimalWithinSafeBounds(d) {
			return d, nil
		}
	}
	return nil, errJSONNumberRange
}

func builtinWriteJSON(args []any, file string, line int) (any, error) {
	if len(args) == 0 {
		return "null", nil
	}
	data, err := json.Marshal(valueToJSON(args[0]))
	if err != nil {
		panic(userError{Msg: "ЗаписатьJSON: " + err.Error()})
	}
	return string(data), nil
}

// valueToJSON рекурсивно конвертирует DSL-значение в JSON-совместимый тип.
func valueToJSON(v any) any {
	return valueToJSONSeen(v, make(map[jsonValueVisit]bool), 0)
}

type jsonValueVisit struct {
	kind byte
	ptr  uintptr
	len  int
}

type jsonValueError string

func (e jsonValueError) MarshalJSON() ([]byte, error) {
	return nil, errors.New(string(e))
}

const maxJSONValueDepth = 1024

func valueToJSONSeen(v any, stack map[jsonValueVisit]bool, depth int) any {
	if depth > maxJSONValueDepth {
		return jsonValueError("JSON value exceeds maximum nesting depth")
	}
	switch x := v.(type) {
	case *Map:
		if x == nil {
			return nil
		}
		visit := jsonValueVisit{kind: 'm', ptr: reflect.ValueOf(x).Pointer()}
		if stack[visit] {
			return jsonValueError("JSON value contains a cycle")
		}
		stack[visit] = true
		defer delete(stack, visit)
		obj := make(map[string]any, len(x.keys))
		for i, k := range x.keys {
			obj[fmt.Sprintf("%v", k)] = valueToJSONSeen(x.vals[i], stack, depth+1)
		}
		return obj
	case *Struct:
		if x == nil {
			return nil
		}
		visit := jsonValueVisit{kind: 't', ptr: reflect.ValueOf(x).Pointer()}
		if stack[visit] {
			return jsonValueError("JSON value contains a cycle")
		}
		stack[visit] = true
		defer delete(stack, visit)
		obj := make(map[string]any, len(x.keys))
		for _, k := range x.keys {
			obj[k] = valueToJSONSeen(x.vals[k], stack, depth+1)
		}
		return obj
	case *Array:
		if x == nil {
			return nil
		}
		visit := jsonValueVisit{kind: 'a', ptr: reflect.ValueOf(x).Pointer()}
		if stack[visit] {
			return jsonValueError("JSON value contains a cycle")
		}
		stack[visit] = true
		defer delete(stack, visit)
		items := make([]any, len(x.items))
		for i, item := range x.items {
			items[i] = valueToJSONSeen(item, stack, depth+1)
		}
		return items
	case []any:
		if x == nil {
			return nil
		}
		visit := jsonValueVisit{kind: 's', ptr: reflect.ValueOf(x).Pointer(), len: len(x)}
		if stack[visit] {
			return jsonValueError("JSON value contains a cycle")
		}
		stack[visit] = true
		defer delete(stack, visit)
		items := make([]any, len(x))
		for i, item := range x {
			items[i] = valueToJSONSeen(item, stack, depth+1)
		}
		return items
	case map[string]any:
		if x == nil {
			return nil
		}
		visit := jsonValueVisit{kind: 'r', ptr: reflect.ValueOf(x).Pointer()}
		if stack[visit] {
			return jsonValueError("JSON value contains a cycle")
		}
		stack[visit] = true
		defer delete(stack, visit)
		obj := make(map[string]any, len(x))
		for key, item := range x {
			obj[key] = valueToJSONSeen(item, stack, depth+1)
		}
		return obj
	case *readOnlyThis:
		// Struct is the one native This value with an established WriteJSON
		// representation. Its read-only snapshot is safe to unwrap here; every
		// nested value was protected while the snapshot was built. Arbitrary
		// host This implementations remain opaque.
		if x != nil {
			if data, ok := x.inner.(*Struct); ok {
				return valueToJSONSeen(data, stack, depth)
			}
			return &readOnlyOpaque{ec: x.ec}
		}
		return nil
	case *Ref:
		// Ссылка в JSON — её идентификатор, а не разложенная по полям структура.
		// Без этой ветки json.Marshal вываливал наружу устройство *Ref
		// (`{"UUID":…,"Name":…,"Manager":null}`), включая поля, которых в DSL нет
		// вовсе. Заодно это делает обёртку ссылочных колонок запроса (#1150)
		// незаметной для интеграций: колонка отдавала UUID строкой и отдаёт её же.
		if x == nil {
			return nil
		}
		return x.UUID
	case UUIDValue:
		// УникальныйИдентификатор — строкой в каноническом виде.
		return x.String()
	case decimal.Decimal:
		// json.Number маршалится как число без кавычек. По умолчанию shopspring
		// сериализует decimal строкой ("30"), что ломает совместимость с JSON-числами.
		return json.Number(x.String())
	default:
		return v // string, float64, int64, bool, nil — маршалятся напрямую
	}
}
