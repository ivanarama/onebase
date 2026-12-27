package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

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

	router := chi.NewRouter()
	s.MountServices(router)

	const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	const target = "/hs/tasks/2678?from=commit"
	wantLocation := "/login?return=" + url.QueryEscape(target)

	send := func(method, accept, cookie string, fetchMetadata ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		if len(fetchMetadata) == 2 {
			if fetchMetadata[0] != "" {
				r.Header.Set("Sec-Fetch-Mode", fetchMetadata[0])
			}
			if fetchMetadata[1] != "" {
				r.Header.Set("Sec-Fetch-Dest", fetchMetadata[1])
			}
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "onebase_session", Value: cookie})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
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
		fetchMode    string
		fetchDest    string
	}{
		{"browser without session", http.MethodGet, browserAccept, "", http.StatusFound, wantLocation, "", "", ""},
		{"browser navigation with fetch metadata", http.MethodGet, browserAccept, "", http.StatusFound, wantLocation, "", "navigate", "document"},
		{"navigation inside iframe", http.MethodGet, browserAccept, "", http.StatusFound, wantLocation, "", "navigate", "iframe"},
		{"fetch with Accept text/html", http.MethodGet, browserAccept, "", http.StatusUnauthorized, "", "требуется аутентификация", "cors", "empty"},
		{"fetch with Accept text/html and stale session", http.MethodGet, browserAccept, "stale-token", http.StatusUnauthorized, "", "недействительная сессия", "cors", "empty"},
		{"same-origin fetch", http.MethodGet, "text/html", "", http.StatusUnauthorized, "", "требуется аутентификация", "same-origin", ""},
		{"navigate mode but image destination", http.MethodGet, browserAccept, "", http.StatusUnauthorized, "", "требуется аутентификация", "navigate", "image"},
		{"browser HEAD without session", http.MethodHead, browserAccept, "", http.StatusFound, wantLocation, "", "", ""},
		{"browser with stale session", http.MethodGet, browserAccept, "stale-token", http.StatusFound, wantLocation, "", "", ""},
		{"no HTML", http.MethodGet, "application/json,text/html;q=0", "", http.StatusUnauthorized, "", "требуется аутентификация", "", ""},
		{"quoted comma", http.MethodGet, `application/json;profile="a,text/html,b"`, "", http.StatusUnauthorized, "", "требуется аутентификация", "", ""},
		{"escaped quote", http.MethodHead, `application/json;profile="a\",text/html,b"`, "", http.StatusUnauthorized, "", "", "", ""},
		{"HTML after quoted parameter", http.MethodGet, `application/json;profile="a,b\\", text/html`, "", http.StatusFound, wantLocation, "", "", ""},
		{"mode only", http.MethodGet, "text/html", "", http.StatusUnauthorized, "", "требуется аутентификация", "navigate", ""},
		{"destination only", http.MethodGet, "text/html", "", http.StatusUnauthorized, "", "требуется аутентификация", "", "document"},
		{"frame HEAD", http.MethodHead, "text/html", "", http.StatusFound, wantLocation, "", "navigate", "frame"},
		{"valid session with mode only", http.MethodGet, "text/html", token, http.StatusOK, "", "ivan", "navigate", ""},
		{"similar subtype", http.MethodGet, "text/html-extra", "", http.StatusUnauthorized, "", "требуется аутентификация", "", ""},
		{"mixed case", http.MethodGet, "Text/HTML;q=0.8", "", http.StatusFound, wantLocation, "", "", ""},
		{"fetch without session", http.MethodGet, "*/*", "", http.StatusUnauthorized, "", "требуется аутентификация", "", ""},
		{"api client without Accept", http.MethodGet, "", "", http.StatusUnauthorized, "", "требуется аутентификация", "", ""},
		{"api client with stale session", http.MethodGet, "application/json", "stale-token", http.StatusUnauthorized, "", "недействительная сессия", "", ""},
		{"browser POST without session", http.MethodPost, browserAccept, "", http.StatusUnauthorized, "", "требуется аутентификация", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := send(c.method, c.accept, c.cookie, c.fetchMode, c.fetchDest)
			if w.Code != c.wantCode {
				t.Fatalf("status=%d, want %d; body=%s", w.Code, c.wantCode, w.Body.String())
			}
			if c.wantCode == http.StatusUnauthorized && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Errorf("expected JSON, got %v", w.Header())
			}
			if got := w.Header().Get("Location"); got != c.wantLocation {
				t.Errorf("Location=%q, want %q", got, c.wantLocation)
			}
			if c.wantBody != "" && !strings.Contains(w.Body.String(), c.wantBody) {
				t.Errorf("body=%q, want it to contain %q", w.Body.String(), c.wantBody)
			}
		})
	}

	for name, value := range map[string]string{"Authorization": "Bearer test", "X-Requested-With": "XMLHttpRequest", "Sec-Fetch-Mode": "", "Sec-Fetch-Dest": ""} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, target, nil)
			r.Header.Set("Accept", browserAccept)
			r.Header.Set(name, value)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized || w.Header().Get("Location") != "" ||
				!strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("status=%d headers=%v", w.Code, w.Header())
			}
		})
	}

	t.Run("login returns to the original service", func(t *testing.T) {
		first := send(http.MethodGet, browserAccept, "expired")
		if first.Code != http.StatusFound || first.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected login redirect: %d %v", first.Code, first.Header())
		}
		form := url.Values{"login": {"ivan"}, "password": {"password"}}
		req := httptest.NewRequest(http.MethodPost, first.Header().Get("Location"), strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		login := httptest.NewRecorder()
		handlers := auth.Handlers{Repo: s.authRepo}
		handlers.LoginSubmit(login, req)
		if login.Code != http.StatusFound || login.Header().Get("Location") != target {
			t.Fatalf("after login: status=%d location=%q", login.Code, login.Header().Get("Location"))
		}
		back := httptest.NewRequest(http.MethodGet, target, nil)
		back.Header.Set("Accept", browserAccept)
		resp := login.Result()
		defer func() { _ = resp.Body.Close() }()
		for _, cookie := range resp.Cookies() {
			back.AddCookie(cookie)
		}
		final := httptest.NewRecorder()
		router.ServeHTTP(final, back)
		if final.Code != http.StatusOK || final.Body.String() != "ivan" {
			t.Fatalf("service after login: status=%d body=%q", final.Code, final.Body.String())
		}
	})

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
