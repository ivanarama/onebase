package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/stretchr/testify/require"
)

func TestAdminCardPreservesTwoFactorAdminUntilHandover(t *testing.T) {
	s, current, ctx := passwordPolicyServer(t)
	repo := s.authRepo
	successor, err := repo.Create(ctx, "successor", "Successor-password-1", "", true)
	require.NoError(t, err)
	enroll := func(user *auth.User) {
		t.Helper()
		secret, err := auth.GenerateTOTPSecret()
		require.NoError(t, err)
		require.NoError(t, repo.EnableTOTP(ctx, user.ID, secret, 0))
	}
	enroll(current)
	require.NoError(t, repo.SaveAuthPolicy(ctx, auth.Policy{Require2FAAdmins: true}))
	session, err := repo.CreateSession(ctx, current.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	require.NoError(t, err)

	router := chi.NewRouter()
	s.Mount(router)
	disableFromCard := func(token string) string {
		t.Helper()
		actor, err := repo.LookupSessionKind(ctx, token, auth.SessionKindEnterprise)
		require.NoError(t, err)
		form := url.Values{"action": {"account_status"}, "disabled": {"1"}}
		req := noCreateRequest(ctx, actor, http.MethodPost, "/ui/admin/users/"+current.ID, nil, form)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, http.StatusOK, res.Code)
		return res.Body.String()
	}
	page := disableFromCard(session)
	require.Contains(t, page, "сначала подготовьте другого администратора, который сможет войти при действующей политике двухфакторной аутентификации")
	saved, err := repo.GetByID(ctx, current.ID)
	require.NoError(t, err)
	require.False(t, saved.Disabled)
	account, err := repo.LookupSessionKind(ctx, session, auth.SessionKindEnterprise)
	require.NoError(t, err)
	require.Equal(t, current.ID, account.ID)

	enroll(successor)
	successorSession, err := repo.CreateSession(ctx, successor.ID, auth.SessionMeta{Kind: auth.SessionKindEnterprise})
	require.NoError(t, err)
	page = disableFromCard(successorSession)
	require.Contains(t, page, "Состояние учётной записи сохранено")
	saved, err = repo.GetByID(ctx, current.ID)
	require.NoError(t, err)
	require.True(t, saved.Disabled)
	sessions, err := repo.ActiveSessions(ctx)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	require.Equal(t, successor.Login, sessions[0].Login)
	account, err = repo.LookupSessionKind(ctx, successorSession, auth.SessionKindEnterprise)
	require.NoError(t, err)
	require.Equal(t, successor.ID, account.ID)
}
