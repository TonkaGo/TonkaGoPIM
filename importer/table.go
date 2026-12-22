// Package importer reads tables from CSV, Excel and JSON files and turns
// their cells into field values.
package importer

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/charmap"
)

// Limits of one file.
const (
	MaxFileBytes = 16 << 20
	MaxRows      = 5000
	MaxColumns   = 200
	maxCellBytes = 1 << 20
	// maxTableBytes counts every cell: an Excel file can repeat one long
	// text in many cells.
	maxTableBytes = 32 << 20
	maxUnzipBytes = 128 << 20
)

// Sources of a table.
const (
	SourceCSV  = "csv"
	SourceXLSX = "xlsx"
	SourceJSON = "json"
)

// Error is a problem of the file that the user can solve. Text is English
// and a key of the translation catalog, Args fill its placeholders.
type Error struct {
	Text string
	Args []any
}

func (e *Error) Error() string { return fmt.Sprintf(e.Text, e.Args...) }

func problem(text string, args ...any) error { return &Error{Text: text, Args: args} }

// Row is one line of the table. Number is its position in the file as the
// user sees it.
type Row struct {
	Number int      `json:"number"`
	Cells  []string `json:"cells"`
}

// Table is the content of a file, all cells as text.
type Table struct {
	Source  string   `json:"source"`
	Columns []string `json:"columns"`
	Rows    []Row    `json:"rows"`
	// Sheets lists the sheets of a workbook, Sheet is the one read.
	Sheets []string `json:"sheets,omitempty"`
	Sheet  string   `json:"sheet,omitempty"`
	// Date1904 is the date system of the workbook.
	Date1904 bool `json:"date1904,omitempty"`
}

// Read parses a file. languages are the content languages: a JSON object
// with only such keys becomes one column per language. sheet selects the
// sheet of a workbook, empty takes the first one.
func Read(name string, content []byte, languages []string, sheet string) (*Table, error) {
	if len(content) == 0 {
		return nil, problem("The file is empty.")
	}
	if len(content) > MaxFileBytes {
		return nil, problem("The file is larger than %d MB.", MaxFileBytes>>20)
	}
	var table *Table
	var err error
	switch strings.ToLower(path.Ext(name)) {
	case ".csv", ".txt", ".tsv":
		table, err = readCSV(content)
	case ".xlsx", ".xlsm":
		table, err = readXLSX(content, sheet)
	case ".json":
		table, err = readJSON(content, languages)
	default:
		return nil, problem("Choose a CSV, XLSX or JSON file.")
	}
	if err != nil {
		return nil, err
	}
	if len(table.Rows) == 0 {
		return nil, problem("The file has no rows below the header.")
	}
	return table, nil
}

// budget enforces the limits while a table grows.
type budget struct{ bytes int }

func (b *budget) add(rows int, cells []string) error {
	if rows >= MaxRows {
		return problem("The file has more than %d rows. Split it.", MaxRows)
	}
	for _, cell := range cells {
		if len(cell) > maxCellBytes {
			return problem("A cell in the file is too long.")
		}
		b.bytes += len(cell)
	}
	if b.bytes > maxTableBytes {
		return problem("The file has too much content. Split it.")
	}
	return nil
}

// tableBuilder takes the lines of CSV and Excel: the first one with
// content is the header.
type tableBuilder struct {
	table  *Table
	budget budget
}

func (b *tableBuilder) line(number int, cells []string) error {
	for len(cells) > 0 && strings.TrimSpace(cells[len(cells)-1]) == "" {
		cells = cells[:len(cells)-1]
	}
	if len(cells) == 0 {
		return nil
	}
	if len(cells) > MaxColumns {
		return problem("The file has more than %d columns.", MaxColumns)
	}
	if b.table.Columns == nil {
		b.table.Columns = make([]string, len(cells))
		for i, cell := range cells {
			b.table.Columns[i] = strings.TrimSpace(cell)
		}
		return b.budget.add(0, cells)
	}
	if err := b.budget.add(len(b.table.Rows), cells); err != nil {
		return err
	}
	for len(b.table.Columns) < len(cells) {
		b.table.Columns = append(b.table.Columns, "")
	}
	b.table.Rows = append(b.table.Rows, Row{Number: number, Cells: slices.Clone(cells)})
	return nil
}

