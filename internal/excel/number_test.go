package excel

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestExactNumberExponent(t *testing.T) {
	for _, literal := range []string{"2.2251e-308", "2225100e-314", "22251" + strings.Repeat("0", 400) + "e-712"} {
		if got, ok := ExactNumber(literal); !ok || got != 2.2251e-308 {
			t.Errorf("%s: %g, %v", literal, got, ok)
		}
	}
	for _, literal := range []string{"12e2147483647", "-1e-2147483648"} {
		text := NumberText(decimal.RequireFromString(literal))
		if text != literal {
			t.Fatalf("want %s, got %q", literal, text)
		}
		if _, ok := ExactNumber(text); ok {
			t.Errorf("accepted %s", text)
		}
	}
	if n, ok := ExactNumber("0e2147483647"); !ok || n != 0 {
		t.Errorf("zero: %g, %v", n, ok)
	}
}
