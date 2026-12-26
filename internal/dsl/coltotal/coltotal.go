// Package coltotal — правило «Итог» колонки, общее для табличной части
// (internal/runtime) и таблицы значений (internal/dsl/interpreter).
//
// После #2796 таблица значений складывала в decimal, а табличная часть во всех
// трёх реализациях (обработчик, Документы.X.Создать(), события формы) — во
// float64: сумма 0.1 + 0.2 из одних и тех же строк давала 0.3 у таблицы и
// 0.30000000000000004 у ТЧ, и сверка «сумма ТЧ = сумма собранной из неё
// таблицы» расходилась (#2873). Формула живёт здесь одна, и копиям больше
// негде разойтись.
//
// Пакет листовой — только стандартная библиотека и decimal. Табличная часть
// живёт в runtime, который не может импортировать интерпретатор (цикл), а
// ядро языка не должно тянуть runtime ради одной формулы.
package coltotal

import (
	"errors"
	"math"

	"github.com/shopspring/decimal"
)

// Пределы числа в сумме — те же, что у арифметики DSL в интерпретаторе
// (maxDecimalQuotientExponent и maxDecimalQuotientCoefficientBits). Точное
// сложение decimal с экспонентой в миллионы разрядов строит big.Int такого же
// размера; float64 прежней формулы ТЧ этого не знал, точная сумма обязана.
const (
	maxExponent        = 4096
	maxCoefficientBits = 16384
)

// ErrOutOfRange — число ячейки вне безопасного диапазона decimal.
var ErrOutOfRange = errors.New("число вне безопасного диапазона")

// Add прибавляет к сумме значение ячейки — шаг «Итог» и «Свернуть». Значение,
// которое не число, пропускается: это прежнее правило «Итог». Число вне
// безопасного диапазона даёт ErrOutOfRange, сумма при этом не меняется.
func Add(sum decimal.Decimal, value any) (decimal.Decimal, error) {
	d, ok := number(value)
	if !ok {
		return sum, nil
	}
	if exp := d.Exponent(); exp < -maxExponent || exp > maxExponent ||
		d.Coefficient().BitLen() > maxCoefficientBits {
		return sum, ErrOutOfRange
	}
	return sum.Add(d), nil
}

// Result — значение итога для DSL: целое в пределах int64 отдаётся int64, как
// и другие целые DSL (например, из ПрочитатьJSON), остальное — decimal.
func Result(sum decimal.Decimal) any {
	if sum.IsInteger() {
		if n := sum.BigInt(); n.IsInt64() {
			return n.Int64()
		}
	}
	return sum
}

// Failure — отказ «Итог», который объект возвращает из CallMethod значением.
// Табличная часть не может поднять исключение DSL сама: runtime не импортирует
// интерпретатор. Интерпретатор узнаёт отказ по маркер-методу MethodFailure
// (интерфейс interpreter.MethodFailure) и поднимает обычное исключение — его
// ловит Попытка.
type Failure struct{ Msg string }

func (f Failure) Error() string { return f.Msg }

// MethodFailure — маркер interpreter.MethodFailure.
func (Failure) MethodFailure() {}

// number — какое значение ячейки считается числом: те же типы, что принимает
// арифметика DSL (decimal, целые, конечные float, строка с числом).
func number(v any) (decimal.Decimal, bool) {
	switch n := v.(type) {
	case decimal.Decimal:
		return n, true
	case *decimal.Decimal:
		if n == nil {
			return decimal.Zero, false
		}
		return *n, true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(n), true
	case float32:
		if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat32(n), true
	case int:
		return decimal.NewFromInt(int64(n)), true
	case int8:
		return decimal.NewFromInt(int64(n)), true
	case int16:
		return decimal.NewFromInt(int64(n)), true
	case int32:
		return decimal.NewFromInt(int64(n)), true
	case int64:
		return decimal.NewFromInt(n), true
	case uint:
		return decimal.NewFromUint64(uint64(n)), true
	case uint8:
		return decimal.NewFromUint64(uint64(n)), true
	case uint16:
		return decimal.NewFromUint64(uint64(n)), true
	case uint32:
		return decimal.NewFromUint64(uint64(n)), true
	case uint64:
		return decimal.NewFromUint64(n), true
	case string:
		if d, err := decimal.NewFromString(n); err == nil {
			return d, true
		}
	}
	return decimal.Zero, false
}
