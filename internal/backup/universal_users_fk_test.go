package backup

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestImportUniversalUsersHeader(t *testing.T) {
	ctx := t.Context()
	config := filepath.Join("..", "..", "examples", "user-card")
	proj, err := project.Load(config)
	require.NoError(t, err)
	defer proj.Close()
	src := newSQLite(t, "source")
	require.NoError(t, src.EnsureServiceSchema(ctx))
	require.NoError(t, auth.NewRepo(src).EnsureSchema(ctx))
	require.NoError(t, src.Migrate(ctx, proj.Entities))
	owner := uuid.NewString()
	_, err = src.Exec(ctx, `INSERT INTO _users(id,login,password_hash,full_name,is_admin) VALUES (?,'owner','unused','',true)`, owner)
	require.NoError(t, err)
	_, err = src.Exec(ctx, `INSERT INTO "сотрудник"(id,"учётка_id") VALUES (?,?)`, uuid.NewString(), owner)
	require.NoError(t, err)
	var archive bytes.Buffer
	require.NoError(t, ExportUniversal(ctx, src, "file", config, "", "users", &archive))
	invalid := archiveWithMissingFKTarget(t, archive.Bytes(), owner, "сотрудник")
	dbtest.ForEachDialect(t, func(t *testing.T, dst *storage.DB) {
		require.NoError(t, auth.NewRepo(dst).EnsureSchema(ctx))
		out := filepath.Join(t.TempDir(), "project")
		if dst.IsSQLite() {
			_, err := ImportUniversal(ctx, dst, "file", out, "", bytes.NewReader(invalid), int64(len(invalid)))
			require.ErrorContains(t, err, "foreign_key_check")
			var enabled int
			require.NoError(t, dst.QueryRow(ctx, "PRAGMA foreign_keys").Scan(&enabled))
			require.Equal(t, 1, enabled)
		}
		for range 2 {
			_, err := ImportUniversal(ctx, dst, "file", out, "", bytes.NewReader(archive.Bytes()), int64(archive.Len()))
			require.NoError(t, err)
			var got string
			require.NoError(t, dst.QueryRow(ctx, `SELECT "учётка_id" FROM "сотрудник"`).Scan(&got))
			require.Equal(t, owner, got)
			_, err = dst.Exec(ctx, `INSERT INTO "сотрудник"(id,"учётка_id") VALUES (`+dst.Dialect().Placeholder(1)+","+dst.Dialect().Placeholder(2)+")", uuid.NewString(), uuid.NewString())
			require.True(t, storage.IsForeignKeyViolation(err), "missing user accepted or wrong error: %v", err)
		}
	})
}
