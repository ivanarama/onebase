package api

// Логирование HTTP-запросов с редактированием чувствительных query-параметров.
// middleware.Logger пишет полный RequestURI в stdout — значения сессионных
// токенов и одноразовых кодов в логе недопустимы (план 53, анализ §2.2).

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/ivantit66/onebase/internal/auth"
	oblog "github.com/ivantit66/onebase/internal/logging"
)

// redactURI заменяет значения чувствительных параметров на ***, сохраняя порядок
// и кодировку остальных. Оставлено как локальная обёртка для старых тестов API.
func redactURI(uri string) string {
	return oblog.RedactURI(uri)
}

// requestLogger logs HTTP requests as structured slog records with redacted URI.
func requestLogger() func(http.Handler) http.Handler {
	logger := oblog.Component("http")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			var formLog *oblog.FormRequestLog
			if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/ui/") &&
				(strings.HasSuffix(r.URL.Path, "/form-event") || strings.HasSuffix(r.URL.Path, "/form-close-intent")) {
				ctx, fields := oblog.WithFormRequestLog(r.Context())
				r, formLog = r.WithContext(ctx), fields
			}
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			defer func() {
				route := chi.RouteContext(r.Context()).RoutePattern()
				if route == "" {
					route = "other"
				}
				attrs := []slog.Attr{
					slog.String("method", r.Method),
					slog.String("route", route),
					slog.Int("status", ww.Status()),
					slog.Int("bytes", ww.BytesWritten()),
					slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				}
				if formLog != nil {
					attrs = formLog.AppendAttrs(attrs, ww.Status())
				} else {
					attrs = append(attrs, slog.String("uri", redactURI(r.RequestURI)),
						slog.String("remote_addr", r.RemoteAddr),
						slog.String("request_id", middleware.GetReqID(r.Context())))
					if u := auth.UserFromContext(r.Context()); u != nil {
						attrs = append(attrs, slog.String("user_login", u.Login))
					}
				}
				logger.LogAttrs(r.Context(), slog.LevelInfo, "http request", attrs...)
			}()
			next.ServeHTTP(ww, r)
		})
	}
}
