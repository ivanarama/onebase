package auth

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// syncBuffer — буфер журнала под мьютексом: slog пишет из обработчика запроса.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Помощник проверки билетов не настроен (keytab нет; на машине CI может не
// быть и python3-gssapi). При уровне журнала по умолчанию (Info) администратор
// видит причину отказа, а не одни ответы 403, и видит её один раз, а не на
// каждую попытку входа.
func TestLinuxKerberosHelperFaultVisibleAtDefaultLogLevel(t *testing.T) {
	captureHelperFaults(t) // чистый счётчик поломок
	var out syncBuffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo})))
	h := Handlers{WindowsDomain: DomainSettings{SPN: "HTTP/erp.example.org", Realm: "EXAMPLE.ORG", Keytab: filepath.Join(t.TempDir(), "missing.keytab")}}
	for range 2 {
		req := httptest.NewRequest(http.MethodGet, "https://erp.example.org/auth/windows", nil).WithContext(t.Context())
		req.Header.Set("X-OneBase-Windows", "1")
		req.Header.Set("Authorization", "Negotiate "+base64.StdEncoding.EncodeToString([]byte("test token")))
		rec := httptest.NewRecorder()
		h.WindowsLogin(rec, req)
		if rec.Code != http.StatusForbidden || rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("login with a broken verifier: HTTP %d, headers %v", rec.Code, rec.Header())
		}
	}
	log := out.String()
	if n := strings.Count(log, "помощник проверки билетов Kerberos не работает"); n != 1 {
		t.Fatalf("verifier fault records at Info: %d, want 1\n%s", n, log)
	}
	if !strings.Contains(log, "level=ERROR") || !strings.Contains(log, "вход через Kerberos:") {
		t.Fatalf("the record does not name the cause at Error level:\n%s", log)
	}
	if strings.Contains(log, "test token") || strings.Contains(log, base64.StdEncoding.EncodeToString([]byte("test token"))) {
		t.Fatal("the ticket leaked into the log")
	}
}
