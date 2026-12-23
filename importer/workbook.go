package importer

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Limits of a workbook. Files often come from suppliers, and a small file can
// hold an extreme amount of content. So the reader below unpacks only the parts
// it needs, reads them as a stream and keeps only what the table needs.
const (
	maxUnzipBytes    = 128 << 20
	maxSheets        = 500
	maxRelations     = 5000
	maxSharedStrings = 1_000_000
	// maxTokenBytes limits one tag with its attributes, one text or one
	// comment. Excel itself allows 32767 characters in a cell.
	maxTokenBytes = 1 << 20
)

var (
	errTooMuch    = problem("The file has too much content. Split it.")
	errUnreadable = problem("The Excel file cannot be read. Save it again as XLSX without a password.")
)

// workbookReader gives access to the parts of an XLSX file.
type workbookReader struct {
	ctx   context.Context
	parts map[string]*zip.File
	// left is what may still be unpacked.
	left int64
}

type relation struct{ kind, target string }

type sheetEntry struct{ name, relation string }

func readXLSX(ctx context.Context, content []byte, sheet string) (*Table, error) {
	table, err := readWorkbook(ctx, content, sheet)
	var known *Error
	switch {
	case err == nil:
		return table, nil
	case errors.As(err, &known):
		return nil, known
	case errors.Is(err, context.DeadlineExceeded):
		return nil, errTooMuch
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	return nil, errUnreadable
}

func readWorkbook(ctx context.Context, content []byte, sheet string) (*Table, error) {
	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, err
	}
	book := &workbookReader{ctx: ctx, parts: map[string]*zip.File{}, left: maxUnzipBytes}
	for _, file := range archive.File {
		name := partName(file.Name)
		if book.parts[name] == nil {
			book.parts[name] = file
		}
	}
	root, err := book.relations("")
	if err != nil {
		return nil, err
	}
	main := "xl/workbook.xml"
	for _, entry := range root {
		if entry.kind == "officeDocument" {
			main = entry.target
		}
	}
	relations, err := book.relations(main)
	if err != nil {
		return nil, err
	}
	table := &Table{Source: SourceXLSX}
	sheets, err := book.sheets(main, table)
	if err != nil {
		return nil, err
	}
	// Charts have sheets of their own, without cells.
	sheets = slices.DeleteFunc(sheets, func(entry sheetEntry) bool { return relations[entry.relation].kind != "worksheet" })
	if len(sheets) == 0 {
		return nil, errUnreadable
	}
	for _, entry := range sheets {
		table.Sheets = append(table.Sheets, entry.name)
	}
	table.Sheet = cmp.Or(sheet, table.Sheets[0])
	index := slices.Index(table.Sheets, table.Sheet)
	if index < 0 {
		return nil, problem("The sheet %s does not exist.", sheet)
	}
	var shared []string
	for _, entry := range relations {
		if entry.kind == "sharedStrings" && book.parts[entry.target] != nil {
			if shared, err = book.sharedStrings(entry.target); err != nil {
				return nil, err
			}
			break
		}
	}
	return book.rows(relations[sheets[index].relation].target, shared, table)
}

func partName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/"))
}

// scan reads one part and gives every token to visit. RawToken keeps no stack,
// so deeply nested elements cost nothing.
func (b *workbookReader) scan(part string, visit func(xml.Token) error) error {
	file := b.parts[part]
	if file == nil {
		return errUnreadable
	}
	// Reject a part that cannot fit before spending time decompressing it.
	// partReader still checks actual bytes independently of the ZIP metadata.
	if b.left < 0 || file.UncompressedSize64 > uint64(b.left) {
		return errTooMuch
	}
	reader, err := file.Open()
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	source := &partReader{book: b, source: reader}
	decoder := xml.NewDecoder(source)
	for {
		source.pending = 0
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(token); err != nil {
			return err
		}
	}
}

// partReader enforces the limits while a part is unpacked. pending counts what
// was read for the current token, which the decoder keeps in memory.
type partReader struct {
	book    *workbookReader
	source  io.Reader
	pending int
}

func (r *partReader) Read(buffer []byte) (int, error) {
	if err := r.book.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.source.Read(buffer)
	r.pending += n
	r.book.left -= int64(n)
	if r.book.left < 0 || r.pending > maxTokenBytes {
		return 0, errTooMuch
	}
	return n, err
}

func attribute(element xml.StartElement, name string) string {
	for _, attr := range element.Attr {
		if attr.Name.Local == name && attr.Name.Space == "" {
			return attr.Value
		}
	}
	return ""
}

