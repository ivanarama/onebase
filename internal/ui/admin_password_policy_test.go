package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/httpservice"
	"github.com/ivantit66/onebase/internal/i18n"
)

func passwordPolicyServer(t *testing.T) (*Server, *auth.User, context.Context) {
	t.Helper()
	s := newSecuredServiceServer(t, &httpservice.Service{
		Name: "T", RootURL: "t", Auth: "none",
		Templates: []httpservice.URLTemplate{{Template: "/", Methods: map[string]string{"GET": "Корень"}}},
	})
	ctx := context.Background()
	if err := s.authRepo.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := s.authRepo.Create(ctx, "admin", "Str0ng-Passw0rd!", "Администратор", true)
	if err != nil {
		t.Fatal(err)
	}
	return s, admin, ctx
}

func postPasswordPolicy(t *testing.T, s *Server, admin *auth.User, form string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/ui/admin/auth/password-policy", strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = r.WithContext(auth.ContextWithUser(context.Background(), admin))
	w := httptest.NewRecorder()
	s.adminAuthPasswordPolicySave(w, r)
	return w
}

// Политика паролей правится и в Предприятии, и её сохранение обязано применяться
// сразу — как и в конфигураторе.
func TestAdminPasswordPolicySaveApplies(t *testing.T) {
	s, admin, ctx := passwordPolicyServer(t)

	if w := postPasswordPolicy(t, s, admin, "password_min_length=4&allow_empty_passwords=1"); w.Code != http.StatusFound {
		t.Fatalf("сохранение политики: код=%d тело=%q", w.Code, w.Body.String())
	}
	policy := s.authRepo.EffectivePasswordPolicy(ctx)
	if policy.MinLength != 4 || !policy.AllowEmpty {
		t.Fatalf("политика не применилась: %+v", policy)
	}
	if err := s.authRepo.UpdatePassword(ctx, admin.ID, ""); err != nil {
		t.Errorf("пустой пароль отвергнут после разрешения: %v", err)
	}
}

