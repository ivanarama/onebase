package expreval

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/compose"
)

// Формулы компоновки видят показатели по тем же именам, что sort, conditional и
// chart: имя поля — первый объявленный показатель этого поля, заголовок — свой
// показатель. Формула, ссылающаяся на заголовок вычисляемого показателя,
// объявленного ниже, вычисляется после него.
func TestComposeFormulaAddressesMeasureByTitle(t *testing.T) {
	rows := []compose.Row{
		{"Товар": "Стол", "Количество": "10"},
		{"Товар": "Стол", "Количество": "30"},
	}
	spec := report.Composition{
		Groupings: []string{"Товар"},
		Measures: []report.Measure{
			{Field: "Количество", Agg: "sum", Title: "СуммаКол"},
			{Field: "Количество", Agg: "avg", Title: "СреднееКол"},
			{Field: "Итог", Expr: "Разница * 2"},
			{Field: "Р", Title: "Разница", Expr: "СуммаКол - СреднееКол"},
			{Field: "ПоПолю", Expr: "Количество"},
		},
		Totals: report.Totals{Grand: true},
	}
	res, err := compose.Compose(rows, spec, New(interpreter.New(), DefaultProfile()))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("формулы по заголовкам не должны давать предупреждений: %v", res.Warnings)
	}
	if len(res.Groups) != 1 {
		t.Fatalf("групп %d, ждали 1", len(res.Groups))
	}
	// Сумма 40, среднее 20; Разница = 40 − 20; Итог = Разница × 2;
	// ПоПолю — имя поля, то есть сумма.
	want := []string{"40", "20", "40", "20", "40"}
	for name, values := range map[string][]any{"группа": res.Groups[0].MeasureValues, "итог": res.GrandValues} {
		if len(values) != len(want) {
			t.Fatalf("%s: значений %d, ждали %d: %v", name, len(values), len(want), values)
		}
		for i, w := range want {
			d, ok := compose.ExportToDecimal(values[i])
			if !ok || !d.Equal(decimal.RequireFromString(w)) {
				t.Errorf("%s: показатель %d (%s) = %v, ждали %s", name, i, spec.Measures[i].Field, values[i], w)
			}
		}
	}
}
