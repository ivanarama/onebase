package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/httpservice"
)

// Ссылка на сервис с auth: session, открытая браузером без сессии, должна вести
// на форму входа с возвратом на исходный адрес, как /ui, а не отдавать JSON 401.
// Остальные клиенты (fetch, интеграции, curl) получают прежний 401 JSON.
func TestServiceSessionAuth_BrowserRedirectsToLogin(t *testing.T) {
	s, ctx := newServiceTestServer(t)
	// Модуль с обработчиком «Кто» зарегистрирован в тестовом сервере под именем
	// Secure; здесь тот же сервис публикуется с auth: session.
	svc := &httpservice.Service{Name: "Secure", RootURL: "tasks", Auth: "session", Templates: []httpservice.URLTemplate{
		{Template: "/{code}", Methods: map[string]string{"GET": "Кто", "HEAD": "Кто", "POST": "Кто"}},
	}}
	svc.Normalize()
	s.reg.LoadHTTPServices([]*httpservice.Service{svc})

	u, err := s.authRepo.Create(ctx, "ivan", "password", "Иван", false)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.authRepo.CreateSession(ctx, u.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	if err != nil {
		t.Fatal(err)
	}

	const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	const target = "/hs/tasks/2678?from=commit"
	wantLocation := "/login?return=" + url.QueryEscape(target)

	send := func(method, accept, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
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

	cases := []struct {
		name         string
		method       string
		accept       string
		cookie       string
		wantCode     int
		wantLocation string
		wantBody     string
	}{
		{"browser without session", http.MethodGet, browserAccept, "", http.StatusFound, wantLocation, ""},
		{"browser HEAD without session", http.MethodHead, browserAccept, "", http.StatusFound, wantLocation, ""},
		{"browser with stale session", http.MethodGet, browserAccept, "stale-token", http.StatusFound, wantLocation, ""},
		{"fetch without session", http.MethodGet, "*/*", "", http.StatusUnauthorized, "", "требуется аутентификация"},
		{"api client without Accept", http.MethodGet, "", "", http.StatusUnauthorized, "", "требуется аутентификация"},
		{"api client with stale session", http.MethodGet, "application/json", "stale-token", http.StatusUnauthorized, "", "недействительная сессия"},
		{"browser POST without session", http.MethodPost, browserAccept, "", http.StatusUnauthorized, "", "требуется аутентификация"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := send(c.method, c.accept, c.cookie)
			if w.Code != c.wantCode {
				t.Fatalf("status=%d, want %d; body=%s", w.Code, c.wantCode, w.Body.String())
			}
			if got := w.Header().Get("Location"); got != c.wantLocation {
				t.Errorf("Location=%q, want %q", got, c.wantLocation)
			}
			if c.wantBody != "" && !strings.Contains(w.Body.String(), c.wantBody) {
				t.Errorf("body=%q, want it to contain %q", w.Body.String(), c.wantBody)
			}
		})
	}

	// Действующая сессия доходит до обработчика, и он видит пользователя.
	w := send(http.MethodGet, browserAccept, token)
	if w.Code != http.StatusOK {
		t.Fatalf("valid session: status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Body.String() != "ivan" {
		t.Errorf("valid session: body=%q, want ivan", w.Body.String())
	}
	if got := w.Header().Get("Location"); got != "" {
		t.Errorf("unexpected redirect for a valid session: %q", got)
	}
}
