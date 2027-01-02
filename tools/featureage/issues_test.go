package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCLILinkedIssues(t *testing.T) {
	dir := t.TempDir()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	bin := filepath.Join(dir, "featureage"+suffix)
	for target, src := range map[string]string{bin: ".", filepath.Join(dir, "gh"+suffix): "./testdata/gh.go"} {
		//nolint:gosec // G204: fixed sources and private output directory.
		if out, err := exec.Command("go", "build", "-o", target, src).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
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
				//nolint:gosec // G204: local binary built above.
				out, err := exec.Command(bin, args...).CombinedOutput()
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
}
