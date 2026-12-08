package launcher

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/api"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/ui"
)

// windowsLoginFixture — база за боевым HTTP-роутером, пользователь operator,
// привязанный к учётной записи Windows текущего процесса, и лаунчер, у
// которого подменено только открытие окна на рабочем столе.
type windowsLoginFixture struct {
	db       *storage.DB
	repo     *auth.Repo
	operator *auth.User
	account  string // ДОМЕН\пользователь из токена процесса
	server   http.Handler
	ts       *httptest.Server
	base     *Base
	window   *fakeBrowser
	router   chi.Router
}

func newWindowsLoginFixture(t *testing.T) *windowsLoginFixture {
	t.Helper()
	const secret = "test-base-control-secret"
	t.Setenv("ONEBASE_CONTROL_TOKEN", secret)
	t.Setenv("ONEBASE_BASE_ID", "base-control")
	ctx := t.Context()
	db, err := storage.ConnectSQLite(ctx, filepath.Join(t.TempDir(), "base.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	repo := auth.NewRepo(db)
	if err := repo.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	operator, err := repo.Create(ctx, "operator", "onebase-test-password", "", false)
	if err != nil {
		t.Fatal(err)
	}
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetWindowsAccount(ctx, operator.ID, account.Username); err != nil {
		t.Fatal(err)
	}
	reg, interp := runtime.NewRegistry(), interpreter.New()
	frontend := ui.New(reg, db, interp, repo, ui.Config{}, nil)
	baseServer := api.New(reg, db, interp, repo, "", 0, api.Config{}, frontend, nil)
	ts := httptest.NewServer(baseServer.Handler())
	t.Cleanup(ts.Close)
	base := controlTestBase(t, ts, secret)
	base.DBType, base.ConfigSource, base.Path = "sqlite", "file", t.TempDir()
	store := &Store{path: filepath.Join(t.TempDir(), "ibases.yaml")}
	if err := store.Add(base); err != nil {
		t.Fatal(err)
	}
	window := &fakeBrowser{}
	h := &handler{store: store, runner: NewRunner(), isoBrowser: window}
	router := chi.NewRouter()
	router.Post("/bases/{id}/start", h.start)
	router.Post("/bases/{id}/start-native", h.startNative)
	return &windowsLoginFixture{
		db: db, repo: repo, operator: operator, account: account.Username,
		server: baseServer.Handler(), ts: ts, base: base, window: window, router: router,
	}
}

// start нажимает кнопку «Предприятие» в лаунчере.
func (f *windowsLoginFixture) start(t *testing.T, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/bases/"+f.base.ID+path, nil)
	f.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "code=") {
		t.Fatal("launcher failed to open Enterprise or disclosed a private URL")
	}
	return rec.Body.String()
}

// open — переход окна по адресу на локальном соединении с базой. cookies —
// то, что лежит в cookie-jar профиля этого окна.
func (f *windowsLoginFixture) open(target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, f.ts.Listener.Addr()))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, req)
	return rec
}

