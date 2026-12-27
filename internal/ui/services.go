package ui

// HTTP-сервисы (план 61) — серверная сторона по аналогии с «HTTPСервис» 1С.
// Конфигурация публикует собственные REST-эндпоинты под /hs/<корень>/…, а их
// обработчики пишутся на DSL (src/<имя>.service.os). Здесь — маршрутизация,
// аутентификация по сервису и запуск обработчика с полным набором DSL-
// переменных (тот же, что у обработок: Запрос/Документы/Справочники/…).

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/httpservice"
	oblog "github.com/ivantit66/onebase/internal/logging"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/secrets"
	"github.com/ivantit66/onebase/internal/storage"
)

// resolveAuthSecret разыменовывает секрет входящего контура — HTTP-сервиса или
// шлюза приёма — в момент проверки вызова: в конфигурации лежит ссылка
// env:/file:/enc:, а не значение (план 83).
//
// Любая неудача — 401: контур, чей секрет не удалось получить, обязан не пускать
// никого. Причина уходит в журнал администратору, а не вызывающему: наружу
// нельзя раскрывать даже то, задан ли секрет вообще.
func resolveAuthSecret(ref, kind, name string, w http.ResponseWriter) (string, bool) {
	v, err := secrets.Default().Resolve(ref)
	if err != nil {
		oblog.Component("secrets").Warn("секрет входящего контура не разыменован",
			"вид", kind, "имя", name, "ошибка", err)
		writeServiceError(w, http.StatusUnauthorized, "секрет "+kind+" не задан")
		return "", false
	}
	if strings.TrimSpace(v) == "" {
		writeServiceError(w, http.StatusUnauthorized, "секрет "+kind+" не задан")
		return "", false
	}
	return v, true
}

// endpointLimiter — скользящее окно запросов в минуту на сервис (rate_limit).
type endpointLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func (l *endpointLimiter) allow(key string, max int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = make(map[string][]time.Time)
	}
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= max {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}

// MountServices монтирует поверхность HTTP-сервисов. Регистрируется на верхнем
// уровне роутера (вне session-middleware веб-интерфейса): каждый сервис сам
// объявляет свою аутентификацию (none/basic/session), поэтому публичные
// сервисы-приёмники вебхуков работают без cookie. Диспетчер читает реестр
// «вживую», поэтому --watch подхватывает новые сервисы без рестарта.
func (s *Server) MountServices(r chi.Router) {
	r.Handle("/hs", http.HandlerFunc(s.serviceIndex))
	r.Handle("/hs/", http.HandlerFunc(s.serviceIndex))
	// Статические маршруты приоритетнее catch-all /hs/* в chi.
	r.Get("/hs/docs", s.serviceDocs)
	r.Get("/hs/docs/rapidoc-min.js", s.serviceDocsAsset)
	r.Handle("/hs/*", http.HandlerFunc(s.serviceDispatch))
	// Опубликованные вложения (план 127) — тоже публичная поверхность вне
	// session-middleware: право на файл даёт непредсказуемый токен в адресе.
	r.Get("/pub/{token}", s.publicFileServe)
	// HEAD обязателен для публичной раздачи: CDN и мониторинги проверяют им
	// доступность; ServeContent сам не пишет тело на HEAD.
	r.Head("/pub/{token}", s.publicFileServe)
}

// serviceIndex — GET /hs: машиночитаемый список опубликованных сервисов
// (имя, заголовок, корневой URL, шаблоны и методы). Помогает интеграторам и
// заменяет ?wsdl-дискавери из мира SOAP.
func (s *Server) serviceIndex(w http.ResponseWriter, r *http.Request) {
	type tmplInfo struct {
		Template string   `json:"template"`
		Methods  []string `json:"methods"`
	}
	type svcInfo struct {
		Name      string     `json:"name"`
		Title     string     `json:"title,omitempty"`
		RootURL   string     `json:"root_url"`
		BaseURL   string     `json:"base_url"`
		Auth      string     `json:"auth"`
		Roles     []string   `json:"roles,omitempty"`
		Templates []tmplInfo `json:"templates"`
	}
	services := s.reg.HTTPServices()
	out := make([]svcInfo, 0, len(services))
	for _, svc := range services {
		info := svcInfo{Name: svc.Name, Title: svc.Title, RootURL: svc.RootURL, BaseURL: "/hs/" + svc.RootURL, Auth: svc.Auth, Roles: svc.Roles}
		for _, t := range svc.Templates {
			info.Templates = append(info.Templates, tmplInfo{Template: t.Template, Methods: sortedMethods(t.Methods)})
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RootURL < out[j].RootURL })
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	respondJSONTo(w, map[string]any{"services": out})
}

