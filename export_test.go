package main

import (
	"testing"

	"github.com/xuri/excelize/v2"
)

// 엑셀 라이브러리를 올려도 내보내기 파일이 그대로 만들어지고 다시 읽히는지 확인한다.
func TestWriteXLSXRoundTrip(t *testing.T) {
	old := dataDir
	dataDir = t.TempDir()
	defer func() { dataDir = old }()

	path, err := writeXLSX(exportReq{Title: "테스트", Rows: []exportRow{
		{School: "가학교", Title: "본공사", Amount: 1200000},
		{School: "가학교", Title: "1차 변경", Level: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := f.GetRows("계약 추진현황")
	if err != nil {
		t.Fatal(err)
	}
	if got := rows[0][0]; got != "테스트" {
		t.Errorf("A1 = %q", got)
	}
	last := rows[len(rows)-1]
	if last[1] != "  └ 1차 변경" {
		t.Errorf("child title = %q", last[1])
	}
	if amt := rows[len(rows)-2][9]; amt == "" {
		t.Errorf("amount cell empty")
	}
}
