//go:build windows && webview

package launcher

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"

	webview "github.com/webview/webview_go"
)

//go:embed enterprise_logout.js
var enterpriseLogoutScript string

// installEnterpriseLogout is called only for a native Enterprise window. The
// window-scoped secret is injected into its trusted top-level document.
func installEnterpriseLogout(w webview.WebView, entryURL string) {
	target, err := url.Parse(entryURL)
	if err != nil || target.Host == "" || target.User != nil ||
		(target.Scheme != "https" && target.Scheme != "http") {
		return
	}
	origin := (&url.URL{Scheme: target.Scheme, Host: target.Host}).String()

	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		respondLog().Warn("не удалось настроить закрытие окна при выходе", "err", err)
		return
	}
	secret := hex.EncodeToString(random[:])
	if err := w.Bind("obNativeEnterpriseLogout", func(proof string) bool {
		if proof != secret {
			return false
		}
		hwnd := uintptr(w.Window())
		if hwnd == 0 {
			return false
		}
		ok, _, _ := procPostMessage.Call(hwnd, wmClose, 0, 0)
		return ok != 0
	}); err != nil {
		respondLog().Warn("не удалось настроить закрытие окна при выходе", "err", err)
		return
	}

	args, err := json.Marshal([]string{origin, secret})
	if err != nil {
		return
	}
	w.Init(strings.TrimSpace(enterpriseLogoutScript) + "(..." + string(args) + ");")
}
