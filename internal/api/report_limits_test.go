package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/ui"
)

// Pause immediately after admission, before either SQL path starts.
type reportProbe struct {
	Frontend
	admitted func(context.Context)
}

func (p *reportProbe) BeginReport(r *http.Request, name string) (context.Context, int, func(string, int), bool) {
	ctx, n, finish, ok := p.Frontend.BeginReport(r, name)
	if ok && p.admitted != nil {
		p.admitted(ctx)
	}
	return ctx, n, finish, ok
}

func TestMountedReportBudget(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		cat := &metadata.Entity{Name: "Items", Kind: metadata.KindCatalog, Fields: []metadata.Field{{Name: "Category", Type: metadata.FieldTypeString}}}
		if err := db.Migrate(ctx, []*metadata.Entity{cat}); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			if err := db.Upsert(ctx, cat.Name, uuid.New(), map[string]any{"Category": "A"}, cat); err != nil {
				t.Fatal(err)
			}
		}
		rep := &report.Report{Name: "Summary", Query: "ВЫБРАТЬ Category ИЗ Справочник.Items", Composition: &report.Composition{Groupings: []string{"Category"}, Detail: true}}
		reg := runtime.NewRegistry()
		reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{cat}, Reports: []*report.Report{rep}})
		repo := auth.NewRepo(db)
		if err := repo.EnsureSchema(ctx); err != nil {
			t.Fatal(err)
		}
		u, err := repo.Create(ctx, "report-admin", "password123", "", true)
		if err != nil {
			t.Fatal(err)
		}
		session, err := repo.CreateSession(ctx, u.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
		if err != nil {
			t.Fatal(err)
		}
		_, token, err := repo.CreateAPIToken(ctx, "reports", u.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, maxRows := range []int{1, 0, 5} {
			limits := ui.RuntimeLimits{ReportMaxRows: maxRows}
			if maxRows != 0 {
				limits.ReportConcurrency = 1
				limits.ReportTimeoutSec = 1
			}
			interp := interpreter.New()
			front := ui.New(reg, db, interp, repo, ui.Config{Limits: limits, Lang: "ru"}, nil)
			t.Cleanup(front.Close)
			probe := &reportProbe{Frontend: front}
			srv := New(reg, db, interp, repo, "127.0.0.1", 0, Config{}, probe, nil)
			request := func(path string, want int) string {
				t.Helper()
				req := httptest.NewRequest("GET", path, nil)
				if strings.HasPrefix(path, "/api/") {
					req.Header.Set("Authorization", "Bearer "+token)
				} else {
					req.AddCookie(&http.Cookie{Name: "onebase_session", Value: session})
				}
				w := httptest.NewRecorder()
				srv.Handler().ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("max=%d path=%s got %d want %d: %.300s", maxRows, path, w.Code, want, w.Body.String())
				}
				return w.Body.String()
			}
			const path = "/api/v2/report/Summary?limit=1"
			for _, suffix := range []string{"", "&composition=1"} {
				if maxRows == 1 {
					body := request(path+suffix, 422)
					if !strings.Contains(body, "report_max_rows exceeded") || strings.Contains(body, `"data"`) {
						t.Fatal(body)
					}
				} else if body := request(path+suffix, 200); !strings.Contains(body, `"total":5`) {
					t.Fatal(body)
				}
			}
			if maxRows != 5 {
				continue
			}
			probe.admitted = func(c context.Context) {
				if _, ok := c.Deadline(); !ok {
					t.Fatal("missing report deadline")
				}
				request(path, 429)
				request("/ui/report/Summary?__run=1", 429)
				<-c.Done()
			}
			request(path, 504)
			probe.admitted = nil
			request(path, 200)
			request("/ui/report/Summary?__run=1", 200)
		}
	})
}
