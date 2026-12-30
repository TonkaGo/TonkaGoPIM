package tonkagopim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/TonkaGo/TonkaGoCore/bundle"
	"github.com/TonkaGo/TonkaGoPIM/importer"
)

// maxBatch is the number of rows of one request.
const maxBatch = 200

// importHost is what the import needs from the core.
type importHost interface {
	bundle.ObjectImportHost
	bundle.ObjectQueryHost
}

// Targets of a column besides the fields.
const (
	targetKey       = "key"
	targetID        = "id"
	targetParent    = "parent"
	targetPublished = "published"
	targetField     = "field"
)

// column tells where the cells of one column go.
type column struct {
	Target   string `json:"target"` // "" leaves the column out
	Field    string `json:"field,omitempty"`
	Language string `json:"language,omitempty"`
}

// importRequest is one batch. The browser sends the rows that it received
// from the read request, so nothing is stored between the requests.
type importRequest struct {
	ClassID  int64          `json:"class_id"`
	Source   string         `json:"source"`
	Decimal  string         `json:"decimal"`
	Date1904 bool           `json:"date1904"`
	Mode     string         `json:"mode"`  // "upsert", "create" or "update"
	Match    string         `json:"match"` // "key", "id" or "field:<name>"
	Parent   string         `json:"parent"`
	Publish  bool           `json:"publish"`
	DryRun   bool           `json:"dry_run"`
	Columns  []column       `json:"columns"`
	Rows     []importer.Row `json:"rows"`
}

// rowProblem names the field when the problem belongs to one.
type rowProblem struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

type rowResult struct {
	Row      int          `json:"row"`
	Status   string       `json:"status"` // "create", "update", "unchanged", "skipped" or "error"
	ID       int64        `json:"id,omitempty"`
	Path     string       `json:"path,omitempty"`
	Changed  []string     `json:"changed,omitempty"`
	Problems []rowProblem `json:"problems,omitempty"`
	// Identities are the same for two rows that mean the same object.
	Identities []string `json:"identities,omitempty"`
}

// job is a checked request.
type job struct {
	host       importHost
	access     bundle.Access
	class      *bundle.ClassDetail
	fields     map[string]bundle.ClassField
	format     importer.Format
	request    importRequest
	matchField *bundle.ClassField
	translate  func(string) string
}

// textError is a refused request with a translated message.
type textError struct{ text string }

func (e textError) Error() string { return e.text }

// matchTypes are the field types that can identify an object.
var matchTypes = []string{"input", "number", "email", "urlslug"}

func newJob(ctx context.Context, host importHost, access bundle.Access, request importRequest, languages []string, translate func(string) string) (*job, error) {
	refuse := func(text string) (*job, error) { return nil, textError{translate(text)} }
	if len(request.Rows) == 0 || len(request.Rows) > maxBatch || len(request.Columns) > importer.MaxColumns {
		return refuse("The request is not valid.")
	}
	if !slices.Contains([]string{importer.SourceCSV, importer.SourceXLSX, importer.SourceJSON}, request.Source) ||
		!slices.Contains([]string{"upsert", "create", "update"}, request.Mode) ||
		!slices.Contains([]string{"", ".", ","}, request.Decimal) {
		return refuse("The request is not valid.")
	}
	class, err := host.ClassDetail(ctx, access, request.ClassID)
	if err != nil && !errors.Is(err, bundle.ErrForbidden) {
		return nil, err
	}
	if err != nil || class == nil {
		return refuse("Choose a class.")
	}
	j := &job{
		host: host, access: access, class: class, request: request, translate: translate, fields: map[string]bundle.ClassField{},
		format: importer.Format{Source: request.Source, Decimal: request.Decimal, Date1904: request.Date1904},
	}
	for _, field := range class.Fields {
		if importable(field) {
			j.fields[field.Name] = field
		}
	}
	seen := map[column]bool{}
	for _, col := range request.Columns {
		if col.Target == "" {
			continue
		}
		if seen[col] {
			return refuse("Two columns have the same target.")
		}
		seen[col] = true
		switch col.Target {
		case targetKey, targetID, targetParent, targetPublished:
			if col.Field != "" || col.Language != "" {
				return refuse("The request is not valid.")
			}
		case targetField:
			field, known := j.fields[col.Field]
			if !known || field.Localized != (col.Language != "") || (field.Localized && !slices.Contains(languages, col.Language)) {
				return refuse("A column has a target that the class does not have.")
			}
		default:
			return refuse("The request is not valid.")
		}
	}
	switch name, isField := strings.CutPrefix(request.Match, "field:"); {
	case isField:
		field, known := j.fields[name]
		if !known || field.Localized || !slices.Contains(matchTypes, field.Type) || !seen[column{Target: targetField, Field: name}] {
			return refuse("Assign a column to the field that identifies the objects.")
		}
		j.matchField = &field
	case request.Match == targetKey, request.Match == targetID:
		if !seen[column{Target: request.Match}] {
			return refuse("Assign a column to the field that identifies the objects.")
		}
	default:
		return refuse("The request is not valid.")
	}
	return j, nil
}

