package importer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func summary(table *Table) string {
	var out strings.Builder
	fmt.Fprint(&out, strings.Join(table.Columns, "|"))
	for _, row := range table.Rows {
		fmt.Fprintf(&out, "\n%d:%s", row.Number, strings.Join(row.Cells, "|"))
	}
	return out.String()
}

func TestReadText(t *testing.T) {
	utf16le := []byte{0xFF, 0xFE}
	for _, char := range "sku;name\nA;Zürich\n" {
		utf16le = append(utf16le, byte(char), byte(char>>8))
	}
	for name, test := range map[string]struct{ file, content, want string }{
		"semicolon":    {"a.csv", "\ufeffsku;name\r\nA-1;\"Zelt; gross\"\r\n\r\nA-2;Rucksack\r\n", "sku|name\n2:A-1|Zelt; gross\n4:A-2|Rucksack"},
		"comma":        {"a.CSV", "sku,\"a;b;c\"\nA,1\n", "sku|a;b;c\n2:A|1"},
		"tab":          {"a.tsv", "sku\tname\nA\tB\n", "sku|name\n2:A|B"},
		"windows-1252": {"a.csv", "sku;name\nA;Z\xfcrich\n", "sku|name\n2:A|Zürich"},
		"utf-16":       {"a.csv", string(utf16le), "sku|name\n2:A|Zürich"},
		"uneven":       {"a.csv", "sku,name\nA\nB,C,D\n", "sku|name|\n2:A||\n3:B|C|D"},
		"line break":   {"a.csv", "sku,name\nA,\"one\ntwo\"\nB,C\n", "sku|name\n2:A|one\ntwo\n4:B|C"},
		"export mark":  {"a.csv", "n,t\n'-5,'quoted'\n", "n|t\n2:-5|'quoted'"},
		"json":         {"a.json", `[{"b":1.50,"a":{"de":"x","en":null}},{"c":[1,2],"b":true,"d":{"x":1}}]`, "b|a.de|a.en|c|d\n1:1.50|x|||\n2:true|||[1,2]|{\"x\":1}"},
		"json wrapped": {"a.json", `{"total":1,"items":[{"a":"b"}]}`, "a\n1:b"},
	} {
		table, err := Read(t.Context(), test.file, []byte(test.content), []string{"de", "en"}, "")
		if err != nil || summary(table) != test.want {
			t.Errorf("%s: %v\n%v\nwant\n%s", name, err, table, test.want)
		}
	}
}

