package ui

import (
	"strings"
	"testing"

	reportpkg "github.com/ivantit66/onebase/internal/report"
)

func TestReportActionsAfterSettings(t *testing.T) {
	rep := &reportpkg.Report{
		Name:   "Search",
		Params: []reportpkg.Param{{Name: "Filter", Type: "string"}},
	}
	data := map[string]any{
		"Report":             rep,
		"ReportParams":       []reportParamUI{{Name: "Filter"}},
		"ParamValues":        map[string]any{"Filter": "retained"},
		"ReportCols":         []string{"ReportRow"},
		"ReportSettingsJSON": "{}",
		"Cols":               []string{"ReportRow"},
		"Rows":               []map[string]any{{"ReportRow": "rendered"}},
		"Cfg":                Config{},
		"Lang":               "ru",
	}
	render := func() string {
		t.Helper()
		var out strings.Builder
		if err := tmpl.ExecuteTemplate(&out, "page-report", data); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	out := render()
	previous := -1
	for _, want := range []string{
		`href="/ui/export-jobs"`, `data-block="params"`, `value="retained"`,
		`data-block="settings"`, `data-ob-report-actions`, `onclick="window.print()"`, `<td>rendered</td>`,
	} {
		position := strings.Index(out, want)
		if position <= previous {
			t.Fatalf("missing or misplaced %s", want)
		}
		previous = position
	}
	for _, format := range []string{"excel", "pdf"} {
		url := `/ui/report/search/export/` + format + `?Filter=retained`
		if strings.Count(out, url) != 1 {
			t.Fatalf("expected one background export link with submitted parameters: %s", url)
		}
	}
	delete(data, "Rows")
	delete(data, "Cols")
	if strings.Contains(render(), `data-ob-report-actions`) {
		t.Fatal("actions appeared before there was a result")
	}
}
