package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ivantit66/onebase/internal/project"
	querylang "github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/shopspring/decimal"
	"github.com/spf13/cobra"
)

var queryCmd = &cobra.Command{
	Use:   "query <текст запроса>",
	Short: "Выполнить read-only запрос OneBase headless",
	Long: `Компилирует запрос OneBase в SQL и выполняет его на выбранной базе.
Команда предназначена для быстрой проверки гипотез ИИ и разработчиком.
Разрешены только запросы, начинающиеся с ВЫБРАТЬ или SELECT.`,
	Args:          cobra.MaximumNArgs(1),
	RunE:          runQuery,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	addBaseFlags(queryCmd)
	queryCmd.Flags().String("file", "", "прочитать текст запроса из файла")
	queryCmd.Flags().String("params", "", "JSON-объект параметров &Имя")
	queryCmd.Flags().Int("limit", 100, "максимум строк результата; 0 = без усечения")
	queryCmd.Flags().Bool("json", false, "вывести результат в JSON")
	queryCmd.Flags().Bool("sql", false, "показать скомпилированный SQL")
	rootCmd.AddCommand(queryCmd)
}

type queryOutput struct {
	SQL     string              `json:"sql,omitempty"`
	Args    []any               `json:"args,omitempty"`
	Columns []string            `json:"columns"`
	Rows    []map[string]any    `json:"rows"`
	Count   int                 `json:"count"`
	Elapsed string              `json:"elapsed"`
	Sources []querySourceOutput `json:"sources,omitempty"`
}

type querySourceOutput struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

