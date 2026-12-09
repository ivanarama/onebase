package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/i18n"
)

// Карточка пользователя в Предприятии показывает отказ привязки учётной
// записи Windows и заглушку поля на языке интерфейса. Формат
// ДОМЕН\пользователь проверяется до обращения к ОС, поэтому UPN
// воспроизводится на любой платформе.
func TestAdminCardWindowsBindingFollowsInterfaceLanguage(t *testing.T) {
	// На Ubuntu карточка привязки видна только при настроенном домене.
	t.Setenv("ONEBASE_PUBLIC_URL", "https://erp.example.test")
	t.Setenv("ONEBASE_WINDOWS_SPN", "HTTP/erp.example.test")
	t.Setenv("ONEBASE_KRB5_REALM", "EXAMPLE.TEST")
	t.Setenv("ONEBASE_KRB5_KEYTAB", "/etc/onebase/erp.keytab")
	s, ctx := newSubmitTestServer(t, nil)
	repo := auth.NewRepo(s.store)
	s.authRepo = repo
	if err := repo.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := repo.Create(ctx, "admin", "password1", "", true)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := repo.Create(ctx, "operator", "password2", "", false)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := i18n.Load(i18n.EmbeddedLocales, "")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Bundle = bundle
	router := chi.NewRouter()
	s.Mount(router)

	form := url.Values{"action": {"windows_account"}, "windows_enabled": {"1"}, "windows_account": {"user@example.com"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/admin/users/"+operator.ID, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept-Language", "en")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req.WithContext(auth.ContextWithUser(req.Context(), admin)))
	if res.Code != http.StatusOK {
		t.Fatalf("user card: HTTP %d", res.Code)
	}
	page := res.Body.String()
	if !strings.Contains(page, `Enter the account as DOMAIN\user`) {
		t.Error("the binding rejection is not in the interface language")
	}
	if strings.Contains(page, "ДОМЕН") {
		t.Error("the English card still shows the Russian account format")
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		if !strings.Contains(page, `placeholder="DOMAIN\user"`) {
			t.Error("the account field placeholder is not translated")
		}
	}
}
