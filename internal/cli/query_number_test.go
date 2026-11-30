package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestQueryJSONNumberParameters(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		dir, _ := queryCommandFixture(t)
		cmd := userReferenceCLICommand(t, db, dir, false)
		args := []string{"query", "--project", dir, "--json"}
		for _, flag := range []string{"sqlite", "db"} {
			value, err := cmd.Flags().GetString(flag)
			if err != nil {
				t.Fatal(err)
			}
			if value != "" {
				args = append(args, "--"+flag, value)
			}
		}
		run := func(params, query string) (string, error) {
			return executeQueryCommand(t, append(append([]string{}, args...), "--params", params, query)...)
		}
		type numberCase struct{ input, argument, want string }
		cases := []numberCase{
			{"9007199254740993", "9007199254740993", "9007199254740993"},
			{"-9223372036854775808", "-9223372036854775808", "-9223372036854775808"},
			{"9223372036854775807", "9223372036854775807", "9223372036854775807"},
			{"9.007199254740993e15", "9007199254740993", "9007199254740993"},
			{"-1.25e-1", "-0.125", "-0.125"},
			{`"0017"`, `"0017"`, `"0017"`},
		}
		if !db.IsSQLite() {
			cases = append(cases, numberCase{"1234567890123456.78", "1234567890123456.78", "1234567890123456.78"})
		}
		for _, tc := range cases {
			out, err := run(`{"n":`+tc.input+"}\n", "ВЫБРАТЬ &n КАК value")
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Args []json.RawMessage
				Rows []map[string]json.RawMessage
			}
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Args) != 1 || len(result.Rows) != 1 {
				t.Fatalf("result for %s: %s", tc.input, out)
			}
			row := string(result.Rows[0]["value"])
			// NUMERIC rows in the existing PostgreSQL output use decimal.Decimal's JSON string.
			if !db.IsSQLite() && strings.Contains(tc.want, ".") {
				row = strings.Trim(row, "\"")
			}
			if string(result.Args[0]) != tc.argument || row != tc.want {
				t.Errorf("input %s: args %s, row %s", tc.input, result.Args[0], row)
			}
		}
		nullOut, err := run(`{"n":null}`, "ВЫБРАТЬ &n КАК value")
		if err != nil || !strings.Contains(nullOut, `"value": null`) {
			t.Errorf("NULL value: %s, %v", nullOut, err)
		}
		sql, err := run(`{"n":9007199254740993}`, "ВЫБРАТЬ &n - 9007199254740992 КАК difference")
		if err != nil || !strings.Contains(sql, `"difference": 1`) {
			t.Errorf("integer subtraction: %s, %v", sql, err)
		}
		listOut, err := run(`{"n":[9007199254740993,-3]}`, "ВЫБРАТЬ 1 КАК matched ГДЕ 9007199254740993 В (&n)")
		if err != nil || !strings.Contains(listOut, `"matched": 1`) || !strings.Contains(listOut, "9007199254740993") {
			t.Errorf("numeric list: %s, %v", listOut, err)
		}

		invalid := []string{`{"n":9223372036854775808}`, `{"n":-9223372036854775809}`, `{"n":1} {}`, "null"}
		if db.IsSQLite() {
			invalid = append(invalid, `{"n":1234567890123456.78}`)
		}
		for _, params := range invalid {
			if _, err := run(params, "ВЫБРАТЬ &n КАК value"); err == nil || !strings.Contains(err.Error(), "--params") {
				t.Errorf("expected --params error for %s, got %v", params, err)
			}
		}
	})
}
