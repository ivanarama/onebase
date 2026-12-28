package excel

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
	"github.com/xuri/excelize/v2"
)

// NumberText preserves decimal values without expanding extreme powers of ten
// beyond Excel's 32767-character cell limit.
func NumberText(value any) string {
	if d, ok := value.(decimal.Decimal); ok {
		if d.IsZero() {
			return "0"
		}
		exp := int64(d.Exponent())
		coeff := d.Coefficient().String()
		// Allow for the sign and "0." when the decimal point precedes all digits.
		if int64(len(coeff))+exp > excelize.TotalCellChars || -exp+3 > excelize.TotalCellChars {
			return coeff + "e" + strconv.FormatInt(exp, 10)
		}
	}
	return fmt.Sprint(value)
}

// ExactNumber reports whether Excel can store a decimal literal without changing it.
func ExactNumber(text string) (float64, bool) {
	d, err := decimal.NewFromString(text)
	if err != nil {
		return 0, false
	}
	if d.IsZero() {
		return 0, true
	}
	// Bound the decimal order before rescaling. The stored exponent alone
	// depends on trailing zeros and can be at either int32 limit.
	digits := d.Abs().Coefficient().String()
	order := int64(d.Exponent()) + int64(len(digits)) - 1
	significant := strings.TrimRight(digits, "0")
	if order < -308 || order > 307 || len(significant) > 15 {
		return 0, false
	}
	// Compare the compact value so even a long tail of zeros costs no big power.
	coeff, err := strconv.ParseInt(significant, 10, 64)
	if err != nil {
		return 0, false
	}
	exponent := order + 1 - int64(len(significant))
	if exponent < math.MinInt32 || exponent > math.MaxInt32 {
		return 0, false
	}
	normalized := decimal.New(coeff, int32(exponent))
	f := normalized.InexactFloat64()
	if f < 2.2251e-308 || f > 9.99999999999999e307 || !decimal.NewFromFloat(f).Equal(normalized) {
		return 0, false
	}
	return math.Copysign(f, float64(d.Sign())), true
}
