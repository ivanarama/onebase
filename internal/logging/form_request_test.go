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
	for _, entry := range fields.AppendAttrs(nil) {
		found[entry.Key] = entry.Value
	}
	if len(found) != 8 || found["form_actor_id"].String() != actorID.String() || found["form_event"].String() != "ПриАктивизацииСтроки" || found["form_element"].String() != "ТаблицаАдреса" ||
		found["external_service"].String() != "geo.example" ||
		found["external_status"].Int64() != 0 || found["external_outcome"].String() != "timeout" ||
		found["external_calls"].Int64() != 1 || found["external_duration_ms"].Kind() != slog.KindInt64 {
		t.Fatalf("unexpected attrs: %v", found)
	}
	ctx, noUser := WithFormRequestLog(t.Context())
	SetFormRequestEvent(ctx, "ПриОткрытии", "", uuid.Nil)
	if attrs := noUser.AppendAttrs(nil); len(attrs) != 1 || attrs[0].Key != "form_event" {
		t.Fatalf("unexpected anonymous attrs: %v", attrs)
	}
	if TrackFormHTTP(t.Context(), "Geo.Example") != nil {
		t.Fatal("outbound instrumentation should be scoped to form requests")
	}
}
