package storage

import (
	"database/sql/driver"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
	sqlite "modernc.org/sqlite"
)

// Точная сумма на SQLite.
//
// Число на SQLite хранится текстом ("0.1"), и встроенный sum() переводит каждое
// значение в double. Деньги от этого расходятся на ровном месте: движения 0.1,
// 0.2 и −0.3 давали остаток 2.78e-17, и отбор «ГДЕ СуммаОстаток <> 0»
// возвращал закрытую позицию. На PostgreSQL колонки NUMERIC, и сумма там точная
// сама по себе — диалекты расходились в самом базовом агрегате учёта.
//
// Встроенную функцию SQLite разрешает перекрыть своей с тем же именем и числом
// аргументов, поэтому исправление одно на всех: СУММА() в запросах, виртуальные
// таблицы Остатки/Обороты/ОстаткиИОбороты, итоги регистров, балансы
// бухрегистра и проверки doctor получают точную сумму без правки генераторов SQL.
//
// Контракт встроенного sum() сохранён: NULL пропускаются, пустой набор даёт
// NULL, сумма целых остаётся INTEGER, переполнение целой суммы — ошибка
// «integer overflow», работает и как оконная функция. Меняется одно: нецелые
// значения складываются в десятичной арифметике, и результат один раз
// округляется до ближайшего double. Тип результата прежний (REAL), поэтому
// сравнения и арифметика над суммой в SQL работают как раньше. Граница —
// вычисления внутри SQL до суммирования: произведение Количество * Цена
// по-прежнему считается в double. Там, где такое вычисление — разность двух
// сумм (сальдо бухрегистра из итогов, Σ(Дт − Кт)), генератор SQL зовёт
// ob_sum_diff: обе стороны копятся точно и вычитаются один раз.
func init() {
	sqlite.MustRegisterFunction("sum", &sqlite.FunctionImpl{
		NArgs:         1,
		Deterministic: true,
		MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
			return &exactSum{}, nil
		},
	})
	sqlite.MustRegisterFunction("ob_rollup_sum", &sqlite.FunctionImpl{
		NArgs: 2, Deterministic: true,
		MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
			return &rollupSum{}, nil
		},
	})
	sqlite.MustRegisterFunction("ob_sum_diff", &sqlite.FunctionImpl{
		NArgs: 2, Deterministic: true,
		MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
			return &exactSumDiff{}, nil
		},
	})
}

var errSumIntegerOverflow = errors.New("integer overflow")

// exactSum повторяет состояние встроенного sum() SQLite (func.c, SumCtx), но
// нецелую часть ведёт точной десятичной суммой. Пока она помещается в int64,
// сумма хранится в фиксированной точке (fixed × 10^-scale) и не аллоцирует на
// строку; переполнение или значение, которое так не выразить, переводят её в
// decimal до конца агрегата.
type exactSum struct {
	cnt    int64 // непустых значений в агрегате (в окне)
	approx bool  // встречалось нецелое значение: результат REAL
	ovrfl  bool  // сумма целых переполнила int64
	iSum   int64 // сумма, пока все значения целые и без переполнения

	fixed int64
	scale int32
	isBig bool
	big   decimal.Decimal
	// SQLite keeps IEEE infinities (and returns NULL for NaN). Once an
	// infinity enters the sum, follow its floating-point window arithmetic.
	hasSpecial bool
	special    float64
}

// sumNum — слагаемое: m × 10^-sc либо, если так не выразить, d.
type sumNum struct {
	m          int64
	sc         int32
	d          decimal.Decimal
	useD       bool
	special    float64
	useSpecial bool
}

func (s *exactSum) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	s.add(args[0], false)
	return nil
}

// WindowInverse убирает из окна строку, добавленную раньше, — чтобы
// SUM(...) OVER (...) работал так же, как со встроенной функцией.
func (s *exactSum) WindowInverse(_ *sqlite.FunctionContext, args []driver.Value) error {
	s.add(args[0], true)
	return nil
}

func (s *exactSum) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	if s.cnt <= 0 {
		return nil, nil
	}
	if !s.approx {
		return s.iSum, nil
	}
	if s.ovrfl {
		return nil, errSumIntegerOverflow
	}
	if s.hasSpecial {
		if math.IsNaN(s.special) {
			return nil, nil
		}
		return s.special, nil
	}
	f, _ := s.total().Float64()
	return f, nil
}

