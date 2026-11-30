package backup

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/storage"
)

func TestUniversalRollupPostingLock(t *testing.T) {
	ctx := context.Background()
	src := newSQLite(t, "source")
	if err := src.EnsureRollupTable(ctx); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2026-02-10", "2025-12-01"} {
		if _, err := src.Exec(ctx, `INSERT INTO _rollup (id, cutoff, created_at) VALUES (?, ?, ?)`, date, date, date); err != nil {
			t.Fatal(err)
		}
	}
	custom := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		lock   time.Time
		legacy bool
		want   string
	}{
		{"explicit", custom, false, "2026-03-01"},
		{"explicitly-cleared", time.Time{}, false, ""},
		{"old-archive", time.Time{}, true, "2026-02-10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := src.SavePostingLockDate(ctx, tc.lock); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := ExportUniversal(ctx, src, "file", testConfigDir(t), "", "test", &buf); err != nil {
				t.Fatal(err)
			}
			archive := buf.Bytes()
			if tc.legacy {
				// Older v2 META files did not promise the presence of the lock setting.
				archive = replaceZipEntryForExternalObjectTest(t, archive, "META.txt", []byte("onebase_full_export\nversion=2\nformat=universal\n"))
			}
			for _, mode := range []ExchangeRestoreMode{ExchangeRestoreClone, ExchangeRestoreDisasterRecovery} {
				t.Run(string(mode), func(t *testing.T) {
					dst := newSQLite(t, "restore")
					if err := dst.SavePostingLockDate(ctx, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
						t.Fatal(err)
					}
					if _, err := ImportUniversalWithOptions(ctx, dst, "file", t.TempDir(), "", bytes.NewReader(archive), int64(len(archive)), ImportOptions{ExchangeMode: mode}); err != nil {
						t.Fatal(err)
					}
					lock, ok := dst.GetPostingLockDate(ctx)
					if ok != (tc.want != "") || ok && lock.Format(time.DateOnly) != tc.want {
						t.Fatalf("lock = %v, present %t; want %q", lock, ok, tc.want)
					}
					if ok && !storage.PostingFrozen(lock, time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)) {
						t.Fatal("January receipt can be reposted")
					}
				})
			}
		})
	}
}
