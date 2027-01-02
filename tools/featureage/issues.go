package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

// GitHub returns both issues and pull requests at this endpoint. A transferred
// issue may redirect elsewhere, so verify the identity before trusting state.
func issueState(number string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := "repos/ivanarama/onebase/issues/" + number
	//nolint:gosec // G204: issueRe admits only digits in the variable suffix.
	raw, err := exec.CommandContext(ctx, "gh", "api", "--hostname", "github.com", path).Output()
	var issue struct {
		Number json.Number `json:"number"`
		State  string      `json:"state"`
		URL    string      `json:"url"`
	}
	if err != nil || json.Unmarshal(raw, &issue) != nil || issue.Number.String() != number || issue.URL != "https://api.github.com/"+path {
		return "unknown"
	}
	switch issue.State {
	case "open", "closed":
		return issue.State
	default:
		return "unknown"
	}
}
