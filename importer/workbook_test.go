package importer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

// hostileBook is a workbook whose parts repeat one element.
func hostileBook(t *testing.T, sheets, strs string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, text := range map[string]string{
		"[Content_Types].xml":        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/></Types>`,
		"_rels/.rels":                `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>`,
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="A" sheetId="1" r:id="rId1"/>` + sheets + `</sheets></workbook>`,
		"xl/worksheets/sheet1.xml":   `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c></row><row r="2"><c r="A2" t="s"><v>0</v></c></row></sheetData></worksheet>`,
		"xl/sharedStrings.xml":       `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>name</t></si>` + strs + `</sst>`,
	} {
		part, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestWorkbookPartBudget(t *testing.T) {
	data := hostileBook(t, "", "")
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	part := archive.File[0]
	size := int64(part.UncompressedSize64)
	book := workbookReader{ctx: t.Context(), parts: map[string]*zip.File{part.Name: part}, left: size - 1}
	visit := func(xml.Token) error { return nil }
	if err := book.scan(part.Name, visit); !errors.Is(err, errTooMuch) || book.left != size-1 {
		t.Fatalf("over budget: err=%v, remaining=%d", err, book.left)
	}
	book.left = size
	if err := book.scan(part.Name, visit); err != nil || book.left != 0 {
		t.Fatalf("exact budget: err=%v, remaining=%d", err, book.left)
	}
}

func TestHostileWorkbookStaysSmall(t *testing.T) {
	if table, err := Read(t.Context(), "a.xlsx", hostileBook(t, "", ""), nil, ""); err != nil || len(table.Rows) != 1 || table.Rows[0].Cells[0] != "name" {
		t.Fatalf("plain workbook = %+v, %v", table, err)
	}
	for name, book := range map[string][]byte{
		"sheets":     hostileBook(t, strings.Repeat(`<sheet name="a"/>`, 1<<20), ""),
		"strings":    hostileBook(t, "", strings.Repeat(`<si/>`, 8<<20)),
		"attributes": hostileBook(t, `<a `+strings.Repeat(`a=""`, 8<<20)+`/>`, ""),
		"quotes":     hostileBook(t, `<!-- " --><a `+strings.Repeat(`a=">"`, 8<<20)+`/>`, ""),
		"comment":    hostileBook(t, "<!--"+strings.Repeat("<", 64<<20)+"-->", ""),
		"cdata":      hostileBook(t, "<![CDATA["+strings.Repeat("<", 64<<20)+"]]>", ""),
		"text":       hostileBook(t, "", "<si><t>"+strings.Repeat("x", 32<<20)+"</t></si>"),
		"size":       hostileBook(t, "", strings.Repeat("<a>"+strings.Repeat(" ", 4089)+"</a>", maxUnzipBytes/4096)),
	} {
		expectLimit(t, name, book, 300)
	}
	// Nothing to refuse: the parts cost time in proportion to their size only.
	for name, book := range map[string][]byte{
		"nesting": hostileBook(t, strings.Repeat(`<a>`, 1<<20), ""),
		"names":   hostileBook(t, strings.Repeat(`<definedName/>`, 1<<20), ""),
		"runs":    hostileBook(t, "", `<si>`+strings.Repeat(`<r/>`, 1<<20)+`</si>`),
	} {
		start := time.Now()
		if _, err := Read(t.Context(), "a.xlsx", book, nil, ""); err != nil || time.Since(start) > 20*time.Second {
			t.Errorf("%s = %v after %v", name, err, time.Since(start))
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	if _, err := Read(ctx, "a.xlsx", hostileBook(t, "", ""), nil, ""); !errors.Is(err, errTooMuch) {
		t.Errorf("after the time limit = %v", err)
	}
	// An encrypted file with a harmless archive behind it.
	if _, err := Read(t.Context(), "a.xlsx", append([]byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"), make([]byte, 4096)...), nil, ""); !errors.Is(err, errUnreadable) {
		t.Errorf("encrypted = %v", err)
	}
}

// expectLimit reads a file that must be refused without keeping much memory.
func expectLimit(t *testing.T, name string, book []byte, megabytes uint64) {
	t.Helper()
	var peak atomic.Uint64
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			var now runtime.MemStats
			runtime.ReadMemStats(&now)
			if now.HeapAlloc > before.HeapAlloc {
				peak.Store(max(peak.Load(), (now.HeapAlloc-before.HeapAlloc)>>20))
			}
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	start := time.Now()
	_, err := Read(t.Context(), "a.xlsx", book, nil, "")
	took := time.Since(start)
	close(done)
	<-stopped
	var limit *Error
	if !errors.As(err, &limit) || errors.Is(limit, errUnreadable) {
		t.Errorf("%s = %v", name, err)
	}
	t.Logf("%s: %v, peak %d MB", name, took.Round(time.Millisecond), peak.Load())
	if peak.Load() > megabytes || took > 20*time.Second {
		t.Errorf("%s takes %v and %d MB", name, took, peak.Load())
	}
}

// The reader and excelize agree on the content of a varied workbook.
func TestWorkbookReadsLikeExcelize(t *testing.T) {
	content := workbook(t, func(book *excelize.File) {
		for cell, value := range map[string]any{
			"A1": "a", "B1": "b", "C1": "c", "D1": "d", "E1": "e", "F1": "f",
			"A2": "Grüsse & <b>", "B2": -1.5, "C2": 1e21, "D2": false, "E2": " space ", "F2": "line\nbreak",
			"B4": 0.1, "C4": "_x0041_", "F4": 123456789012, "D9": "7",
		} {
			if err := book.SetCellValue("Sheet1", cell, value); err != nil {
				t.Fatal(err)
			}
		}
		if err := book.SetCellRichText("Sheet1", "A4", []excelize.RichTextRun{{Text: "bold", Font: &excelize.Font{Bold: true}}, {Text: " plain"}}); err != nil {
			t.Fatal(err)
		}
		if err := book.SetCellFormula("Sheet1", "E4", "1+1"); err != nil {
			t.Fatal(err)
		}
	})
	table, err := Read(t.Context(), "a.xlsx", content, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = book.Close() }()
	for _, row := range table.Rows {
		for i, got := range row.Cells {
			name, _ := excelize.CoordinatesToCellName(i+1, row.Number)
			want, err := book.GetCellValue("Sheet1", name, excelize.Options{RawCellValue: true})
			if err != nil || got != plainNumber(want) {
				t.Errorf("%s = %q, want %q, %v", name, got, want, err)
			}
		}
	}
	if len(table.Rows) != 3 || table.Rows[2].Number != 9 {
		t.Fatalf("rows = %+v", table.Rows)
	}
}

func TestLargestAllowedWorkbookIsRead(t *testing.T) {
	for extra := range 2 {
		content := workbook(t, func(book *excelize.File) {
			stream, err := book.NewStreamWriter("Sheet1")
			if err != nil {
				t.Fatal(err)
			}
			cells := make([]any, MaxColumns)
			for i := range cells {
				cells[i] = "x"
			}
			for row := 1; row <= MaxRows+1+extra; row++ {
				if err := stream.SetRow(fmt.Sprintf("A%d", row), cells); err != nil {
					t.Fatal(err)
				}
			}
			if err := stream.Flush(); err != nil {
				t.Fatal(err)
			}
		})
		table, err := Read(t.Context(), "a.xlsx", content, nil, "")
		if extra == 1 {
			if err == nil {
				t.Fatal("too many rows were read")
			}
			continue
		}
		if err != nil || len(table.Rows) != MaxRows || len(table.Columns) != MaxColumns {
			t.Fatalf("largest workbook: %v", err)
		}
	}
}

func FuzzReadWorkbook(f *testing.F) {
	f.Add(`<sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>a</t></is></c></row></sheetData>`)
	f.Add(`<row><c t="s"><v>0</v></c><c r="ZZZZ1"><v>1E+5</v></c></row><row r="-1"/>`)
	f.Add(`<v>0</c>0`)
	f.Fuzz(func(t *testing.T, sheet string) {
		var buffer bytes.Buffer
		archive := zip.NewWriter(&buffer)
		for name, text := range map[string]string{
			"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="1" Type="x/worksheet" Target="s.xml"/></Relationships>`,
			"xl/workbook.xml":            `<workbook><sheet name="A" r:id="1"/></workbook>`,
			"xl/s.xml":                   sheet,
		} {
			part, _ := archive.Create(name)
			_, _ = io.WriteString(part, text)
		}
		_ = archive.Close()
		_, _ = Read(t.Context(), "a.xlsx", buffer.Bytes(), nil, "")
	})
}
