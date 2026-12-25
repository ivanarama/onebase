package storage_test

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/userdata"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresFilesRootBeforeDial(t *testing.T) {
	t.Setenv(userdata.PortableRootEnv, "")
	t.Setenv("ONEBASE_FILES_DIR", "")
	home := filepath.Join(t.TempDir(), "missing")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const dsn = "postgres://onebase:secret@127.0.0.1:1/app"
	if _, err := storage.Connect(t.Context(), dsn); err == nil || strings.Contains(err.Error(), "ONEBASE_FILES_DIR") {
		t.Fatalf("expected connection failure, got %v", err)
	}
	for _, opts := range []storage.ConnectOptions{{FilesDir: "relative"}, {}} {
		t.Setenv("ONEBASE_FILES_DIR", "relative")
		if _, err := storage.ConnectWithOptions(t.Context(), dsn, opts); err == nil || !strings.Contains(err.Error(), "absolute") {
			t.Fatalf("relative root: %v", err)
		}
	}
}

func TestPostgresFilesRoot(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	t.Setenv(userdata.PortableRootEnv, "")
	t.Setenv("ONEBASE_FILES_DIR", "")
	home := filepath.Join(t.TempDir(), "missing")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := storage.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	for _, entry := range []string{"Connect", "ConnectWithPool", "ConnectWithSchema"} {
		t.Run(entry, func(t *testing.T) {
			schema := storage.NewEphemeralSchemaName()
			if err := admin.CreateSchema(ctx, schema); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := admin.DropSchemaCascade(ctx, schema); err != nil {
					t.Error(err)
				}
			}()
			scoped := dsn + " search_path=" + schema + ",public"
			if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
				u, err := url.Parse(dsn)
				if err != nil {
					t.Fatal(err)
				}
				q := u.Query()
				q.Set("search_path", schema+",public")
				u.RawQuery = q.Encode()
				scoped = u.String()
			}
			var db *storage.DB
			var err error
			switch entry {
			case "Connect":
				db, err = storage.Connect(ctx, scoped)
			case "ConnectWithPool":
				db, err = storage.ConnectWithPool(ctx, scoped, storage.PoolConfig{MaxConns: 3})
			case "ConnectWithSchema":
				db, err = storage.ConnectWithSchema(ctx, dsn, schema)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var current string
			if err = db.QueryRow(ctx, "select current_schema()").Scan(&current); err != nil || current != schema {
				t.Fatalf("schema %q: %v", current, err)
			}
			if err = db.EnsureBlobTable(ctx); err != nil {
				t.Fatal(err)
			}
			if err = db.EnsureAttachmentTable(ctx); err != nil {
				t.Fatal(err)
			}
			db.SetBlobStore(&filesGuardStore{objects: map[string][]byte{}}, "files")
			root := t.TempDir()
			t.Setenv("ONEBASE_FILES_DIR", root)
			for _, mode := range []string{storage.FileStorageDB, storage.FileStorageS3} {
				if err = db.SaveFileStorageMode(ctx, mode); err != nil {
					t.Fatal(err)
				}
				b, err := db.PutBlob(ctx, "image/png", strings.NewReader("payload"), 100, storage.BlobOwner{})
				if err != nil {
					t.Fatal(err)
				}
				_, r, err := db.OpenBlob(ctx, b.ID)
				filesGuardRead(t, r, err)
				if err = db.DeleteBlob(ctx, b.ID); err != nil {
					t.Fatal(err)
				}
				a, err := db.UploadAttachment(ctx, "catalog", "Items", uuid.New(), "a.txt", "text/plain", "", strings.NewReader("payload"), 100)
				if mode == storage.FileStorageDB {
					if err == nil || !strings.Contains(err.Error(), "ONEBASE_FILES_DIR") || filesGuardCount(t, db, "_attachments") != 0 {
						t.Fatalf("unguarded upload: %v", err)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					ar, _, err := db.OpenAttachment(ctx, a.ID)
					filesGuardRead(t, ar, err)
					if err = db.DeleteAttachment(ctx, a.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err = os.Stat(home); !os.IsNotExist(err) {
				t.Fatalf("home created: %v", err)
			}
			open := func(path string) *storage.DB {
				h, err := storage.ConnectWithOptions(ctx, dsn, storage.ConnectOptions{Schema: schema, FilesDir: path})
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			env := open("")
			defer env.Close()
			if got, err := env.RequireFilesDir(); err != nil || got != root {
				t.Fatalf("env %q: %v", got, err)
			}
			t.Setenv("ONEBASE_FILES_DIR", "relative")
			pinned := open(filepath.Join(root, "pinned"))
			defer pinned.Close()
			if err = pinned.SaveFileStorageMode(ctx, storage.FileStorageDisk); err != nil {
				t.Fatal(err)
			}
			b, err := pinned.PutBlob(ctx, "image/png", strings.NewReader("payload"), 100, storage.BlobOwner{})
			if err != nil {
				t.Fatal(err)
			}
			if err = db.SaveFileStorageMode(ctx, storage.FileStorageS3); err != nil {
				t.Fatal(err)
			}
			if _, _, err = db.OpenBlob(ctx, b.ID); err == nil {
				t.Fatal("opened disk blob without home")
			}
			if err = db.DeleteBlob(ctx, b.ID); err == nil || filesGuardCount(t, db, "_blobs") != 1 {
				t.Fatal("lost historical disk blob")
			}
			restored := open(filepath.Join(root, "pinned"))
			defer restored.Close()
			_, r, err := restored.OpenBlob(ctx, b.ID)
			filesGuardRead(t, r, err)
		})
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := admin.RequireFilesDir(); err != nil || got != filepath.Join(home, ".onebase", "files", cfg.ConnConfig.Database) {
		t.Fatalf("home layout %q: %v", got, err)
	}
}