func (s *exactSum) Final(*sqlite.FunctionContext) {}

// total — накопленная сумма без потерь: целая, в фиксированной точке или
// decimal. Бесконечности сюда не входят, их ведёт special.
func (s *exactSum) total() decimal.Decimal {
	switch {
	case !s.approx:
		return decimal.NewFromInt(s.iSum)
	case s.isBig:
		return s.big
	}
	return decimal.New(s.fixed, -s.scale)
}

// float — сумма как double: бесконечность как есть, иначе точная сумма с
// одним округлением.
func (s *exactSum) float() float64 {
	if s.hasSpecial {
		return s.special
	}
	f, _ := s.total().Float64()
	return f
}

func (s *exactSum) add(v driver.Value, remove bool) {
	n, isInt, ok := sumOperand(v)
	if !ok {
		return // NULL
	}
	if remove {
		s.cnt--
	} else {
		s.cnt++
	}
	if !s.approx {
		if isInt {
			r, overflow := addInt64(s.iSum, n.m)
			if remove {
				r, overflow = subInt64(s.iSum, n.m)
			}
			if !overflow {
				s.iSum = r
				return
			}
			s.ovrfl = true
		}
		// Переход к точной сумме: накопленная целая часть плюс текущее значение.
		s.approx = true
		s.fixed, s.scale = s.iSum, 0
	} else if !isInt {
		// Как у встроенной функции: нецелое значение снимает признак
		// переполнения — результат уже не целый.
		s.ovrfl = false
	}
	s.accumulate(n, remove)
}

func (s *exactSum) accumulate(n sumNum, remove bool) {
	if s.hasSpecial {
		if n.useSpecial {
			if remove {
				s.special -= n.special
			} else {
				s.special += n.special
			}
		}
		return
	}
	if n.useSpecial {
		total := s.big
		if !s.isBig {
			total = decimal.New(s.fixed, -s.scale)
		}
		s.special, _ = total.Float64()
		s.hasSpecial = true
		if remove {
			s.special -= n.special
		} else {
			s.special += n.special
		}
		return
	}
	// -MinInt64 overflows before addFixed can detect it.
	if !s.isBig && !n.useD && (!remove || n.m != math.MinInt64) {
		m := n.m
		if remove {
			m = -m
		}
		if s.addFixed(m, n.sc) {
			return
		}
	}
	if !s.isBig {
		s.isBig = true
		s.big = decimal.New(s.fixed, -s.scale)
	}
	d := n.d
	if !n.useD {
		d = decimal.New(n.m, -n.sc)
	}
	if remove {
		s.big = s.big.Sub(d)
	} else {
		s.big = s.big.Add(d)
	}
	// Точная сумма вышла за диапазон double — дальше как встроенный sum():
	// переполнение даёт бесконечность, и следующие конечные слагаемые её уже не
	// меняют (1e308 + 1e308 − 1e308 = +Inf, а не 1e308).
	if f, _ := s.big.Float64(); math.IsInf(f, 0) {
		s.hasSpecial = true
		s.special = f
	}
}

// addFixed прибавляет m × 10^-sc к сумме в фиксированной точке; false —
// не поместилось в int64, сумма остаётся прежней.
func (s *exactSum) addFixed(m int64, sc int32) bool {
	fixed, scale := s.fixed, s.scale
	if sc > scale {
		var ok bool
		if fixed, ok = mulPow10(fixed, sc-scale); !ok {
			return false
		}
		scale = sc
	}
	v, ok := mulPow10(m, scale-sc)
	if !ok {
		return false
	}
	r, overflow := addInt64(fixed, v)
	if overflow {
		return false
	}
	s.fixed, s.scale = r, scale
	return true
}

// sumOperand приводит значение к числу по правилам sqlite3_value_numeric_type:
// целое (в том числе текст «12») остаётся целым; текст с дробной частью или
// экспонентой и REAL — нецелые. Текст, не являющийся числом, считается нулём и
// делает результат REAL, как у встроенного sum(). ok=false — NULL.
func sumOperand(v driver.Value) (n sumNum, isInt, ok bool) {
	switch x := v.(type) {
	case nil:
		return sumNum{}, false, false
	case int64:
		return sumNum{m: x}, true, true
	case float64:
		return sumFloat(x), false, true
	case string:
		n, isInt = sumText(x)
		return n, isInt, true
	case []byte:
		n, isInt = sumText(x)
		return n, isInt, true
	default:
		return sumNum{}, false, true
	}
}

