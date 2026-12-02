package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangelogPlaceholderCLI(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "mergecheck.exe")
	//nolint:gosec // G204: fixed compiler, test-owned output, no shell.
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	const (
		heading = "## Не выпущено\n\n"
		version = "\n\n## v0.15.0 — 2026-11-26\n"
		prefix  = "# История изменений\n\n" + heading
		suffix  = version + "\nСтарая заметка.\n"
		old     = "Изменения после v0.15.0 будут перечисляться здесь."
		warning = "- Запрос поддерживает ВРег.\n  При обновлении проверьте запросы."
		first   = "- Настройка интервала формы.\n  Проверьте форму.\n  Проверьте форму."
		second  = "- Изменение cookie.\n  Проверьте форму."
	)
	base, source := prefix+old+suffix, prefix+warning+suffix
	mainPrefix := "Уточнение в main.\n" + prefix
	mainSuffix := version + "\nНовая редакция старой заметки.\n"
	main := mainPrefix + first + "\n\n" + second + mainSuffix
	want := mainPrefix + first + "\n\n" + second + "\n\n" + warning + mainSuffix
	conflict := mainPrefix + "<<<<<<< HEAD\n" + warning + "\n=======\n" +
		first + "\n\n" + second + "\n>>>>>>> origin/main" + mainSuffix

	type inputs struct{ base, pr, main, result string }
	for _, tc := range []struct {
		name   string
		change func(*inputs)
		pass   bool
	}{
		{name: "concurrent warnings and unrelated main edits", pass: true},
		{name: "fake placeholder", change: func(f *inputs) { f.base = strings.ReplaceAll(f.base, "здесь.", "там.") }},
		{name: "placeholder for another version", change: func(f *inputs) { f.base = strings.Replace(f.base, "v0.15.0", "v0.14.0", 1) }},
		{name: "base also has a warning", change: func(f *inputs) { f.base = strings.Replace(f.base, old, old+"\n\n"+first, 1) }},
		{name: "source changes the historical notes", change: func(f *inputs) { f.pr += "Ещё изменение.\n" }},
		{name: "source changes the introduction", change: func(f *inputs) { f.pr = "Вступление.\n" + f.pr }},
		{name: "duplicate heading in main", change: func(f *inputs) { f.main += heading }},
		{name: "main release rolls over", change: func(f *inputs) { f.main = strings.Replace(f.main, "v0.15.0", "v0.15.1", 1) }},
		{name: "main still has the placeholder", change: func(f *inputs) { f.main = base }},
		{name: "source deleted the placeholder", change: func(f *inputs) { f.pr = strings.Replace(f.pr, warning, "", 1) }},
		{name: "source adds two warnings", change: func(f *inputs) { f.pr = strings.Replace(f.pr, warning, warning+"\n\n"+first, 1) }},
		{name: "source injects a heading", change: func(f *inputs) { f.pr = strings.Replace(f.pr, warning, warning+"\n  ## Другой раздел", 1) }},
		{name: "main warnings contain plain paragraph", change: func(f *inputs) { f.main = strings.Replace(f.main, second, "Абзац.", 1) }},
		{name: "main already contains warning", change: func(f *inputs) { f.main = strings.Replace(f.main, second, warning, 1) }},
		{name: "unresolved parent", change: func(f *inputs) { f.main += ">>>>>>>>>>> main\n" }},
		{name: "lost repeated continuation", change: func(f *inputs) { f.result = strings.Replace(f.result, "  Проверьте форму.\n", "", 1) }},
		{name: "lost main historical edit", change: func(f *inputs) { f.result = strings.Replace(f.result, mainSuffix, suffix, 1) }},
		{name: "lost PR warning", change: func(f *inputs) { f.result = main }},
		{name: "reordered warnings", change: func(f *inputs) { f.result = mainPrefix + warning + "\n\n" + first + "\n\n" + second + mainSuffix }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := inputs{base, source, main, want}
			if tc.change != nil {
				tc.change(&f)
			}
			dir := t.TempDir()
			result := filepath.Join(dir, "result")
			args := []string{"-kind", "changelog-placeholder"}
			for _, input := range []struct{ flag, content string }{
				{"base", f.base}, {"ours", f.pr}, {"theirs", f.main}, {"result", f.result},
			} {
				path := filepath.Join(dir, input.flag)
				if err := os.WriteFile(path, []byte(input.content), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-"+input.flag, path)
			}
			check := func(wantPass bool, expected string, flags ...string) {
				t.Helper()
				//nolint:gosec // G204: binary and arguments are test-owned.
				out, err := exec.Command(binary, append(args, flags...)...).CombinedOutput()
				if (err == nil) != wantPass {
					t.Fatalf("want pass=%v: %v: %s", wantPass, err, out)
				}
				after, err := os.ReadFile(result)
				if err != nil || string(after) != expected {
					t.Fatalf("result changed unexpectedly: %v\n%q", err, after)
				}
			}
			check(tc.pass, f.result)
			check(false, f.result, "-resolve") // A resolved file is never overwritten.
			if f.result != want {
				return // Cases above changed only the result, not the sources.
			}
			if err := os.WriteFile(result, []byte(conflict), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.pass {
				check(true, want, "-resolve")
				check(true, want)
			} else {
				check(false, conflict, "-resolve")
			}
		})
	}
}
