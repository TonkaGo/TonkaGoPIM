package importer

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

// Format tells how the cells of a table are written.
type Format struct {
	Source string
	// Decimal is the decimal separator of a CSV file, "." or ",".
	Decimal  string
	Date1904 bool
}

// Value turns a cell into the value of a field. The core validates the
// value again; this step only brings the spelling of tables into the form
// that fields store.
func (f Format) Value(fieldType, cell string) (any, error) {
	text := strings.TrimSpace(cell)
	switch fieldType {
	case "number", "slider":
		return f.number(text)
	case "checkbox", "newsletteractive", "newsletterconfirmed":
		return boolean(text)
	case "date":
		return f.date(text, "2006-01-02", "2006-01-02", "2.1.2006", "2006-01-02T15:04:05", "2006-01-02 15:04:05")
	case "datetime":
		return f.date(text, "2006-01-02T15:04:05", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05",
			"2006-01-02 15:04", "2006-01-02", "2.1.2006 15:04:05", "2.1.2006 15:04", "2.1.2006", time.RFC3339)
	case "time":
		return f.date(text, "15:04:05", "15:04:05", "15:04")
	case "asset", "relation":
		return reference(text), nil
	case "assets", "relations", "multiselect", "countries", "languages":
		return list(fieldType, text)
	case "quantityvalue":
		return f.quantity(text)
	case "daterange", "fieldcollection":
		return structure(text)
	case "input", "textarea", "wysiwyg":
		return cell, nil
	default:
		return text, nil
	}
}

var (
	plainPattern = regexp.MustCompile(`^[+-]?\d+(\.\d+)?([eE][+-]?\d+)?$`)
	// Groups of three digits, separated by the same mark.
	groupedPattern = regexp.MustCompile(`^[+-]?\d{1,3}(?:(?:,\d{3})+|(?:'\d{3})+|(?: \d{3})+)(\.\d+)?$`)
)

func (f Format) number(text string) (json.Number, error) {
	invalid := problem("%s is not a number.", text)
	plain := strings.NewReplacer("’", "'", "\u00a0", " ", "\u202f", " ", "−", "-").Replace(text)
	if f.Source == SourceCSV {
		if f.Decimal == "," {
			// Swap both marks, the rest reads the English form.
			plain = strings.NewReplacer(",", ".", ".", ",").Replace(plain)
		}
		if groupedPattern.MatchString(plain) {
			plain = strings.NewReplacer(",", "", "'", "", " ", "").Replace(plain)
		}
	}
	if !plainPattern.MatchString(plain) {
		return "", invalid
	}
	number, err := strconv.ParseFloat(plain, 64)
	if err != nil || math.IsInf(number, 0) {
		return "", invalid
	}
	if whole, err := strconv.ParseInt(strings.TrimPrefix(plain, "+"), 10, 64); err == nil {
		return json.Number(strconv.FormatInt(whole, 10)), nil
	}
	digits := -1
	if f.Source == SourceXLSX {
		// Excel shows 15 digits and stores the noise behind them.
		digits = 15
	}
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(number, 'g', digits, 64), 64)
	return json.Number(strconv.FormatFloat(rounded, 'f', -1, 64)), nil
}

func boolean(text string) (bool, error) {
	switch strings.ToLower(text) {
	case "true", "1", "yes", "y", "x", "on", "ja", "wahr", "oui", "vrai", "sì", "si", "vero", "sí", "verdadero":
		return true, nil
	case "false", "0", "no", "n", "off", "nein", "falsch", "non", "faux", "falso":
		return false, nil
	}
	return false, problem("%s is not yes or no.", text)
}

// date reads the given layouts and, in a workbook, the day number.
func (f Format) date(text, stored string, layouts ...string) (string, error) {
	if f.Source == SourceXLSX {
		if serial, err := strconv.ParseFloat(text, 64); err == nil && serial >= 0 {
			moment, err := excelize.ExcelDateToTime(serial, f.Date1904)
			if err != nil || moment.Year() > 9999 {
				return "", problem("%s is not a valid date or time.", text)
			}
			return moment.Round(time.Second).Format(stored), nil
		}
	}
	for _, layout := range layouts {
		if moment, err := time.Parse(layout, text); err == nil {
			return moment.Format(stored), nil
		}
	}
	return "", problem("%s is not a valid date or time.", text)
}

// reference is an id or a path; the core looks the path up.
func reference(text string) any {
	if _, err := strconv.ParseInt(text, 10, 64); err == nil {
		return json.Number(text)
	}
	return text
}

func list(fieldType, text string) (any, error) {
	if strings.HasPrefix(text, "[") {
		return structure(text)
	}
	items := []any{}
	for _, part := range strings.FieldsFunc(text, func(char rune) bool { return char == '|' || char == '\n' || char == '\r' }) {
		part = strings.TrimSpace(part)
		switch {
		case part == "":
		case fieldType == "assets" || fieldType == "relations":
			items = append(items, reference(part))
		default:
			items = append(items, part)
		}
	}
	return items, nil
}

var quantityPattern = regexp.MustCompile(`^(.*\d)\s*([^\d\s].*)?$`)

func (f Format) quantity(text string) (any, error) {
	if strings.HasPrefix(text, "{") {
		return structure(text)
	}
	parts := quantityPattern.FindStringSubmatch(text)
	if parts == nil {
		return nil, problem("%s is not a number.", text)
	}
	number, err := f.number(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, err
	}
	return map[string]any{"value": number, "unit": strings.TrimSpace(parts[2])}, nil
}

func structure(text string) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.UseNumber()
	var value any
	if !json.Valid([]byte(text)) || decoder.Decode(&value) != nil {
		return nil, problem("This field needs JSON.")
	}
	return value, nil
}
