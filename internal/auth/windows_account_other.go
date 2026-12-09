//go:build !windows && !linux

package auth

import (
	"context"

	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
)

func (r *Repo) resolveWindowsAccount(context.Context, string) (string, string, error) {
	return "", "", i18nerr.New("эта ОС не поддерживает привязку учётной записи Windows")
}
