package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	oblog "github.com/ivantit66/onebase/internal/logging"
	"github.com/ivantit66/onebase/internal/metadata"
)

func logFormTarget(r *http.Request, object string, form *metadata.FormModule, closing bool) {
	name := ""
	if form != nil {
		name = form.Name
		if name == "" {
			name = form.Kind
		}
	}
	oblog.SetFormRequestTarget(r.Context(), object, name)
	event := ""
	if closing {
		event = string(metadata.FormEventBeforeClose)
	}
	logFormEvent(r, event, browserFormEventTarget{})
}

func logFormEvent(r *http.Request, event string, target browserFormEventTarget) {
	element := ""
	if target.element != nil {
		element = target.element.Name
	} else if target.command != nil {
		element = target.command.Name
	}

	var actorID uuid.UUID
	if user := auth.UserFromContext(r.Context()); user != nil {
		actorID, _ = uuid.Parse(user.ID)
	}
	oblog.SetFormRequestEvent(r.Context(), event, element, actorID)
}

type formEventEncoder struct {
	*json.Encoder
	ctx context.Context
}

func (enc formEventEncoder) Encode(value any) error {
	err := enc.Encoder.Encode(value)
	if err != nil {
		oblog.SetFormRequestOutcome(enc.ctx, "error")
	} else if response, ok := value.(formEventResponse); ok {
		recordFormResponseOutcome(enc.ctx, response)
	}
	return err
}

func recordFormResponseOutcome(ctx context.Context, response formEventResponse) {
	outcome := "success"
	switch {
	case response.Error != "" || !response.OK:
		outcome = "error"
	case response.Cancel || response.Close != nil && !response.Close.Allowed:
		outcome = "rejected"
	case response.Question != nil:
		outcome = "awaiting_answer"
	case response.Deferred:
		outcome = "deferred"
	}
	oblog.SetFormRequestOutcome(ctx, outcome)
}

func recordFormDeadline(ctx, operation context.Context) {
	if errors.Is(operation.Err(), context.DeadlineExceeded) {
		oblog.SetFormRequestOutcome(ctx, "timeout")
	}
}
