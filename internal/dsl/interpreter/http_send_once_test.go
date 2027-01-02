package interpreter_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func httpSendOnceSource(srv *httptest.Server, path, method, result string, timeout int) string {
	scheme, address, _ := strings.Cut(srv.URL, "://")
	https := "Ложь"
	if scheme == "https" {
		https = "Истина"
	}
	return fmt.Sprintf(`Функция Тест()
  Соединение = Новый HTTPСоединение("%s", 0, %s, %d);
  Запрос = Новый HTTPЗапрос("%s");
  Запрос.УстановитьЗаголовок("Authorization", "Bearer test-token");
  Запрос.УстановитьЗаголовок("Idempotency-Key", "test-key");
  Запрос.УстановитьТелоИзСтроки("{""id"":42}");
  Ответ = Соединение.%s(Запрос, "POST");
  Возврат %s;
КонецФункции`, address, https, timeout, path, method, result)
}

func TestHTTPConnectionSendOnceReturnsOriginalHTTPSResponse(t *testing.T) {
	var redirectHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()

	var requests atomic.Int32
	for _, code := range []int{202, 301, 302, 307, 308} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "HTTP/1.1", r.Proto)
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
				assert.Equal(t, "test-key", r.Header.Get("Idempotency-Key"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"id":42}`, string(body))
				w.Header().Set("Location", target.URL)
				w.WriteHeader(code)
				_, _ = fmt.Fprint(w, "original response")
			}))
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()
			src := httpSendOnceSource(srv, "/command", "ОтправитьОднократно",
				`Ответ.КодСостояния = `+fmt.Sprint(code)+
					` И Ответ.ПолучитьТелоКакСтроку() = "original response" И Ответ.ПолучитьЗаголовок("Location") = "`+target.URL+`"`, 5)
			extra := interpreter.NewHTTPFunctions(nil)
			before := requests.Load()
			err := runHTTPSrcError(t, src, extra)
			require.ErrorContains(t, err, "x509:")
			require.Equal(t, before, requests.Load())
			original := http.DefaultTransport
			http.DefaultTransport = srv.Client().Transport
			t.Cleanup(func() { http.DefaultTransport = original })
			assert.Equal(t, true, runHTTPSrc(t, src, extra))
			assert.Equal(t, before+1, requests.Load())
			assert.Zero(t, redirectHits.Load())
		})
	}
}

func TestHTTPConnectionSendOnceDoesNotReplayAcceptedRequest(t *testing.T) {
	for _, method := range []string{"ОтправитьДля", "SendOnce"} {
		t.Run(method, func(t *testing.T) {
			var accepted atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/warmup" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"id":42}`, string(body))
				assert.Equal(t, "test-key", r.Header.Get("Idempotency-Key"))
				if accepted.Add(1) > 1 {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				conn, _, err := http.NewResponseController(w).Hijack()
				if assert.NoError(t, err) {
					_ = conn.Close()
				}
			}))
			defer srv.Close()
			transport := &http.Transport{}
			defer transport.CloseIdleConnections()
			original := http.DefaultTransport
			http.DefaultTransport = transport
			t.Cleanup(func() { http.DefaultTransport = original })
			warmup := fmt.Sprintf(`Функция Тест()
  Соединение = Новый HTTPСоединение("%s");
  Возврат Соединение.Получить(Новый HTTPЗапрос("/warmup")).КодСостояния;
КонецФункции`, srv.Listener.Addr())
			extra := interpreter.NewHTTPFunctions(nil)
			require.Equal(t, float64(204), runHTTPSrc(t, warmup, extra))
			src := httpSendOnceSource(srv, "/command", method, "Ответ.КодСостояния", 5)
			if method == "ОтправитьДля" {
				require.Equal(t, float64(202), runHTTPSrc(t, src, extra))
				assert.EqualValues(t, 2, accepted.Load(), "ordinary send must exercise Go's retry path")
				return
			}
			require.ErrorContains(t, runHTTPSrcError(t, src, extra), "EOF")
			assert.EqualValues(t, 1, accepted.Load())
		})
	}
}

func TestHTTPConnectionSendOnceHonorsTimeoutAndNetGuard(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer srv.Close()
	src := httpSendOnceSource(srv, "/command", "ОтправитьОднократно", "Ответ.КодСостояния", 1)
	extra := interpreter.NewHTTPFunctions(func() error { return errors.New("test network denial") })
	require.ErrorContains(t, runHTTPSrcError(t, src, extra), "test network denial")
	require.Zero(t, requests.Load())
	start := time.Now()
	require.ErrorContains(t, runHTTPSrcError(t, src, interpreter.NewHTTPFunctions(nil)), "Client.Timeout")
	assert.Less(t, time.Since(start), 3*time.Second)
	assert.EqualValues(t, 1, requests.Load())
}
