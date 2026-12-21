package interpreter

import (
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/boffik/onebase/internal/storage"
)

// BuiltinFunc is a callable value that can be injected via extraVars (e.g. Сообщить).
type BuiltinFunc func(args []any, file string, line int) (any, error)

// ReadOnlyBuiltinFunc is an explicit opt-in for an injected callback that is
// safe to invoke from an unattended debugger condition. Ordinary BuiltinFunc
// values fail closed there: the interpreter cannot infer whether an arbitrary
// Go closure writes data or performs an external action.
type ReadOnlyBuiltinFunc BuiltinFunc

// FallbackBuiltinFunc is an injected platform function that is used only when
// the application does not declare a procedure with the same name. It is meant
// for compatibility-sensitive additions to the global DSL namespace: existing
// common-module and same-file procedures keep their historical meaning, while
// new configurations can still call the platform function directly.
type FallbackBuiltinFunc BuiltinFunc

// DSLError is returned by Error() built-in; stops execution and cancels Save.
type DSLError struct {
	File string
	Line int
	Msg  string
	// Err — исходная ошибка (если есть), например i18nerr с ключом перевода.
	// Unwrap отдаёт её, чтобы i18nerr.Localize смог локализовать сообщение по
	// цепочке (иначе текст сплющивался бы в строку и перевод терялся).
	Err error
	// Set only by an explicit configuration exception, never by host failures.
	explicitMessage *string
}

func (e *DSLError) Error() string {
	if e.File != "" && e.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg)
	}
	return e.Msg
}

// UserMessage — текст для пользователя (UI/REST), без пути к модулю и номера строки.
// Error() по-прежнему отдаёт file:line: msg для check, логов и отладчика.
func (e *DSLError) UserMessage() string {
	if e == nil {
		return ""
	}
	return e.Msg
}

// FormatUserError отдаёт пользовательский текст бизнес-ошибки DSL.
// Для *DSLError — только Msg; иначе err.Error().
func FormatUserError(err error) string {
	if err == nil {
		return ""
	}
	var dsl *DSLError
	if errors.As(err, &dsl) {
		return dsl.UserMessage()
	}
	return err.Error()
}

func (e *DSLError) Unwrap() error { return e.Err }

// ExplicitExceptionMessage returns the original configuration message through
// diagnostic wrappers. A DSLError alone does not make a failure safe to display.
func ExplicitExceptionMessage(err error) (string, bool) {
	for err != nil {
		var dsl *DSLError
		if !errors.As(err, &dsl) || dsl == nil {
			break
		}
		if dsl.explicitMessage != nil {
			return *dsl.explicitMessage, true
		}
		err = dsl.Err
	}
	return "", false
}

func raiseExplicitException(args []any, file string, line int) (any, error) {
	msg := ""
	if len(args) > 0 {
		msg = fmt.Sprintf("%v", args[0])
	}
	panic(userError{Msg: msg, File: file, Line: line, explicitMessage: &msg})
}

func raiseUserException(args []any, file string, line int) (any, error) {
	msg := ""
	if len(args) > 0 {
		msg = fmt.Sprintf("%v", args[0])
	}
	panic(userError{Msg: msg, File: file, Line: line})
}

func raiseWithoutCaughtException(args []any, file string, line int) (any, error) {
	if len(args) > 0 {
		return raiseExplicitException(args, file, line)
	}
	panic(userError{
		Msg:  "ВызватьИсключение без аргумента допустимо только внутри блока Исключение",
		File: file,
		Line: line,
	})
}