// Обе формы правят одну запись политики. Сохранение любой из них не должно
// ронять поля другой: иначе включение 2FA молча возвращало бы минимум пароля к
// умолчанию, а смена минимума — снимала требование второго фактора.
func TestAdminPolicyFormsDoNotOverwriteEachOther(t *testing.T) {
	s, admin, ctx := passwordPolicyServer(t)

	if w := postPasswordPolicy(t, s, admin, "password_min_length=4&allow_empty_passwords=1"); w.Code != http.StatusFound {
		t.Fatalf("сохранение политики паролей: код=%d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "/ui/admin/auth/policy",
		strings.NewReader("require_2fa_admins=1&allow_self_enroll_2fa=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = r.WithContext(auth.ContextWithUser(context.Background(), admin))
	w := httptest.NewRecorder()
	s.adminAuthPolicySave(w, r)
	if w.Code != http.StatusFound {
		t.Fatalf("сохранение политик входа: код=%d тело=%q", w.Code, w.Body.String())
	}

	policy := s.authRepo.AuthPolicy(ctx)
	if !policy.Require2FAAdmins {
		t.Error("требование второго фактора не сохранено")
	}
	if policy.PasswordMinLength != 4 || !policy.AllowEmptyPasswords {
		t.Errorf("политика паролей затёрта формой политик входа: %+v", policy)
	}

	// И симметрично: правка паролей не трогает второй фактор.
	if w := postPasswordPolicy(t, s, admin, "password_min_length=6"); w.Code != http.StatusFound {
		t.Fatalf("повторное сохранение политики паролей: код=%d", w.Code)
	}
	policy = s.authRepo.AuthPolicy(ctx)
	if !policy.Require2FAAdmins || !policy.SelfEnroll2FA {
		t.Errorf("политика второго фактора затёрта формой паролей: %+v", policy)
	}
	if policy.AllowEmptyPasswords {
		t.Error("снятая галка не сняла разрешение пустых паролей")
	}
}

// Длина вне диапазона не сохраняется и возвращает форму с ошибкой, а не 500.
func TestAdminPasswordPolicyRejectsOutOfRange(t *testing.T) {
	s, admin, ctx := passwordPolicyServer(t)

	for _, form := range []string{"password_min_length=0", "password_min_length=500", "password_min_length=8.5", "password_min_length=1e2"} {
		w := postPasswordPolicy(t, s, admin, form)
		if w.Code != http.StatusOK {
			t.Errorf("%q: ожидалась форма с ошибкой, получен код %d", form, w.Code)
		}
		if !strings.Contains(w.Body.String(), "Минимальная длина пароля должна быть целым числом") {
			t.Errorf("%q: в ответе нет объяснения отказа", form)
		}
	}
	if got := s.authRepo.AuthPolicy(ctx).PasswordMinLength; got != 0 {
		t.Errorf("невалидное значение сохранено: %d", got)
	}
}

func TestAdminPasswordPolicyResetRestoresEnvironmentDefault(t *testing.T) {
	t.Setenv("ONEBASE_MIN_PASSWORD_LENGTH", "12")
	s, admin, ctx := passwordPolicyServer(t)

	if w := postPasswordPolicy(t, s, admin, "password_min_length=10"); w.Code != http.StatusFound {
		t.Fatalf("сохранение override: код=%d тело=%q", w.Code, w.Body.String())
	}
	if w := postPasswordPolicy(t, s, admin, "password_min_length="); w.Code != http.StatusFound {
		t.Fatalf("сброс override: код=%d тело=%q", w.Code, w.Body.String())
	}
	if got := s.authRepo.AuthPolicy(ctx).PasswordMinLength; got != 0 {
		t.Fatalf("сброс оставил override %d", got)
	}

	// Имитируем новый процесс: env читается при создании Repo. Если форма
	// материализовала бы прежние 12 в БД, новое значение 14 сюда не дошло бы.
	t.Setenv("ONEBASE_MIN_PASSWORD_LENGTH", "14")
	fresh := auth.NewRepo(s.store).EffectivePasswordPolicy(ctx)
	if fresh.MinLength != 14 || fresh.MinLengthSource != auth.PasswordMinLengthSourceEnvironment {
		t.Fatalf("после смены env действует %+v", fresh)
	}
}

func TestAdminPasswordPolicyRendersInheritedValueAndEnglishText(t *testing.T) {
	t.Setenv("ONEBASE_MIN_PASSWORD_LENGTH", "12")
	s, admin, _ := passwordPolicyServer(t)
	bundle, err := i18n.Load(i18n.EmbeddedLocales, "")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Bundle = bundle

	r := httptest.NewRequest(http.MethodGet, "/ui/admin/auth", nil)
	r.Header.Set("Accept-Language", "en")
	r = r.WithContext(auth.ContextWithUser(context.Background(), admin))
	w := httptest.NewRecorder()
	s.adminAuth(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("рендер: код=%d тело=%q", w.Code, w.Body.String())
	}
	html := w.Body.String()
	if !strings.Contains(html, `name="password_min_length" min="1" max="72" value="" placeholder="12"`) {
		t.Error("форма не разделяет сохранённое и действующее значения")
	}
	for _, want := range []string{"Password policy", "Minimum password length", "Effective value:", "ONEBASE_MIN_PASSWORD_LENGTH", "Save password policy"} {
		if !strings.Contains(html, want) {
			t.Errorf("в английской форме нет %q", want)
		}
	}
}

func TestUserManagementEnglish(t *testing.T) {
	t.Setenv("ONEBASE_MIN_PASSWORD_LENGTH", "12")
	s, admin, ctx := passwordPolicyServer(t)
	bundle, err := i18n.Load(i18n.EmbeddedLocales, "")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Bundle = bundle
	u, err := s.authRepo.Create(ctx, "operator", "Str0ng-Passw0rd!", "", false)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Post("/ui/admin/users/{id}", s.adminUserCard)
	router.Post("/ui/admin/users/{id}/delete", s.adminUserDelete)
	router.Post("/ui/profile/passwd", s.selfPasswd)
	const short = "The password is too short: minimum 12 characters"
	const last = "The last administrator cannot be disabled"
	for _, tc := range []struct {
		user             *auth.User
		path, form, want string
		status           int
	}{
		{admin, "/ui/admin/users/" + admin.ID + "/delete", "", last, 409},
		{admin, "/ui/admin/users/" + admin.ID, "action=account_status&disabled=1", last, 200},
		{admin, "/ui/admin/users/" + u.ID, "action=passwd&new_password=abc&confirm_password=abc", short, 200},
		{u, "/ui/profile/passwd", "old_password=Str0ng-Passw0rd!&new_password=abc&confirm_password=abc", short, 200},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.form))
		r.Header.Set("Accept-Language", "en")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r.WithContext(auth.ContextWithUser(ctx, tc.user)))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: status=%d, want %d and %q", tc.path, w.Code, tc.status, tc.want)
		}
	}
}
