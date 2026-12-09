package launcher

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/backup"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/userdata"
)

// После смены регистра имени вида (Product → PRODUCT) новые вложения
// записываются владельцем PRODUCT. На регистронезависимой ФС (Windows,
// macOS) их файл попадает в уже существующий каталог Product/, и полная
// выгрузка отказывала: путь в метаданных и на диске различались регистром.
// Чтение вложения через метаданные при этом работает — ФС сама находит файл.
// На Linux каталоги разные, и тест зелёный по построению.
func TestBackupFullExportAfterOwnerCaseRename(t *testing.T) {
	// Каталог файлов SQLite-базы берётся из userdata: уводим его во временный.
	t.Setenv(userdata.PortableRootEnv, t.TempDir())
	h, b := universalExportHandler(t, true)

	ctx := context.Background()
	db, err := storage.ConnectSQLite(ctx, b.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureAttachmentTable(ctx); err != nil {
		db.Close()
		t.Fatal(err)
	}
	owner := uuid.New()
	ids := map[string]uuid.UUID{}
	// Тот же путь записи, что у UI, REST v2 и DSL ПрисоединитьФайл: имя
	// владельца — текущее entity.Name. Первое — до смены регистра, второе — после.
	for _, name := range []string{"Product", "PRODUCT"} {
		a, err := db.UploadAttachment(ctx, "catalog", name, owner, name+".txt", "text/plain", "tester",
			strings.NewReader("content of "+name), 1024)
		if err != nil {
			db.Close()
			t.Fatalf("upload as %s: %v", name, err)
		}
		ids[name] = a.ID
	}
	db.Close()

	rec := postUniversalExport(t, h, b)
	if rec.Code != http.StatusOK {
		t.Fatalf("full export after case-only rename: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Архив раскладывает файлы по владельцу из метаданных — ровно так, как его
	// сняли бы на Linux. Иначе файл из Product/ с владельцем PRODUCT не нашёлся
	// бы после восстановления на регистрозависимой ФС.
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("response is not a ZIP: %v", err)
	}
	entries := map[string]bool{}
	for _, f := range zr.File {
		entries[f.Name] = true
	}
	for name, id := range ids {
		if want := "attachments/" + name + "/" + id.String(); !entries[want] {
			t.Errorf("archive has no %s; entries: %v", want, entries)
		}
	}
}

// Обратный путь: архив, снятый на Linux после той же смены регистра, держит
// вложения в двух каталогах — Product/ и PRODUCT/. На регистронезависимой ФС
// распаковка сливает их в один, и восстановление отказывало по той же
// побайтной сверке пути. Восстанавливаем через HTTP-маршрут лаунчера и читаем
// оба вложения штатным путём.
func TestBackupFullImportRestoresOwnerCaseRenamedArchive(t *testing.T) {
	t.Setenv(userdata.PortableRootEnv, t.TempDir())
	archive, owner, files := exportAttachmentArchive(t, "до переименования", "после переименования")
	// Так тот же архив выглядит, если его сняли на Linux после переименования:
	// второе вложение записано владельцем PRODUCT и лежит в своём каталоге.
	entries := withAttachmentOwner(t, archive, files[1].ID, "Product", "PRODUCT", true)

	h, b, targetPath := adoptedBase(t, "owner-case-restore", false)
	resp := postFullImport(t, h, b, entries)
	if errText, ok := resp["error"].(string); ok && errText != "" {
		t.Fatalf("restore of an archive with Product/ and PRODUCT/ failed: %s", errText)
	}

	ctx := context.Background()
	target, err := storage.ConnectSQLite(ctx, targetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	assertRestoredAttachment(t, target, files[0].ID, "Product", "до переименования")
	assertRestoredAttachment(t, target, files[1].ID, "PRODUCT", "после переименования")
	list, err := target.ListAttachments(ctx, "catalog", "PRODUCT", owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Errorf("restored object lists %d attachments, want 2", len(list))
	}
}

// Сверка пути не стала регистронезависимой. Файл в Product/ при владельце
// PRODUCT принимается только там, где путь из метаданных открывает этот самый
// файл. На регистрозависимой ФС путь PRODUCT/<id> ничего не находит, и архив,
// как и раньше, отвергается до восстановления: иначе после него вложение не
// открылось бы.
func TestBackupFullImportOwnerCaseMismatchFollowsFilesystem(t *testing.T) {
	t.Setenv(userdata.PortableRootEnv, t.TempDir())
	archive, _, files := exportAttachmentArchive(t, "содержимое")
	entries := withAttachmentOwner(t, archive, files[0].ID, "Product", "PRODUCT", false)

	h, b, targetPath := adoptedBase(t, "owner-case-mismatch", false)
	resp := postFullImport(t, h, b, entries)
	errText, _ := resp["error"].(string)
	if !caseInsensitiveFS(t) {
		if !strings.Contains(errText, "casing mismatch") {
			t.Fatalf("case-sensitive filesystem accepted PRODUCT metadata for a file in Product/: %v", resp)
		}
		return
	}
	if errText != "" {
		t.Fatalf("case-insensitive filesystem rejected a file its metadata path opens: %s", errText)
	}
	target, err := storage.ConnectSQLite(context.Background(), targetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	assertRestoredAttachment(t, target, files[0].ID, "PRODUCT", "содержимое")
}

// exportAttachmentArchive снимает universal-архив базы, в которой у одного
// элемента справочника Product есть вложения с данным содержимым.
func exportAttachmentArchive(t *testing.T, contents ...string) ([]byte, uuid.UUID, []storage.Attachment) {
	t.Helper()
	ctx := context.Background()
	source, err := storage.ConnectSQLite(ctx, filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := source.EnsureAttachmentTable(ctx); err != nil {
		t.Fatal(err)
	}
	owner := uuid.New()
	var files []storage.Attachment
	for i, content := range contents {
		a, err := source.UploadAttachment(ctx, "catalog", "Product", owner, fmt.Sprintf("file%d.txt", i),
			"text/plain", "tester", strings.NewReader(content), 1024)
		if err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
		files = append(files, a)
	}
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "app.yaml"), []byte("name: Owner case restore\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := backup.ExportUniversal(ctx, source, "file", configDir, source.FilesDir(), "source", &archive); err != nil {
		t.Fatalf("ExportUniversal: %v", err)
	}
	return archive.Bytes(), owner, files
}

// withAttachmentOwner переносит вложение id к владельцу newOwner: меняет
// owner_name его строки в system/_attachments.jsonl, а с moveFile — и путь
// его файла в архиве.
func withAttachmentOwner(t *testing.T, archive []byte, id uuid.UUID, oldOwner, newOwner string, moveFile bool) []fullImportTestEntry {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatalf("open universal archive: %v", err)
	}
	oldFile := "attachments/" + oldOwner + "/" + id.String()
	var entries []fullImportTestEntry
	foundFile, movedRow := false, false
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, readErr := io.ReadAll(r)
		closeErr := r.Close()
		if readErr != nil || closeErr != nil {
			t.Fatalf("read %s: %v / %v", f.Name, readErr, closeErr)
		}
		name := f.Name
		switch name {
		case oldFile:
			foundFile = true
			if moveFile {
				name = "attachments/" + newOwner + "/" + id.String()
			}
		case "system/_attachments.jsonl":
			lines := strings.Split(string(data), "\n")
			for i := 1; i < len(lines); i++ {
				if !strings.Contains(lines[i], id.String()) {
					continue
				}
				var row map[string]json.RawMessage
				if err := json.Unmarshal([]byte(lines[i]), &row); err != nil {
					t.Fatalf("attachment row: %v", err)
				}
				row["owner_name"], _ = json.Marshal(newOwner)
				patched, err := json.Marshal(row)
				if err != nil {
					t.Fatal(err)
				}
				lines[i] = string(patched)
				movedRow = true
			}
			data = []byte(strings.Join(lines, "\n"))
		}
		entries = append(entries, fullImportTestEntry{name: name, data: data})
	}
	if !foundFile || !movedRow {
		t.Fatalf("archive has no attachment %s to move (file %t, row %t)", id, foundFile, movedRow)
	}
	return entries
}

// assertRestoredAttachment открывает вложение восстановленной базы штатным
// путём (по владельцу из метаданных) и сверяет владельца и содержимое.
func assertRestoredAttachment(t *testing.T, db *storage.DB, id uuid.UUID, owner, content string) {
	t.Helper()
	r, a, err := db.OpenAttachment(context.Background(), id)
	if err != nil {
		t.Fatalf("open restored attachment %s: %v", owner, err)
	}
	data, readErr := io.ReadAll(r)
	closeErr := r.Close()
	if readErr != nil || closeErr != nil {
		t.Fatalf("read restored attachment %s: %v / %v", owner, readErr, closeErr)
	}
	if a.OwnerName != owner || string(data) != content {
		t.Errorf("restored attachment: owner=%q content=%q, want %q %q", a.OwnerName, data, owner, content)
	}
}

// caseInsensitiveFS сообщает, что ФС временного каталога, куда распаковывается
// архив, не различает регистр имён (Windows, macOS по умолчанию).
func caseInsensitiveFS(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	return err == nil
}