var builtins = map[string]func(args []any, file string, line int) (any, error){

	// ─── Сообщения ────────────────────────────────────────────────────────
	"сообщить": func(args []any, file string, line int) (any, error) { return nil, nil },
	"message":  func(args []any, file string, line int) (any, error) { return nil, nil },

	// ─── Ошибки ───────────────────────────────────────────────────────────
	"error":             raiseExplicitException,
	"raise":             raiseWithoutCaughtException,
	"вызватьисключение": raiseWithoutCaughtException,

	// ─── Даты ─────────────────────────────────────────────────────────────
	"today": func(args []any, file string, line int) (any, error) {
		t := time.Now()
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local), nil
	},
	"текущаядата": func(args []any, file string, line int) (any, error) {
		t := time.Now()
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local), nil
	},
	"now": func(args []any, file string, line int) (any, error) {
		return time.Now(), nil
	},
	"текущаядатавремя": func(args []any, file string, line int) (any, error) {
		return time.Now(), nil
	},
	"year": func(args []any, file string, line int) (any, error) {
		if t, ok := toTime(args, 0); ok {
			return float64(t.Year()), nil
		}
		return nil, nil
	},
	"год": func(args []any, file string, line int) (any, error) {
		if t, ok := toTime(args, 0); ok {
			return float64(t.Year()), nil
		}
		return nil, nil
	},
	"month": func(args []any, file string, line int) (any, error) {
		if t, ok := toTime(args, 0); ok {
			return float64(t.Month()), nil
		}
		return nil, nil
	},
	"месяц": func(args []any, file string, line int) (any, error) {
		if t, ok := toTime(args, 0); ok {
			return float64(t.Month()), nil
		}
		return nil, nil
	},
	"day": func(args []any, file string, line int) (any, error) {
		if t, ok := toTime(args, 0); ok {
			return float64(t.Day()), nil
		}
		return nil, nil
	},
	"день": func(args []any, file string, line int) (any, error) {
		if t, ok := toTime(args, 0); ok {
			return float64(t.Day()), nil
		}
		return nil, nil
	},

	// ─── Строки ───────────────────────────────────────────────────────────
	"str":    builtinToString,
	"строка": builtinToString,
	"number": builtinToNumber,
	"число":  builtinToNumber,
	"upper": func(args []any, file string, line int) (any, error) {
		return strings.ToUpper(strArg(args, 0)), nil
	},
	"врег": func(args []any, file string, line int) (any, error) {
		return strings.ToUpper(strArg(args, 0)), nil
	},
	"lower": func(args []any, file string, line int) (any, error) {
		return strings.ToLower(strArg(args, 0)), nil
	},
	"нрег": func(args []any, file string, line int) (any, error) {
		return strings.ToLower(strArg(args, 0)), nil
	},
	"trimall": func(args []any, file string, line int) (any, error) {
		return strings.TrimSpace(strArg(args, 0)), nil
	},
	"сокрлп": func(args []any, file string, line int) (any, error) {
		return strings.TrimSpace(strArg(args, 0)), nil
	},
	"left": func(args []any, file string, line int) (any, error) {
		s := []rune(strArg(args, 0))
		n := int(floatArg(args, 1))
		if n > len(s) {
			n = len(s)
		}
		if n < 0 {
			n = 0
		}
		return string(s[:n]), nil
	},
	"лев": func(args []any, file string, line int) (any, error) {
		s := []rune(strArg(args, 0))
		n := int(floatArg(args, 1))
		if n > len(s) {
			n = len(s)
		}
		if n < 0 {
			n = 0
		}
		return string(s[:n]), nil
	},
	"right": func(args []any, file string, line int) (any, error) {
		s := []rune(strArg(args, 0))
		n := int(floatArg(args, 1))
		if n > len(s) {
			n = len(s)
		}
		if n < 0 {
			n = 0
		}
		return string(s[len(s)-n:]), nil
	},
	"прав": func(args []any, file string, line int) (any, error) {
		s := []rune(strArg(args, 0))
		n := int(floatArg(args, 1))
		if n > len(s) {
			n = len(s)
		}
		if n < 0 {
			n = 0
		}
		return string(s[len(s)-n:]), nil
	},
	"mid": func(args []any, file string, line int) (any, error) {
		return midStr(args), nil
	},
	"сред": func(args []any, file string, line int) (any, error) {
		return midStr(args), nil
	},
	"strlen": func(args []any, file string, line int) (any, error) {
		return float64(len([]rune(strArg(args, 0)))), nil
	},
	"стрдлина": func(args []any, file string, line int) (any, error) {
		return float64(len([]rune(strArg(args, 0)))), nil
	},
	"strfind": func(args []any, file string, line int) (any, error) {
		s := strArg(args, 0)
		sub := strArg(args, 1)
		idx := strings.Index(s, sub)
		if idx < 0 {
			return float64(0), nil
		}
		return float64(len([]rune(s[:idx])) + 1), nil
	},
	"стрнайти": func(args []any, file string, line int) (any, error) {
		s := strArg(args, 0)
		sub := strArg(args, 1)
		idx := strings.Index(s, sub)
		if idx < 0 {
			return float64(0), nil
		}
		return float64(len([]rune(s[:idx])) + 1), nil
	},

	// ─── Математика ───────────────────────────────────────────────────────
	"round":          builtinRound,
	"окр":            builtinRound,
	"abs":            builtinAbs,
	"абс":            builtinAbs,
	"int":            builtinTrunc,
	"цел":            builtinTrunc,
	"max":            builtinMax,
	"макс":           builtinMax,
	"min":            builtinMin,
	"мин":            builtinMin,
	"randomnumber":   randomNumberBuiltin,
	"случайноечисло": randomNumberBuiltin,

	// ─── JSON ─────────────────────────────────────────────────────────────
	"прочитатьjson": builtinReadJSON,
	"readjson":      builtinReadJSON,
	"записатьjson":  builtinWriteJSON,
	"writejson":     builtinWriteJSON,

	// ─── XML ──────────────────────────────────────────────────────────────
	"прочитатьxml": builtinReadXML,
	"readxml":      builtinReadXML,
	"записатьxml":  builtinWriteXML,
	"writexml":     builtinWriteXML,
	"xmlстрока":    builtinXMLString,
	"xmlstring":    builtinXMLString,
	"xmlзначение":  builtinXMLValue,
	"xmlтипзнч":    builtinXMLTypeOf,
	"xmltypeof":    builtinXMLTypeOf,
	"xmlvalue":     builtinXMLValue,
	"найтинедопустимыесимволыxml": builtinFindDisallowedXMLChars,
	"finddisallowedxmlcharacters": builtinFindDisallowedXMLChars,
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func strArg(args []any, i int) string {
	if i < len(args) && args[i] != nil {
		v := args[i]
		if t, ok := v.(time.Time); ok {
			return t.Format("02.01.2006")
		}
		// Resolved reference (MapThis) — return display name
		if m, ok := v.(*MapThis); ok {
			if name := m.Get("наименование"); name != nil {
				return fmt.Sprintf("%v", name)
			}
			return ""
		}
		return fmt.Sprintf("%v", v)
	}
	return ""
}

