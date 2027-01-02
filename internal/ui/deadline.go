package ui

import (
	"encoding/json"
	"net/http"
	"time"
)

// Preserve the saved instant even when two instants share the same wall time.
func deadlineInstant(saved map[string]time.Time, name, value string) string {
	t, ok := saved[name]
	if !ok || t.In(time.Local).Format(dateInputLayout) != value {
		t, ok = canonicalFormDate(value)
	}
	if !ok || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func deadlineInputInstant(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(deadlineInstant(nil, "", r.PostFormValue("value")))
}