// serviceDispatch разбирает /hs/<корень>/<путь>, находит сервис и шаблон,
// проверяет метод и аутентификацию, затем выполняет DSL-обработчик.
func (s *Server) serviceDispatch(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/hs/")
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		s.serviceIndex(w, r)
		return
	}
	if rest == "openapi.json" {
		s.serviceOpenAPI(w, r)
		return
	}
	// Предохранитель сети (план 62): входящие сервисы — тоже сетевая
	// поверхность конфигурации. Дискавери (индекс/openapi) выше остаётся
	// доступным, а вызовы обработчиков — 503, пока сеть не разрешена.
	if !s.netEnabled(r.Context()) {
		writeServiceError(w, http.StatusServiceUnavailable, ErrNetworkLocked.Error())
		return
	}

	// План 90: входные шлюзы делят префикс /hs/ с сервисами. Их endpoint — полный
	// путь; при совпадении обслуживаем как приёмник (реестр читается вживую).
	if s.dispatchIntake(w, r) {
		return
	}

	root, remainder, _ := strings.Cut(rest, "/")
	svc := s.reg.GetHTTPServiceByRoot(root)
	if svc == nil {
		writeServiceError(w, http.StatusNotFound, "HTTP-сервис не найден: "+root)
		return
	}

	// План 128. Заголовки — до всего остального, чтобы политика стояла и на
	// ответах об ошибке. Сжатие — обёрткой writer'а: решение «сжимать ли»
	// принимается по факту записи, когда известны тип и объём тела.
	applyServiceSecurityHeaders(w, r, svc)
	if svc.CompressEnabled() {
		// URL с включённым сжатием существует в двух вариантах — сжатом и нет,
		// поэтому Vary обязан стоять на ОБОИХ: общий кэш без него отдаст
		// вариант первого клиента всем остальным.
		w.Header().Add("Vary", "Accept-Encoding")
		if clientAcceptsGzip(r) {
			gzw := newGzipResponseWriter(w)
			defer gzw.closeAfterHandler()
			w = gzw
		}
	}

	// CORS уровня сервиса. Заголовки Allow-Origin ставим на все ответы сервиса,
	// а preflight (OPTIONS) обрабатываем здесь же, не запуская обработчик.
	if svc.CORS != nil {
		s.setCORSHeaders(w, r, svc)
		if r.Method == http.MethodOptions {
			s.writeCORSPreflight(w, r, svc, remainder)
			return
		}
	}

	// CSRF-эквивалент для /hs/* (глобальный CSRF с сервисов снят, см.
	// api.csrfExceptServices): мутирующий запрос с чужим Origin исполняем,
	// только если источник явно разрешён CORS-политикой сервиса. Иначе —
	// браузерная межсайтовая атака (cookie session/basic) отклоняется.
	if isMutatingMethod(r.Method) {
		if origin := r.Header.Get("Origin"); origin != "" && !sameOriginHost(origin, r.Host) {
			allowed := false
			if svc.CORS != nil {
				if _, _, ok := matchOrigin(svc.CORS.Origins, origin); ok {
					allowed = true
				}
			}
			if !allowed {
				writeServiceError(w, http.StatusForbidden, "cross-origin запрос отклонён")
				return
			}
		}
	}

	tmpl, pathParams, ok := svc.Match("/" + remainder)
	if !ok {
		writeServiceError(w, http.StatusNotFound, "ресурс не найден: /"+remainder)
		return
	}
	handlerName, ok := tmpl.Methods[strings.ToUpper(r.Method)]
	if !ok {
		w.Header().Set("Allow", strings.Join(sortedMethods(tmpl.Methods), ", "))
		writeServiceError(w, http.StatusMethodNotAllowed, "метод не поддержан: "+r.Method)
		return
	}

	// Rate-limit уровня сервиса (поглощено из плана 58): защищает публичные
	// приёмники вебхуков от спама и cost-DoS. Ключуем по (сервис, IP клиента),
	// иначе один отправитель флудом исчерпал бы общую квоту и заблокировал
	// легитимные вебхуки остальных.
	if svc.RateLimit > 0 && !s.endpointLimit.allow(svc.RootURL+"|"+clientIP(r), svc.RateLimit) {
		w.Header().Set("Retry-After", "60")
		writeServiceError(w, http.StatusTooManyRequests, "превышен лимит запросов")
		return
	}

	// Кэш ответов (план 126). Только GET/HEAD и только при auth: none —
	// иначе ответ, собранный под правами одного пользователя, достался бы
	// другому. Промахи по одному ключу сериализуются: параллельные запросы на
	// холодную страницу не должны запускать несколько исполнений DSL.
	reqLang := s.resolveLang(r)
	cacheUsable := s.serviceCacheUsable(svc, r)
	// Язык отдаём обработчику там, где он не отравит общую запись кэша: либо
	// кэш этот запрос не обслуживает, либо ключ разведён по языку (vary: lang).
	// Иначе НСтр в сервисе всегда берёт язык базы, а vary: lang заводит по
	// записи на язык с одинаковым содержимым — расход памяти без пользы (#1000).
	passLang := !cacheUsable || svc.Cache.VaryBy("lang")

	if cacheUsable {
		key := serviceCacheKey(svc, r, reqLang)
		if resp, ok := s.svcCache.Get(key); ok {
			writeCachedResponse(w, r, resp, svc)
			return
		}
		// Замок берём только там, где кэш может наполниться. Ключ, ответ по
		// которому уже оказался некэшируемым, помечен отрицательно: без этого
		// запросы к такой странице выстраивались бы в очередь по одному
		// навсегда (#1000).
		if !s.svcCache.uncacheableRecently(key) {
			release := s.svcCache.lockKey(key)
			defer release()
			// Пока ждали замок, ответ мог собрать сосед.
			if resp, ok := s.svcCache.Get(key); ok {
				writeCachedResponse(w, r, resp, svc)
				return
			}
		}
		out := w
		capture := newCacheCapture(out, svc.Cache.BodyLimit())
		defer func() {
			// Паника обработчика раскручивает стек через этот defer: capture в
			// этот момент — нетронутый 200 с пустым телом, и без проверки он
			// ушёл бы в кэш на весь TTL. Пробрасываем панику дальше, в
			// incident.Recoverer — тот отдаст 500, заголовок ещё не отправлен.
			if rec := recover(); rec != nil {
				panic(rec)
			}
			if capture.cacheable(svc) {
				resp := capture.toCachedResponse()
				s.svcCache.Put(key, svc.RootURL, resp, time.Duration(svc.Cache.TTL)*time.Second)
				s.svcCache.forgetUncacheable(key)
				writeCachedResponse(out, r, resp, svc)
				return
			}
			// Ошибки, слишком большие тела и ответы с Set-Cookie отдаём как
			// есть, мимо кэша. Ключ запоминаем как некэшируемый — следующие
			// запросы к нему не будут ждать замок впустую.
			s.svcCache.markUncacheable(key, svc.RootURL)
			flushCapture(out, capture)
		}()
		w = capture
	}

	// Тело читаем целиком ДО аутентификации (ограничено maxFileSizeBytes):
	// auth hmac проверяет подпись тела, а обработчик получает его как
	// байты/строку без возни с потоком.
	var body []byte
	if r.Body != nil {
		var rerr error
		body, rerr = io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxFileSizeBytes))
		closeRead("тело запроса", r.Body)
		if rerr != nil {
			// Тело больше лимита нельзя молча усекать: hmac посчитал бы подпись
			// по огрызку (ложный 401), а обработчик обработал бы битые данные.
			var maxErr *http.MaxBytesError
			if errors.As(rerr, &maxErr) {
				writeServiceError(w, http.StatusRequestEntityTooLarge, "тело запроса превышает допустимый размер")
			} else {
				writeServiceError(w, http.StatusBadRequest, "не удалось прочитать тело запроса")
			}
			return
		}
	}

	ctx, ok := s.resolveServiceAuth(svc, w, r, body)
	if !ok {
		return // 401 уже отправлен
	}

	// Авторизация по ролям (план 61). Непустой roles: требует
	// аутентифицированного пользователя с одной из ролей (админ — всегда).
	if len(svc.Roles) > 0 {
		u := auth.UserFromContext(ctx)
		if u == nil || !u.HasAnyRole(svc.Roles) {
			writeServiceError(w, http.StatusForbidden, "доступ запрещён: требуется роль "+strings.Join(svc.Roles, "/"))
			return
		}
	}

	procDecl := s.reg.GetServiceProcedure(svc.Name, handlerName)
	if procDecl == nil {
		writeServiceError(w, http.StatusInternalServerError,
			"обработчик "+handlerName+" не найден в src/"+strings.ToLower(svc.Name)+".service.os")
		return
	}

	// Host в Go живёт отдельным полем запроса: net/http вынимает его из карты
	// заголовков ещё при разборе. Обработчик про это не знает и читает
	// «Запрос.Заголовки.Получить("Host")» — получал пустую строку, а вместе с
	// ней молчаливо неверный ответ. Так в examples/cms выбор сайта по домену
	// не работал вовсе: маршрут всегда доставался первому активному сайту,
	// хотя кэш при этом варьировался по host правильно (движок берёт r.Host
	// напрямую) — расхождение, которое из конфигурации не видно никак.
	hdr := r.Header
	if r.Host != "" && hdr.Get("Host") == "" {
		hdr = r.Header.Clone()
		hdr.Set("Host", r.Host)
	}
	reqObj := interpreter.NewServiceRequest(r.Method, svc.RootURL, r.URL.Path, pathParams, r.URL.Query(), hdr, body)

	opCtx, finish, ok := s.beginOperation(r, opHTTPServiceRun, svc.Name+"."+handlerName)
	if !ok {
		writeServiceError(w, http.StatusTooManyRequests, "слишком много одновременно выполняемых HTTP-сервисов, повторите позже")
		return
	}
	ctx = auth.ContextWithUser(opCtx, auth.UserFromContext(ctx))
	// Язык кладётся ПОСЛЕ beginOperation: opCtx растёт от контекста запроса, а
	// не от ctx, поэтому значение, положенное раньше, здесь бы потерялось.
	if passLang {
		ctx = withLang(ctx, reqLang)
	}
	opStatus := "ok"
	defer func() { finish(opStatus, 0, false) }()

	var msgs []string
	mc := runtime.NewMovementsCollector("service", uuid.Nil)
	dslVars, txState := s.buildDSLVarsWithMessagesTx(ctx, mc, &msgs)
	defer rollbackDSLExecution(txState)
	// Запрос доступен и как параметр обработчика, и как глобальная переменная —
	// чтобы работали оба стиля: Функция H(Запрос) и Функция H() с чтением Запрос.
	dslVars["Запрос"] = reqObj
	dslVars["Request"] = reqObj

	var result any
	var err error
	if timeout := s.operationTimeout(opHTTPServiceRun); timeout > 0 {
		result, err = s.interp.CallSandboxed(procDecl, reqObj, []any{reqObj}, interpreter.SandboxProfile{Context: ctx, MaxWallClock: timeout}, dslVars)
	} else {
		result, err = s.interp.Call(procDecl, reqObj, []any{reqObj}, dslVars)
	}
	err = finishDSLExecution(txState, err)
	if err != nil {
		opStatus = operationStatus(opCtx, err)
		writeServiceError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.writeServiceResult(w, result)
}

