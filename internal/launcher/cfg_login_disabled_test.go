package launcher

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/auth"
)

// Администратора отключают, пока он вводит код второго фактора на входе в
// Конфигуратор. Выдача сессии отказывает, и это обычный отказ — возврат к
// вводу пароля, — а не «Внутренняя ошибка» 500. Подсказка логинов на форме
// входа отключённых не предлагает. Запросы идут через боевой роутер лаунчера.
func TestConfiguratorLoginRefusesDisabledAccount(t *testing.T) {
	ctx := t.Context()
	b := &Base{ID: "cfg-disabled-login", Name: "s", ConfigSource: "file", Path: t.TempDir(),
		DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "s.db")}
	store := &Store{path: filepath.Join(t.TempDir(), "ibases.yaml")}
	if err := store.Add(b); err != nil {
		t.Fatalf("store.Add: %v", err)
	}
	t.Cleanup(CloseAuthPools)
	db, err := getAuthDB(ctx, b)
	if err != nil {
		t.Fatalf("getAuthDB: %v", err)
	}
	repo := auth.NewRepo(db)
	if err := repo.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if _, err := repo.Create(ctx, "admin", "Str0ng-Passw0rd!", "", true); err != nil {
		t.Fatalf("Create admin: %v", err)
	}
	admin2, err := repo.Create(ctx, "admin2", "Str0ng-Passw0rd!", "", true)
	if err != nil {
		t.Fatalf("Create admin2: %v", err)
	}
	if err := repo.SetShowInList(ctx, admin2.ID, true); err != nil {
		t.Fatalf("SetShowInList: %v", err)
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.EnableTOTP(ctx, admin2.ID, secret, 0); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}

	savedBundle := launcherBundle
	t.Cleanup(func() { launcherBundle = savedBundle })
	srv, err := NewServer(store, NewRunner())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(func() {
		client.CloseIdleConnections()
		srv.Close()
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	loginPath := "/bases/" + b.ID + "/configurator/login"
	// reply — то, что браузер увидел в ответе; тело читается и закрывается в send.
	type reply struct {
		status   int
		location string
		cookies  map[string]string
		body     string
	}
	send := func(method, path string, form url.Values, cookies ...*http.Cookie) reply {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL()+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			req.Header.Set("Origin", srv.URL())
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		got := reply{status: resp.StatusCode, location: resp.Header.Get("Location"),
			cookies: map[string]string{}, body: string(body)}
		for _, c := range resp.Cookies() {
			got.cookies[c.Name] = c.Value
		}
		return got
	}

	if page := send(http.MethodGet, loginPath, nil); !strings.Contains(page.body, `value="admin2"`) {
		t.Fatalf("форма входа не предлагает действующего администратора:\n%s", page.body)
	}
	passwordStep := send(http.MethodPost, loginPath, url.Values{"login": {"admin2"}, "password": {"Str0ng-Passw0rd!"}})
	challenge := passwordStep.cookies[cfgChallengeCookie]
	if passwordStep.status != http.StatusOK || challenge == "" {
		t.Fatalf("пароль не довёл до шага второго фактора: HTTP %d\n%s", passwordStep.status, passwordStep.body)
	}

	// Другой администратор отключает admin2, пока тот достаёт телефон.
	if err := repo.SetDisabled(ctx, admin2.ID, true); err != nil {
		t.Fatalf("SetDisabled: %v", err)
	}
	if page := send(http.MethodGet, loginPath, nil); strings.Contains(page.body, `value="admin2"`) {
		t.Error("форма входа предлагает отключённую учётную запись")
	}
	code, err := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got := send(http.MethodPost, "/bases/"+b.ID+"/configurator/2fa", url.Values{"code": {code}},
		&http.Cookie{Name: cfgChallengeCookie, Value: challenge})
	if got.status != http.StatusFound || got.location != loginPath {
		t.Errorf("ожидался возврат к вводу пароля, получено HTTP %d, Location %q: %s", got.status, got.location, got.body)
	}
	if got.cookies[configuratorSessionCookieName] != "" {
		t.Error("отключённая учётная запись получила сессию конфигуратора")
	}
}
