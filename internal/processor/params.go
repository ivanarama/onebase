package processor

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FoldInputKeys indexes supplied names using DSL casing, rejecting ambiguous spellings.
func FoldInputKeys[T any](values map[string]T) (map[string]T, error) {
	out := make(map[string]T, len(values))
	for key, value := range values {
		fold := strings.ToLower(key)
		if _, found := out[fold]; found {
			return nil, fmt.Errorf("параметр %q задан несколько раз", fold)
		}
		out[fold] = value
	}
	return out, nil
}

// ApplyDefaults fills omitted scalar inputs; files require an explicit upload or CLI path.
func ApplyDefaults(params []Param, values map[string]any) {
	for _, p := range params {
		if _, supplied := values[p.Name]; !supplied && p.Default != nil && p.Type != "file" && p.Type != "binary" {
			value := DefaultValue(p.Default, p.Type)
			if text, ok := value.(string); ok {
				value = ParseText(text, p.Type)
			}
			values[p.Name] = value
		}
	}
}

// MissingRequired returns display labels in declaration order.
func MissingRequired(params []Param, values map[string]any) string {
	var missing []string
	for _, p := range params {
		if !p.Required {
			continue
		}
		v, ok := values[p.Name]
		if !ok || paramValueBlank(v) {
			label := p.Label
			if label == "" {
				label = p.Name
			}
			missing = append(missing, "«"+label+"»")
		}
	}
	return strings.Join(missing, ", ")
}

// paramValueBlank — «значение не заполнено». Строка разбирается БЕЗ Sprintf:
// у параметра типа file здесь лежит всё содержимое загруженного файла (до
// предела вложений, полсотни мегабайт), и «%v» копировал бы его целиком ради
// проверки на пустоту.
func paramValueBlank(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", t)) == ""
	}
}

// DefaultValue normalizes the YAML default for a processor input.
func DefaultValue(def any, typ string) any {
	switch typ {
	case "bool":
		switch d := def.(type) {
		case bool:
			return d
		case string:
			return d == "true" || d == "1" || strings.EqualFold(d, "да")
		default:
			return false
		}
	case "date":
		if t, ok := def.(time.Time); ok {
			return t.Format("2006-01-02")
		}
		return fmt.Sprint(def)
	default:
		return def
	}
}

// boolParamTrue — значения параметра `bool`, читаемые как истина.
//
// Регистр не важен и русские литералы обязательны: параметр приходит не только
// из чекбокса формы, но и из `procrun --set Флаг=Истина`, а «Истина» — самое
// естественное значение для русскоязычного DSL. Раньше набор был `true`, `on`,
// `1` и `да`, поэтому `--set Флаг=Истина` молча давал Ложь, и обработка
// пропускала ветку, которую человек включал (#1437).
//
// Всё остальное, включая произвольный текст, по-прежнему ложь: строгий отказ на
// нераспознанное значение меняет поведение существующих конфигураций и вынесен
// в отдельное продуктовое решение.
var boolParamTrue = map[string]bool{
	"true":   true,
	"on":     true,
	"1":      true,
	"да":     true,
	"истина": true,
}

// ParseText converts a submitted scalar parameter to its DSL value.
func ParseText(s, typ string) any {
	if typ == "bool" {
		// Чекбокс: значение приходит в форме только когда флажок установлен.
		return boolParamTrue[strings.ToLower(s)]
	}
	if s == "" {
		return nil
	}
	switch typ {
	case "date":
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return t
			}
		}
		return s
	case "number":
		if f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil {
			return f
		}
		return s
	default:
		return s
	}
}