// resolveServiceAuth применяет аутентификацию конкретного сервиса. body нужен
// режиму hmac (подпись тела). Возвращает контекст (с вложенным пользователем
// при успехе) и ok=false, если запрос уже отклонён (401 отправлен).
func (s *Server) resolveServiceAuth(svc *httpservice.Service, w http.ResponseWriter, r *http.Request, body []byte) (ctxOut context.Context, ok bool) {
	switch strings.ToLower(strings.TrimSpace(svc.Auth)) {
	case "", "none":
		return r.Context(), true

	case "token":
		// Постоянный секрет в заголовке — простой режим для вебхуков
		// (поглощено из плана 58). Сравнение constant-time.
		secret, ok := resolveAuthSecret(svc.Secret, "сервиса", svc.Name, w)
		if !ok {
			return nil, false
		}
		got := r.Header.Get("X-Webhook-Token")
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
			writeServiceError(w, http.StatusUnauthorized, "неверный токен")
			return nil, false
		}
		return r.Context(), true

	case "hmac":
		// Подпись запроса. Новая (versioned) схема с freshness/replay и старая
		// схема «подпись только тела» — в verifyServiceHMAC (#785).
		secret, ok := resolveAuthSecret(svc.Secret, "сервиса", svc.Name, w)
		if !ok {
			return nil, false
		}
		if ok, reason := verifyServiceHMAC(secret, svc.Name, r, body, serviceReplay); !ok {
			writeServiceError(w, http.StatusUnauthorized, reason)
			return nil, false
		}
		return r.Context(), true

	case "basic":
		login, pass, has := r.BasicAuth()
		if !has || s.authRepo == nil {
			return s.denyBasic(w)
		}
		// Брутфорс-защита: тот же лимитер попыток, что у формы входа. Без него
		// поток Authorization: Basic перебирал бы пароль без блокировки (+ cost-DoS
		// на bcrypt). Ключ — (IP, логин), как у /login.
		limKey := clientIP(r) + "|" + strings.ToLower(strings.TrimSpace(login))
		if ok, retry := s.loginLimit.Allow(limKey); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			writeServiceError(w, http.StatusTooManyRequests, "слишком много попыток входа, повторите позже")
			return nil, false
		}
		// Политика входа действует и здесь. Иначе `auth: basic` был бы дырой
		// мимо неё: при sso_only локальный пароль обязан отклоняться, а учётке
		// с обязательным вторым фактором одного пароля недостаточно — код
		// сервиса исполнялся бы под личностью и ролями администратора
		// (ТекущийПользователь, аудит, RLS) по одному утёкшему паролю.
		// Исключение планом 84 выдавалось API-токенам (план 26), не паролю.
		policy := s.authRepo.AuthPolicy(r.Context())
		if !policy.PasswordLoginAllowed() {
			writeServiceError(w, http.StatusUnauthorized,
				"вход по паролю отключён политикой; используйте API-токен")
			return nil, false
		}
		u, err := s.authRepo.Authenticate(r.Context(), login, pass)
		if err != nil {
			s.loginLimit.Fail(limKey)
			return s.denyBasic(w)
		}
		// Второй фактор в потоке Basic предъявить негде, поэтому учётка, которой
		// он положен, паролем здесь не входит вовсе. Ошибку чтения признака
		// трактуем как «фактор есть»: путь fail-closed.
		if u != nil {
			enabled, totpErr := s.authRepo.TOTPEnabled(r.Context(), u.ID)
			if totpErr != nil || enabled || s.authRepo.RequiresTwoFactor(r.Context(), policy, u) {
				writeServiceError(w, http.StatusUnauthorized,
					"учётной записи требуется второй фактор; используйте API-токен")
				return nil, false
			}
		}
		s.loginLimit.Reset(limKey)
		return s.serviceUserCtx(r.Context(), u), true

	case "session":
		if s.authRepo == nil {
			writeServiceError(w, http.StatusUnauthorized, "требуется аутентификация")
			return nil, false
		}
		// Персональный API-токен (Authorization: Bearer) — тот же пользователь
		// без браузера, как в /api/v2: скрипт или ИИ-агент открывает ту же
		// ссылку, что и человек, с его правами. Предъявленный токен проверяется
		// строго: неверный не откатывается на cookie и не ведёт на форму входа.
		if raw, present := auth.BearerToken(r); present {
			u, err := s.authRepo.LookupAPIToken(r.Context(), raw)
			if err != nil {
				writeServiceError(w, http.StatusUnauthorized, "недействительный API-токен")
				return nil, false
			}
			return s.serviceUserCtx(r.Context(), u), true
		}
		token := sessionToken(r)
		if token == "" {
			if redirectServiceToLogin(w, r) {
				return nil, false
			}
			writeServiceError(w, http.StatusUnauthorized, "требуется аутентификация")
			return nil, false
		}
		u, err := s.authRepo.LookupSessionKind(r.Context(), token, auth.SessionKindEnterprise)
		if err != nil {
			if redirectServiceToLogin(w, r) {
				return nil, false
			}
			writeServiceError(w, http.StatusUnauthorized, "недействительная сессия")
			return nil, false
		}
		return s.serviceUserCtx(r.Context(), u), true

	default:
		// Неизвестный режим — это ошибка конфигурации; не открываем доступ молча.
		writeServiceError(w, http.StatusInternalServerError, "неизвестный режим аутентификации сервиса: "+svc.Auth)
		return nil, false
	}
}