func TestReadRefusesFiles(t *testing.T) {
	many := "a\n" + strings.Repeat("x\n", MaxRows+1)
	for name, test := range map[string]struct{ file, content string }{
		"empty":       {"a.csv", ""},
		"header only": {"a.csv", "a,b\n"},
		"type":        {"a.pdf", "x"},
		"old excel":   {"a.xls", "x"},
		"rows":        {"a.csv", many},
		"columns":     {"a.csv", strings.Repeat("a,", MaxColumns) + "b\n1\n"},
		"quote":       {"a.csv", "a,b\n\"x,1\n"},
		"binary":      {"a.csv", "a\n\x00\n"},
		"cell":        {"a.csv", "a\n" + strings.Repeat("x", maxCellBytes+1) + "\n"},
		"not excel":   {"a.xlsx", "PK"},
		"json":        {"a.json", `[{"a":1}`},
		"json scalar": {"a.json", `[1]`},
		"json lists":  {"a.json", `{"a":[],"b":[]}`},
	} {
		_, err := Read(t.Context(), test.file, []byte(test.content), nil, "")
		var expected *Error
		if !errors.As(err, &expected) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func workbook(t *testing.T, change func(*excelize.File)) []byte {
	t.Helper()
	book := excelize.NewFile()
	change(book)
	var out bytes.Buffer
	if err := book.Write(&out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestReadWorkbook(t *testing.T) {
	content := workbook(t, func(book *excelize.File) {
		for cell, value := range map[string]any{
			"A2": "ean", "B2": "price", "C2": "from",
			"A3": 7612345678901, "B3": 12.3, "C3": time.Date(2026, 12, 24, 18, 30, 0, 0, time.UTC),
			"A5": "x", "C5": true,
		} {
			if err := book.SetCellValue("Sheet1", cell, value); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"Second", "Hidden"} {
			if _, err := book.NewSheet(name); err != nil {
				t.Fatal(err)
			}
		}
		_ = book.SetSheetRow("Second", "A1", &[]any{"a"})
		_ = book.SetSheetRow("Second", "A2", &[]any{"b"})
		_ = book.SetSheetVisible("Hidden", false)
	})
	table, err := Read(t.Context(), "a.xlsx", content, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := summary(table); !strings.HasPrefix(got, "ean|price|from\n3:7612345678901|12.3|46380.77") || !strings.HasSuffix(got, "\n5:x||1") {
		t.Fatalf("table = %s", got)
	}
	if fmt.Sprint(table.Sheets) != "[Sheet1 Second]" || table.Date1904 {
		t.Fatalf("sheets = %v", table.Sheets)
	}
	date, err := Format{Source: SourceXLSX}.Value("datetime", table.Rows[0].Cells[2])
	if err != nil || date != "2026-12-24T18:30:00" {
		t.Fatalf("date = %v, %v", date, err)
	}
	if table, err = Read(t.Context(), "a.xlsx", content, nil, "Second"); err != nil || summary(table) != "a\n2:b" {
		t.Fatalf("second = %v, %v", table, err)
	}
	if _, err = Read(t.Context(), "a.xlsx", content, nil, "Hidden"); err == nil {
		t.Fatal("hidden sheet was read")
	}
}

// One shared text in many cells must not grow without a limit.
func TestReadWorkbookLimitsRepeatedText(t *testing.T) {
	text := strings.Repeat("x", 30000)
	content := workbook(t, func(book *excelize.File) {
		for row := 1; row <= 1200; row++ {
			if err := book.SetCellValue("Sheet1", fmt.Sprintf("A%d", row), text); err != nil {
				t.Fatal(err)
			}
		}
	})
	if len(content) > MaxFileBytes {
		t.Fatal("the file itself is too large for this test")
	}
	if _, err := Read(t.Context(), "a.xlsx", content, nil, ""); err == nil {
		t.Fatal("repeated text passed the limit")
	}
}

func TestValue(t *testing.T) {
	english, german := Format{Source: SourceCSV, Decimal: "."}, Format{Source: SourceCSV, Decimal: ","}
	excel := Format{Source: SourceXLSX}
	for _, test := range []struct {
		format          Format
		fieldType, cell string
		want            string // JSON, empty means refused
	}{
		{english, "number", " 12.50 ", "12.5"},
		{english, "number", "1,234.5", "1234.5"},
		{english, "number", "1'234.50", "1234.5"},
		{english, "number", "12,5", ""},
		{english, "number", "1,2,3", ""},
		{english, "number", "9007199254740993", "9007199254740993"},
		{english, "number", "0x10", ""},
		{english, "number", "NaN", ""},
		{english, "number", "1e999", ""},
		{german, "number", "1.234,50", "1234.5"},
		{german, "number", "-12,5", "-12.5"},
		{german, "number", "12.5", ""},
		{excel, "number", "12.300000000000001", "12.3"},
		{excel, "number", "12,5", ""},
		{english, "checkbox", "Ja", "true"},
		{english, "checkbox", "0", "false"},
		{english, "checkbox", "maybe", ""},
		{english, "date", "24.12.2026", `"2026-12-24"`},
		{english, "date", "2026-12-24", `"2026-12-24"`},
		{english, "date", "12/24/2026", ""},
		{english, "date", "46380", ""},
		{excel, "date", "46380", `"2026-12-24"`},
		{Format{Source: SourceXLSX, Date1904: true}, "date", "44918", `"2026-12-24"`},
		{excel, "time", "0.75", `"18:00:00"`},
		{english, "datetime", "24.12.2026 18:30", `"2026-12-24T18:30:00"`},
		{english, "asset", "/img/a.jpg", `"/img/a.jpg"`},
		{english, "relation", "42", "42"},
		{english, "relations", "/a | 7|", `["/a",7]`},
		{english, "multiselect", "red|blue", `["red","blue"]`},
		{english, "multiselect", `["red"]`, `["red"]`},
		{german, "quantityvalue", "1,5 kg", `{"unit":"kg","value":1.5}`},
		{english, "quantityvalue", "20", `{"unit":"","value":20}`},
		{english, "quantityvalue", "kg", ""},
		{english, "daterange", `{"from":"2026-01-01","to":"2026-01-31"}`, `{"from":"2026-01-01","to":"2026-01-31"}`},
		{english, "daterange", "January", ""},
		{english, "input", " A ", `" A "`},
		{english, "select", " red ", `"red"`},
	} {
		value, err := test.format.Value(test.fieldType, test.cell)
		if test.want == "" {
			var expected *Error
			if !errors.As(err, &expected) {
				t.Errorf("%s %q = %v, want a refusal", test.fieldType, test.cell, value)
			}
			continue
		}
		got, _ := json.Marshal(value)
		if err != nil || string(got) != test.want {
			t.Errorf("%s %q = %s, %v, want %s", test.fieldType, test.cell, got, err, test.want)
		}
	}
}
