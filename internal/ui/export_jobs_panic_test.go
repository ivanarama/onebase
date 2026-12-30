package ui

// Паника в фоновой горутине экспорта не должна ронять процесс: она вне
// HTTP-цепочки, chi Recoverer её не прикрывает. runReportExportJob обязан
// перехватить панику и перевести джобу в статус «Ошибка».

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	reportpkg "github.com/ivantit66/onebase/internal/report"
)

// Имитируем панику при подключении задачи к завершению работы сервера.
// Разыменование nil на Windows может завершить процесс ещё до вызова recover.
type panickingExportContext struct{ context.Context }

const exportTestPanic = "сбой в контексте фоновой выгрузки"

func (panickingExportContext) Done() <-chan struct{} {
	panic(exportTestPanic)
}

func TestRunReportExportJobRecoversPanic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{backgroundCtx: panickingExportContext{ctx}, backgroundCancel: cancel}
	t.Cleanup(s.Close)
	jobs := s.exportJobStore()
	job := jobs.create("tester", "report", "Сломанный", "excel")

	r := httptest.NewRequest("POST", "/ui/report/x/export-job/excel", nil)
	s.runReportExportJob(r, job.ID, &reportpkg.Report{Name: "Сломанный"}, "excel")

	got, ok := jobs.get(job.ID)
	if !ok {
		t.Fatal("джоба пропала из стора")
	}
	if got.Status != exportJobError {
		t.Fatalf("статус = %q, ожидался error", got.Status)
	}
	if !strings.Contains(got.Error, exportTestPanic) {
		t.Fatalf("ожидалась ошибка из перехваченной паники, получено %q", got.Error)
	}
}

// Sweeper стора экспортов убирает просроченные джобы без обращений к API стора.
func TestExportJobStoreSweeper(t *testing.T) {
	jobs := newExportJobStore(50 * time.Millisecond)
	t.Cleanup(jobs.Close)
	job := jobs.create("tester", "report", "R", "pdf")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		jobs.mu.Lock()
		_, exists := jobs.jobs[job.ID]
		jobs.mu.Unlock()
		if !exists {
			return // sweeper убрал сам, get() не вызывался
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("sweeper не убрал просроченную джобу за 5 секунд")
}

func TestExportJobStoreCloseStopsSweeperAndClearsPayloads(t *testing.T) {
	jobs := newExportJobStore(time.Minute)
	job := jobs.create("tester", "report", "R", "pdf")
	jobs.markDone(job.ID, reportExportFile{Data: []byte("large payload")})

	jobs.Close()
	jobs.Close()

	select {
	case <-jobs.done:
	default:
		t.Fatal("sweeper did not stop")
	}
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if len(jobs.jobs) != 0 {
		t.Fatalf("jobs retained after close: %d", len(jobs.jobs))
	}
}
