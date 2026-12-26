package storage_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestAttachmentOwnerCaseAfterRename(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		filesGuardPrepare(t, db)
		ownerID := uuid.New()
		for _, item := range []struct{ kind, name string }{
			{"catalog", "Товар"}, {"catalog", "Другой"}, {"document", "Товар"},
		} {
			_, err := db.UploadAttachment(ctx, item.kind, item.name, ownerID, "invoice.txt", "text/plain", "tester", strings.NewReader(item.kind+item.name), 100)
			if err != nil {
				t.Fatal(err)
			}
		}
		files, err := db.ListAttachments(ctx, "catalog", "ТОВАР", ownerID)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 || files[0].OwnerName != "Товар" || files[0].OwnerKind != "catalog" {
			t.Fatalf("attachments after rename: %+v", files)
		}
		r, _, err := db.OpenAttachment(ctx, files[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		}()
		b, err := io.ReadAll(r)
		if err != nil || string(b) != "catalogТовар" {
			t.Fatalf("reading stored file: %q, %v", b, err)
		}
	})
}