// redirectServiceToLogin отправляет браузер без действующей сессии на /login с
// возвратом на исходный адрес — так же, как это делает /ui. Иначе ссылка на
// сервис с auth: session (например, на задачу из комментария коммита) у
// незалогиненного пользователя открывалась голым JSON 401 вместо формы входа.
// Перенаправляется только навигация браузера: GET/HEAD с Accept: text/html.
// fetch, интеграции и curl получают прежний 401 JSON — для них редирект на HTML
// страницу входа был бы ошибкой: клиент потерял бы сигнал об истечении сессии,
// а форма входа попала бы в область сервиса.
//
// Accept: text/html умеет прислать и fetch, поэтому навигацию подтверждают
// заголовки Fetch Metadata, когда браузер их передаёт: Sec-Fetch-Mode должен
// быть navigate, а Sec-Fetch-Dest — документом или фреймом. Без этих
// заголовков (старый браузер, прокси их срезал) решает Accept.
func redirectServiceToLogin(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.Header.Get("Authorization") != "" || r.Header.Get("X-Requested-With") != "" {
		return false
	}
	if !serviceAcceptsHTML(r.Header.Values("Accept")) {
		return false
	}
	modes, dests := r.Header.Values("Sec-Fetch-Mode"), r.Header.Values("Sec-Fetch-Dest")
	if len(modes) != 0 || len(dests) != 0 {
		if len(modes) != 1 || len(dests) != 1 || !strings.EqualFold(strings.TrimSpace(modes[0]), "navigate") {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(dests[0])) {
		case "document", "iframe", "frame":
		default:
			return false
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login?return="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
	return true
}

// Требуется явное согласие на HTML. Маски */* и text/* часто присылают API-клиенты.
func serviceAcceptsHTML(values []string) bool {
	for _, value := range values {
		for value != "" {
			var item string
			item, value = cutServiceAccept(value)
			mediaType, params, err := mime.ParseMediaType(item)
			if err != nil || mediaType != "text/html" {
				continue
			}
			if q, ok := params["q"]; ok {
				weight, err := strconv.ParseFloat(q, 64)
				if err != nil || !(weight > 0 && weight <= 1) {
					continue
				}
			}
			return true
		}
	}
	return false
}

// Запятая разделяет типы только вне кавычек. Внутри них обратная косая
// черта экранирует следующий байт. Параметры разбирает mime.ParseMediaType.
func cutServiceAccept(value string) (item, rest string) {
	quoted := false
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case ',':
			if !quoted {
				return value[:i], value[i+1:]
			}
		}
	}
	return value, ""
}

