package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
)

// Use the registered CLI handler and the real HTTP S3 client. Background
// contexts must not keep materialized copies alive after a processor returns.
func TestProcrunS3AttachmentCleanup(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		if db.IsPostgres() {
			home := filepath.Join(t.TempDir(), "missing")
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("ONEBASE_FILES_DIR", "")
		}
		objects := map[string][]byte{}
		var mu sync.Mutex
		srv := fakeS3Server(objects, &mu)
		defer srv.Close()
		projectDir := t.TempDir()
		writeProcrunFixture(t, projectDir, "config/app.yaml", fmt.Sprintf(`name: attachment-cleanup
version: "1.0"
file_storage:
  s3:
    endpoint: %q
    bucket: bucket
    access_key: AKIA_TEST
    secret_key: secret
    use_ssl: false
    path_style: true
`, strings.TrimPrefix(srv.URL, "http://")))
		writeProcrunFixture(t, projectDir, "catalogs/Файлы.yaml", "name: Файлы\nfields:\n  - name: Наименование\n    type: string\n")
		writeProcrunFixture(t, projectDir, "processors/Чтение.yaml", "name: Чтение\n")
		if err := db.EnsureAttachmentTable(context.Background()); err != nil {
			t.Fatal(err)
		}
		cfg, err := project.LoadConfig(projectDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := applyFileStorageS3(db, cfg); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveFileStorageMode(context.Background(), storage.FileStorageS3); err != nil {
			t.Fatal(err)
		}
		a, err := db.UploadAttachment(context.Background(), "catalog", "Файлы", uuid.New(), "sample.txt", "text/plain", "test", bytes.NewBufferString("attachment bytes"), 1024)
		if err != nil {
			t.Fatal(err)
		}
		if db.IsPostgres() {
			if err := db.SaveNetworkEnabled(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			if err := db.EnsurePublicFilesSchema(t.Context()); err != nil {
				t.Fatal(err)
			}
			token, err := db.PublishAttachment(t.Context(), a.ID, storage.PublishOptions{})
			if err != nil {
				t.Fatal(err)
			}
			dsn, err := userReferenceCLICommand(t, db, projectDir, false).Flags().GetString("db")
			if err != nil {
				t.Fatal(err)
			}
			writeProcrunFixture(t, projectDir, "src/Чтение.proc.os", "Процедура Выполнить()\nКонецПроцедуры\n")
			base, _, stop := bootSmokeDatabase(t, projectDir, "", dsn)
			defer stop(t)
			resp, err := http.Get(base + "/pub/" + token)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil || resp.StatusCode != 200 || string(data) != "attachment bytes" {
				t.Fatalf("run S3: HTTP %d, %q, %v", resp.StatusCode, data, err)
			}
			stop(t)
		}
		// Keep the fixture DB handle open: cleanup must follow this execution's
		// lifetime, without closing an unrelated handle or canceling its readers.
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("error=%v", fail), func(t *testing.T) {
				for attempt := range 2 {
					body := fmt.Sprintf("Процедура Выполнить()\n    Путь = ПутьКВложению(%q);\n    Сообщить(Путь);\n    Сообщить(ПрочитатьФайл(Путь));\n", a.ID.String())
					if fail {
						body += "    ВызватьИсключение \"cleanup error control\";\n"
					}
					writeProcrunFixture(t, projectDir, "src/Чтение.proc.os", body+"КонецПроцедуры\n")
					tempRoot := t.TempDir()
					for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
						t.Setenv(key, tempRoot)
					}
					out, err := captureStdout(t, func() error {
						cmd := userReferenceCLICommand(t, db, projectDir, false)
						cmd.Flags().String("proc", "Чтение", "")
						cmd.Flags().StringArray("set", nil, "")
						cmd.Flags().StringArray("file", nil, "")
						return procrunCmd.RunE(cmd, nil)
					})
					if fail != (err != nil) || (fail && !strings.Contains(err.Error(), "cleanup error control")) {
						t.Fatalf("attempt %d: error=%v, want error=%v", attempt, err, fail)
					}
					if !strings.Contains(out, "onebase-attachments-") || !strings.Contains(out, a.ID.String()) || !strings.Contains(out, "attachment bytes") {
						t.Fatalf("materialization did not execute: %q", out)
					}
					entries, err := os.ReadDir(tempRoot)
					if err != nil || len(entries) != 0 {
						t.Fatalf("attempt %d: copies left after procrun: %v, %v", attempt, entries, err)
					}
				}
			})
		}
	})
}