// importable leaves out passwords: they do not belong into a table.
func importable(field bundle.ClassField) bool { return field.Type != "password" }

func (j *job) run(ctx context.Context) ([]rowResult, error) {
	results := make([]rowResult, 0, len(j.request.Rows))
	for _, row := range j.request.Rows {
		result, err := j.row(ctx, row)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", row.Number, err)
		}
		results = append(results, result)
	}
	return results, nil
}

// row imports one row. Problems of the row are part of the result, an
// error stops the import.
func (j *job) row(ctx context.Context, source importer.Row) (rowResult, error) {
	result := rowResult{Row: source.Number}
	object := bundle.ObjectImport{ClassKey: j.class.Key, ParentPath: j.request.Parent, Publish: j.request.Publish, Data: map[string]any{}}
	for i, col := range j.request.Columns {
		// Empty cells change nothing.
		if col.Target == "" || i >= len(source.Cells) || strings.TrimSpace(source.Cells[i]) == "" {
			continue
		}
		if err := j.cell(&object, col, source.Cells[i]); err != nil {
			result.Problems = append(result.Problems, rowProblem{Field: col.Field, Message: message(j.translate, err)})
		}
	}
	if len(result.Problems) > 0 {
		result.Status = "error"
		return result, nil
	}
	if err := j.identify(ctx, &object, &result); err != nil {
		return j.failed(result, bundle.ObjectImportResult{}, err)
	}
	exists := object.ID > 0
	if j.request.Mode == "update" && !exists {
		return j.failed(result, bundle.ObjectImportResult{}, &importer.Error{Text: "There is no object for this row."})
	}
	if j.request.Mode == "create" && exists {
		result.ID, result.Status = object.ID, "skipped"
		return result, nil
	}
	outcome, err := j.host.ImportObject(ctx, j.access, object, j.request.DryRun)
	if err != nil {
		return j.failed(result, outcome, err)
	}
	result.ID, result.Path, result.Status, result.Changed = outcome.ID, outcome.Path, outcome.Action, outcome.Changed
	if result.Path != "" {
		result.Identities = append(result.Identities, "path:"+result.Path)
	}
	return result, nil
}

func (j *job) cell(object *bundle.ObjectImport, col column, cell string) error {
	text := strings.TrimSpace(cell)
	switch col.Target {
	case targetKey:
		object.Key = text
	case targetParent:
		object.ParentPath = text
	case targetID:
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil || id < 1 {
			return &importer.Error{Text: "%s is not an object ID.", Args: []any{text}}
		}
		object.ID = id
	case targetPublished:
		value, err := j.format.Value("checkbox", text)
		if err != nil {
			return err
		}
		object.Publish = value == true
	case targetField:
		value, err := j.format.Value(j.fields[col.Field].Type, cell)
		if err != nil {
			return err
		}
		if col.Language == "" {
			object.Data[col.Field] = value
			return nil
		}
		translations, _ := object.Data[col.Field].(map[string]any)
		if translations == nil {
			translations = map[string]any{}
			object.Data[col.Field] = translations
		}
		translations[col.Language] = value
	}
	return nil
}

