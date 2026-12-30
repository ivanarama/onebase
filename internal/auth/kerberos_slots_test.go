package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// slotWarnings перехватывает журнал по умолчанию на время теста и считает
// предупреждения об отказе по занятости проверок билетов.
type slotWarnings struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *slotWarnings) Enabled(context.Context, slog.Level) bool { return true }
func (h *slotWarnings) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *slotWarnings) WithGroup(string) slog.Handler            { return h }
func (h *slotWarnings) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func captureSlotWarnings(t *testing.T) *slotWarnings {
	t.Helper()
	h := &slotWarnings{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

// busy возвращает атрибуты всех предупреждений об отказе по занятости.
func (h *slotWarnings) busy() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]any
	for _, r := range h.records {
		if r.Level != slog.LevelWarn || !strings.Contains(r.Message, "все проверки билетов заняты") {
			continue
		}
		attrs := map[string]any{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.Any()
			return true
		})
		out = append(out, attrs)
	}
	return out
}

// waitQueued ждёт, пока в очереди окажется n запросов.
func waitQueued(t *testing.T, s *acceptSlots, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(s.queue) != n {
		if time.Now().After(deadline) {
			t.Fatalf("в очереди %d запросов, ожидалось %d", len(s.queue), n)
		}
		time.Sleep(time.Millisecond)
	}
}

type acquired struct {
	release func()
	err     error
}

func acquireAsync(ctx context.Context, s *acceptSlots) <-chan acquired {
	done := make(chan acquired, 1)
	go func() {
		release, err := s.acquire(ctx)
		done <- acquired{release, err}
	}()
	return done
}

// Вход, пришедший при занятых проверках, дожидается освободившейся проверки,
// а не получает отказ сразу.
func TestKerberosSlotsLoginWaitsForReleasedCheck(t *testing.T) {
	logs := captureSlotWarnings(t)
	s := newAcceptSlots(1, 1, time.Minute)
	busy, err := s.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := acquireAsync(t.Context(), s)
	waitQueued(t, s, 1)
	busy()
	got := <-done
	if got.err != nil {
		t.Fatalf("вход не дождался освободившейся проверки: %v", got.err)
	}
	if len(s.run) != 1 || len(s.queue) != 0 {
		t.Fatalf("после ожидания: проверок %d, в очереди %d", len(s.run), len(s.queue))
	}
	got.release()
	if len(s.run) != 0 {
		t.Fatal("освобождение не вернуло проверку")
	}
	if warnings := logs.busy(); len(warnings) != 0 {
		t.Fatalf("дождавшийся вход записан как отказ: %v", warnings)
	}
}

// Ожидание ограничено: проверка, не освободившаяся вовремя, — отказ с
// предупреждением в журнале. Повторный отказ в ту же минуту журнал не
// засоряет, а попадает в счётчик следующей записи.
func TestKerberosSlotsRejectAfterWaitWithWarning(t *testing.T) {
	logs := captureSlotWarnings(t)
	s := newAcceptSlots(1, 1, 20*time.Millisecond)
	busy, err := s.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer busy()
	started := time.Now()
	if _, err := s.acquire(t.Context()); !errors.Is(err, errKerberosBusy) {
		t.Fatalf("занятая проверка: %v, want errKerberosBusy", err)
	}
	if waited := time.Since(started); waited < 20*time.Millisecond {
		t.Fatalf("отказ без ожидания: %v", waited)
	}
	if _, err := s.acquire(t.Context()); !errors.Is(err, errKerberosBusy) {
		t.Fatalf("повторный отказ: %v", err)
	}
	warnings := logs.busy()
	if len(warnings) != 1 {
		t.Fatalf("предупреждений %d, want 1: %v", len(warnings), warnings)
	}
	if warnings[0]["workers"] != int64(1) || warnings[0]["rejected_since_last_warning"] != int64(1) {
		t.Fatalf("предупреждение без размера пула или счётчика: %v", warnings[0])
	}
	if len(s.queue) != 0 {
		t.Fatal("отказ оставил запрос в очереди")
	}

	// Через минуту следующая запись называет и отказы, не попавшие в журнал.
	s.mu.Lock()
	s.warnedAt = s.warnedAt.Add(-kerberosBusyWarnEvery)
	s.mu.Unlock()
	if _, err := s.acquire(t.Context()); !errors.Is(err, errKerberosBusy) {
		t.Fatalf("отказ после паузы: %v", err)
	}
	warnings = logs.busy()
	if len(warnings) != 2 || warnings[1]["rejected_since_last_warning"] != int64(2) {
		t.Fatalf("вторая запись не учла пропущенный отказ: %v", warnings)
	}
}

// Очередь ограничена: при заполненной очереди отказ приходит сразу, без
// ожидания.
func TestKerberosSlotsRejectAtOnceWhenQueueFull(t *testing.T) {
	logs := captureSlotWarnings(t)
	s := newAcceptSlots(1, 1, time.Minute)
	busy, err := s.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer busy()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := acquireAsync(ctx, s)
	waitQueued(t, s, 1)
	started := time.Now()
	if _, err := s.acquire(t.Context()); !errors.Is(err, errKerberosBusy) {
		t.Fatalf("переполненная очередь: %v, want errKerberosBusy", err)
	}
	if waited := time.Since(started); waited >= 30*time.Second {
		t.Fatalf("переполненная очередь ждала %v", waited)
	}
	if warnings := logs.busy(); len(warnings) != 1 {
		t.Fatalf("предупреждений %d, want 1", len(warnings))
	}
	cancel()
	if got := <-waiting; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("ожидание после отмены запроса: %v", got.err)
	}
}

// Запрос, от которого ушёл клиент, перестаёт ждать сразу, место в очереди
// освобождает и предупреждением о перегрузке не считается.
func TestKerberosSlotsStopWaitingWhenRequestEnds(t *testing.T) {
	logs := captureSlotWarnings(t)
	s := newAcceptSlots(1, 1, time.Minute)
	busy, err := s.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer busy()
	ctx, cancel := context.WithCancel(t.Context())
	waiting := acquireAsync(ctx, s)
	waitQueued(t, s, 1)
	cancel()
	if got := <-waiting; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("ожидание после ухода клиента: %v", got.err)
	}
	if len(s.queue) != 0 {
		t.Fatal("ушедший запрос остался в очереди")
	}
	if warnings := logs.busy(); len(warnings) != 0 {
		t.Fatalf("уход клиента записан как перегрузка: %v", warnings)
	}
}
