package auth

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestLinuxKerberosRejectsLoginWhenVerifierUnavailable(t *testing.T) {
	h := Handlers{WindowsDomain: DomainSettings{SPN: "HTTP/erp.example.org", Realm: "EXAMPLE.ORG", Keytab: filepath.Join(t.TempDir(), "missing.keytab")}}
	request := func(ctx context.Context) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://erp.example.org/auth/windows", nil).WithContext(ctx)
		req.Header.Set("X-OneBase-Windows", "1")
		req.Header.Set("Authorization", "Negotiate "+base64.StdEncoding.EncodeToString([]byte("test token")))
		rec := httptest.NewRecorder()
		h.WindowsLogin(rec, req)
		if rec.Code != http.StatusForbidden || rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("failed verification returned HTTP %d, headers %v", rec.Code, rec.Header())
		}
	}
	request(t.Context())
	if len(kerberosAcceptSlots.run) != 0 {
		t.Fatal("failed verification leaked a worker slot")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	request(cancelled)
	if len(kerberosAcceptSlots.run) != 0 || len(kerberosAcceptSlots.queue) != 0 {
		t.Fatal("cancelled request leaked a worker slot")
	}
}

// Вход через /auth/windows при занятых проверках ждёт освободившуюся проверку.
// Помощник проверки здесь не настроен, поэтому ответ всё равно 403, но причина
// отказа — проверка билета, а не занятость.
func TestLinuxKerberosLoginWaitsForBusyVerifier(t *testing.T) {
	saved := kerberosAcceptSlots
	t.Cleanup(func() { kerberosAcceptSlots = saved })
	h := Handlers{WindowsDomain: DomainSettings{SPN: "HTTP/erp.example.org", Realm: "EXAMPLE.ORG", Keytab: filepath.Join(t.TempDir(), "missing.keytab")}}
	login := func() <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			req := httptest.NewRequest(http.MethodGet, "https://erp.example.org/auth/windows", nil).WithContext(t.Context())
			req.Header.Set("X-OneBase-Windows", "1")
			req.Header.Set("Authorization", "Negotiate "+base64.StdEncoding.EncodeToString([]byte("test token")))
			rec := httptest.NewRecorder()
			h.WindowsLogin(rec, req)
			done <- rec
		}()
		return done
	}

	// Проверка освобождается, пока вход ждёт: до помощника он доходит.
	kerberosAcceptSlots = newAcceptSlots(1, 1, time.Minute)
	logs := captureSlotWarnings(t)
	busy, err := kerberosAcceptSlots.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := login()
	waitQueued(t, kerberosAcceptSlots, 1)
	busy()
	if rec := <-done; rec.Code != http.StatusForbidden {
		t.Fatalf("login with missing keytab: HTTP %d", rec.Code)
	}
	if warnings := logs.busy(); len(warnings) != 0 {
		t.Fatalf("login that got a released check was rejected as busy: %v", warnings)
	}

	// Проверка так и не освободилась: отказ после ожидания и предупреждение.
	kerberosAcceptSlots = newAcceptSlots(1, 1, 20*time.Millisecond)
	busy, err = kerberosAcceptSlots.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer busy()
	if rec := <-login(); rec.Code != http.StatusForbidden || rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("login without a free check: HTTP %d, headers %v", rec.Code, rec.Header())
	}
	if warnings := logs.busy(); len(warnings) != 1 {
		t.Fatalf("busy rejection warnings: %d, want 1", len(warnings))
	}
}
