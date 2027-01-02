package configfmt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatYAMLFileRejectsStreamsBeforeWriting(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"two documents", "name: Alpha\nvalue: 1\n---\nname: Beta\nvalue: 2\n"},
		{"empty second document", "name: Alpha\n---\n"},
		{"broken second document", "name: Alpha\n---\nvalue: [\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.yaml")
			if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, check := range []bool{true, false} {
				ok, err := FormatYAMLFile(path, check)
				if ok || err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("check=%t: expected error with path, got %t, %v", check, ok, err)
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.data {
					t.Fatalf("check=%t: file changed to %q", check, got)
				}
			}
		})
	}
}

func TestFormatYAMLSingleDocumentWithMarker(t *testing.T) {
	out, err := FormatYAMLBytes([]byte("---\nz: |\n  ---\na: 1\n"))
	if err != nil || string(out) != "a: 1\nz: |\n  ---\n" {
		t.Fatalf("got %q, %v", out, err)
	}
}