// Exercise both Enterprise buttons with a real process token, a database
// binding resolved by Windows and the production base HTTP router. The only
// substituted side effect is actually opening the desktop window.
func TestEnterpriseWindowsLogin(t *testing.T) {
	f := newWindowsLoginFixture(t)
	ctx, repo, operator, window, ts, base := t.Context(), f.repo, f.operator, f.window, f.ts, f.base
	start := func(path string) string {
		t.Helper()
		return f.start(t, path)
	}
	redeem := func(target string) *httptest.ResponseRecorder { return f.open(target) }
	for _, path := range []string{"/start?open=enterprise", "/start-native"} {
		previous := window.calls
		start(path)
		if window.calls != previous+1 || !strings.HasPrefix(window.url, ts.URL+"/auth/windows/local?code=") {
			t.Fatal("launcher did not open a signed URL for the bound identity")
		}
		unsigned := window.url[:strings.LastIndexByte(window.url, '.')]
		if got := redeem(unsigned); got.Header().Get("Set-Cookie") != "" {
			t.Fatal("unsigned challenge opened a session")
		}
		remote := httptest.NewRecorder()
		f.server.ServeHTTP(remote, httptest.NewRequest(http.MethodGet, window.url, nil))
		if remote.Header().Get("Location") != "/login" || remote.Header().Get("Set-Cookie") != "" {
			t.Fatal("local code must be unusable on a remote connection")
		}
		forwarded := httptest.NewRequest(http.MethodGet, window.url, nil)
		forwarded.RemoteAddr = "127.0.0.1:12345"
		wrongPort := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: base.Port + 1}
		forwarded = forwarded.WithContext(context.WithValue(forwarded.Context(), http.LocalAddrContextKey, wrongPort))
		wrong := httptest.NewRecorder()
		f.server.ServeHTTP(wrong, forwarded)
		if wrong.Header().Get("Location") != "/login" || wrong.Header().Get("Set-Cookie") != "" {
			t.Fatal("local code must be bound to its original TCP endpoint")
		}
		got := redeem(window.url)
		if got.Code != http.StatusFound || got.Header().Get("Location") != "/ui" {
			t.Fatalf("bootstrap failed: HTTP %d", got.Code)
		}
		cookies := got.Result().Cookies()
		if len(cookies) == 0 {
			t.Fatal("missing Enterprise session")
		}
		var token string
		for _, c := range cookies {
			if c.Name == "onebase_session" {
				token = c.Value
			}
		}
		active, err := repo.LookupSessionKind(ctx, token, auth.SessionKindEnterprise)
		if err != nil || active == nil || active.ID != operator.ID || active.IsAdmin {
			t.Fatal("the session must belong to the bound ordinary Enterprise user")
		}
		if got := redeem(window.url); got.Header().Get("Set-Cookie") != "" {
			t.Fatal("replayed one-time code opened a session")
		}
	}
	start("/start?open=enterprise")
	if err := repo.SetDisabled(ctx, operator.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := redeem(window.url); got.Header().Get("Set-Cookie") != "" {
		t.Fatal("disabled account opened a session with an outstanding code")
	}
	if err := repo.SetDisabled(ctx, operator.ID, false); err != nil {
		t.Fatal(err)
	}
	start("/start?open=enterprise")
	pendingURL := window.url
	if err := repo.SetWindowsAccount(ctx, operator.ID, ""); err != nil {
		t.Fatal(err)
	}
	other, err := repo.Create(ctx, "alternate", "onebase-test-password", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetWindowsAccount(ctx, other.ID, f.account); err != nil {
		t.Fatal(err)
	}
	if got := redeem(pendingURL); got.Header().Get("Set-Cookie") != "" {
		t.Fatal("reassigning the SID changed the target user of an outstanding code")
	}
	start("/start?open=enterprise")
	pendingURL = window.url
	if err := repo.SetWindowsAccount(ctx, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := redeem(pendingURL); got.Header().Get("Set-Cookie") != "" {
		t.Fatal("a code issued before unbinding opened a session")
	}
	previous := window.calls
	if body := start("/start?open=enterprise"); window.calls != previous || !strings.Contains(body, ts.URL) {
		t.Fatal("unbound user did not receive the ordinary base URL")
	}
}

// responseCookie — кука ответа с непустым значением.
func responseCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.Value != "" {
			return c
		}
	}
	return nil
}

