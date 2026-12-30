//go:build windows && webview

package launcher

import (
	"os"
	"os/exec"
	"strings"
)

// nativeIsolatedSupported: нативные WebView2-окна доступны в GUI-сборке под
// Windows (план 78, п. 4.2) — на них работает сам лаунчер, runtime заведомо есть.
func nativeIsolatedSupported() bool { return true }

// nativeIsolatedCommand строит запуск нативного окна: сам же exe
// (`onebase-gui window --url ...`). Непустой profileDir задаётся через
// ONEBASE_WEBVIEW_PROFILE (её читает наш патч webview.h в third_party/webview_go)
// — у изолированного окна свой каталог профиля WebView2, а значит свой
// cookie-jar. Пустой profileDir = ОБЩИЙ профиль (%APPDATA%\<exe>, как у самого
// лаунчера): переменную не задаём, окно делит сеанс с Предприятием — это путь
// кнопки «Предприятие».
func nativeIsolatedCommand(profileDir, url, baseID string) (*exec.Cmd, bool) {
	exe, err := os.Executable()
	if err != nil {
		return nil, false
	}
	// The Windows-login URL can include a single-use code. Keep it out of
	// the child command line and pass the base ID separately.
	args := []string{"window", "--url", "-", "--title", "onebase — Предприятие"}
	if baseID != "" {
		args = append(args, "--base", baseID)
	}
	cmd := exec.Command(exe, args...) //nolint:gosec // G204: executable from os.Executable, arguments for this CLI
	cmd.Stdin = strings.NewReader(url)
	cmd.Env = environmentWithout(os.Environ(), "ONEBASE_WEBVIEW_PROFILE")
	if profileDir != "" {
		cmd.Env = append(cmd.Env, "ONEBASE_WEBVIEW_PROFILE="+profileDir)
	}
	return cmd, true
}
