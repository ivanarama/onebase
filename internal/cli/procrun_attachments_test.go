package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
)

// Use the registered CLI handler and the real HTTP S3 client. Background
// contexts must not keep materialized copies alive after a processor returns.
func TestProcrunS3AttachmentCleanup(t *testing.T) {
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
	dbPath := filepath.Join(t.TempDir(), "attachments.db")
	db, err := storage.ConnectSQLite(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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
					return procrunCmd.RunE(procrunCommandFor(t, projectDir, dbPath, "Чтение"), nil)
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
}
