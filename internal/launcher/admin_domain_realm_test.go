package launcher

import (
	"net/http"
	"testing"
)

// Realm, введённый в Конфигураторе строчными, сохраняется заглавными: так он
// записан в keytab и в билетах домена, а помощник проверки билетов на Ubuntu
// сравнивает его с учётом регистра. Администратор видит в форме то значение,
// с которым будет работать вход.
func TestCfgAdminDomainSettingsSavesRealmUppercase(t *testing.T) {
	t.Setenv("ONEBASE_PUBLIC_URL", "")
	t.Setenv("ONEBASE_WINDOWS_SPN", "")
	t.Setenv("ONEBASE_KRB5_REALM", "")
	t.Setenv("ONEBASE_KRB5_KEYTAB", "")
	f := newDomainConfigurator(t, "domain-realm-case")
	f.request(t, "settings/domain", f.adminToken, map[string]any{
		"public_url": "https://erp.example.test",
		"spn":        "HTTP/erp.example.test",
		"realm":      "example.test",
		"keytab":     "/etc/onebase/erp.keytab",
	}, http.StatusOK)
	page := f.request(t, "settings", f.adminToken, nil, http.StatusOK)
	if got := browserSubmit(t, page, "/configurator/admin/settings/domain").Get("realm"); got != "EXAMPLE.TEST" {
		t.Fatalf("Configurator shows realm %q, want EXAMPLE.TEST", got)
	}
	settings, err := f.repo.EffectiveDomainSettings(t.Context())
	if err != nil || settings.Realm != "EXAMPLE.TEST" {
		t.Fatalf("effective realm = %q, err = %v", settings.Realm, err)
	}
}
