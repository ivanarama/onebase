package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"time"
)

// GitHub returns both issues and pull requests at this endpoint. A transferred
// issue may redirect elsewhere, so verify the identity before trusting state.
func issueState(number string) string {
	// Only a canonical decimal issue number can become part of the API path.
	id, err := strconv.ParseUint(number, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != number {
		return "unknown"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := "repos/ivanarama/onebase/issues/" + strconv.FormatUint(id, 10)
	//nolint:gosec // G204: fixed gh command and host, API path suffix is a canonical uint64.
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
