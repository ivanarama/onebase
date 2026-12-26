package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTailBacklogImportCLI(t *testing.T) {
	binary := pipelinehealthCLI(t)
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	valid := `{"repository":"ivanarama/onebase","base":"main","counts":{"ready":1},"completions":{},"reason":"ignored"}`
	for _, tc := range []struct{ name, data, state, reason string }{
		{"plain", valid, "not-observed", ""},
		{"PowerShell", "\xef\xbb\xbf" + valid + "\r\n", "not-observed", ""},
		{"absent", "", "unavailable", "file_unreadable"},
		{"truncated", "{", "unavailable", "invalid_json"},
		{"foreign", strings.Replace(valid, "ivanarama/onebase", "other/project", 1), "unavailable", "repository_mismatch"},
		{"other-base", strings.Replace(valid, "main", "other", 1), "unavailable", "base_mismatch"},
		{"bad-count", strings.Replace(valid, `"ready":1`, `"ready":-1`, 1), "unavailable", "invalid_snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".json")
			if tc.data != "" {
				if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			//nolint:gosec // G204: executable built by this test with local JSON fixtures.
			cmd := exec.Command(binary, "-json", "-prs", empty, "-issues", empty, "-tail-backlog", path)
			cmd.Dir = repoRoot(t)
			raw, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("pipelinehealth: %v\n%s", err, raw)
			}
			var result struct {
				Tail *tailBacklogHealth `json:"tail_backlog"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if result.Tail == nil || result.Tail.State != tc.state || result.Tail.Reason != tc.reason {
				t.Fatalf("tail_backlog = %+v, want %s/%s", result.Tail, tc.state, tc.reason)
			}
			if tc.reason == "" && result.Tail.Counts["ready"] != 1 {
				t.Fatal("ready count lost during import")
			}
		})
	}
}

func TestTailBacklogDistinguishesCurrentAndUnverifiedCounts(t *testing.T) {
	now := time.Date(2026, time.November, 21, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "tail.json")
	for _, tt := range []struct {
		name        string
		repository  string
		minutes     int
		pending     int
		recheck     int
		unavailable int
		want        string
	}{
		{"current", "ivanarama/onebase", 1, 0, 0, 0, "complete"},
		{"stale", "ivanarama/onebase", 10, 0, 0, 0, "stale"},
		{"pending proof", "ivanarama/onebase", 1, 2, 0, 0, "incomplete"},
		{"overdue proof", "ivanarama/onebase", 1, 0, 1, 0, "incomplete"},
		{"unavailable remote proof", "ivanarama/onebase", 1, 0, 0, 1, "unavailable"},
		{"foreign", "ivanarama/other", 1, 0, 0, 0, "unavailable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			timeText := now.Add(-time.Duration(tt.minutes) * time.Minute).Format(time.RFC3339)
			data := fmt.Sprintf(`{"repository":%q,"base":"main","discovery":{"state":"complete",
				"discovery_complete_through":%q,"last_complete_at":%q,"pending_intervals":0},
				"counts":{"ready":0,"ambiguous-create":1,"pending-proof":%d},"completions":{},"recheck_due":%d,
				"proof_unavailable_count":%d}`,
				tt.repository, timeText, timeText, tt.pending, tt.recheck, tt.unavailable)
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			got := readTailBacklog(path, "ivanarama/onebase", now)
			if got.State != tt.want {
				t.Fatalf("state = %q, want %q", got.State, tt.want)
			}
			_, hasZero := got.Counts["ready"]
			if hasZero != (tt.want == "complete") {
				t.Fatalf("unexpected zero count evidence: %v", got.Counts)
			}
			if tt.repository == "ivanarama/onebase" && got.Counts["ambiguous-create"] != 1 {
				t.Fatalf("positive count was lost: %v", got.Counts)
			}
		})
	}
}
