package printform

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ivantit66/onebase/internal/excel"
	"github.com/ivantit66/onebase/internal/report/compose"
	"github.com/shopspring/decimal"
)

// ApplyFormat formats value according to spec string (e.g. "date", "number:2").
func ApplyFormat(value any, spec string) string {
	if spec == "" {
		return anyToString(value)
	}
	parts := strings.SplitN(spec, ":", 2)
	name := strings.TrimSpace(parts[0])
	arg := ""
	if len(parts) == 2 {
		arg = strings.TrimSpace(parts[1])
	}

	switch name {
	case "date":
		return formatDate(value)
	case "datetime":
		return formatDateTime(value)
	case "number":
		n := 0
		if arg != "" {
			n, _ = strconv.Atoi(arg)
		}
		return formatNumber(value, n)
	case "currency":
		return formatNumber(value, 2)
	case "upper":
		return strings.ToUpper(anyToString(value))
	case "lower":
		return strings.ToLower(anyToString(value))
	case "default":
		s := anyToString(value)
		if s == "" || s == "<nil>" {
			return arg
		}
		return s
	}
	return anyToString(value)
}

func formatDate(v any) string {
	if t, ok := toTime(v); ok {
		return t.Format("02.01.2006")
	}
	return anyToString(v)
}

func formatDateTime(v any) string {
	if t, ok := toTime(v); ok {
		return t.Format("02.01.2006 15:04")
	}
	return anyToString(v)
}

func formatNumber(v any, decimals int) string {
	if text, ok := FormatNumber(v, decimals); ok {
		return text
	}
	return anyToString(v)
}

// FormatNumber distinguishes a rounded number from an unformatted fallback.
func FormatNumber(v any, decimals int) (string, bool) {
	d, ok := printDecimal(v)
	if !ok || decimals < 0 || decimals > 1_000_000 {
		return "", false
	}
	if decimals == 0 {
		return d.StringFixed(0), true
	}
	return d.StringFixedBank(int32(decimals)), true //nolint:gosec // precision is bounded above as in fmt
}

func toTime(v any) (time.Time, bool) {
	if t, ok := v.(time.Time); ok {
		return t, true
	}
	if s, ok := v.(string); ok {
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func printDecimal(v any) (decimal.Decimal, bool) {
	if s, ok := v.(string); ok {
		v = strings.ReplaceAll(s, ",", ".")
	}
	d, ok := compose.ExportToDecimal(v)
	raw, isDecimal := v.(decimal.Decimal)
	if ok || !isDecimal {
		return d, ok
	}
	if raw.IsZero() {
		return decimal.Zero, true
	}
	// Retry equivalent representations within the same report limits.
	// Strip coefficient zeros, without expanding a power of ten.
	digits := raw.Coefficient().String()
	trimmed := strings.TrimRight(digits, "0")
	exp := int64(raw.Exponent()) + int64(len(digits)-len(trimmed))
	if trimmed == digits || exp > math.MaxInt32 {
		return decimal.Zero, false
	}
	compact, err := decimal.NewFromString(trimmed + "e" + strconv.FormatInt(exp, 10))
	if err != nil {
		return decimal.Zero, false
	}
	return compose.ExportToDecimal(compact)
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	return excel.NumberText(v)
}