// Окна «Предприятия» в GUI-сборке делят один профиль WebView2 и его куки.
// Если профиль уже вошёл под привязанным пользователем, следующее окно
// продолжает этот сеанс: без новой строки _sessions и без повторного кода
// второго фактора. Любая другая кука — чужой, истёкший или отозванный сеанс,
// сеанс конфигуратора, снятая привязка Windows — ведёт обычным путём входа.
func TestEnterpriseButtonContinuesSignedInSession(t *testing.T) {
	f := newWindowsLoginFixture(t)
	ctx := t.Context()
	click := func() string {
		t.Helper()
		f.start(t, "/start-native")
		if !strings.HasPrefix(f.window.url, f.ts.URL+"/auth/windows/local?code=") {
			t.Fatalf("лаунчер не открыл вход через Windows: %s", f.window.url)
		}
		return f.window.url
	}
	sessionCookie := func(token string) *http.Cookie {
		return &http.Cookie{Name: "onebase_session", Value: token}
	}
	operatorSessions := func() int {
		t.Helper()
		sessions, err := f.repo.ActiveSessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range sessions {
			if s.Login == f.operator.Login && s.Kind == auth.SessionKindEnterprise {
				n++
			}
		}
		return n
	}

	// Первое окно входит под привязанным пользователем.
	first := f.open(click())
	signedIn := responseCookie(first, "onebase_session")
	if first.Header().Get("Location") != "/ui" || signedIn == nil {
		t.Fatalf("первое окно не вошло: HTTP %d, Location %q", first.Code, first.Header().Get("Location"))
	}

	// Следующее окно того же профиля продолжает сеанс, а не входит заново.
	again := f.open(click(), signedIn)
	if loc := again.Header().Get("Location"); loc != "/ui" || len(again.Result().Cookies()) != 0 {
		t.Errorf("вошедший пользователь входит заново: Location %q, Set-Cookie %q", loc, again.Header().Values("Set-Cookie"))
	}
	if n := operatorSessions(); n != 1 {
		t.Errorf("каждое нажатие «Предприятие» заводит новый сеанс: у operator их %d", n)
	}

	// Со вторым фактором обычный путь требовал бы код в каждом новом окне.
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.EnableTOTP(ctx, f.operator.ID, secret, 0); err != nil {
		t.Fatal(err)
	}
	if loc := f.open(click(), signedIn).Header().Get("Location"); loc != "/ui" {
		t.Errorf("вошедшего пользователя на каждом нажатии «Предприятие» снова спрашивают второй фактор (Location %q)", loc)
	}

	// Всё, кроме живого сеанса Предприятия привязанного пользователя, идёт
	// обычным путём — здесь это шаг второго фактора.
	ordinary := func(name string, cookie *http.Cookie) {
		t.Helper()
		got := f.open(click(), cookie)
		if loc := got.Header().Get("Location"); loc != "/login/2fa" || responseCookie(got, "onebase_2fa") == nil {
			t.Errorf("%s: окно миновало обычный вход (Location %q)", name, loc)
		}
	}
	other, err := f.repo.Create(ctx, "alternate", "onebase-test-password", "", false)
	if err != nil {
		t.Fatal(err)
	}
	otherSession, err := f.repo.CreateSession(ctx, other.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	if err != nil {
		t.Fatal(err)
	}
	ordinary("сеанс другого пользователя", sessionCookie(otherSession))
	configurator, err := f.repo.CreateSession(ctx, f.operator.ID, auth.SessionMeta{Kind: auth.SessionKindConfigurator})
	if err != nil {
		t.Fatal(err)
	}
	ordinary("сеанс конфигуратора", sessionCookie(configurator))
	revoked, err := f.repo.CreateSession(ctx, f.operator.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DeleteSession(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	ordinary("отозванный сеанс", sessionCookie(revoked))
	if _, err := f.db.Exec(ctx, `UPDATE _sessions SET expires_at = '2000-01-01 00:00:00' WHERE user_id = ?`, f.operator.ID); err != nil {
		t.Fatal(err)
	}
	ordinary("истёкший сеанс", signedIn)

	// Привязку лаунчер подтвердил, когда выдавал код. Снятая до открытия
	// окна, она сильнее живого сеанса.
	fresh, err := f.repo.CreateSession(ctx, f.operator.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	if err != nil {
		t.Fatal(err)
	}
	pending := click()
	if err := f.repo.SetWindowsAccount(ctx, f.operator.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.open(pending, sessionCookie(fresh)); got.Header().Get("Location") != "/login" || len(got.Result().Cookies()) != 0 {
		t.Errorf("после снятия привязки Windows окно продолжило сеанс (Location %q)", got.Header().Get("Location"))
	}
}
