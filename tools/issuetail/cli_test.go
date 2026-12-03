package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLINegatedClosureIsOnlyAMention(t *testing.T) {
	dir := t.TempDir()
	issues := filepath.Join(dir, "issues.json")
	prs := filepath.Join(dir, "prs.json")
	if err := os.WriteFile(issues, []byte(`[{"number":41},{"number":42},{"number":43},{"number":44}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prs, []byte(`[{
		"number": 50, "title": "Изменение не закрывает #41.",
		"body": "Пока НЕ\u00a0исправляет #42. Закрывает #42. Вполне решает #43."
	}, {
		"number": 51, "title": "Документация про частицу не", "body": "Закрывает #44."
	}]`), 0600); err != nil {
		t.Fatal(err)
	}

	for _, all := range []bool{false, true} {
		args := []string{"run", ".", "-issues", issues, "-prs", prs}
		if all {
			args = append(args, "-all")
		}
		//nolint:gosec // Fixed Go command and fixture paths from t.TempDir.
		out, err := exec.Command("go", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("issuetail (-all=%t): %v\n%s", all, err, out)
		}
		declared, mentions, found := strings.Cut(string(out), "\nупоминания без заявки о закрытии")
		if strings.Contains(declared, "#41") || !strings.Contains(declared, "«Закрывает #42»") ||
			!strings.Contains(declared, "«решает #43»") || !strings.Contains(declared, "«Закрывает #44»") {
			t.Errorf("неверные заявления о закрытии (-all=%t):\n%s", all, out)
		}
		if found != all || (all && (!strings.HasPrefix(mentions, " — 1 ") || !strings.Contains(mentions, "#41"))) {
			t.Errorf("неверные упоминания (-all=%t):\n%s", all, out)
		}
	}
}
