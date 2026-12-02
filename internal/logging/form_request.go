package logging

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type formRequestLogKey struct{}

// FormRequestLog adds metadata from the authenticated handler to the enclosing
// HTTP log. Only the authenticated account UUID and verified form names are retained.
type FormRequestLog struct {
	mu sync.Mutex

	event   string
	element string
	actorID uuid.UUID
	host    string
	status  int
	outcome string
	elapsed time.Duration
	calls   int
}

func WithFormRequestLog(ctx context.Context) (context.Context, *FormRequestLog) {
	fields := &FormRequestLog{}
	return context.WithValue(ctx, formRequestLogKey{}, fields), fields
}

func SetFormRequestEvent(ctx context.Context, event, element string, actorID uuid.UUID) {
	fields, _ := ctx.Value(formRequestLogKey{}).(*FormRequestLog)
	if fields == nil {
		return
	}
	fields.mu.Lock()
	defer fields.mu.Unlock()
	fields.event, fields.element, fields.actorID = event, element, actorID
}

// TrackFormHTTP records the slowest outbound call and the number of calls.
// Only the hostname is retained. The client must never pass a full URL here.
func TrackFormHTTP(ctx context.Context, hostname string) func(int, error) {
	fields, _ := ctx.Value(formRequestLogKey{}).(*FormRequestLog)
	if fields == nil {
		return nil
	}
	started := time.Now()
	host := strings.ToLower(hostname)
	return func(status int, err error) {
		outcome := "response"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			outcome = "timeout"
		case errors.Is(err, context.Canceled):
			outcome = "canceled"
		case err != nil:
			outcome = "error"
		}
		elapsed := time.Since(started)
		fields.mu.Lock()
		defer fields.mu.Unlock()
		fields.calls++
		if fields.calls == 1 || elapsed > fields.elapsed {
			fields.host, fields.status, fields.outcome, fields.elapsed = host, status, outcome, elapsed
		}
	}
}

func (fields *FormRequestLog) AppendAttrs(attrs []slog.Attr) []slog.Attr {
	fields.mu.Lock()
	defer fields.mu.Unlock()
	if fields.event != "" {
		attrs = append(attrs, slog.String("form_event", fields.event))
	}
	if fields.element != "" {
		attrs = append(attrs, slog.String("form_element", fields.element))
	}
	if fields.actorID != uuid.Nil {
		attrs = append(attrs, slog.String("form_actor_id", fields.actorID.String()))
	}
	if fields.calls > 0 {
		attrs = append(attrs, slog.String("external_service", fields.host),
			slog.Int64("external_duration_ms", fields.elapsed.Milliseconds()),
			slog.Int("external_status", fields.status),
			slog.String("external_outcome", fields.outcome),
			slog.Int("external_calls", fields.calls))
	}
	return attrs
}
