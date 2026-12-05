package excel

import (
	"os"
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
	temp, err := os.CreateTemp(t.TempDir(), "truncated-*.xls")
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := temp.Write(data[:508])
	closeErr := temp.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("write fixture: %v, %v", writeErr, closeErr)
	}
	if rows, err := ImportRows(temp.Name()); err == nil || rows != nil {
		t.Fatalf("truncated XLS returned %v, %v", rows, err)
	}
}