func runQuery(cmd *cobra.Command, args []string) error {
	bc, err := resolveBase(cmd)
	if err != nil {
		return err
	}
	defer bc.Cleanup()

	text, err := queryTextFromFlags(cmd, args)
	if err != nil {
		return err
	}
	text = stripOuterQuotes(strings.TrimSpace(text))
	if text == "" {
		return fmt.Errorf("пустой запрос")
	}
	if !isSelectQuery(text) {
		return fmt.Errorf("onebase query выполняет только read-only запросы ВЫБРАТЬ/SELECT")
	}
	params, err := queryParamsFromJSON(cmd, bc.DBType == "sqlite")
	if err != nil {
		return err
	}
	jsonOut, _ := cmd.Flags().GetBool("json")
	showSQL, _ := cmd.Flags().GetBool("sql")

	ctx := context.Background()
	db, err := bc.OpenDB(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	proj, err := project.Load(bc.Dir)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	defer proj.Close()

	compiled, err := querylang.Compile(text, querylang.CompileOpts{
		Params:      params,
		Entities:    proj.Entities,
		Registers:   proj.Registers,
		InfoRegs:    proj.InfoRegisters,
		AccountRegs: proj.AccountRegisters,
		Dialect:     db.Dialect(),
	})
	if err != nil {
		if showSQL {
			return fmt.Errorf("compile query: SQL ещё не построен: %w", err)
		}
		return fmt.Errorf("compile query: %w", err)
	}

	limit, _ := cmd.Flags().GetInt("limit")
	if limit > 0 {
		compiled.SQL = "SELECT * FROM (" + compiled.SQL + ") _onebase_q LIMIT " + fmt.Sprint(limit)
	}
	if showSQL && !jsonOut {
		outf("SQL:\n%s\nARGS: %v\n\n", compiled.SQL, compiled.Args)
	}
	start := time.Now()
	rows, cols, err := querylang.Run(ctx, db, &compiled)
	if err != nil {
		if showSQL && jsonOut {
			return fmt.Errorf("SQL:\n%s\nARGS: %v\n\n%w", compiled.SQL, compiled.Args, err)
		}
		return err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	if cols == nil {
		cols = []string{}
	}
	elapsed := time.Since(start).Round(time.Millisecond)

	out := queryOutput{
		Columns: cols,
		Rows:    rows,
		Count:   len(rows),
		Elapsed: elapsed.String(),
		Sources: toQuerySourceOutput(compiled.Sources),
	}
	if showSQL || jsonOut {
		out.SQL = compiled.SQL
		out.Args = append([]any(nil), compiled.Args...)
		for i, arg := range out.Args {
			if d, ok := arg.(decimal.Decimal); ok {
				out.Args[i] = json.Number(d.String())
			}
		}
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	printRowsText(cols, rows)
	outf("\n%d строк, %s\n", len(rows), elapsed)
	return nil
}

func toQuerySourceOutput(in []querylang.SourceRef) []querySourceOutput {
	if len(in) == 0 {
		return nil
	}
	out := make([]querySourceOutput, len(in))
	for i, src := range in {
		out[i] = querySourceOutput{Kind: src.Kind, Name: src.Name}
	}
	return out
}

func queryTextFromFlags(cmd *cobra.Command, args []string) (string, error) {
	path, _ := cmd.Flags().GetString("file")
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	if len(args) > 0 {
		return args[0], nil
	}
	if st, err := os.Stdin.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) == 0 {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		if len(strings.TrimSpace(string(data))) > 0 {
			return string(data), nil
		}
	}
	return "", fmt.Errorf("укажите текст запроса аргументом или через --file")
}

func queryParamsFromJSON(cmd *cobra.Command, sqlite bool) (map[string]any, error) {
	params, err := paramsFromJSONFlag(cmd, true)
	if err != nil {
		return nil, err
	}
	for name, value := range params {
		params[name], err = queryParamValue(value, sqlite)
		if err != nil {
			return nil, fmt.Errorf("--params.%s: %w", name, err)
		}
	}
	return params, nil
}

func paramsFromJSONFlag(cmd *cobra.Command, exact bool) (map[string]any, error) {
	raw, _ := cmd.Flags().GetString("params")
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var params map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	if exact {
		dec.UseNumber()
	}
	if err := dec.Decode(&params); err != nil {
		return nil, fmt.Errorf("--params должен быть JSON-объектом: %w", err)
	}
	if strings.Trim(raw[dec.InputOffset():], " \t\r\n") != "" || (exact && params == nil) {
		return nil, fmt.Errorf("--params должен содержать один JSON-объект")
	}
	return params, nil
}

func queryParamValue(value any, sqlite bool) (any, error) {
	switch v := value.(type) {
	case []any:
		for i, item := range v {
			n, err := queryParamValue(item, sqlite)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			v[i] = n
		}
		return v, nil
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, nil
		}
		d, err := storage.ParseJSONNumber(v)
		if err != nil {
			return nil, err
		}
		if d.IsInteger() {
			if d.LessThan(decimal.NewFromInt(math.MinInt64)) || d.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
				return nil, fmt.Errorf("целое вне диапазона int64")
			}
			return d.IntPart(), nil
		}
		if !sqlite {
			return d, nil
		}
		f, _ := d.Float64()
		if math.IsInf(f, 0) || !decimal.NewFromFloat(f).Equal(d) {
			return nil, fmt.Errorf("SQLite REAL не сохраняет точность дроби")
		}
		return f, nil
	default:
		return v, nil
	}
}

func isSelectQuery(text string) bool {
	up := strings.ToUpper(strings.TrimLeftFunc(text, func(r rune) bool {
		return r == '\ufeff' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}))
	return strings.HasPrefix(up, "ВЫБРАТЬ") || strings.HasPrefix(up, "SELECT")
}

func stripOuterQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func printRowsText(cols []string, rows []map[string]any) {
	if len(cols) == 0 && len(rows) > 0 {
		for k := range rows[0] {
			cols = append(cols, k)
		}
		sort.Strings(cols)
	}
	if len(cols) == 0 {
		return
	}
	outln(strings.Join(cols, "\t"))
	for _, row := range rows {
		vals := make([]string, len(cols))
		for i, col := range cols {
			vals[i] = formatCLIValue(row[col])
		}
		outln(strings.Join(vals, "\t"))
	}
}

func formatCLIValue(v any) string {
	switch t := v.(type) {
	case time.Time:
		return t.Format("2006-01-02 15:04:05")
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", t)
	}
}
