package launcher

import (
	"encoding/json"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

// cfgErrorText достаёт поле error из JSON-ответа Конфигуратора.
func cfgErrorText(t *testing.T, body string) string {
	t.Helper()
	var reply struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		t.Fatalf("ответ не JSON: %v: %s", err, body)
	}
	return reply.Error
}

// Отказ в привязке учётной записи Windows приходит на языке интерфейса
// Конфигуратора, и заглушка поля ввода тоже переведена. Формат
// ДОМЕН\пользователь проверяется до обращения к ОС, поэтому UPN отклоняется
// одинаково на любой платформе.
func TestCfgAdminWindowsAccountRejectionFollowsInterfaceLanguage(t *testing.T) {
	t.Setenv("ONEBASE_PUBLIC_URL", "")
	t.Setenv("ONEBASE_WINDOWS_SPN", "")
	t.Setenv("ONEBASE_KRB5_REALM", "")
	t.Setenv("ONEBASE_KRB5_KEYTAB", "")
	f := newDomainConfigurator(t, "windows-binding-i18n")
	// На Ubuntu редактор привязки появляется только при настроенном домене.
	f.request(t, "settings/domain", f.adminToken, map[string]any{
		"public_url": "https://erp.example.test",
		"spn":        "HTTP/erp.example.test",
		"realm":      "EXAMPLE.TEST",
		"keytab":     "/etc/onebase/erp.keytab",
	}, http.StatusOK)

	upn := map[string]any{"id": f.operator.ID, "enabled": true, "account": "user@example.com"}
	for _, tc := range []struct{ lang, error, placeholder string }{
		{"en", `Enter the account as DOMAIN\user`, `placeholder="DOMAIN\user"`},
		{"ru", `укажите учётную запись в формате ДОМЕН\пользователь`, `placeholder="ДОМЕН\пользователь"`},
	} {
		f.acceptLanguage = tc.lang
		body := f.request(t, "users/windows-account", f.adminToken, upn, http.StatusBadRequest)
		if got := cfgErrorText(t, body); got != tc.error {
			t.Errorf("%s: отказ привязки UPN = %q, want %q", tc.lang, got, tc.error)
		}
		if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
			continue // редактора привязки на этой ОС нет
		}
		page := f.request(t, "users", f.adminToken, nil, http.StatusOK)
		if !strings.Contains(page, tc.placeholder) {
			t.Errorf("%s: в диалоге привязки нет заглушки %s", tc.lang, tc.placeholder)
		}
	}
}