// sumFloat берёт у REAL кратчайшую десятичную запись — ту, что печатается
// (−0.1 из унарного минуса над текстом «0.1» остаётся −0.1, а не двоичной
// дробью рядом с ней).
func sumFloat(x float64) sumNum {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return sumNum{special: x, useSpecial: true}
	}
	var buf [32]byte
	if m, sc, _, ok := parseFixed(strconv.AppendFloat(buf[:0], x, 'f', -1, 64)); ok {
		return sumNum{m: m, sc: sc}
	}
	return sumNum{d: decimal.NewFromFloat(x), useD: true}
}

func sumText[T ~string | ~[]byte](s T) (sumNum, bool) {
	if m, sc, hasDot, ok := parseFixed(s); ok {
		return sumNum{m: m, sc: sc}, !hasDot
	}
	// Экспонента, больше 18 цифр — медленный, но точный путь. Целое из 19 цифр
	// SQLite по-прежнему считает целым.
	text := trimSumSpace(string(s))
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		return sumNum{m: i}, true
	}
	if n, ok := sumDecimalText(text); ok {
		return n, false
	}
	// SQLite's sum() accepts a numeric prefix even when the rest of a TEXT or
	// BLOB value is not numeric. Such values are REAL, including "12x".
	if end := sumNumericPrefix(text); end > 0 {
		prefix := text[:end]
		if n, ok := sumDecimalText(prefix); ok {
			return n, false
		}
	}
	return sumNum{}, false // не число: ноль, результат REAL
}

// An enormous exponent in a short input can make decimal.Add materialize an
// enormous power of ten. SQLite converts these operands to REAL; use that
// conversion outside the bounded range needed for finite float64 values.
func sumDecimalText(text string) (sumNum, bool) {
	if i := strings.LastIndexAny(text, "eE"); i >= 0 {
		exp, err := strconv.ParseInt(text[i+1:], 10, 32)
		if err != nil || exp > 324 || exp < -324 {
			f, err := strconv.ParseFloat(text, 64)
			if err == nil || errors.Is(err, strconv.ErrRange) {
				return sumFloat(f), true
			}
			return sumNum{}, false
		}
	}
	if d, err := decimal.NewFromString(text); err == nil {
		// Граница — фактическая величина, а не только порядок: текст, который
		// SQLite переводит в бесконечность (2e308, −1e324), остаётся
		// бесконечностью. Иначе '2e308' и '-2e308' взаимно гасились бы в ноль там,
		// где встроенный sum() даёт NULL.
		if f, _ := d.Float64(); math.IsInf(f, 0) {
			return sumFloat(f), true
		}
		return sumNum{d: d, useD: true}, true
	}
	return sumNum{}, false
}

// trimSumSpace снимает по краям только пробельные символы SQLite (ASCII:
// пробел, \t, \n, \v, \f, \r). Неразрывный пробел числом его не делает —
// strings.TrimSpace сняла бы и его.
func trimSumSpace(s string) string {
	i, j := 0, len(s)
	for i < j && isSumSpace(s[i]) {
		i++
	}
	for j > i && isSumSpace(s[j-1]) {
		j--
	}
	return s[i:j]
}

// sumNumericPrefix returns the longest decimal prefix accepted by SQLite's
// numeric conversion. An exponent belongs to the prefix only with digits.
func sumNumericPrefix(s string) int {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return 0
	}
	end := i
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i > start {
			end = i
		}
	}
	return end
}

