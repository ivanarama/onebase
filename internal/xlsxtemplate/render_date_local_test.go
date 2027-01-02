package xlsxtemplate

import (
	"bytes"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/printform"
	"github.com/xuri/excelize/v2"
)

// excelize пишет в ячейку стенные часы той зоны, в которой пришло значение, а
// SQLite отдаёт дату в UTC: местная полночь попадала в книгу вчерашним вечером.
func TestRenderBytesWritesDateInLocalTime(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("UTC+5", 5*60*60)
	t.Cleanup(func() { time.Local = saved })

	f := excelize.NewFile()
	for axis, text := range map[string]string{"A1": "{{Дата}}", "A2": "от {{Дата | date}}"} {
		if err := f.SetCellStr("Sheet1", axis, text); err != nil {
			t.Fatal(err)
		}
	}
	var input bytes.Buffer
	if err := f.Write(&input); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	result, err := RenderBytes(input.Bytes(), &printform.RenderContext{
		Document: map[string]any{"Дата": time.Date(2026, 12, 28, 19, 0, 0, 0, time.UTC)},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := excelize.OpenReader(bytes.NewReader(result))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	// 46385 — порядковый номер 29.12.2026 в Excel; дробная часть — время суток.
	raw, err := out.GetCellValue("Sheet1", "A1", excelize.Options{RawCellValue: true})
	if err != nil || raw != "46385" {
		t.Errorf("A1 = %q, %v; ждали 46385 (29.12.2026 00:00)", raw, err)
	}
	if text, err := out.GetCellValue("Sheet1", "A2"); err != nil || text != "от 29.12.2026" {
		t.Errorf("A2 = %q, %v", text, err)
	}
}
