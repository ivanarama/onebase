package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/spf13/cobra"
)

func TestRollupAuxAccountRequiresCommit(t *testing.T) {
	ctx := context.Background()
	dir, dbPath := queryCommandFixture(t)
	file := filepath.Join(dir, "registers", "stock.yaml")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("name: Stock\nresources:\n  - {name: Qty, type: number}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := storage.ConnectSQLite(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.MigrateRegisters(ctx, []*metadata.Register{{Name: "Stock", Resources: []metadata.Field{{Name: "Qty", Type: "number"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveRollupAuxAccount(ctx, "000"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		dry    bool
		answer string
		want   string
	}{
		{"preview", true, "", "000"}, {"decline", false, "n\n", "000"}, {"confirm", false, "y\n", "41"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			addBaseFlags(cmd)
			for key, v := range map[string]string{"project": dir, "sqlite": dbPath} {
				if err := cmd.Flags().Set(key, v); err != nil {
					t.Fatal(err)
				}
			}
			cmd.Flags().String("date", "2026-02-10", "")
			cmd.Flags().String("aux-account", "41", "")
			cmd.Flags().Bool("dry-run", tc.dry, "")
			cmd.SetIn(strings.NewReader(tc.answer))
			if err := runRollup(cmd, nil); err != nil {
				t.Fatal(err)
			}
			if got := db.GetRollupAuxAccount(ctx); got != tc.want {
				t.Fatalf("saved account %q, want %q", got, tc.want)
			}
		})
	}
}
