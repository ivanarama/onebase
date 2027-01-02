package sheet

import (
	"fmt"
	"strings"
	"testing"
)

func TestHTMLReportGroupingIndentsByLevel(t *testing.T) {
	d := NewDocument()
	cases := []struct {
		label string
		pad   int
	}{
		{"Направление", 6},
		{"Короткий тип", 22},
		{"Выезд", 38},
		{"Реклама", 76},
		{"Канал гораздо длиннее", 38},
		{"Другая реклама", 76},
		{"Другое направление", 6},
		{"Тип", 44},
		{"Итого", 0},
	}
	for row, c := range cases {
		d.SetCell(row, 0, c.label)
		d.GetCell(row, 0).Align = "center"
		d.GetCell(row, 0).ColSpan = 2
		d.SetCell(row, 2, "123")
		d.GetCell(row, 2).Align = "right"
		if row == 3 || row == 5 {
			d.GetCell(row, 0).Align = "left"
		}
	}
	d.Groups = []RowGroup{
		{Start: 0, HeaderEnd: 0, End: 5, Level: 1, Closed: true},
		{Start: 1, HeaderEnd: 1, End: 5, Level: 2, Closed: true},
		{Start: 2, HeaderEnd: 2, End: 3, Level: 3, Closed: true},
		{Start: 4, HeaderEnd: 4, End: 5, Level: 3, Closed: true},
		{Start: 6, HeaderEnd: 6, End: 7, Level: 1, Closed: true},
		{Start: 7, HeaderEnd: 7, End: 7, Level: 2, Closed: true},
	}
	rows := strings.Split(d.HTMLString(), "<tr")[1:]
	if len(rows) != len(cases) {
		t.Fatalf("got %d HTML rows, want %d", len(rows), len(cases))
	}
	for row, c := range cases {
		rendered, _, _ := strings.Cut(rows[row], "</tr>")
		padding := fmt.Sprintf("padding-inline-start:%dpx", c.pad)
		if c.pad > 0 && (!strings.Contains(rendered, padding) || !strings.Contains(rendered, "text-align:left")) {
			t.Errorf("row %d (%s): expected %s and left alignment: %s", row, c.label, padding, rendered)
		}
		if c.pad == 0 && strings.Contains(rendered, "padding-inline-start:") {
			t.Errorf("row %d outside groups was indented: %s", row, rendered)
		}
		if !strings.Contains(rendered, "<td style=\"text-align:right\">123</td>") {
			t.Errorf("row %d metric changed: %s", row, rendered)
		}
	}
	if d.GetCell(1, 0).Align != "center" {
		t.Fatal("HTML rendering mutated the stored cell alignment")
	}
}

func TestHTMLReportBordersUseCellColor(t *testing.T) {
	d := NewDocument()
	d.SetCell(0, 0, "")
	*d.GetCell(0, 0) = Cell{
		Border: "thin", BorderColor: "#ccc085",
		BorderTop: "thin", BorderBottom: "thin", BorderLeft: "thin", BorderRight: "none",
	}
	d.SetCell(0, 1, "Сумма")
	*d.GetCell(0, 1) = Cell{Text: "Сумма", Border: "thick", BorderColor: "#000"}
	d.SetCell(0, 2, "Таблица")
	*d.GetCell(0, 2) = Cell{Text: "Таблица", Border: "thin", BorderColor: "#ccc085"}
	html := d.HTMLString()
	for _, expected := range []string{
		"border-left:1px solid #ccc085;border-top:1px solid #ccc085;border-right:none;border-bottom:1px solid #ccc085",
		"border:2px solid #000",
		"border:1px solid #ccc085",
	} {
		if !strings.Contains(html, expected) {
			t.Errorf("missing %q", expected)
		}
	}
}
