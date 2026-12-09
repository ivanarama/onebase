package compose

import (
	"testing"

	"github.com/ivantit66/onebase/internal/report"
)

// Заголовок показателя, совпавший с именем группировки, не перехватывает
// сортировку по группировке: до адресации по title такой ключ сортировал по
// ключу группы, и отчёт не должен поменять порядок.
func TestSortByGroupingNameKeepsGroupingWhenTitleCollides(t *testing.T) {
	rows := []Row{
		{"М": "А", "Сумма": "300"},
		{"М": "Б", "Сумма": "100"},
	}
	spec := report.Composition{
		Groupings: []string{"М"},
		Measures:  []report.Measure{{Field: "Сумма", Agg: "sum", Title: "М"}},
		Sort:      []report.SortKey{{Field: "М", Dir: "desc"}},
	}
	res, err := Compose(rows, spec, noEval{})
	if err != nil {
		t.Fatal(err)
	}
	if got := []any{res.Groups[0].Key, res.Groups[1].Key}; got[0] != "Б" || got[1] != "А" {
		t.Fatalf("сортировка по группировке «М» desc: %v, ждали [Б А]", got)
	}
}
