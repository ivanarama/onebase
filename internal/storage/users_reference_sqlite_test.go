package storage_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestUsersHeaderEvolutionMatrix(t *testing.T) {
	for _, mode := range []string{"added", "without-id", "retype", "rename"} {
		t.Run(mode, func(t *testing.T) {
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				repo, owner := usersHeaderAccounts(t, db)
				ctx := t.Context()
				e, before := usersHeaderEntity(), usersHeaderEntity()
				if mode == "without-id" {
					for i := range e.Fields {
						e.Fields[i].ID = ""
						before.Fields[i].ID = ""
					}
				}
				if mode == "rename" || mode == "retype" {
					before.Fields[1].Type, before.Fields[1].RefEntity = metadata.FieldTypeString, ""
					if mode == "rename" {
						before.Fields[1].Name = "Previous"
					}
				} else {
					before.Fields = before.Fields[:1]
				}
				require.NoError(t, db.Migrate(ctx, []*metadata.Entity{before}))
				id := uuid.New()
				fields := map[string]any{"Title": "old"}
				if len(before.Fields) > 1 {
					fields[before.Fields[1].Name] = owner
				}
				require.NoError(t, db.Upsert(ctx, e.Name, id, fields, before))
				for range 2 {
					require.NoError(t, db.Migrate(ctx, []*metadata.Entity{e}))
				}
				var author *string
				require.NoError(t, db.QueryRow(ctx, "SELECT author_id FROM userheader WHERE title='old'").Scan(&author))
				if len(before.Fields) > 1 {
					require.Equal(t, &owner, author)
				} else {
					require.Nil(t, author)
				}
				_, err := db.Exec(ctx, "DELETE FROM userheader WHERE title='old'")
				require.NoError(t, err)
				usersHeaderProtection(t, db, e, repo, owner)
			})
		})
	}
}

