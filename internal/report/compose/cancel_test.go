package compose

import (
	"context"
	"testing"

	"github.com/ivantit66/onebase/internal/report"
	"github.com/shopspring/decimal"
)

type cancelMeasure struct {
	Evaluator
	cancel context.CancelFunc
	calls  int
}

func (e *cancelMeasure) EvalNum(string, Row) (decimal.Decimal, bool, error) {
	e.calls++
	e.cancel()
	return decimal.Zero, true, nil
}

func TestCancelDuringComposition(t *testing.T) {
	rows := []Row{{"group": "A", "col": "X"}, {"group": "B", "col": "Y"}}
	spec := report.Composition{Groupings: []string{"group"}, Measures: []report.Measure{{Field: "value", Expr: "1"}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ev := &cancelMeasure{cancel: cancel}
	if result, err := ComposeContext(ctx, rows, spec, ev, 0); err != context.Canceled || result != nil || ev.calls != 1 {
		t.Fatalf("grouped: result=%v err=%v calls=%d", result, err, ev.calls)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	ev = &cancelMeasure{cancel: cancel}
	spec.Columns = []string{"col"}
	if result, err := ComposeCrossContext(ctx, rows, spec, ev, 0); err != context.Canceled || result != nil || ev.calls != 1 {
		t.Fatalf("cross: result=%v err=%v calls=%d", result, err, ev.calls)
	}
}
