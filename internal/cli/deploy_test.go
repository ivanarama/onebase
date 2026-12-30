package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/project"
)

func TestDeployDatabaseSelection(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example.invalid/env")
	require.NoError(t, deployCmd.ValidateRequiredFlags())
	cmd := &cobra.Command{}
	cmd.Flags().String("db", "", "")
	require.Equal(t, "postgres://example.invalid/env", explicitDSN(cmd))
	require.NoError(t, cmd.Flags().Set("db", "postgres://example.invalid/flag"))
	require.Equal(t, "postgres://example.invalid/flag", explicitDSN(cmd))
	require.NoError(t, cmd.Flags().Set("db", ""))
	t.Setenv("DATABASE_URL", "")
	require.Equal(t, "postgres://localhost/onebase", dsnFromFlags(cmd))
	// Invalid YAML stops execution before a connection even if the DSN guard regresses.
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "config"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config", "app.yaml"), []byte("name: ["), 0600))
	cmd.Flags().String("project", dir, "")
	for _, env := range []string{"", "   "} {
		t.Setenv("DATABASE_URL", env)
		err := runDeploy(cmd, nil)
		require.ErrorContains(t, err, "--db")
		require.ErrorContains(t, err, "DATABASE_URL")
	}
}

func TestDeployVersionMessage(t *testing.T) {
	tests := []struct {
		name     string
		dir      string
		explicit string
		cfg      *project.AppConfig
		want     string
	}{
		{
			name:     "explicit message wins",
			dir:      "/tmp/trade",
			explicit: "  release 2.0.0  ",
			cfg:      &project.AppConfig{Name: "Trade", Version: "1.0.0"},
			want:     "release 2.0.0",
		},
		{
			name: "app name and version",
			dir:  "/tmp/trade",
			cfg:  &project.AppConfig{Name: "Trade", Version: "1.4.0"},
			want: "release Trade 1.4.0",
		},
		{
			name: "version without name",
			dir:  "/tmp/trade",
			cfg:  &project.AppConfig{Version: "1.4.0"},
			want: "release 1.4.0",
		},
		{
			name: "name without version",
			dir:  "/tmp/trade",
			cfg:  &project.AppConfig{Name: "Trade"},
			want: "release Trade",
		},
		{
			name: "directory fallback",
			dir:  "/tmp/trade",
			want: "release trade",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deployVersionMessage(tt.dir, tt.explicit, tt.cfg); got != tt.want {
				t.Fatalf("deployVersionMessage() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDeployReleaseKeepsPriorVersionOnFailure(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		dir := t.TempDir()
		require.NoError(t, project.Scaffold(dir, "DeployTest"))
		const good = "name: Item\nfields:\n  - {name: Title, type: string}\n"
		item := filepath.Join(dir, "catalogs", "Item.yaml")
		require.NoError(t, os.WriteFile(item, []byte(good), 0o600))
		repo := configdb.New(db)
		require.NoError(t, repo.EnsureSchema(ctx))
		first, err := deployRelease(ctx, db, repo, dir, "one")
		require.NoError(t, err)
		assertOriginal := func(t *testing.T) {
			t.Helper()
			versions, err := repo.ListVersions(ctx, 0)
			require.NoError(t, err)
			require.Len(t, versions, 1)
			require.Equal(t, first.ID, versions[0].ID)
			restarted, err := project.LoadFromDB(ctx, repo)
			require.NoError(t, err)
			defer restarted.Close()
			require.Len(t, restarted.Entities, 1)
			require.Equal(t, "Item", restarted.Entities[0].Name)
			raw, found, err := repo.ReadFile(ctx, "catalogs/Item.yaml")
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, good, string(raw))
		}
		require.NoError(t, os.WriteFile(item, []byte("name: Item\nfields: ["), 0o600))
		_, err = deployRelease(ctx, db, repo, dir, "invalid")
		require.ErrorContains(t, err, "load project")
		assertOriginal(t)

		prior, err := project.LoadFromDB(ctx, repo)
		require.NoError(t, err)
		entity := prior.Entities[0]
		for i := 0; i < 2; i++ {
			require.NoError(t, db.Upsert(ctx, entity.Name, uuid.New(), map[string]any{"Title": "same"}, entity))
		}
		prior.Close()
		withIndex := good + "indexes:\n  - fields: [Title]\n    unique: true\n"
		require.NoError(t, os.WriteFile(item, []byte(withIndex), 0o600))
		_, err = deployRelease(ctx, db, repo, dir, "conflicting index")
		require.ErrorContains(t, err, "migrate entities")
		assertOriginal(t)
		var saved int
		require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM item WHERE title = 'same'").Scan(&saved))
		require.Equal(t, 2, saved)

		require.NoError(t, os.WriteFile(item, []byte(good), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "catalogs", "NewItem.yaml"), []byte("name: NewItem\n"), 0o600))
		_, err = db.Exec(ctx, "CREATE UNIQUE INDEX audit_release_message ON _config_versions(message)")
		require.NoError(t, err)
		_, err = deployRelease(ctx, db, repo, dir, "one")
		require.ErrorContains(t, err, "config version")
		assertOriginal(t)
		exists, err := db.TableExists(ctx, "newitem")
		require.NoError(t, err)
		require.False(t, exists)
		_, err = deployRelease(ctx, db, repo, dir, "two")
		require.NoError(t, err)
		exists, err = db.TableExists(ctx, "newitem")
		require.NoError(t, err)
		require.True(t, exists)
	})
}