func TestUsersHeaderSQLiteRebuild(t *testing.T) {
	for _, mode := range []string{"legacy", "nested", "late-ddl", "broken", "empty", "incompatible", "cancel", "unrelated-violation"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "users.db")
			open := func() *storage.DB {
				db, err := storage.ConnectSQLite(ctx, path)
				require.NoError(t, err)
				t.Cleanup(db.Close)
				return db
			}
			db := open()
			require.NoError(t, db.EnsureServiceSchema(ctx))
			_, owner := usersHeaderAccounts(t, db)
			e := usersHeaderEntity()
			e.TableParts = []metadata.TablePart{{Name: "Lines"}}
			exec := func(q string, args ...any) { _, err := db.Exec(ctx, q, args...); require.NoError(t, err) }
			scalar := func(conn *storage.DB, q string) string {
				var v string
				require.NoError(t, conn.QueryRow(ctx, q).Scan(&v))
				return v
			}
			ref := ""
			if mode == "incompatible" {
				ref = " REFERENCES _users(id) ON DELETE CASCADE"
			}
			exec(`CREATE TABLE userheader(id TEXT PRIMARY KEY,title TEXT,author_id TEXT` + ref + `,
    parent TEXT REFERENCES userheader(id) ON DELETE CASCADE,
    orphan TEXT NOT NULL DEFAULT 'a),b' CHECK(length(orphan)>0), UNIQUE(title,orphan))`)
			exec("CREATE UNIQUE INDEX ext ON userheader(title) WHERE title IS NOT NULL")
			exec("CREATE TABLE log(value TEXT)")
			exec("CREATE TRIGGER audit AFTER UPDATE ON userheader BEGIN INSERT INTO log VALUES(new.orphan); END")
			exec("CREATE TABLE inbound(parent TEXT REFERENCES userheader(id) ON DELETE CASCADE)")
			exec(storage.CreateTablePartSQL(db.Dialect(), e, e.TableParts[0]))
			value := owner
			if mode == "broken" {
				value = uuid.NewString()
			}
			if mode == "empty" {
				value = ""
			}
			exec("INSERT INTO userheader(rowid,id,title,author_id,parent) VALUES(42,'00000000-0000-4000-8000-000000000001','title',?,'00000000-0000-4000-8000-000000000001')", value)
			exec("INSERT INTO inbound VALUES('00000000-0000-4000-8000-000000000001')")
			exec("INSERT INTO userheader_lines(id,parent_id,строка) VALUES('child','00000000-0000-4000-8000-000000000001',1)")
			if mode == "late-ddl" {
				exec("CREATE VIEW dependent AS SELECT title FROM userheader")
			}
			if mode == "unrelated-violation" {
				exec("PRAGMA foreign_keys=OFF")
				exec("INSERT INTO inbound VALUES('missing')")
				exec("PRAGMA foreign_keys=ON")
			}
			const schema = "SELECT sql FROM sqlite_schema WHERE name='userheader'"
			before := scalar(db, schema)
			migrate := func(c context.Context) error { return db.Migrate(c, []*metadata.Entity{e}) }
			var err error
			switch mode {
			case "nested":
				err = db.WithTx(ctx, migrate)
			case "cancel":
				c, cancel := context.WithCancel(ctx)
				defer cancel()
				// The table-part warning runs after the header swap and before commit.
				exec("ALTER TABLE userheader_lines ADD COLUMN mismatch INTEGER")
				e.TableParts[0].Fields = []metadata.Field{{Name: "Mismatch", Type: metadata.FieldTypeString}}
				peer := open()
				_, err = peer.Exec(ctx, "PRAGMA busy_timeout=0")
				require.NoError(t, err)
				reached := false
				db.SetSchemaOptions(storage.SchemaOptions{Warn: func(w storage.SchemaTypeWarning) {
					if w.Table != "userheader_lines" {
						return
					}
					reached = true
					require.Equal(t, "1", scalar(peer, "PRAGMA foreign_keys"))
					_, writeErr := peer.Exec(ctx, "UPDATE userheader SET author_id='bad'")
					require.ErrorContains(t, writeErr, "SQLITE_BUSY")
					_, deleteErr := peer.Exec(ctx, "DELETE FROM _users WHERE id=?", owner)
					require.ErrorContains(t, deleteErr, "SQLITE_BUSY")
					cancel()
				}})
				err = migrate(c)
				require.True(t, reached)
			default:
				err = migrate(ctx)
			}
			if mode == "legacy" {
				require.NoError(t, err)
				after := scalar(db, schema)
				require.NotEqual(t, before, after)
				require.NoError(t, migrate(ctx))
				require.Equal(t, after, scalar(db, schema))
			} else {
				require.Error(t, err)
				if mode == "late-ddl" {
					require.ErrorContains(t, err, "dependent")
				}
				require.Equal(t, before, scalar(db, schema))
			}
			other := open()
			for _, conn := range []*storage.DB{db, other} {
				require.Equal(t, "1", scalar(conn, "PRAGMA foreign_keys"))
				require.Equal(t, value, scalar(conn, "SELECT author_id FROM userheader WHERE rowid=42 AND parent=id AND orphan='a),b'"))
				require.Equal(t, "00000000-0000-4000-8000-000000000001", scalar(conn, "SELECT parent FROM inbound WHERE parent='00000000-0000-4000-8000-000000000001'"))
				require.Equal(t, "child", scalar(conn, "SELECT id FROM userheader_lines WHERE parent_id='00000000-0000-4000-8000-000000000001'"))
				require.Equal(t, "1", scalar(conn, "SELECT count(*) FROM pragma_index_list('userheader') WHERE name='ext' AND partial AND \"unique\""))
				if mode == "legacy" {
					_, err := conn.Exec(ctx, "UPDATE userheader SET author_id='missing'")
					require.True(t, storage.IsForeignKeyViolation(err))
					_, err = conn.Exec(ctx, "DELETE FROM _users WHERE id=?", owner)
					require.True(t, storage.IsForeignKeyViolation(err))
				}
			}
			exec("UPDATE userheader SET title='changed'")
			require.Equal(t, "a),b", scalar(db, "SELECT value FROM log"))
		})
	}
}
