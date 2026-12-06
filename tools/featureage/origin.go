package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var githubOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)$`)

// The catalog history can establish when a heading appeared on main. The
// accompanying commit lets the operator check when the feature itself worked.
type sectionOrigin struct {
	date        string
	commit      string
	active      bool
	needsReview bool
}

func catalogOrigins(path string) (map[string]sectionOrigin, string) {
	dir := filepath.Dir(path)
	run := func(args ...string) ([]byte, error) {
		//nolint:gosec // G204: fixed git subcommands; the catalog path is a literal pathspec after --.
		return exec.Command("git", append([]string{"-C", dir, "--literal-pathspecs"}, args...)...).Output()
	}
	shallow, err := run("rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, "репозиторий Git недоступен"
	}
	if string(bytes.TrimSpace(shallow)) != "false" {
		return nil, "неполная история Git"
	}
	ref := "refs/remotes/origin/main"
	if _, err := run("rev-parse", "--verify", ref+"^{commit}"); err != nil {
		ref = "refs/heads/main"
	}
	raw, err := run("log", "--first-parent", "--reverse", "--root", "--no-ext-diff", "--no-textconv", "--no-renames",
		"--no-color", "--diff-merges=first-parent", "-U0", "--format=@%cs %H", ref, "--", filepath.Base(path))
	if err != nil {
		return nil, "история main недоступна"
	}
	remote, _ := run("remote", "get-url", "origin")
	commitURL := ""
	if match := githubOrigin.FindStringSubmatch(strings.TrimSuffix(strings.TrimSpace(string(remote)), ".git")); match != nil {
		commitURL = "https://github.com/" + match[1] + "/commit/"
	}
	origins := make(map[string]sectionOrigin)
	var revision sectionOrigin
	var additions []string
	var removals []string
	finishHunk := func() {
		for _, title := range removals {
			origin := origins[title]
			origin.active = false
			origins[title] = origin
		}
		for _, title := range additions {
			origin, seen := origins[title]
			if !seen {
				origin = revision
			}
			origin.active = true
			origin.needsReview = origin.needsReview || seen || len(removals) > 0
			origins[title] = origin
		}
		additions = additions[:0]
		removals = removals[:0]
	}
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			finishHunk()
		case strings.HasPrefix(line, "@"):
			finishHunk()
			date, commit, _ := strings.Cut(line[1:], " ")
			revision = sectionOrigin{date: date, commit: commitURL + commit}
		case strings.HasPrefix(line, "+## "):
			additions = append(additions, strings.TrimSpace(line[4:]))
		case strings.HasPrefix(line, "-## "):
			removals = append(removals, strings.TrimSpace(line[4:]))
		}
	}
	finishHunk()
	return origins, ""
}

func originReport(candidate verdict, origins map[string]sectionOrigin, unavailable string, cutoff time.Time) string {
	if unavailable != "" {
		return "нужна ручная сверка: " + unavailable
	}
	origin, found := origins[candidate.title]
	if !found || !origin.active {
		return "нужна ручная сверка: заголовок в истории main не найден"
	}
	first, err := time.Parse(time.DateOnly, origin.date)
	if err != nil {
		return "нужна ручная сверка: дата коммита недоступна"
	}
	days := int(first.Sub(candidate.date).Hours() / 24)
	detail := fmt.Sprintf("заголовок в main %s, разница %+d дн., %s", origin.date, days, origin.commit)
	if origin.needsReview {
		return detail + " — возможное переименование или повторное появление, нужна ручная сверка"
	}
	if first.After(cutoff) {
		return detail + " — срок со дня появления раздела ещё не вышел"
	}
	return detail
}