func floatArg(args []any, i int) float64 {
	if i < len(args) {
		if f, ok := toFloat(args[i]); ok {
			return f
		}
	}
	return 0
}

func decimalArg(args []any, i int) decimal.Decimal {
	if i < len(args) {
		if d, ok := toDecimal(args[i]); ok {
			return d
		}
	}
	return decimal.Zero
}

// builtinToString — Строка()/Стр(). Для decimal и целых используем точное
// представление напрямую: маршрут через toFloat терял бы точность на больших
// числах (#2871).
func builtinToString(args []any, file string, line int) (any, error) {
	if len(args) == 0 || args[0] == nil {
		return "", nil
	}
	if wrapped, ok := args[0].(readOnlyStringValue); ok {
		return wrapped.stringValue(), nil
	}
	if s, ok := args[0].(string); ok {
		return s, nil
	}
	if d, ok := args[0].(decimal.Decimal); ok {
		return d.String(), nil
	}
	if d, ok := args[0].(*decimal.Decimal); ok && d != nil {
		return d.String(), nil
	}
	if s, ok := exactIntegerString(args[0]); ok {
		return s, nil
	}
	if f, ok := toFloat(args[0]); ok {
		return floatToDSLString(f), nil
	}
	if t, ok := args[0].(time.Time); ok {
		// Пустая дата — sentinel, а не момент для перевода в историческую
		// зону (в Москве это дало бы 02:30:17). IsZero узнаёт её и после
		// смены локации драйвером, поэтому сначала возвращаем каноничный вид.
		if t.IsZero() {
			return "01.01.0001 00:00:00", nil
		}
		// Как Час/День и Формат: показываем местные часы, сохраняя момент.
		return t.In(time.Local).Format("02.01.2006 15:04:05"), nil
	}
	// Resolved reference (MapThis) — return its "наименование" field
	if m, ok := args[0].(*MapThis); ok {
		if name := m.Get("наименование"); name != nil {
			return fmt.Sprintf("%v", name), nil
		}
		if name := m.Get("name"); name != nil {
			return fmt.Sprintf("%v", name), nil
		}
		return "", nil
	}
	return fmt.Sprintf("%v", args[0]), nil
}