// finish gives every row the full width.
func (b *tableBuilder) finish() *Table {
	for i := range b.table.Rows {
		row := &b.table.Rows[i]
		for len(row.Cells) < len(b.table.Columns) {
			row.Cells = append(row.Cells, "")
		}
	}
	return b.table
}

func readCSV(content []byte) (*Table, error) {
	text, err := decodeText(content)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = delimiter(text)
	reader.FieldsPerRecord = -1
	builder := tableBuilder{table: &Table{Source: SourceCSV}}
	for {
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return builder.finish(), nil
		}
		var invalid *csv.ParseError
		if errors.As(err, &invalid) {
			return nil, problem("Line %d of the CSV file has a wrong quotation mark.", invalid.Line)
		}
		if err != nil {
			return nil, err
		}
		number, _ := reader.FieldPos(0)
		for i, cell := range cells {
			cells[i] = restoreFormula(cell)
		}
		if err := builder.line(number, cells); err != nil {
			return nil, err
		}
	}
}

// restoreFormula removes the apostrophe that the CSV export of the Studio
// puts before a text that a spreadsheet would run as a formula.
func restoreFormula(cell string) string {
	if len(cell) > 1 && cell[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(cell[1])) {
		return cell[1:]
	}
	return cell
}

// decodeText reads UTF-8, UTF-16 with a byte order mark and, for files of
// older spreadsheet programs, Windows-1252.
func decodeText(content []byte) (string, error) {
	switch {
	case bytes.HasPrefix(content, []byte{0xEF, 0xBB, 0xBF}):
		content = content[3:]
	case bytes.HasPrefix(content, []byte{0xFF, 0xFE}), bytes.HasPrefix(content, []byte{0xFE, 0xFF}):
		units := make([]uint16, 0, len(content)/2)
		for i := 2; i+1 < len(content); i += 2 {
			if content[0] == 0xFF {
				units = append(units, uint16(content[i])|uint16(content[i+1])<<8)
			} else {
				units = append(units, uint16(content[i])<<8|uint16(content[i+1]))
			}
		}
		content = []byte(string(utf16.Decode(units)))
	}
	if !utf8.Valid(content) {
		decoded, err := charmap.Windows1252.NewDecoder().Bytes(content)
		if err != nil {
			return "", problem("The text encoding of the file is unknown. Save it as UTF-8.")
		}
		content = decoded
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return "", problem("The file is not a text file.")
	}
	return string(content), nil
}

// delimiter finds the separator of the header line.
func delimiter(text string) rune {
	counts := map[rune]int{}
	quoted := false
	for _, char := range strings.TrimLeft(text, "\r\n") {
		if char == '"' {
			quoted = !quoted
		}
		if quoted {
			continue
		}
		if char == '\n' || char == '\r' {
			break
		}
		counts[char]++
	}
	best := ','
	for _, candidate := range []rune{';', '\t', '|'} {
		if counts[candidate] > counts[best] {
			best = candidate
		}
	}
	return best
}

func readXLSX(content []byte, sheet string) (*Table, error) {
	unreadable := problem("The Excel file cannot be read. Save it again as XLSX without a password.")
	book, err := excelize.OpenReader(bytes.NewReader(content), excelize.Options{
		RawCellValue: true, UnzipSizeLimit: maxUnzipBytes, UnzipXMLSizeLimit: maxUnzipBytes,
	})
	if err != nil {
		return nil, unreadable
	}
	defer func() { _ = book.Close() }()
	table := &Table{Source: SourceXLSX}
	for _, name := range book.GetSheetList() {
		if visible, err := book.GetSheetVisible(name); err == nil && visible {
			table.Sheets = append(table.Sheets, name)
		}
	}
	if len(table.Sheets) == 0 {
		return nil, unreadable
	}
	table.Sheet = table.Sheets[0]
	if sheet != "" {
		if !slices.Contains(table.Sheets, sheet) {
			return nil, problem("The sheet %s does not exist.", sheet)
		}
		table.Sheet = sheet
	}
	if properties, err := book.GetWorkbookProps(); err == nil && properties.Date1904 != nil {
		table.Date1904 = *properties.Date1904
	}
	rows, err := book.Rows(table.Sheet)
	if err != nil {
		return nil, unreadable
	}
	defer func() { _ = rows.Close() }()
	builder := tableBuilder{table: table}
	for number := 1; rows.Next(); number++ {
		cells, err := rows.Columns()
		if err != nil {
			return nil, unreadable
		}
		for i, cell := range cells {
			cells[i] = plainNumber(cell)
		}
		if err := builder.line(number, cells); err != nil {
			return nil, err
		}
	}
	if rows.Error() != nil {
		return nil, unreadable
	}
	return builder.finish(), nil
}