func (s *Server) denyBasic(w http.ResponseWriter) (context.Context, bool) {
	w.Header().Set("WWW-Authenticate", `Basic realm="onebase"`)
	writeServiceError(w, http.StatusUnauthorized, "требуется аутентификация")
	return nil, false
}

// serviceUserCtx вкладывает пользователя в контекст так, чтобы ТекущийПользователь()
// и аудит записи видели вызывающего (как делает session-middleware веб-интерфейса).
func (s *Server) serviceUserCtx(ctx context.Context, u *auth.User) context.Context {
	if roles, err := s.authRepo.GetRolesForUser(ctx, u.ID); err == nil {
		u.Roles = roles
	}
	ctx = auth.ContextWithUser(ctx, u)
	ctx = storage.WithAuditUser(ctx, u.ID, u.Login)
	return ctx
}

// writeServiceResult сериализует результат обработчика в HTTP-ответ. Кроме
// явного HTTPСервисОтвет поддержаны «голые» возвраты (удобство сверх 1С):
// строка → text/plain, Структура/Соответствие/Массив/число → JSON, Неопределено → 204.
func (s *Server) writeServiceResult(w http.ResponseWriter, result any) {
	switch v := result.(type) {
	case *interpreter.DSLServiceResponse:
		for k, val := range v.HeadersMap() {
			w.Header().Set(k, val)
		}
		code := v.StatusCodeValue()
		if code == 0 {
			code = http.StatusOK
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.WriteHeader(code)
		_, _ = w.Write(v.BodyBytes()) //nolint:gosec // G705: ответ уходит с инертным типом (text/plain или application/json), браузер его не исполняет
	case nil:
		w.WriteHeader(http.StatusNoContent)
	case string:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(v)) //nolint:gosec // G705: ответ уходит с инертным типом (text/plain или application/json), браузер его не исполняет
	default:
		data, err := interpreter.MarshalDSLValue(v)
		if err != nil {
			writeServiceError(w, http.StatusInternalServerError, "сериализация ответа: "+err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(data) //nolint:gosec // G705: ответ уходит с инертным типом (text/plain или application/json), браузер его не исполняет
	}
}

func writeServiceError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	respondJSONTo(w, map[string]any{"error": msg})
}

// sessionToken читает токен сессии ТОЛЬКО из cookie onebase_session. Приём из
// query-параметра _tk убран (план 53): токен в URL утекает в историю браузера,
// Referer и access-логи прокси. Это совпадает с auth.Middleware, где _tk тоже
// больше не принимается.
func sessionToken(r *http.Request) string {
	if c, err := r.Cookie("onebase_session"); err == nil && c.Value != "" {
		return c.Value
	}
	return ""
}

// clientIP возвращает IP-адрес клиента из RemoteAddr (без порта). X-Forwarded-For
// намеренно не используется — без доверенного прокси заголовок подделывается и
// позволил бы обходить лимиты или блокировать чужие IP.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isMutatingMethod — методы, для которых проверяем cross-origin (как CSRFProtect).
func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

// sameOriginHost сравнивает host:port из Origin с Host запроса.
func sameOriginHost(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// setCORSHeaders ставит Access-Control-Allow-Origin (+ credentials) согласно
// политике сервиса. С credentials нельзя отвечать «*» — эхо конкретного источника.
func (s *Server) setCORSHeaders(w http.ResponseWriter, r *http.Request, svc *httpservice.Service) {
	origin := r.Header.Get("Origin")
	allow, wildcard, ok := matchOrigin(svc.CORS.Origins, origin)
	if !ok {
		return
	}
	if svc.CORS.Credentials {
		// Учётные данные (cookie session/basic) с CORS требуют ЯВНОГО источника.
		// Если Origin совпал только по «*», credentialed CORS НЕ выдаём: иначе
		// любой сайт прочитал бы ответ сервиса с куками жертвы (отражение
		// произвольного Origin + Allow-Credentials: true).
		if wildcard {
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	} else {
		w.Header().Set("Access-Control-Allow-Origin", allow)
	}
	w.Header().Add("Vary", "Origin")
}

// writeCORSPreflight отвечает на OPTIONS-preflight: разрешённые методы (из
// шаблона ресурса либо объединение всех), заголовки и время кэша.
func (s *Server) writeCORSPreflight(w http.ResponseWriter, r *http.Request, svc *httpservice.Service, remainder string) {
	var methods []string
	if t, _, ok := svc.Match("/" + remainder); ok {
		methods = sortedMethods(t.Methods)
	} else {
		set := map[string]string{}
		for _, t := range svc.Templates {
			for m := range t.Methods {
				set[m] = ""
			}
		}
		methods = sortedMethods(set)
	}
	methods = append(methods, http.MethodOptions)
	w.Header().Set("Access-Control-Allow-Methods", strings.Join(methods, ", "))

	if len(svc.CORS.Headers) > 0 {
		w.Header().Set("Access-Control-Allow-Headers", strings.Join(svc.CORS.Headers, ", "))
	} else if reqH := r.Header.Get("Access-Control-Request-Headers"); reqH != "" {
		w.Header().Set("Access-Control-Allow-Headers", reqH)
	}
	if svc.CORS.MaxAge > 0 {
		w.Header().Set("Access-Control-Max-Age", strconv.Itoa(svc.CORS.MaxAge))
	}
	w.WriteHeader(http.StatusNoContent)
}

// matchOrigin возвращает значение для Allow-Origin, признак совпадения по
// wildcard «*» и признак совпадения вообще. Явное совпадение источника имеет
// приоритет над «*» (важно для credentialed CORS, где «*» недопустим).
func matchOrigin(origins []string, origin string) (allow string, wildcard bool, ok bool) {
	hasWildcard := false
	for _, o := range origins {
		if o == "*" {
			hasWildcard = true
			continue
		}
		if origin != "" && strings.EqualFold(o, origin) {
			return origin, false, true
		}
	}
	if hasWildcard {
		return "*", true, true
	}
	return "", false, false
}

func sortedMethods(methods map[string]string) []string {
	out := make([]string, 0, len(methods))
	for m := range methods {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}
