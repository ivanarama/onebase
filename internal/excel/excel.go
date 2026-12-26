package excel

import (
	"bytes"
	"fmt"
	"io"
	"time"

	"github.com/xuri/excelize/v2"

	oblog "github.com/ivantit66/onebase/internal/logging"
)

// closeBook освобождает временные файлы excelize. Книга к этому моменту уже
// сериализована, поэтому ошибка вторична — но не молчит.
func closeBook(f *excelize.File) {
	if err := f.Close(); err != nil {
		oblog.Component("excel").Debug("не удалось закрыть книгу excelize", "err", err)
	}
}

// ExportList builds an xlsx workbook from headers + rows and returns the raw bytes.
// Cells are formatted: dates → "ДД.ММ.ГГГГ", numbers → right-aligned.
func ExportList(cols []string, rows [][]any) ([]byte, error) {
	var out bytes.Buffer
	if err := WriteList(&out, cols, rows); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// listStyles registers the shared list-export cell styles on f and returns their
// IDs: bold frozen header, bordered data cell, and right-aligned number cell.
// Shared by ExportList and WriteList so both render identically.
// Ошибки NewStyle игнорируются намеренно: excelize возвращает при них нулевой
// идентификатор, то есть оформление по умолчанию. Последствие чисто
// косметическое — рамки и выравнивание, — и ронять из-за него готовую выгрузку
// было бы хуже, чем отдать её без разметки.
func listStyles(f *excelize.File) (bold, cell, num int) {
	bold, _ = f.NewStyle(&excelize.Style{
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"E2E8F0"}, Pattern: 1},
		Font:      &excelize.Font{Bold: true},
		Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "center", WrapText: true},
		Border: []excelize.Border{
			{Type: "left", Color: "CBD5E1", Style: 1},
			{Type: "right", Color: "CBD5E1", Style: 1},
			{Type: "top", Color: "CBD5E1", Style: 1},
			{Type: "bottom", Color: "CBD5E1", Style: 1},
		},
	})
	cell, _ = f.NewStyle(&excelize.Style{
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: false},
		Border: []excelize.Border{
			{Type: "left", Color: "E2E8F0", Style: 1},
			{Type: "right", Color: "E2E8F0", Style: 1},
			{Type: "top", Color: "E2E8F0", Style: 1},
			{Type: "bottom", Color: "E2E8F0", Style: 1},
		},
	})
	num, _ = f.NewStyle(&excelize.Style{
		Alignment: &excelize.Alignment{Horizontal: "right", Vertical: "top"},
		Border: []excelize.Border{
			{Type: "left", Color: "E2E8F0", Style: 1},
			{Type: "right", Color: "E2E8F0", Style: 1},
			{Type: "top", Color: "E2E8F0", Style: 1},
			{Type: "bottom", Color: "E2E8F0", Style: 1},
		},
	})
	return
}

