package printform

import (
	"fmt"
	"strconv"
	"strings"
	"time"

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
	d, ok := printDecimal(v)
	if !ok || decimals < 0 || decimals > 1_000_000 {
		return anyToString(v)
	}
	if decimals == 0 {
		return d.StringFixed(0)
	}
	return d.StringFixedBank(int32(decimals)) //nolint:gosec // precision is bounded above as in fmt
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
	return compose.ExportToDecimal(v)
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}
