package sheet

import "testing"

func TestBooleanCellDisplayText(t *testing.T) {
	for _, tc := range []struct {
		value      any
		text, want string
	}{
		{true, "true", "Да"},
		{false, "false", "Нет"},
		{"true", "true", "true"},
		{nil, "", ""},
	} {
		cell := Cell{Value: tc.value, Text: tc.text}
		if got := cell.DisplayText(); got != tc.want {
			t.Errorf("DisplayText(%#v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}