// plainNumber writes a number that the workbook stores with an exponent,
// for example an EAN, without it.
func plainNumber(cell string) string {
	if len(cell) > 32 || !strings.Contains(cell, "E+") {
		return cell
	}
	mantissa, exponent, _ := strings.Cut(cell, "E+")
	power, err := strconv.Atoi(exponent)
	if err != nil || power > 20 || !strings.Contains(mantissa, ".") {
		return cell
	}
	number, err := strconv.ParseFloat(cell, 64)
	if err != nil {
		return cell
	}
	return strconv.FormatFloat(number, 'f', -1, 64)
}

func readJSON(content []byte, languages []string) (*Table, error) {
	content = bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})
	items, err := jsonItems(content)
	if err != nil {
		return nil, err
	}
	table := &Table{Source: SourceJSON}
	index := map[string]int{}
	var size budget
	for i, item := range items {
		members, ok := orderedMembers(item)
		if !ok {
			return nil, problem("Entry %d of the JSON file is not an object.", i+1)
		}
		cells := make([]string, len(table.Columns))
		set := func(name string, value json.RawMessage) error {
			column, known := index[name]
			if !known {
				if len(table.Columns) == MaxColumns {
					return problem("The file has more than %d columns.", MaxColumns)
				}
				column = len(table.Columns)
				index[name] = column
				table.Columns = append(table.Columns, name)
			}
			for len(cells) <= column {
				cells = append(cells, "")
			}
			cells[column] = jsonCell(value)
			return nil
		}
		for _, member := range members {
			nested, isObject := orderedMembers(member.value)
			if isObject && len(nested) > 0 && !slices.ContainsFunc(nested, func(m jsonMember) bool { return !slices.Contains(languages, m.name) }) {
				for _, translation := range nested {
					if err := set(member.name+"."+translation.name, translation.value); err != nil {
						return nil, err
					}
				}
				continue
			}
			if err := set(member.name, member.value); err != nil {
				return nil, err
			}
		}
		if err := size.add(len(table.Rows), cells); err != nil {
			return nil, err
		}
		table.Rows = append(table.Rows, Row{Number: i + 1, Cells: cells})
	}
	builder := tableBuilder{table: table}
	return builder.finish(), nil
}

// jsonItems returns the entries of a list, or of the only list inside an
// object such as {"items": […]}.
func jsonItems(content []byte) ([]json.RawMessage, error) {
	if !json.Valid(content) {
		return nil, problem("The JSON file is not valid.")
	}
	var items []json.RawMessage
	if json.Unmarshal(content, &items) == nil {
		return items, nil
	}
	members, _ := orderedMembers(content)
	lists := 0
	for _, member := range members {
		var list []json.RawMessage
		if len(member.value) > 0 && member.value[0] == '[' && json.Unmarshal(member.value, &list) == nil {
			items, lists = list, lists+1
		}
	}
	if lists != 1 {
		return nil, problem("The JSON file must contain one list of objects.")
	}
	return items, nil
}

type jsonMember struct {
	name  string
	value json.RawMessage
}

// orderedMembers keeps the order of the file, unlike a map.
func orderedMembers(raw json.RawMessage) ([]jsonMember, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	var members []jsonMember
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		members = append(members, jsonMember{name: name.(string), value: value})
	}
	return members, true
}

func jsonCell(value json.RawMessage) string {
	if len(value) > 0 && value[0] == '"' {
		var text string
		if json.Unmarshal(value, &text) == nil {
			return text
		}
	}
	if string(value) == "null" {
		return ""
	}
	return string(value)
}
