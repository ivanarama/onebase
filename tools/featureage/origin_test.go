package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Each test owns the executable and the optional, offline gh stand-in.
func buildTestCLI(t *testing.T, dir string, fakeGH bool) func(...string) ([]byte, error) {
	t.Helper()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binary := filepath.Join(dir, "featureage"+suffix)
	build := func(name, src string) {
		t.Helper()
		//nolint:gosec // G204: the output executable is inside the private test directory.
		if out, err := exec.Command("go", "build", "-o", name, src).CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", src, err, out)
		}
	}
	build(binary, ".")
	if fakeGH {
		build(filepath.Join(dir, "gh"+suffix), "./testdata/gh.go")
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return func(args ...string) ([]byte, error) {
		//nolint:gosec // G204: executable built from this package by the test.
		return exec.Command(binary, args...).CombinedOutput()
	}
}

func TestFeatureageCLIUsesFirstParentForProvenance(t *testing.T) {
	temp := t.TempDir()
	run := buildTestCLI(t, temp, false)
	dir := filepath.Join(temp, "source")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(date string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...) //nolint:gosec // G204: fixed test commands for a disposable local repository.
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date+"T12:00:00Z", "GIT_COMMITTER_DATE="+date+"T12:00:00Z")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const early = "2026-10-01"
	git(early, "init", "-b", "main")
	git(early, "config", "user.name", "Catalog Test")
	git(early, "config", "user.email", "catalog@example.com")
	git(early, "config", "commit.gpgSign", "false")
	git(early, "remote", "add", "origin", "https://github.com/ivanarama/onebase.git")
	git(early, "commit", "--allow-empty", "-m", "Initial main")
	git(early, "checkout", "-b", "topic")
	path := filepath.Join(dir, "features.md")
	initial := "## Column width [+]\n<!-- status: testing -->\n<!-- date: " + early + " -->\n\nTry width.\n"
	if err := os.WriteFile(path, []byte(initial+"\n"+strings.Replace(initial, "Column width", "Old caption", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	git(early, "add", "features.md")
	git(early, "commit", "-m", "Introduce feature on topic")
	git(early, "checkout", "main")
	git("2026-11-25", "merge", "--no-ff", "topic", "-m", "Land column width")
	landed := git(early, "rev-parse", "HEAD")
	if err := os.WriteFile(path, []byte(initial+"\n"+strings.Replace(initial, "Column width", "New caption", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	git("2026-11-26", "commit", "-am", "Rename catalog entry")
	renamed := git(early, "rev-parse", "HEAD")
	// The working catalog can contain sections that have not landed on main yet.
	input := initial + "\n" + strings.Replace(initial, "Column width", "New caption", 1) + "\n" + strings.Replace(initial, "Column width", "Unpublished", 1)
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run("-file", path, "-now", "2026-11-29")
	if err != nil {
		t.Fatalf("featureage: %v\n%s", err, out)
	}
	for _, want := range []string{
		"2026-11-25, разница +55 дн., https://github.com/ivanarama/onebase/commit/" + landed,
		"срок со дня появления раздела ещё не вышел",
		"2026-11-26, разница +56 дн., https://github.com/ivanarama/onebase/commit/" + renamed,
		"возможное переименование", "заголовок в истории main не найден",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != input {
		t.Fatalf("report changed the catalog: %v", err)
	}
}
