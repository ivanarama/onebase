package auth

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// faultRecords перехватывает журнал по умолчанию на время теста и отбирает
// записи о поломке помощника проверки билетов.
type faultRecords struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *faultRecords) Enabled(context.Context, slog.Level) bool { return true }
func (h *faultRecords) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *faultRecords) WithGroup(string) slog.Handler            { return h }
func (h *faultRecords) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

type helperFaultRecord struct {
	level   slog.Level
	err     string
	repeats int64
}

func (h *faultRecords) faults() []helperFaultRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []helperFaultRecord
	for _, r := range h.records {
		if !strings.Contains(r.Message, "помощник проверки билетов Kerberos не работает") {
			continue
		}
		rec := helperFaultRecord{level: r.Level}
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "err":
				rec.err = fmt.Sprint(a.Value.Any())
			case "repeats_since_last_record":
				rec.repeats = a.Value.Int64()
			}
			return true
		})
		out = append(out, rec)
	}
	return out
}

// captureHelperFaults даёт тесту чистый счётчик поломок и перехваченный журнал.
func captureHelperFaults(t *testing.T) *faultRecords {
	t.Helper()
	savedFaults := kerberosHelperFaults
	kerberosHelperFaults = newHelperFaultLog()
	h := &faultRecords{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		kerberosHelperFaults = savedFaults
	})
	return h
}

// helperExit — завершение помощника с кодом, как *exec.ExitError.
type helperExit int

func (e helperExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e helperExit) ExitCode() int { return int(e) }

// Поломка помощника видна администратору в обычном журнале с причиной, одна и
// та же — не чаще раза в минуту. Отклонённый билет клиента и ушедший клиент в
// обычный журнал не попадают.
func TestKerberosHelperFaultReachesDefaultLog(t *testing.T) {
	logs := captureHelperFaults(t)
	ctx := t.Context()
	noPackages := "вход через Kerberos: требуются пакеты python3-gssapi и python3-samba"
	noKeytab := "вход через Kerberos: проверьте права на keytab и наличие в нём принципала службы"

	if err := kerberosHelperFailure(ctx, helperExit(kerberosHelperNoPackages)); err == nil || err.Error() != noPackages {
		t.Fatalf("код 2: %v", err)
	}
	if err := kerberosHelperFailure(ctx, helperExit(kerberosHelperNoPackages)); err == nil || err.Error() != noPackages {
		t.Fatalf("код 2 повторно: %v", err)
	}
	if err := kerberosHelperFailure(ctx, helperExit(kerberosHelperNoKeytab)); err == nil || err.Error() != noKeytab {
		t.Fatalf("код 3: %v", err)
	}
	if err := kerberosHelperFailure(ctx, helperExit(kerberosHelperTicketRejected)); err == nil || !strings.Contains(err.Error(), "проверка билета") {
		t.Fatalf("отклонённый билет: %v", err)
	}
	notStarted := &fs.PathError{Op: "fork/exec", Path: "/usr/bin/python3", Err: fs.ErrNotExist}
	if err := kerberosHelperFailure(ctx, notStarted); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("помощник не запустился: %v", err)
	}
	if err := kerberosHelperFailure(ctx, helperExit(-1)); err == nil || !strings.Contains(err.Error(), "аварийно") {
		t.Fatalf("помощник упал: %v", err)
	}
	expired, cancelExpired := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelExpired()
	if err := kerberosHelperFailure(expired, helperExit(-1)); err == nil || !strings.Contains(err.Error(), "не ответил вовремя") {
		t.Fatalf("помощник завис: %v", err)
	}
	gone, cancelGone := context.WithCancel(ctx)
	cancelGone()
	if err := kerberosHelperFailure(gone, helperExit(-1)); err == nil || !strings.Contains(err.Error(), "прервана") {
		t.Fatalf("клиент ушёл: %v", err)
	}

	got := logs.faults()
	want := []struct {
		level slog.Level
		err   string
	}{
		{slog.LevelError, noPackages},
		{slog.LevelError, noKeytab},
		{slog.LevelError, "сбой запуска помощника проверки билетов: fork/exec /usr/bin/python3"},
		{slog.LevelError, "помощник проверки билетов завершился аварийно: exit status -1"},
		{slog.LevelWarn, "помощник проверки билетов не ответил вовремя"},
	}
	if len(got) != len(want) {
		t.Fatalf("записей о поломке %d, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].level != w.level || !strings.Contains(got[i].err, w.err) || got[i].repeats != 0 {
			t.Errorf("запись %d = %+v, want уровень %v с причиной %q", i, got[i], w.level, w.err)
		}
	}

	// Через минуту та же причина пишется снова и называет пропущенные повторы.
	kerberosHelperFaults.mu.Lock()
	kerberosHelperFaults.last[noPackages] = kerberosHelperFaults.last[noPackages].Add(-kerberosFaultLogEvery)
	kerberosHelperFaults.mu.Unlock()
	if err := kerberosHelperFailure(ctx, helperExit(kerberosHelperNoPackages)); err == nil {
		t.Fatal("код 2 после паузы: нет ошибки")
	}
	got = logs.faults()
	if last := got[len(got)-1]; len(got) != len(want)+1 || last.err != noPackages || last.repeats != 1 {
		t.Fatalf("запись после паузы = %+v (всего %d), want причину %q и 1 повтор", last, len(got), noPackages)
	}
}
