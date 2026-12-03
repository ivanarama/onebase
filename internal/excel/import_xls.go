package excel

import (
	"bytes"
	"fmt"
	"time"

	biff "github.com/jloor/go-excel-reader"
)

// Binary Excel 97-2003 workbooks live in an OLE compound file. Uploads
// reach ImportRows via temporary paths, so dispatch on file contents.
func isBinaryWorkbook(data []byte) bool {
	return bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"))
}

func importBinaryWorkbook(data []byte) ([][]string, error) {
	reader, err := biff.OpenXLS(bytes.NewReader(data), biff.WithErrorValues(true))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errImportXML, err)
	}
	defer reader.Close() //nolint:errcheck // reader borrows an in-memory stream
	if !reader.NextSheet() {
		return nil, errImportXML
	}
	var out [][]string
	width, lastNonEmpty := 0, 0
	for reader.Read() {
		index, columns := reader.RowIndex(), reader.FieldCount()
		if index < len(out) {
			return nil, errImportXML
		}
		width = max(width, columns)
		if index >= importMaxRows || width > importMaxCols || (index+1)*width > importMaxCells {
			return nil, errImportLimit
		}
		for len(out) <= index {
			out = append(out, nil)
		}
		row := make([]string, columns)
		for index := range row {
			if cell, ok := reader.Cell(index); ok {
				row[index] = binaryCellText(cell)
				if row[index] != "" {
					lastNonEmpty = len(out)
				}
			}
		}
		out[index] = row
	}
	if err := reader.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", errImportXML, err)
	}
	out = out[:lastNonEmpty]
	for index, row := range out {
		if len(row) < width {
			out[index] = append(row, make([]string, width-len(row))...)
		}
	}
	return out, nil
}

func binaryCellText(cell biff.Cell) string {
	switch value := cell.Value.(type) {
	case time.Time:
		if value.Equal(value.Truncate(24 * time.Hour)) {
			return value.Format(time.DateOnly)
		}
		return value.Format(time.RFC3339)
	case bool:
		if value {
			return "TRUE"
		}
		return "FALSE"
	default:
		return cell.Raw
	}
}