// WriteList streams an xlsx workbook (headers + rows) straight to w with a
// StreamWriter, so neither the full cell model nor the finished file is held in
// memory by the exporter. ExportList buffers the ZIP when the caller needs bytes. Same
// visual result as ExportList (bold frozen header, bordered cells, right-aligned
// numbers, dd.mm.yyyy dates, approximate auto column width). Use it for large
// HTTP exports. rows is expected to already be in memory here, so scanning it for
// column widths costs time but not extra memory. План 111 (P2-3).
//
// StreamWriter requires ascending row order and column widths set before any
// row; SetRow errors surface before any bytes reach w, so a caller can still
// send an error status as long as it has not written to w yet.
func WriteList(w io.Writer, cols []string, rows [][]any) error {
	f := excelize.NewFile()
	defer closeBook(f)

	sheetName := "Лист1"
	if err := f.SetSheetName("Sheet1", sheetName); err != nil {
		return err
	}
	// StreamWriter serializes worksheet metadata at construction, before rows.
	if err := setListUsedRange(f, sheetName, cols, rows); err != nil {
		return err
	}
	boldStyle, cellStyle, numStyle := listStyles(f)

	sw, err := f.NewStreamWriter(sheetName)
	if err != nil {
		return err
	}

	// Column widths must be set before any row is written in stream mode.
	for ci, width := range listColumnWidths(cols, rows) {
		if err := sw.SetColWidth(ci+1, ci+1, width); err != nil {
			return err
		}
	}

	// Freeze the header row.
	if err := sw.SetPanes(&excelize.Panes{
		Freeze: true, Split: false, YSplit: 1,
		TopLeftCell: "A2", ActivePane: "bottomLeft",
	}); err != nil {
		return err
	}

	// Header row.
	header := make([]any, len(cols))
	for ci, col := range cols {
		header[ci] = excelize.Cell{StyleID: boldStyle, Value: col}
	}
	if err := sw.SetRow("A1", header, excelize.RowOpts{Height: 22}); err != nil {
		return err
	}

	// Data rows.
	for ri, row := range rows {
		cells := make([]any, len(row))
		for ci, val := range row {
			switch v := val.(type) {
			case time.Time:
				cells[ci] = excelize.Cell{StyleID: cellStyle, Value: v.Format("02.01.2006")}
			case float64, float32, int, int32, int64, uint, uint32, uint64:
				cells[ci] = excelize.Cell{StyleID: numStyle, Value: v}
			case nil:
				cells[ci] = excelize.Cell{StyleID: cellStyle, Value: ""}
			case string:
				cells[ci] = excelize.Cell{StyleID: cellStyle, Value: v}
			default:
				cells[ci] = excelize.Cell{StyleID: cellStyle, Value: fmt.Sprintf("%v", v)}
			}
		}
		cellRef, _ := excelize.CoordinatesToCellName(1, ri+2)
		if err := sw.SetRow(cellRef, cells, excelize.RowOpts{Height: 18}); err != nil {
			return err
		}
	}

	if err := sw.Flush(); err != nil {
		return err
	}
	return f.Write(w)
}

// Bounds include headers and every written value/style cell, including nils,
// ragged rows beyond the header width and empty styled tails. Row height alone
// does not create a used cell. Never infer the extent from non-empty text only.
const listLongestLineLimit = 64

func listColumnWidths(cols []string, rows [][]any) []float64 {
	lengths := make([]int, len(cols))
	for i, col := range cols {
		lengths[i] = longestListLine(col)
	}
	for _, row := range rows {
		for i, value := range row[:min(len(row), len(lengths))] {
			if lengths[i] < listLongestLineLimit {
				lengths[i] = max(lengths[i], listValueWidth(value))
			}
		}
	}
	widths := make([]float64, len(lengths))
	for i, length := range lengths {
		widths[i] = max(10, float64(length)*1.1+2)
	}
	return widths
}

func listValueWidth(value any) int {
	switch v := value.(type) {
	case time.Time:
		return len("02.01.2006")
	case nil:
		return 0
	case string:
		return longestListLine(v)
	default:
		return longestListLine(fmt.Sprint(v))
	}
}

func longestListLine(text string) int {
	line, longest := 0, 0
	for _, r := range text {
		switch r {
		case '\n':
			longest = max(longest, line)
			line = 0
		case '\r':
		case '\t':
			line += 4
		default:
			line++
		}
		if line >= listLongestLineLimit {
			return listLongestLineLimit
		}
	}
	return max(longest, line)
}

func setListUsedRange(f *excelize.File, name string, cols []string, rows [][]any) error {
	maxCol, lastRow := len(cols), 1
	for i, row := range rows {
		if len(row) > 0 {
			maxCol = max(maxCol, len(row))
			lastRow = i + 2
		}
	}
	ref := "A1"
	if maxCol > 0 {
		last, err := excelize.CoordinatesToCellName(maxCol, lastRow)
		if err != nil {
			return err
		}
		if last != "A1" {
			ref += ":" + last
		}
	}
	return f.SetSheetDimension(name, ref)
}
