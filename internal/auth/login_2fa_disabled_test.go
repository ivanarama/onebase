package auth_test

// Учётную запись отключают, пока её владелец стоит на шаге второго фактора:
// пароль принят минуты назад, а challenge живёт в памяти процесса, и
// отключение его не гасит. Шаг обязан перечитать учётную запись и отказать
// обычным образом — вход начинается заново, без HTTP 500, без сессии и без
// привязки второго фактора к отключённой учётной записи. Форма входа
// отключённых не предлагает.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
)

// totpNow — действующий код приложения-аутентификатора.
func totpNow(t *testing.T, secret string) string {
	t.Helper()
	code, err := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
	if err != nil {
		t.Fatalf("TOTPCode: %v", err)
	}
	return code
}

// userWithTOTP заводит обычного пользователя с включённым вторым фактором.
func userWithTOTP(t *testing.T, ctx context.Context, repo *auth.Repo, login string) (*auth.User, string) {
	t.Helper()
	user, err := repo.Create(ctx, login, "S3cret-pass", "", false)
	if err != nil {
		t.Fatalf("Create %s: %v", login, err)
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	if err := repo.EnableTOTP(ctx, user.ID, secret, 0); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	return user, secret
}

// loginJSONChallenge — вход JSON-клиента (POST /auth/login) до шага второго
// фактора; возвращает токен challenge.
func loginJSONChallenge(t *testing.T, h *auth.Handlers, login string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/auth/login",
		strings.NewReader(`{"login":"`+login+`","password":"S3cret-pass"}`))
	rec := httptest.NewRecorder()
	h.LoginJSON(rec, req)
	var body struct{ Error, Challenge string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error != "2fa_required" || body.Challenge == "" {
		t.Fatalf("ожидался challenge второго фактора: HTTP %d %s", rec.Code, rec.Body.String())
	}
	return body.Challenge
}

// postTwoFactorJSON — шаг второго фактора JSON-клиента (POST /auth/2fa).
func postTwoFactorJSON(t *testing.T, h *auth.Handlers, challenge, code string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"challenge": challenge, "code": code})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.TwoFactorJSON(rec, httptest.NewRequest(http.MethodPost, "/auth/2fa", strings.NewReader(string(body))))
	return rec
}

// requireLoginRestarted — шаг второго фактора отказал обычным образом: вход
// начинается заново с /login, сессии нет.
func requireLoginRestarted(t *testing.T, step string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Errorf("%s: ожидался возврат на /login, получено HTTP %d, Location %q: %s",
			step, rec.Code, rec.Header().Get("Location"), firstLine(rec.Body.String()))
	}
	if cookieNamed(rec, "onebase_session") != nil {
		t.Errorf("%s: отключённая учётная запись получила сессию", step)
	}
}

func TestSecondFactorStepRefusesDisabledAccount(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		repo := auth.NewRepo(db)
		if err := repo.EnsureSchema(ctx); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
		if _, err := repo.Create(ctx, "admin", "S3cret-pass", "Админ", true); err != nil {
			t.Fatalf("Create admin: %v", err)
		}
		admin2, err := repo.Create(ctx, "admin2", "S3cret-pass", "Второй администратор", true)
		if err != nil {
			t.Fatalf("Create admin2: %v", err)
		}
		if err := repo.SaveAuthPolicy(ctx, auth.Policy{Require2FAAdmins: true, SelfEnroll2FA: true}); err != nil {
			t.Fatalf("SaveAuthPolicy: %v", err)
		}
		h := &auth.Handlers{Repo: repo, Challenges: auth.NewChallenges(10 * time.Minute)}

		// Настройка второго фактора: admin2 получил QR, другой администратор
		// отключает его, admin2 отправляет верный код из приложения.
		enroll := postLogin(t, h, "admin2", "S3cret-pass")
		challenge := cookieNamed(enroll, "onebase_2fa")
		if challenge == nil {
			t.Fatalf("не выдан challenge настройки: %s", firstLine(enroll.Body.String()))
		}
		secret := secretFromEnrollPage(t, enroll.Body.String())
		if err := repo.SetDisabled(ctx, admin2.ID, true); err != nil {
			t.Fatalf("SetDisabled admin2: %v", err)
		}
		requireLoginRestarted(t, "настройка", postTwoFactor(t, h, challenge, totpNow(t, secret)))
		if enabled, err := repo.TOTPEnabled(ctx, admin2.ID); err != nil || enabled {
			t.Errorf("второй фактор привязан к отключённой учётной записи (enabled=%v, err=%v)", enabled, err)
		}
		requireLoginRestarted(t, "повторная отправка", postTwoFactor(t, h, challenge, totpNow(t, secret)))

		// Ввод кода у пользователя, у которого второй фактор уже включён.
		buh, buhSecret := userWithTOTP(t, ctx, repo, "buh")
		form := cookieNamed(postLogin(t, h, "buh", "S3cret-pass"), "onebase_2fa")
		if form == nil {
			t.Fatal("не выдан challenge второго фактора")
		}
		if err := repo.SetDisabled(ctx, buh.ID, true); err != nil {
			t.Fatalf("SetDisabled buh: %v", err)
		}
		requireLoginRestarted(t, "код", postTwoFactor(t, h, form, totpNow(t, buhSecret)))

		// Тот же шаг у JSON-клиента.
		api, apiSecret := userWithTOTP(t, ctx, repo, "api")
		token := loginJSONChallenge(t, h, "api")
		if err := repo.SetDisabled(ctx, api.ID, true); err != nil {
			t.Fatalf("SetDisabled api: %v", err)
		}
		if got := postTwoFactorJSON(t, h, token, totpNow(t, apiSecret)); got.Code != http.StatusUnauthorized || cookieNamed(got, "onebase_session") != nil {
			t.Errorf("JSON: ожидался отказ 401 без сессии, получено HTTP %d: %s", got.Code, got.Body.String())
		}
	})
}