// exactIntegerString печатает целое Go-типа без промежуточного float64.
// Такие целые приходят из ПрочитатьJSON (int64, #2791) и из запросов (SQLite
// и PostgreSQL отдают целое выражение как int64): через float64 разряды за
// 2^53 терялись, а 9223372036854775807 переполнял int64(f) и менял знак.
func exactIntegerString(v any) (string, bool) {
	switch n := v.(type) {
	case int:
		return strconv.FormatInt(int64(n), 10), true
	case int8:
		return strconv.FormatInt(int64(n), 10), true
	case int16:
		return strconv.FormatInt(int64(n), 10), true
	case int32:
		return strconv.FormatInt(int64(n), 10), true
	case int64:
		return strconv.FormatInt(n, 10), true
	case uint:
		return strconv.FormatUint(uint64(n), 10), true
	case uint8:
		return strconv.FormatUint(uint64(n), 10), true
	case uint16:
		return strconv.FormatUint(uint64(n), 10), true
	case uint32:
		return strconv.FormatUint(uint64(n), 10), true
	case uint64:
		return strconv.FormatUint(n, 10), true
	}
	return "", false
}

// floatToDSLString — Строка() для float64: целое значение без дробной части
// и экспоненты, дробное — кратчайшей записью. Целое за пределами int64
// печатается тем же точным значением, что и внутри диапазона, но без
// int64(f): на нём преобразование переполняется и меняет знак. Так литерал
// 9223372036854775808, который SQLite хранит как REAL, печатается так же,
// как numeric того же литерала на PostgreSQL.
func floatToDSLString(f float64) string {
	const twoPow63 = 1 << 63
	if f == math.Trunc(f) {
		if f >= -twoPow63 && f < twoPow63 {
			return strconv.FormatInt(int64(f), 10)
		}
		return strconv.FormatFloat(f, 'f', 0, 64)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// builtinToNumber — Число()/Number(). Возвращает decimal, запятая → точка.
func builtinToNumber(args []any, file string, line int) (any, error) {
	if len(args) == 0 {
		return decimal.Zero, nil
	}
	if d, ok := args[0].(decimal.Decimal); ok {
		return d, nil
	}
	// Булево → 1/0. Без этой ветки Число(Истина) шло в разбор строки «true»,
	// не парсилось и молча давало 0 — то есть Число(Истина) = Число(Ложь), и
	// типовая проверка флага «Если Число(Флаг) <> 1» не срабатывала никогда.
	// Значение поля типа bool приходит в DSL то булевым (форма, restore из БД),
	// то числом 0/1 (ПолучитьОбъект на SQLite) — Число() выравнивает оба случая.
	if b, ok := args[0].(bool); ok {
		if b {
			return decimal.NewFromInt(1), nil
		}
		return decimal.Zero, nil
	}
	// Дата → ГГГГММДДЧЧММСС, обратно к Дата(число) по календарным компонентам
	// с точностью до секунды. Числовой формат не хранит наносекунды и часовой
	// пояс. Раньше дата уходила в
	// разбор строки «2026-05-11 00:00:00 +0300 MSK», не парсилась и молча
	// давала 0 — и это выглядело как «даты считаются числами, просто эта
	// пустая», из-за чего арифметику времени строили на нуле. Формат выбран
	// симметричным конструктору для обычных DSL-дат. Не epoch-секунды: они
	// казались бы совместимыми с `Дата + N`, но в конструктор не вернулись бы.
	if t, ok := args[0].(time.Time); ok {
		// Компактный формат имеет ровно четыре цифры года. Не возвращаем
		// правдоподобное, но уже необратимое число для значений, которые
		// dateConstructor заведомо не сможет прочитать обратно.
		if t.IsZero() || t.Year() < 1 || t.Year() > 9999 {
			return decimal.Zero, nil
		}
		return decimal.NewFromString(t.Format("20060102150405"))
	}
	s := fmt.Sprintf("%v", args[0])
	d, err := decimal.NewFromString(strings.ReplaceAll(s, ",", "."))
	if err != nil {
		if _, isString := args[0].(string); isString {
			return raiseUserException([]any{"Преобразование значения к типу Число не может быть выполнено"}, file, line)
		}
		return decimal.Zero, nil
	}
	return d, nil
}

// builtinRound — Окр(Число, Точность, Режим). Режим 0 (по умолчанию) —
// математическое (half away from zero, как Окр в 1С); 1 — банковское.
func builtinRound(args []any, file string, line int) (any, error) {
	d := decimalArg(args, 0)
	places := int32(floatArg(args, 1))
	mode := int(floatArg(args, 2))
	if mode == 1 {
		return d.RoundBank(places), nil
	}
	return d.Round(places), nil
}

func builtinAbs(args []any, file string, line int) (any, error) {
	return decimalArg(args, 0).Abs(), nil
}

func builtinTrunc(args []any, file string, line int) (any, error) {
	return decimalArg(args, 0).Truncate(0), nil
}

func builtinMax(args []any, file string, line int) (any, error) {
	a, b := decimalArg(args, 0), decimalArg(args, 1)
	if a.Cmp(b) >= 0 {
		return a, nil
	}
	return b, nil
}

func builtinMin(args []any, file string, line int) (any, error) {
	a, b := decimalArg(args, 0), decimalArg(args, 1)
	if a.Cmp(b) <= 0 {
		return a, nil
	}
	return b, nil
}

func randomNumberBuiltin(args []any, file string, line int) (any, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("СлучайноеЧисло: ожидаются 2 аргумента, получено %d", len(args))
	}
	minimum, minimumOK := toFloat(args[0])
	maximum, maximumOK := toFloat(args[1])
	const maxExactInteger = float64(1 << 53)
	if !minimumOK || !maximumOK || math.IsNaN(minimum) || math.IsNaN(maximum) ||
		math.IsInf(minimum, 0) || math.IsInf(maximum, 0) ||
		math.Trunc(minimum) != minimum || math.Trunc(maximum) != maximum ||
		minimum < -maxExactInteger || maximum > maxExactInteger {
		return nil, fmt.Errorf("СлучайноеЧисло: границы должны быть конечными целыми числами в диапазоне -9007199254740992..9007199254740992")
	}
	if minimum > maximum {
		return nil, fmt.Errorf("СлучайноеЧисло: минимальная граница не может быть больше максимальной")
	}
	minInt := int64(minimum)
	maxInt := int64(maximum)
	span := big.NewInt(maxInt)
	span.Sub(span, big.NewInt(minInt))
	span.Add(span, big.NewInt(1))
	randomOffset, err := cryptorand.Int(cryptorand.Reader, span)
	if err != nil {
		return nil, fmt.Errorf("СлучайноеЧисло: не удалось получить случайное значение: %w", err)
	}
	return float64(minInt) + float64(randomOffset.Int64()), nil
}

// toTime приводит аргумент функций работы с датой к time.Time — это единственная
// воронка, через которую дату получают Год/Месяц/День/Час/Минута/Секунда,
// НачалоДня/КонецМесяца/НачалоНедели и арифметика дат.
//
// Делает две вещи.
//
// Во-первых, принимает не только time.Time, но и СТРОКОВОЕ представление даты:
// результат запроса не типизируется по метаданным (storage.RunQuery отдаёт
// значения через normalizeValue, которому типы полей неизвестны), и на SQLite
// колонка даты приходит из запроса строкой RFC3339. Без разбора строки
// Час(Стр.Дата) молча возвращал Неопределено, Число() превращал это в 0, и время
// суток из запроса было недоступно — прикладные конфигурации вынуждены были
// дублировать час отдельным числовым полем при записи.
//
// Во-вторых, приводит момент к ЛОКАЛЬНОМУ времени. Момент хранится в UTC (на
// запись: t.UTC().Format(RFC3339), см. storage.fieldValueDialect), а стенные
// часы у платформы везде локальные: ТекущаяДатаВремя() отдаёт локальное, форма
// показывает локальное (ui.formatFieldValueForInput), и соседние функции этого
// же слоя уже СТРОЯТ результат в time.Local (dateBegWeek, dateEndMonth). Без
// приведения слой смешивал два отсчёта: день брался из UTC-часов, а полночь
// достраивалась локальная. Записанное «17:25» читалось как 14:25.
//
// Приведение — точная обратная операция к записи: обе стороны идут через один и
// тот же time.Local процесса, поэтому день и время суток, введённые
// пользователем, читаются обратно без сдвига в любом часовом поясе. Меняется
// только настенное представление, сам момент не меняется — сравнения и
// разность дат не затронуты.
//
// Правка намеренно ограничена этим слоем: storage отдаёт момент как есть, и что
// именно считать «стенными часами», решает потребитель.
func toTime(args []any, i int) (time.Time, bool) {
	if i >= len(args) {
		return time.Time{}, false
	}
	switch v := args[i].(type) {
	case time.Time:
		return v.In(time.Local), true
	case string:
		// ParseRegPeriod, а не собственный список форматов: он уже знает обе
		// раскладки хранения — со смещением (инстант) и «legacy» без смещения,
		// которую надо читать как местные стенные часы, а не как UTC.
		if t, ok := storage.ParseRegPeriod(v); ok {
			return t.In(time.Local), true
		}
	}
	return time.Time{}, false
}

func midStr(args []any) string {
	s := []rune(strArg(args, 0))
	start := int(floatArg(args, 1)) - 1 // 1-based → 0-based
	if start < 0 {
		start = 0
	}
	if start >= len(s) {
		return ""
	}
	// Длина (3-й аргумент) опциональна: без неё Сред возвращает остаток
	// строки до конца — как в 1С:Предприятие.
	end := len(s)
	if len(args) >= 3 {
		end = start + int(floatArg(args, 2))
		if end < start {
			end = start
		}
		if end > len(s) {
			end = len(s)
		}
	}
	return string(s[start:end])
}

// KnownBuiltinNames returns a set of all known callable names (lowercase):
// platform builtins + runtime-injected functions (HTTP, Email, Tx и т.п.).
// Used by the syntax checker to validate function calls in modules.
//
// Имена из фабрик (NewHTTPFunctions, NewEmailFunctions, NewTxFunctions, ...)
// собираются автоматически — добавил builtin в фабрику → имя сразу появилось
// в чек-листе синтаксиса без правок здесь. Ключи с префиксом `__factory_`
// (это служебные конструкторы для СоздатьОбъект, не пользовательские функции)
// исключаются.
//
// Имена, инжектируемые напрямую через buildDSLVars / контекст интерпретатора
// (Сообщить, ОписаниеОшибки, ТекущийПользователь и т.п.), пока перечислены
// явно — у них нет общей фабрики. После выделения dslvars в отдельный пакет
// этот список можно будет заменить на dslvars.Names().
func KnownBuiltinNames() map[string]struct{} {
	names := make(map[string]struct{}, len(builtins)+32)
	for k := range builtins {
		names[k] = struct{}{}
	}
	// special context variables
	names["this"] = struct{}{}
	names["этотобъект"] = struct{}{}

	// автосбор из фабрик. Фабрики вызываются с zero-аргументами — мы только
	// итерируем ключи карты, замыкания не вызываются (некоторые из них при
	// nil-state упадут при реальном вызове, но для перечисления имён это
	// безопасно).
	factoryMaps := []map[string]any{
		NewHTTPFunctions(nil),
		NewEmailFunctions(nil, nil),
		NewTxFunctions(nil, nil),
		NewChartFunctions(),
		NewSpreadsheetFunctions(),
		NewFileFunctions(nil),
		NewLLMFunctions(nil),
		NewServiceFunctions(),
		NewEquipmentFunctions(),
		NewNotifyFunctions(nil),
	}
	for _, m := range factoryMaps {
		for k := range m {
			if strings.HasPrefix(k, "__factory_") {
				continue // конструкторы для СоздатьОбъект, не вызываются по имени
			}
			names[strings.ToLower(k)] = struct{}{}
		}
	}

	// имена, инжектируемые напрямую через buildDSLVars / контекст —
	// без отдельной фабрики (см. ui/handlers.go и scheduler/scheduler.go).
	for _, k := range []string{
		"сообщить", "message",
		"описаниеошибки", "errordescription",
		"информацияобошибке", "errorinfo",
		"вычислить", "eval",
		"блокировкаданных", "datalock",
		"текущийпользователь", "currentuser",
		"имяпользователя", "username",
		"записатьсобытиеаудита", "writeauditdecision",
		"справочники", "catalogs",
		"символы", "chars",
		"документы", "documents",
		"регистрынакопления", "accumulationregisters",
		"регистрысведений", "inforegisters",
		// исходящие WS-соединения приёмки (план 120B, internal/ui/dsl_websocket.go)
		"вебсокет", "websocket",
		// запуск регламентного задания по требованию (план 123, internal/ui/dsl_scheduled.go)
		"регламентныезадания", "scheduledjobs",
		// очередь фоновых заданий с пулом исполнителей (план 130, internal/ui/dsl_jobqueue.go)
		"фоновыезадания", "backgroundjobs",
		"предопределённыезначения", "predefinedvalues",
		"нумераторы", "numerators",
		// сериализация объектов в XML формата 1С (internal/xdto)
		"сериализаторxdto", "xdtoserializer",
		"значениереквизитаобъекта", "objectattributevalue",
		"значенияреквизитовобъектов", "objectattributevalues",
		"выполнитькоманду", "executecommand",
		"скачатьcsv", "downloadcsv",
		"ссылканаобъект", "objectref",
		"сохранитькартинку", "putimage",
		"добавитьправилооформления", "addformattingrule",
		"очиститьоформление", "clearformatting",
		// глобальный поиск из DSL (план 82, internal/ui/search.go)
		"полнотекстовыйпоиск", "fulltextsearch",
		// вложения из DSL (план 105, internal/ui/dsl_attachments.go)
		"присоединитьфайл", "attachfile",
		"списоквложений", "listattachments",
		"путьквложению", "attachmentpath",
		"удалитьвложение", "deleteattachment",
		// публикация вложений наружу (план 127, internal/ui/dsl_public_files.go)
		// кэш ответов HTTP-сервисов (план 126, internal/ui/dsl_service_cache.go)
		"сброситькэшсервисов", "resetservicecache",
		"размеркэшасервисов", "servicecachesize",
		"опубликоватьфайл", "publishfile",
		"опубликоватькартинку", "publishimage",
		"ссылканакартинку", "publicimageurl",
		"снятьпубликациюкартинки", "unpublishimage",
		"ссылканафайл", "publicfileurl",
		"снятьпубликациюфайла", "unpublishfile",
		// обработчик ожидания управляемой формы (internal/ui/form_idle.go)
		"подключитьобработчикожидания", "attachidlehandler",
		"отключитьобработчикожидания", "detachidlehandler",
	} {
		names[k] = struct{}{}
	}
	return names
}
