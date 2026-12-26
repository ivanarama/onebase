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

const maxFormHTTPSpans = 16

type formHTTPSpan struct {
	Service    string `json:"service"`
	DurationMS int64  `json:"duration_ms"`
	Status     int    `json:"status"`
	Outcome    string `json:"outcome"`
}

// FormRequestLog adds metadata from the authenticated handler to the enclosing
// HTTP log. Only the authenticated account UUID and verified form names are retained.
type FormRequestLog struct {
	mu sync.Mutex

	object   string
	form     string
	result   string
	timedOut bool
	spans    []formHTTPSpan
	event    string
	element  string
	actorID  uuid.UUID
	host     string
	status   int
	outcome  string
	elapsed  time.Duration
	calls    int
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

// SetFormRequestTarget takes names resolved from configuration metadata.
func SetFormRequestTarget(ctx context.Context, object, form string) {
	fields, _ := ctx.Value(formRequestLogKey{}).(*FormRequestLog)
	if fields == nil {
		return
	}
	fields.mu.Lock()
	defer fields.mu.Unlock()
	fields.object, fields.form = object, form
}

func SetFormRequestOutcome(ctx context.Context, outcome string) {
	fields, _ := ctx.Value(formRequestLogKey{}).(*FormRequestLog)
	if fields == nil {
		return
	}
	fields.mu.Lock()
	defer fields.mu.Unlock()
	if outcome == "timeout" {
		fields.timedOut = true
	}
	fields.result = outcome
}

// TrackFormHTTP records outbound call durations and the total number of calls.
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
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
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
		if len(fields.spans) < maxFormHTTPSpans {
			fields.spans = append(fields.spans, formHTTPSpan{Service: host, DurationMS: elapsed.Milliseconds(), Status: status, Outcome: outcome})
		}
		if fields.calls == 1 || elapsed > fields.elapsed {
			fields.host, fields.status, fields.outcome, fields.elapsed = host, status, outcome, elapsed
		}
	}
}

func (fields *FormRequestLog) AppendAttrs(attrs []slog.Attr, status int) []slog.Attr {
	fields.mu.Lock()
	defer fields.mu.Unlock()
	outcome := fields.result
	switch {
	case status == 504 || fields.timedOut:
		outcome = "timeout"
	case status >= 400 || status == 0:
		outcome = "error"
	case outcome == "":
		outcome = "success"
	}
	attrs = append(attrs, slog.String("form_outcome", outcome))
	if fields.object != "" {
		attrs = append(attrs, slog.String("form_object", fields.object))
	}
	if fields.form != "" {
		attrs = append(attrs, slog.String("form_name", fields.form))
	}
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
			slog.Int("external_calls", fields.calls), slog.Any("external_spans", fields.spans))
		if omitted := fields.calls - len(fields.spans); omitted > 0 {
			attrs = append(attrs, slog.Int("external_spans_omitted", omitted))
		}
	}
	return attrs
}
