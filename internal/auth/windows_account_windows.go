package auth

import (
	"context"

	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"golang.org/x/sys/windows"
)

func (r *Repo) resolveWindowsAccount(_ context.Context, name string) (string, string, error) {
	sid, _, kind, err := windows.LookupSID("", name)
	if err != nil {
		return "", "", i18nerr.Wrapf(err, "не удалось найти учётную запись Windows")
	}
	if kind != windows.SidTypeUser {
		return "", "", i18nerr.New("для входа требуется учётная запись пользователя Windows")
	}
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return "", "", i18nerr.Wrapf(err, "не удалось определить имя пользователя Windows")
	}
	rawSID := sid.String()
	if rawSID == "" {
		return "", "", i18nerr.New("не удалось определить SID пользователя Windows")
	}
	return rawSID, domain + `\` + account, nil
}
