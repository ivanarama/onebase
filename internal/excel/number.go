package excel

import (
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// ExactNumber reports whether Excel can store a decimal literal without changing it.
func ExactNumber(text string) (float64, bool) {
	d, err := decimal.NewFromString(text)
	if err != nil || d.Exponent() < -308 || d.Exponent() > 308 {
		return 0, false
	}
	// Trailing zeros only shift the decimal point and do not consume Excel precision.
	if len(strings.TrimRight(d.Abs().Coefficient().String(), "0")) > 15 {
		return 0, false
	}
	f, err := strconv.ParseFloat(text, 64)
	return f, err == nil && decimal.NewFromFloat(f).Equal(d)
}