// Окно гонки: учётную запись отключают уже после того, как шаг перечитал её и
// принял код. Сессию тогда не выдаёт сам INSERT (ErrAccountUnavailable), и это
// тоже обычный отказ, а не HTTP 500.
func TestSecondFactorRefusesAccountDisabledAfterCodeAccepted(t *testing.T) {
	repo, db, ctx := newTestRepoDB(t)
	h := &auth.Handlers{Repo: repo, Challenges: auth.NewChallenges(10 * time.Minute)}
	_, buhSecret := userWithTOTP(t, ctx, repo, "buh")
	_, apiSecret := userWithTOTP(t, ctx, repo, "api")
	form := cookieNamed(postLogin(t, h, "buh", "S3cret-pass"), "onebase_2fa")
	if form == nil {
		t.Fatal("не выдан challenge второго фактора")
	}
	token := loginJSONChallenge(t, h, "api")
	// Принятый код сдвигает totp_last_step. Триггер отключает учётную запись
	// ровно в этот момент — между проверкой кода и выдачей сессии, как это
	// сделал бы администратор параллельным запросом.
	if _, err := db.Exec(ctx, `CREATE TRIGGER disable_on_accepted_code AFTER UPDATE OF totp_last_step ON _users
		BEGIN UPDATE _users SET disabled = 1 WHERE id = NEW.id; END`); err != nil {
		t.Fatalf("CREATE TRIGGER: %v", err)
	}

	requireLoginRestarted(t, "код", postTwoFactor(t, h, form, totpNow(t, buhSecret)))
	requireLoginRestarted(t, "повторная отправка", postTwoFactor(t, h, form, totpNow(t, buhSecret)))

	for _, step := range []string{"JSON", "JSON, повторная отправка"} {
		got := postTwoFactorJSON(t, h, token, totpNow(t, apiSecret))
		if got.Code != http.StatusUnauthorized || cookieNamed(got, "onebase_session") != nil {
			t.Errorf("%s: ожидался отказ 401 без сессии, получено HTTP %d: %s", step, got.Code, got.Body.String())
		}
	}
}

// Форма входа подсказывает только тех, кто может войти. Подбор ссылок на
// _users по-прежнему показывает и отключённых: отключение не убирает учётную
// запись из уже сохранённых ссылок.
func TestLoginPageOffersOnlyEnabledAccounts(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		repo := auth.NewRepo(db)
		if err := repo.EnsureSchema(ctx); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
		if _, err := repo.Create(ctx, "admin", "S3cret-pass", "Админ", true); err != nil {
			t.Fatalf("Create admin: %v", err)
		}
		operator, err := repo.Create(ctx, "operator", "S3cret-pass", "Оператор", false)
		if err != nil {
			t.Fatalf("Create operator: %v", err)
		}
		former, err := repo.Create(ctx, "former", "S3cret-pass", "Уволенный", false)
		if err != nil {
			t.Fatalf("Create former: %v", err)
		}
		for _, u := range []*auth.User{operator, former} {
			if err := repo.SetShowInList(ctx, u.ID, true); err != nil {
				t.Fatalf("SetShowInList %s: %v", u.Login, err)
			}
		}
		if err := repo.SetDisabled(ctx, former.ID, true); err != nil {
			t.Fatalf("SetDisabled: %v", err)
		}

		rec := httptest.NewRecorder()
		(&auth.Handlers{Repo: repo}).LoginPage(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
		body := rec.Body.String()
		if !strings.Contains(body, `data-login="operator"`) {
			t.Errorf("форма входа не предлагает действующую учётную запись:\n%s", body)
		}
		if strings.Contains(body, `data-login="former"`) {
			t.Error("форма входа предлагает отключённую учётную запись")
		}

		picker, err := repo.ListForSelection(ctx)
		if err != nil {
			t.Fatalf("ListForSelection: %v", err)
		}
		found := false
		for _, u := range picker {
			found = found || u.ID == former.ID
		}
		if !found {
			t.Error("подбор ссылок на _users потерял отключённую учётную запись")
		}
	})
}
