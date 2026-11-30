package metadata

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadChartOffBalance(t *testing.T) {
	file := filepath.Join(t.TempDir(), "accounts.yaml")
	const chart = `name: Main
accounts:
  - {code: "004", name: Commission, off_balance: true}
  - {code: "004.01", name: Goods, parent: "004"}
  - {code: "51", name: Bank, off_balance: false}
`
	if err := os.WriteFile(file, []byte(chart), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadChartOfAccountsFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Accounts) != 3 || !got.Accounts[0].OffBalance || got.Accounts[1].OffBalance || got.Accounts[2].OffBalance {
		t.Fatalf("off_balance applies only to explicitly marked accounts: %+v", got.Accounts)
	}
}