// identify finds the object of the row and sets its id. A new object
// without a key takes the value that identifies it.
func (j *job) identify(ctx context.Context, object *bundle.ObjectImport, result *rowResult) error {
	if j.request.Match == targetID {
		return nil
	}
	// The id column only counts when it identifies the objects.
	object.ID = 0
	if j.matchField != nil {
		value, given := object.Data[j.matchField.Name]
		if !given {
			return &importer.Error{Text: "The value that identifies the object is missing."}
		}
		filter, err := json.Marshal(map[string]any{j.matchField.Name: value})
		if err != nil {
			return err
		}
		result.Identities = append(result.Identities, "value:"+string(filter))
		found := 0
		err = j.host.EachObject(ctx, j.access, bundle.ObjectQuery{ClassID: j.class.ID, Data: filter, WithoutData: true}, func(match bundle.Object) bool {
			object.ID, result.Path = match.ID, match.Path
			found++
			return found < 2
		})
		if err != nil {
			return err
		}
		if found > 1 {
			return &importer.Error{Text: "Several objects have this value."}
		}
		if found == 0 && object.Key == "" {
			object.Key = strings.ReplaceAll(fmt.Sprint(value), "/", "-")
		}
		return nil
	}
	if object.Key == "" {
		return &importer.Error{Text: "The value that identifies the object is missing."}
	}
	path := strings.TrimRight(object.ParentPath, "/") + "/" + object.Key
	id, err := j.host.ObjectID(ctx, j.access, path)
	object.ID, result.Path = id, path
	return err
}

// fieldMessages are the texts for the error codes of the core.
var fieldMessages = map[string]string{
	"required":     "This field is required.",
	"type":         "The value does not fit the field type.",
	"option":       "The value is not one of the options.",
	"too_many":     "There are too many entries.",
	"min":          "The number is too small.",
	"max":          "The number is too large.",
	"min_length":   "The text is too short.",
	"max_length":   "The text is too long.",
	"too_long":     "The text is too long.",
	"pattern":      "The value does not match the pattern.",
	"language":     "The language is not known.",
	"languages":    "The language is not known.",
	"translations": "A required language is missing.",
	"locked":       "This field is locked.",
}

// failed turns an expected error into a problem of the row.
func (j *job) failed(result rowResult, outcome bundle.ObjectImportResult, err error) (rowResult, error) {
	result.Status, result.ID, result.Path = "error", outcome.ID, outcome.Path
	var unexpected error
	result.Problems, unexpected = problemsOf(j.translate, outcome, err)
	return result, unexpected
}

// problemsOf explains why the core refused a row. An error that is not the
// fault of the row comes back unchanged.
func problemsOf(translate func(string) string, outcome bundle.ObjectImportResult, err error) ([]rowProblem, error) {
	var problems []rowProblem
	for _, name := range slices.Sorted(maps.Keys(outcome.Problems)) {
		for _, code := range outcome.Problems[name] {
			text, known := fieldMessages[code]
			if !known {
				text = "The value is not valid."
			}
			problems = append(problems, rowProblem{Field: name, Message: translate(text)})
		}
	}
	if len(problems) > 0 {
		return problems, nil
	}
	var own *importer.Error
	expected := errors.As(err, &own)
	for _, kind := range []error{bundle.ErrNotFound, bundle.ErrInvalid, bundle.ErrConflict, bundle.ErrForbidden} {
		expected = expected || errors.Is(err, kind)
	}
	if !expected {
		return nil, err
	}
	return []rowProblem{{Message: message(translate, err)}}, nil
}

// message translates an error of the file or of the core. The core puts
// the kind of the error before its text.
func message(translate func(string) string, err error) string {
	if own, ok := errors.AsType[*importer.Error](err); ok {
		return fmt.Sprintf(translate(own.Text), own.Args...)
	}
	if errors.Is(err, bundle.ErrForbidden) {
		return translate("You do not have the right for this.")
	}
	text := err.Error()
	for _, kind := range []error{bundle.ErrNotFound, bundle.ErrInvalid, bundle.ErrConflict} {
		text = strings.TrimPrefix(text, kind.Error()+": ")
	}
	return translate(text)
}

func logImport(j *job, results []rowResult) {
	counts := map[string]int{}
	for _, result := range results {
		counts[result.Status]++
	}
	slog.Info("pim import", "class", j.class.Key, "user", j.access.UserID(), "created", counts["create"],
		"updated", counts["update"], "unchanged", counts["unchanged"], "refused", counts["error"])
}
