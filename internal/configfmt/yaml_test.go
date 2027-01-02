package configfmt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFormatYAMLFileLineEndings(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"canonical CRLF", "a: 1\r\nb: 2\r\n", "a: 1\r\nb: 2\r\n"},
		{"sort CRLF", "b: 2\r\na: 1\r\n", "a: 1\r\nb: 2\r\n"},
		{"sort LF", "b: 2\na: 1\n", "a: 1\nb: 2\n"},
		{"canonical mixed", "a: 1\r\nb: 2\n", "a: 1\r\nb: 2\n"},
		{"sort mixed", "b: 2\r\na: 1\n", "a: 1\r\nb: 2\r\n"},
		{"blank", "\r\n", "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.yaml")
			if err := os.WriteFile(path, []byte(tc.input), 0o600); err != nil {
				t.Fatal(err)
			}
			verify := func(check, wantOK bool, wantData string) {
				t.Helper()
				ok, err := FormatYAMLFile(path, check)
				if err != nil {
					t.Fatal(err)
				}
				if ok != wantOK {
					t.Errorf("check=%t: alreadyFormatted=%t, want %t", check, ok, wantOK)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != wantData {
					t.Errorf("check=%t: got %q, want %q", check, data, wantData)
				}
			}
			canonical := tc.input == tc.want
			verify(true, canonical, tc.input)
			verify(false, canonical, tc.want)
			verify(true, true, tc.want)
		})
	}
}
