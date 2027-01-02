package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLILinkedIssues(t *testing.T) {
	dir := t.TempDir()
	run := buildTestCLI(t, dir, true)
	for _, tc := range []struct{ name, links, body, status, report string }{
		{"closed", "<!-- issue: 1 --><!-- issue: 2 -->", "Текст", "stable", "#2 closed"},
		{"empty", "<!-- issue: 1 -->", "", "needs-description", "#1 closed"},
		{"open", "<!-- issue: 1 --><!-- issue: 3 -->", "Текст", "testing", "#3 open"},
		{"offline", "<!-- issue: 4 --><!-- issue: 1 -->", "Текст", "testing", "#4 unknown"},
		{"malformed", "<!-- issue: 5 -->", "Текст", "testing", "#5 unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "features.md")
			doc := "## Раздел\n<!-- status: testing -->\n<!-- date: 2026-01-01 -->\n" + tc.links + "\n" + tc.body + "\n"
			if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-file", path, "-now", "2026-11-04"}
			for _, apply := range []bool{false, true} {
				want := doc
				if apply {
					args = append(args, "-apply")
					want = strings.Replace(doc, "status: testing", "status: "+tc.status, 1)
				}
				out, err := run(args...)
				if err != nil || !strings.Contains(string(out), tc.report) || !strings.Contains(string(out), "Раздел") {
					t.Fatalf("%v: %s", err, out)
				}
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("%v: %s, want %s", err, got, want)
				}
			}
		})
	}

	t.Run("edited-during-lookup", func(t *testing.T) {
		t.Chdir(dir)
		const name = "edit-during-lookup.md"
		const doc = "## Раздел\n<!-- status: testing -->\n<!-- date: 2026-01-01 -->\n<!-- issue: 7 -->\nOriginal\n"
		revision := strings.Replace(doc, "Original", "Revision", 1)
		t.Setenv("FEATUREAGE_TEST_REVISION", revision)
		if err := os.WriteFile(name, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		out, err := run("-file", name, "-now", "2026-11-04", "-apply")
		if err == nil || !strings.Contains(string(out), "featureage: запись "+name) {
			t.Errorf("expected write failure, got %v: %s", err, out)
		}
		if got, err := os.ReadFile(name); err != nil || string(got) != revision {
			t.Fatalf("revision lost: %v, %s", err, got)
		}
	})

	t.Run("removed-during-lookup", func(t *testing.T) {
		t.Chdir(dir)
		t.Setenv("FEATUREAGE_TEST_MOVE_CATALOG", "1")
		const name = "remove-during-lookup.md"
		const doc = "## Раздел\n<!-- status: testing -->\n<!-- date: 2026-01-01 -->\n<!-- issue: 6 -->\nТекст\n"
		if err := os.WriteFile(name, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		out, err := run("-file", name, "-now", "2026-11-04", "-apply")
		if err == nil || !strings.Contains(string(out), "featureage: запись "+name) {
			t.Fatalf("expected write failure, got %v: %s", err, out)
		}
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("catalog recreated: %v", err)
		}
		got, err := os.ReadFile("moved.md")
		if err != nil || string(got) != doc {
			t.Fatalf("original changed: %v, %s", err, got)
		}
	})
}
