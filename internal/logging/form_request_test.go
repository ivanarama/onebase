package logging

import (
	"context"
	"fmt"
	"log/slog"
	"testing"

	"github.com/google/uuid"
)

func TestFormRequestLogCorrelatesOutboundTimeout(t *testing.T) {
	ctx, fields := WithFormRequestLog(t.Context())
	actorID := uuid.New()
	SetFormRequestEvent(ctx, "ПриАктивизацииСтроки", "ТаблицаАдреса", actorID)
	finish := TrackFormHTTP(ctx, "Geo.Example")
	finish(0, fmt.Errorf("unlogged provider detail: %w", context.DeadlineExceeded))

	found := map[string]slog.Value{}
	for _, entry := range fields.AppendAttrs(nil, 200) {
		found[entry.Key] = entry.Value
	}
	if len(found) != 10 || found["form_outcome"].String() != "success" || found["form_actor_id"].String() != actorID.String() || found["form_event"].String() != "ПриАктивизацииСтроки" || found["form_element"].String() != "ТаблицаАдреса" ||
		found["external_service"].String() != "geo.example" ||
		found["external_status"].Int64() != 0 || found["external_outcome"].String() != "timeout" ||
		found["external_calls"].Int64() != 1 || found["external_duration_ms"].Kind() != slog.KindInt64 {
		t.Fatalf("unexpected attrs: %v", found)
	}
	ctx, noUser := WithFormRequestLog(t.Context())
	SetFormRequestEvent(ctx, "ПриОткрытии", "", uuid.Nil)
	if attrs := noUser.AppendAttrs(nil, 200); len(attrs) != 2 || attrs[1].Key != "form_event" {
		t.Fatalf("unexpected anonymous attrs: %v", attrs)
	}
	if TrackFormHTTP(t.Context(), "Geo.Example") != nil {
		t.Fatal("outbound instrumentation should be scoped to form requests")
	}
}

func TestFormRequestLogListsCallsAndKeepsDeadline(t *testing.T) {
	ctx, fields := WithFormRequestLog(t.Context())
	SetFormRequestTarget(ctx, "document.Bid", "ObjectForm")
	SetFormRequestOutcome(ctx, "timeout")
	SetFormRequestOutcome(ctx, "error") // The final response is encoded after the deadline.
	for i := 0; i < maxFormHTTPSpans+2; i++ {
		TrackFormHTTP(ctx, "svc.example")(200, nil)
	}
	found := map[string]slog.Value{}
	for _, entry := range fields.AppendAttrs(nil, 200) {
		found[entry.Key] = entry.Value
	}
	spans, ok := found["external_spans"].Any().([]formHTTPSpan)
	if !ok || len(spans) != maxFormHTTPSpans || spans[0].Service != "svc.example" ||
		found["external_spans_omitted"].Int64() != 2 || found["form_outcome"].String() != "timeout" ||
		found["form_object"].String() != "document.Bid" || found["form_name"].String() != "ObjectForm" {
		t.Fatalf("unexpected attrs: %v", found)
	}
}
