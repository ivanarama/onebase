package main

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

var (
	unreleasedHeading = regexp.MustCompile(`(?m)^## Не выпущено$`)
	releaseHeading    = regexp.MustCompile(`^## (v[0-9]+\.[0-9]+\.[0-9]+) — [0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	// Git accepts custom conflict marker widths. Never copy a marker from
	// a parent, even when the rest of the marker group is absent.
	changelogMarker = regexp.MustCompile(`(?m)^[ \t]*(<{7,}|={7,}|>{7,}|\|{7,})([ \t].*)?\r?$`)
)

type changelogSection struct {
	prefix, body, suffix string
	release, version     string
}

func splitChangelog(text string) (changelogSection, error) {
	headings := unreleasedHeading.FindAllStringIndex(text, 2)
	if len(headings) != 1 || changelogMarker.MatchString(text) {
		return changelogSection{}, errors.New("expected a unique unreleased section and marker-free parents")
	}
	start := headings[0][1]
	tail, ok := strings.CutPrefix(text[start:], "\n\n")
	if !ok {
		return changelogSection{}, errors.New("missing blank line after the unreleased heading")
	}
	body, rest, ok := strings.Cut(tail, "\n## ")
	if !ok || !strings.HasSuffix(body, "\n") {
		return changelogSection{}, errors.New("missing release heading or blank line after unreleased entry")
	}
	heading, _, _ := strings.Cut(rest, "\n")
	release := "## " + heading
	match := releaseHeading.FindStringSubmatch(release)
	if match == nil {
		return changelogSection{}, errors.New("the unreleased section must precede a dated version heading")
	}
	return changelogSection{
		prefix: text[:start+2], body: strings.TrimSuffix(body, "\n"), suffix: "\n\n## " + rest,
		release: release, version: match[1],
	}, nil
}

// The accepted shape is deliberately limited to individual list entries, with
// exactly two leading spaces for a continuation and one blank between entries.
func changelogWarnings(body string) ([]string, error) {
	entries := strings.Split(body, "\n\n")
	for _, entry := range entries {
		for i, line := range strings.Split(entry, "\n") {
			prefix := "  "
			if i == 0 {
				prefix = "- "
			}
			prose, ok := strings.CutPrefix(line, prefix)
			if !ok || strings.TrimSpace(prose) == "" || strings.HasPrefix(prose, " ") || strings.HasPrefix(prose, "\t") ||
				strings.ContainsRune(prose, '\r') || strings.HasPrefix(prose, "#") || strings.HasPrefix(prose, "- ") ||
				strings.HasPrefix(prose, "```") || strings.HasPrefix(prose, "~~~") {
				return nil, errors.New("expected a plain changelog bullet with indented continuation lines")
			}
		}
	}
	return entries, nil
}

func changelogPlaceholder(base, source, main string) (string, error) {
	original, err := splitChangelog(base)
	if err != nil {
		return "", err
	}
	if original.body != "Изменения после "+original.version+" будут перечисляться здесь." {
		return "", errors.New("base must contain exactly the placeholder for the following release")
	}
	pr, err := splitChangelog(source)
	if err != nil {
		return "", err
	}
	if pr.prefix != original.prefix || pr.suffix != original.suffix {
		return "", errors.New("source changed content outside the placeholder")
	}
	added, err := changelogWarnings(pr.body)
	if err != nil || len(added) != 1 {
		return "", errors.New("source must replace the placeholder with one warning")
	}
	current, err := splitChangelog(main)
	if err != nil {
		return "", err
	}
	if current.release != original.release {
		return "", errors.New("the following release heading changed")
	}
	existing, err := changelogWarnings(current.body)
	if err != nil {
		return "", err
	}
	if slices.Contains(existing, pr.body) {
		return "", errors.New("source warning is already present in main")
	}
	return current.prefix + current.body + "\n\n" + pr.body + current.suffix, nil
}