// relations reads the links of a part to others, by their ID.
func (b *workbookReader) relations(part string) (map[string]relation, error) {
	directory, file := path.Split(part)
	name := directory + "_rels/" + file + ".rels"
	found := map[string]relation{}
	if b.parts[name] == nil {
		return found, nil
	}
	err := b.scan(name, func(token xml.Token) error {
		element, ok := token.(xml.StartElement)
		if !ok || element.Name.Local != "Relationship" {
			return nil
		}
		if len(found) == maxRelations {
			return errTooMuch
		}
		target := strings.ReplaceAll(attribute(element, "Target"), `\`, "/")
		if !strings.HasPrefix(target, "/") {
			target = path.Join("/", directory, target)
		}
		found[attribute(element, "Id")] = relation{kind: path.Base(attribute(element, "Type")), target: partName(target)}
		return nil
	})
	return found, err
}

// sheets lists the visible sheets and reads the date system.
func (b *workbookReader) sheets(part string, table *Table) ([]sheetEntry, error) {
	var sheets []sheetEntry
	count := 0
	err := b.scan(part, func(token xml.Token) error {
		element, ok := token.(xml.StartElement)
		if !ok {
			return nil
		}
		switch element.Name.Local {
		case "workbookPr":
			value := attribute(element, "date1904")
			table.Date1904 = value == "1" || value == "true"
		case "sheet":
			if count++; count > maxSheets {
				return errTooMuch
			}
			if state := attribute(element, "state"); state != "" && state != "visible" {
				return nil
			}
			entry := sheetEntry{name: attribute(element, "name")}
			for _, attr := range element.Attr {
				if attr.Name.Local == "id" && attr.Name.Space != "" {
					entry.relation = attr.Value
				}
			}
			sheets = append(sheets, entry)
		}
		return nil
	})
	return sheets, err
}

// textReader collects the text of a cell or a shared string. The runs of a
// formatted text belong together, phonetic hints do not.
type textReader struct {
	text     strings.Builder
	inText   bool
	phonetic bool
}

func (t *textReader) visit(token xml.Token) error {
	switch token := token.(type) {
	case xml.StartElement:
		switch token.Name.Local {
		case "rPh":
			t.phonetic = true
		case "t":
			t.inText = !t.phonetic
		}
	case xml.EndElement:
		switch token.Name.Local {
		case "rPh":
			t.phonetic = false
		case "t":
			t.inText = false
		}
	case xml.CharData:
		if t.inText {
			return t.add(token)
		}
	}
	return nil
}

func (t *textReader) add(text []byte) error {
	if t.text.Len()+len(text) > maxCellBytes {
		return problem("A cell in the file is too long.")
	}
	t.text.Write(text)
	return nil
}

func (t *textReader) take() string {
	text := unescape(t.text.String())
	*t = textReader{}
	return text
}

var escaped = regexp.MustCompile(`_x[0-9a-fA-F]{4}_`)

// unescape reads characters that XML cannot hold, for example _x000D_.
func unescape(text string) string {
	if !strings.Contains(text, "_x") {
		return text
	}
	return escaped.ReplaceAllStringFunc(text, func(match string) string {
		code, _ := strconv.ParseUint(match[2:6], 16, 16)
		return string(rune(code))
	})
}

func (b *workbookReader) sharedStrings(part string) ([]string, error) {
	var shared []string
	var text textReader
	size := 0
	err := b.scan(part, func(token xml.Token) error {
		if end, ok := token.(xml.EndElement); ok && end.Name.Local == "si" {
			value := text.take()
			if size += len(value); size > maxUnzipBytes/2 || len(shared) == maxSharedStrings {
				return errTooMuch
			}
			shared = append(shared, value)
			return nil
		}
		return text.visit(token)
	})
	return shared, err
}

// rows reads the cells of one sheet.
func (b *workbookReader) rows(part string, shared []string, table *Table) (*Table, error) {
	builder := tableBuilder{table: table}
	var (
		cells        []string
		row, column  int
		kind         string
		value, plain textReader
		inValue      bool
	)
	err := b.scan(part, func(token xml.Token) error {
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "row":
				row++
				if number, err := strconv.Atoi(attribute(token, "r")); err == nil && number > 0 {
					row = number
				}
				cells, column = cells[:0], 0
			case "c":
				column++
				if position := columnNumber(attribute(token, "r")); position > 0 {
					column = position
				}
				kind = attribute(token, "t")
				value, plain, inValue = textReader{}, textReader{}, false
			case "v":
				inValue = true
			}
		case xml.CharData:
			if inValue {
				return value.add(token)
			}
		case xml.EndElement:
			switch token.Name.Local {
			case "v":
				inValue = false
			case "c":
				if column == 0 {
					// Damaged file: the cell never began.
					return errUnreadable
				}
				text, err := cellText(kind, &value, &plain, shared)
				if err != nil || text == "" {
					return err
				}
				if column > MaxColumns {
					if strings.TrimSpace(text) == "" {
						return nil
					}
					return problem("The file has more than %d columns.", MaxColumns)
				}
				for len(cells) < column {
					cells = append(cells, "")
				}
				cells[column-1] = text
				return nil
			case "row":
				return builder.line(row, cells)
			}
		}
		return plain.visit(token)
	})
	if err != nil {
		return nil, err
	}
	return builder.finish(), nil
}

func cellText(kind string, value, plain *textReader, shared []string) (string, error) {
	switch kind {
	case "s":
		number := strings.TrimSpace(value.take())
		if number == "" {
			return "", nil
		}
		index, err := strconv.Atoi(number)
		if err != nil || index < 0 || index >= len(shared) {
			return "", errUnreadable
		}
		return shared[index], nil
	case "inlineStr":
		return plain.take(), nil
	case "str", "e":
		return value.take(), nil
	}
	return plainNumber(strings.TrimSpace(value.take())), nil
}

// columnNumber reads the column of a cell reference: B7 is 2. Zero means that
// there is none.
func columnNumber(reference string) int {
	number := 0
	for i := 0; i < len(reference) && i < 4; i++ {
		letter := reference[i] | 0x20
		if letter < 'a' || letter > 'z' {
			break
		}
		number = number*26 + int(letter-'a') + 1
	}
	return number
}
