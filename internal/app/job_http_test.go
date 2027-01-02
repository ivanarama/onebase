package app

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dsl/ast"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dsl/lexer"
	"github.com/ivantit66/onebase/internal/dsl/parser"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/processor"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/scheduler"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/ui"
)

func TestBuildScheduledHTTPFileLimit(t *testing.T) {
	body := bytes.Repeat([]byte{0, 0xff}, 1<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().(*net.TCPAddr)
	src := fmt.Sprintf(`Процедура Выполнить()
  Соединение = Новый HTTPСоединение("%s", %d);
  Запрос = Новый HTTPЗапрос("/");
  Ответ = Соединение.Получить(Запрос, "result.bin");
КонецПроцедуры`, addr.IP, addr.Port)

	for _, limit := range []int{1, 3} {
		t.Run(fmt.Sprintf("%dMiB", limit), func(t *testing.T) {
			t.Chdir(t.TempDir())
			ctx := t.Context()
			db, err := storage.ConnectSQLite(ctx, "jobs.db")
			require.NoError(t, err)
			defer db.Close()
			require.NoError(t, db.EnsureServiceSchema(ctx))
			require.NoError(t, db.SaveNetworkEnabled(ctx, true))
			prog, err := parser.New(lexer.New(src, "Download.proc.os")).ParseProgram()
			require.NoError(t, err)
			reg := runtime.NewRegistry()
			reg.Load(runtime.LoadOptions{Programs: map[string]*ast.Program{"Download": prog}})
			reg.LoadProcessors([]*processor.Processor{{Name: "Download"}})
			interp := interpreter.New()
			sched := scheduler.New(db, reg, interp)
			require.NoError(t, sched.LoadJobs([]*metadata.ScheduledJob{{Name: "Job", Processor: "Download", Timeout: 10}}))
			application, err := Build(ctx, Config{
				Registry: reg, Store: db, Interpreter: interp, AuthRepo: auth.NewRepo(db),
				Scheduler: sched, UI: ui.Config{MaxFileSizeMB: limit},
			})
			require.NoError(t, err)
			defer func() {
				shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := sched.Shutdown(shutdown); err != nil {
					t.Error(err)
				}
				if err := application.Close(shutdown); err != nil {
					t.Error(err)
				}
			}()

			old := []byte("previous")
			require.NoError(t, os.WriteFile("result.bin", old, 0600))
			id, err := sched.RunNow(ctx, "Job")
			require.NoError(t, err)
			var run *storage.ScheduledRun
			require.Eventually(t, func() bool {
				var readErr error
				run, readErr = sched.RunByID(ctx, id)
				return readErr == nil && run != nil && run.FinishedAt != nil
			}, 15*time.Second, 10*time.Millisecond)
			got, err := os.ReadFile("result.bin")
			require.NoError(t, err)
			if limit == 1 {
				require.Equal(t, "error", run.Status, "%s", run.Error)
				require.Contains(t, run.Error, "ответ превышает лимит 1048576 байт")
				require.True(t, bytes.Equal(old, got), "задание изменило прежний файл")
			} else {
				require.Equal(t, "success", run.Status, "%s", run.Error)
				require.True(t, bytes.Equal(body, got), "файл отличается от тела ответа")
			}
		})
	}
}
