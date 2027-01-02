package nolintbudget

import (
	"bytes"
	"flag"
	"fmt"
	"go/scanner"
	"go/token"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const budget = 714

var update = flag.Bool("update-nolint-report", false, "rewrite the report without changing the budget")
var directive = regexp.MustCompile(`^//nolint([:[:space:]]|$)`)

func entries(path string, src []byte) []string {
	var s scanner.Scanner
	file := token.NewFileSet().AddFile(path, -1, len(src))
	s.Init(file, src, nil, scanner.ScanComments)
	var rows []string
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return rows
		}
		if tok != token.COMMENT || !directive.MatchString(lit) {
			continue
		}
		// Keep the suppressed statement visible without churn from line renumbering.
		start := file.Offset(file.LineStart(file.PositionFor(pos, false).Line))
		line := strings.TrimSpace(string(src[start:file.Offset(pos)]) + lit)
		rows = append(rows, fmt.Sprintf("%q %q", path, line))
	}
}

func compare(want, got []string, limit int) error {
	if slices.Equal(want, got) && len(got) <= limit {
		return nil
	}
	var diff strings.Builder
	if len(got) > limit {
		fmt.Fprintf(&diff, "budget exceeded: %d > %d\n", len(got), limit)
	}
	for len(want) > 0 || len(got) > 0 {
		switch {
		case len(got) == 0 || len(want) > 0 && want[0] < got[0]:
			fmt.Fprintln(&diff, "-", want[0])
			want = want[1:]
		case len(want) == 0 || got[0] < want[0]:
			fmt.Fprintln(&diff, "+", got[0])
			got = got[1:]
		default:
			got, want = got[1:], want[1:]
		}
	}
	return fmt.Errorf("review //nolint changes (see tools/nolintbudget/README.md)\n%s", diff.String())
}

func TestBudget(t *testing.T) {
	const root = "../.."
	paths, err := exec.Command("git", "-C", root, "ls-files", "-z", "--", "*.go").Output()
	if err != nil || len(paths) == 0 {
		t.Fatalf("git ls-files: %v (need tracked Go files)", err)
	}
	tree, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tree.Close(); err != nil {
			t.Error(err)
		}
	}()
	var rows []string
	for _, path := range strings.Split(strings.TrimSuffix(string(paths), "\x00"), "\x00") {
		src, err := tree.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(src, []byte("//nolint")) {
			rows = append(rows, entries(path, src)...)
		}
	}
	slices.Sort(rows)
	const report = "directives.txt"
	if *update {
		var b strings.Builder
		for _, row := range rows {
			fmt.Fprintln(&b, row)
		}
		if err := os.WriteFile(report, []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if len(data) > 0 {
		want = strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	}
	t.Logf("directives: %d, budget: %d", len(rows), budget)
	if err := compare(want, rows, budget); err != nil {
		t.Fatal(err)
	}
}

func TestDirectiveRegression(t *testing.T) {
	src := []byte("package p\nvar s = \"//nolint:x\"\n// example //nolint:y\n/* //nolint:z */\n//nolintish\n//nolint\n//nolint:x // reason\n")
	rows := entries("a.go", src)
	if len(rows) != 2 || compare(rows, rows, 2) != nil || compare(rows, rows, 1) == nil {
		t.Fatalf("budget: %v", rows)
	}
	err := compare(rows[:1], rows[1:], 1)
	if err == nil || !strings.Contains(err.Error(), "- "+rows[0]) || !strings.Contains(err.Error(), "+ "+rows[1]) {
		t.Fatalf("replacement: %v", err)
	}
}