// parseFixed разбирает десятичную запись [пробелы][знак]цифры[.цифры][пробелы]
// в m × 10^-sc. Не больше 18 цифр — тогда m гарантированно в int64; всё, что
// длиннее или с экспонентой, отдаётся медленному пути (ok=false).
func parseFixed[T ~string | ~[]byte](s T) (m int64, sc int32, hasDot, ok bool) {
	i, j := 0, len(s)
	for i < j && isSumSpace(s[i]) {
		i++
	}
	for j > i && isSumSpace(s[j-1]) {
		j--
	}
	neg := false
	if i < j && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	digits := 0
	for ; i < j; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			if digits == 18 {
				return 0, 0, false, false
			}
			digits++
			m = m*10 + int64(c-'0')
			if hasDot {
				sc++
			}
		case c == '.' && !hasDot:
			hasDot = true
		default:
			return 0, 0, false, false
		}
	}
	if digits == 0 {
		return 0, 0, false, false
	}
	if neg {
		m = -m
	}
	return m, sc, hasDot, true
}

func isSumSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// mulPow10 умножает x на 10^k; false — переполнение int64.
func mulPow10(x int64, k int32) (int64, bool) {
	for ; k > 0; k-- {
		if x > math.MaxInt64/10 || x < math.MinInt64/10 {
			return 0, false
		}
		x *= 10
	}
	return x, true
}

func addInt64(a, b int64) (int64, bool) {
	r := a + b
	return r, (a > 0 && b > 0 && r < 0) || (a < 0 && b < 0 && r >= 0)
}

func subInt64(a, b int64) (int64, bool) {
	r := a - b
	return r, (a >= 0 && b < 0 && r < 0) || (a < 0 && b > 0 && r >= 0)
}

// rollupSum returns exact decimal text for writing opening movements back to
// SQLite. Ordinary SQL SUM retains its public INTEGER/REAL result contract.
type rollupSum struct{ total decimal.Decimal }

func (s *rollupSum) add(args []driver.Value, inverse bool) error {
	if args[0] == nil {
		return nil
	}
	n, ok := normalizeNumber(args[0]).(decimal.Decimal)
	if !ok {
		return errors.New("invalid numeric rollup resource")
	}
	if (args[1] == "Приход") != inverse {
		s.total = s.total.Add(n)
	} else {
		s.total = s.total.Sub(n)
	}
	return nil
}
func (s *rollupSum) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	return s.add(args, false)
}
func (s *rollupSum) WindowInverse(_ *sqlite.FunctionContext, args []driver.Value) error {
	return s.add(args, true)
}
func (s *rollupSum) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	return s.total.String(), nil
}
func (*rollupSum) Final(*sqlite.FunctionContext) {}

// exactSumDiff — ob_sum_diff(a, b): точная Σa − Σb.
//
// Сальдо бухрегистра из итогов — разность оборотов Дт и Кт по месяцам, а итоги
// на SQLite лежат REAL-ом. SUM(Дт − Кт) вычитал в double в каждой строке ещё до
// суммирования (0.30 − 0.10 = 0.19999999999999998), и счёт, закрытый копейками
// в другом месяце, давал ±2e-17 вместо нуля — проходил отбор «<> 0». Здесь
// каждая сторона копится как в точном sum(), а разность берётся один раз.
//
// Контракт — как у sum(): строк без значений нет — NULL; NULL в одной колонке —
// нулевой вклад этой стороны; одни целые — INTEGER (переполнение — ошибка
// «integer overflow»), иначе REAL с одним округлением; бесконечности — по
// правилам double, встречные дают NULL.
type exactSumDiff struct{ a, b exactSum }

func (s *exactSumDiff) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	s.a.add(args[0], false)
	s.b.add(args[1], false)
	return nil
}

func (s *exactSumDiff) WindowInverse(_ *sqlite.FunctionContext, args []driver.Value) error {
	s.a.add(args[0], true)
	s.b.add(args[1], true)
	return nil
}

func (s *exactSumDiff) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	if s.a.cnt <= 0 && s.b.cnt <= 0 {
		return nil, nil
	}
	if s.a.ovrfl || s.b.ovrfl {
		return nil, errSumIntegerOverflow
	}
	if !s.a.approx && !s.b.approx {
		r, overflow := subInt64(s.a.iSum, s.b.iSum)
		if overflow {
			return nil, errSumIntegerOverflow
		}
		return r, nil
	}
	if s.a.hasSpecial || s.b.hasSpecial {
		r := s.a.float() - s.b.float()
		if math.IsNaN(r) {
			return nil, nil
		}
		return r, nil
	}
	f, _ := s.a.total().Sub(s.b.total()).Float64()
	return f, nil
}

func (*exactSumDiff) Final(*sqlite.FunctionContext) {}
