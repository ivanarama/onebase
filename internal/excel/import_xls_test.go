package excel

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestImportRowsBinaryWorkbook(t *testing.T) {
	got, err := ImportRows("testdata/students.xls")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"Код", "ФИО", "Баллы", "Дата", "Активен"},
		{"007", "Иванов Иван", "12.25", "2026-12-03", "TRUE"},
		{"012", "Петрова Анна", "", "", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestImportRowsRejectsTruncatedBinaryWorkbook(t *testing.T) {
	data, err := os.ReadFile("testdata/students.xls")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "spreadsheet.xls")
	if err := os.WriteFile(path, data[:508], 0600); err != nil {
		t.Fatal(err)
	}
	if rows, err := ImportRows(path); err == nil || rows != nil {
		t.Fatalf("truncated XLS returned %v, %v", rows, err)
	}
}
