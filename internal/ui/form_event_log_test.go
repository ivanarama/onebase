package ui

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	oblog "github.com/ivantit66/onebase/internal/logging"
)

func TestFormEventJournalRecordsApplicationOutcome(t *testing.T) {
	for name, response := range map[string]formEventResponse{
		"success":         {OK: true},
		"error":           {Error: "some sensitive response"},
		"rejected":        {OK: true, Close: &formCloseDecision{Allowed: false}},
		"deferred":        {OK: true, Deferred: true},
		"awaiting_answer": {OK: true, Question: &questionPayload{}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, fields := oblog.WithFormRequestLog(t.Context())
			w := httptest.NewRecorder()
			enc := formEventEncoder{json.NewEncoder(w), ctx}
			if err := enc.Encode(response); err != nil {
				t.Fatal(err)
			}
			attrs := fields.AppendAttrs(nil, w.Code)
			if len(attrs) != 1 || attrs[0].Key != "form_outcome" || attrs[0].Value.String() != name {
				t.Fatalf("unexpected attrs: %v", attrs)
			}
		})
	}
}
