package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/httpservice"
)

// Сервис с auth: session принимает персональный API-токен (Bearer) с правами
// его пользователя, как /api/v2, — чтобы скрипт или ИИ-агент открывал ту же
// ссылку, что и человек. Предъявленный неверный токен отклоняется 401 без
// отката на cookie и без перенаправления на форму входа.
func TestServiceSessionAuth_AcceptsAPIToken(t *testing.T) {
	s, ctx := newServiceTestServer(t)
	svc := &httpservice.Service{Name: "Secure", RootURL: "tasks", Auth: "session", Templates: []httpservice.URLTemplate{
		{Template: "/{code}", Methods: map[string]string{"GET": "Кто", "POST": "Кто"}},
	}}
	svc.Normalize()
	s.reg.LoadHTTPServices([]*httpservice.Service{svc})
	if err := s.authRepo.EnsureAPITokenSchema(ctx); err != nil {
		t.Fatal(err)
	}

	ivan, err := s.authRepo.Create(ctx, "ivan", "password", "Иван", false)
	if err != nil {
		t.Fatal(err)
	}
	petr, err := s.authRepo.Create(ctx, "petr", "password", "Пётр", false)
	if err != nil {
		t.Fatal(err)
	}
	_, ivanToken, err := s.authRepo.CreateAPIToken(ctx, "agent", ivan.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	revoked, revokedToken, err := s.authRepo.CreateAPIToken(ctx, "old", ivan.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.authRepo.RevokeAPIToken(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	_, expiredToken, err := s.authRepo.CreateAPIToken(ctx, "expired", ivan.ID, &past)
	if err != nil {
		t.Fatal(err)
	}
	petrSession, err := s.authRepo.CreateSession(ctx, petr.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	if err != nil {
		t.Fatal(err)
	}

	const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	send := func(method, authorization, accept, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/hs/tasks/2288", strings.NewReader("ход решения"))
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "onebase_session", Value: cookie})
		}
		w := httptest.NewRecorder()
		s.serviceDispatch(w, r)
		return w
	}

	t.Run("valid token GET runs handler as token owner", func(t *testing.T) {
		w := send(http.MethodGet, "Bearer "+ivanToken, "", "")
		if w.Code != http.StatusOK || w.Body.String() != "ivan" {
			t.Fatalf("status=%d body=%q, want 200 ivan", w.Code, w.Body.String())
		}
	})
	t.Run("valid token POST", func(t *testing.T) {
		w := send(http.MethodPost, "Bearer "+ivanToken, "text/markdown", "")
		if w.Code != http.StatusOK || w.Body.String() != "ivan" {
			t.Fatalf("status=%d body=%q, want 200 ivan", w.Code, w.Body.String())
		}
	})
	t.Run("scheme is case-insensitive", func(t *testing.T) {
		w := send(http.MethodGet, "bearer "+ivanToken, "", "")
		if w.Code != http.StatusOK || w.Body.String() != "ivan" {
			t.Fatalf("status=%d body=%q, want 200 ivan", w.Code, w.Body.String())
		}
	})
	t.Run("token wins over cookie of another user", func(t *testing.T) {
		w := send(http.MethodGet, "Bearer "+ivanToken, "", petrSession)
		if w.Code != http.StatusOK || w.Body.String() != "ivan" {
			t.Fatalf("status=%d body=%q, want 200 ivan", w.Code, w.Body.String())
		}
	})

	rejected := []struct {
		name          string
		authorization string
		accept        string
		cookie        string
	}{
		{"unknown token", "Bearer ob_unknown", "", ""},
		{"revoked token", "Bearer " + revokedToken, "", ""},
		{"expired token", "Bearer " + expiredToken, "", ""},
		{"empty bearer", "Bearer", "", ""},
		{"invalid token from browser is not redirected", "Bearer ob_unknown", browserAccept, ""},
		{"invalid token does not fall back to a valid cookie", "Bearer ob_unknown", "", petrSession},
	}
	for _, c := range rejected {
		t.Run(c.name, func(t *testing.T) {
			w := send(http.MethodGet, c.authorization, c.accept, c.cookie)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status=%d body=%q, want 401", w.Code, w.Body.String())
			}
			if loc := w.Header().Get("Location"); loc != "" {
				t.Errorf("unexpected redirect to %q", loc)
			}
			if !strings.Contains(w.Body.String(), "недействительный API-токен") {
				t.Errorf("body=%q, want API token error", w.Body.String())
			}
		})
	}

	t.Run("token of disabled user", func(t *testing.T) {
		if err := s.authRepo.SetDisabled(ctx, ivan.ID, true); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.authRepo.SetDisabled(ctx, ivan.ID, false) })
		w := send(http.MethodGet, "Bearer "+ivanToken, "", "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d body=%q, want 401", w.Code, w.Body.String())
		}
	})

	t.Run("basic credentials are not a session", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/hs/tasks/2288", nil)
		r.SetBasicAuth("ivan", "password")
		w := httptest.NewRecorder()
		s.serviceDispatch(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d body=%q, want 401", w.Code, w.Body.String())
		}
	})
}
