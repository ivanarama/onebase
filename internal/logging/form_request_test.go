package logging

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
)

func TestFormRequestLogCorrelatesOutboundTimeout(t *testing.T) {
	ctx, fields := WithFormRequestLog(t.Context())
	SetFormRequestEvent(ctx, "ПриАктивизацииСтроки", "ТаблицаАдреса", "fixture")
	finish := TrackFormHTTP(ctx, "Geo.Example")
	finish(0, fmt.Errorf("unlogged provider detail: %w", context.DeadlineExceeded))

	found := map[string]slog.Value{}
	for _, entry := range fields.AppendAttrs(nil) {
		found[entry.Key] = entry.Value
	}
	if found["form_event"].String() != "ПриАктивизацииСтроки" || found["form_element"].String() != "ТаблицаАдреса" ||
		found["form_actor"].String() != "fixture" || found["external_service"].String() != "geo.example" ||
		found["external_status"].Int64() != 0 || found["external_outcome"].String() != "timeout" ||
		found["external_calls"].Int64() != 1 || found["external_duration_ms"].Kind() != slog.KindInt64 {
		t.Fatalf("unexpected attrs: %v", found)
	}
	if TrackFormHTTP(t.Context(), "Geo.Example") != nil {
		t.Fatal("outbound instrumentation should be scoped to form requests")
	}
}
