package tonkagopim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/TonkaGo/TonkaGoCore/bundle"
	"github.com/TonkaGo/TonkaGoCore/bundle/bundletest"
	"github.com/TonkaGo/TonkaGoPIM/importer"
)

// fakeHost keeps objects in memory. The core tests its own checks.
type fakeHost struct {
	paths   map[string]int64
	values  map[string][]int64
	imports []bundle.ObjectImport
	dry     []bool
	answer  func(bundle.ObjectImport) (bundle.ObjectImportResult, error)
}

func (h *fakeHost) ObjectID(_ context.Context, _ bundle.Access, path string) (int64, error) {
	return h.paths[path], nil
}

func (h *fakeHost) ImportObject(_ context.Context, _ bundle.Access, row bundle.ObjectImport, dryRun bool) (bundle.ObjectImportResult, error) {
	h.imports, h.dry = append(h.imports, row), append(h.dry, dryRun)
	if h.answer != nil {
		return h.answer(row)
	}
	if row.ID > 0 {
		return bundle.ObjectImportResult{ID: row.ID, Path: "/found", Action: "update"}, nil
	}
	return bundle.ObjectImportResult{Path: strings.TrimRight(row.ParentPath, "/") + "/" + row.Key, Action: "create"}, nil
}

func (h *fakeHost) ClassDetail(_ context.Context, _ bundle.Access, id int64) (*bundle.ClassDetail, error) {
	if id == 2 {
		return nil, bundle.ErrForbidden
	}
	if id != 1 {
		return nil, nil
	}
	return &bundle.ClassDetail{ID: 1, Key: "product", Name: "Product", Fields: []bundle.ClassField{
		{Name: "sku", Type: "input"}, {Name: "price", Type: "number"}, {Name: "title", Type: "input", Localized: true},
		{Name: "secret", Type: "password"}, {Name: "text", Type: "wysiwyg"},
	}}, nil
}

func (h *fakeHost) EachObject(_ context.Context, _ bundle.Access, query bundle.ObjectQuery, visit func(bundle.Object) bool) error {
	for _, id := range h.values[string(query.Data)] {
		if !visit(bundle.Object{ID: id}) {
			break
		}
	}
	return nil
}

func same(text string) string { return text }

func baseRequest() importRequest {
	return importRequest{
		ClassID: 1, Source: "csv", Decimal: ".", Mode: "upsert", Match: "field:sku", Parent: "/products", Publish: true, DryRun: true,
		Columns: []column{{Target: "field", Field: "sku"}, {Target: "field", Field: "price"}, {Target: "field", Field: "title", Language: "de"}, {Target: "field", Field: "title", Language: "en"}, {}},
		Rows:    []importer.Row{{Number: 2, Cells: []string{"A/1", "12.50", "Zelt", "", "left out"}}},
	}
}

func runRows(t *testing.T, host *fakeHost, request importRequest) []rowResult {
	t.Helper()
	j, err := newJob(context.Background(), host, bundletest.UserAccess(t, 7, false, permissionManage), request, []string{"de", "en"}, same)
	if err != nil {
		t.Fatal(err)
	}
	results, err := j.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func TestImportCreatesAndUpdates(t *testing.T) {
	host := &fakeHost{}
	results := runRows(t, host, baseRequest())
	data, _ := json.Marshal(host.imports[0].Data)
	if string(data) != `{"price":12.5,"sku":"A/1","title":{"de":"Zelt"}}` {
		t.Fatalf("data = %s", data)
	}
	// Without a key column the identifying value becomes the key.
	if row := host.imports[0]; row.Key != "A-1" || row.ParentPath != "/products" || !row.Publish || row.ID != 0 || !host.dry[0] {
		t.Fatalf("row = %+v", row)
	}
	if results[0].Status != "create" || !slices.Equal(results[0].Identities, []string{`value:{"sku":"A/1"}`, "path:/products/A-1"}) {
		t.Fatalf("result = %+v", results[0])
	}

	host = &fakeHost{values: map[string][]int64{`{"sku":"A/1"}`: {42}}}
	if results = runRows(t, host, baseRequest()); results[0].Status != "update" || results[0].ID != 42 {
		t.Fatalf("result = %+v", results[0])
	}
}

func TestImportModesAndMatches(t *testing.T) {
	known := map[string][]int64{`{"sku":"A"}`: {42}, `{"sku":"twice"}`: {1, 2}}
	keyColumns := []column{{Target: "key"}, {Target: "parent"}, {Target: "id"}, {Target: "published"}}
	for name, test := range map[string]struct {
		mode, match string
		columns     []column
		cells       []string
		want        string // status, id and first problem
		publish     bool
	}{
		"skip existing":      {"create", "field:sku", nil, []string{"A"}, "skipped 42 ", false},
		"update missing":     {"update", "field:sku", nil, []string{"B"}, "error 0 There is no object for this row.", false},
		"ambiguous":          {"upsert", "field:sku", nil, []string{"twice"}, "error 0 Several objects have this value.", false},
		"no value":           {"upsert", "field:sku", nil, []string{" ", "1"}, "error 0 The value that identifies the object is missing.", false},
		"wrong number":       {"upsert", "field:sku", nil, []string{"A", "much"}, "error 0 much is not a number.", false},
		"key in folder":      {"upsert", "key", keyColumns, []string{"tent", "/camp/", "", "no"}, "update 9 ", false},
		"key default folder": {"upsert", "key", keyColumns, []string{"tent"}, "create 0 ", true},
		"id column ignored":  {"upsert", "key", keyColumns, []string{"tent", "", "77"}, "create 0 ", true},
		"id":                 {"update", "id", keyColumns, []string{"", "", "77", "ja"}, "update 77 ", true},
		"bad id":             {"update", "id", keyColumns, []string{"", "", "-1"}, "error 0 -1 is not an object ID.", false},
	} {
		host := &fakeHost{values: known, paths: map[string]int64{"/camp/tent": 9}}
		request := baseRequest()
		request.Mode, request.Match = test.mode, test.match
		if test.columns != nil {
			request.Columns = test.columns
		}
		request.Rows = []importer.Row{{Number: 2, Cells: test.cells}}
		result := runRows(t, host, request)[0]
		message := ""
		if len(result.Problems) > 0 {
			message = result.Problems[0].Message
		}
		if got := fmt.Sprintf("%s %d %s", result.Status, result.ID, message); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
		if len(host.imports) > 0 && host.imports[0].Publish != test.publish {
			t.Errorf("%s: publish = %v", name, host.imports[0].Publish)
		}
	}
}

func TestImportReportsProblems(t *testing.T) {
	failure := errors.New("database is gone")
	host := &fakeHost{answer: func(row bundle.ObjectImport) (bundle.ObjectImportResult, error) {
		switch row.Data["sku"] {
		case "fields":
			return bundle.ObjectImportResult{Path: "/x", Problems: map[string][]string{"title": {"required"}, "price": {"min", "strange"}}}, errors.New("fields")
		case "text":
			return bundle.ObjectImportResult{}, fmt.Errorf("%w: Parent path /x not found", bundle.ErrNotFound)
		case "right":
			return bundle.ObjectImportResult{}, bundle.ErrForbidden
		}
		return bundle.ObjectImportResult{}, failure
	}}
	request := baseRequest()
	request.Rows = []importer.Row{{Number: 2, Cells: []string{"fields"}}, {Number: 3, Cells: []string{"text"}}, {Number: 4, Cells: []string{"right"}}}
	got, _ := json.Marshal(runRows(t, host, request))
	for _, want := range []string{
		`{"field":"price","message":"The number is too small."},{"field":"price","message":"The value is not valid."},{"field":"title","message":"This field is required."}`,
		`{"message":"Parent path /x not found"}`, `{"message":"You do not have the right for this."}`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	// An unexpected error stops the import and is not shown as a row.
	request.Rows = []importer.Row{{Number: 2, Cells: []string{"other"}}}
	j, err := newJob(context.Background(), host, bundletest.UserAccess(t, 7, false), request, []string{"de", "en"}, same)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.run(context.Background()); !errors.Is(err, failure) {
		t.Fatalf("error = %v", err)
	}
}

func TestImportRefusesRequests(t *testing.T) {
	for name, change := range map[string]func(*importRequest){
		"no rows":          func(r *importRequest) { r.Rows = nil },
		"too many rows":    func(r *importRequest) { r.Rows = make([]importer.Row, maxBatch+1) },
		"source":           func(r *importRequest) { r.Source = "xml" },
		"mode":             func(r *importRequest) { r.Mode = "delete" },
		"decimal":          func(r *importRequest) { r.Decimal = "x" },
		"forbidden class":  func(r *importRequest) { r.ClassID = 2 },
		"unknown class":    func(r *importRequest) { r.ClassID = 3 },
		"password":         func(r *importRequest) { r.Columns = append(r.Columns, column{Target: "field", Field: "secret"}) },
		"unknown field":    func(r *importRequest) { r.Columns = append(r.Columns, column{Target: "field", Field: "nope"}) },
		"unknown target":   func(r *importRequest) { r.Columns = append(r.Columns, column{Target: "owner"}) },
		"same target":      func(r *importRequest) { r.Columns = append(r.Columns, column{Target: "field", Field: "sku"}) },
		"language missing": func(r *importRequest) { r.Columns = append(r.Columns, column{Target: "field", Field: "title"}) },
		"language unknown": func(r *importRequest) {
			r.Columns = append(r.Columns, column{Target: "field", Field: "title", Language: "xx"})
		},
		"language on plain":   func(r *importRequest) { r.Columns[1].Language = "de" },
		"match unknown":       func(r *importRequest) { r.Match = "field:nope" },
		"match not assigned":  func(r *importRequest) { r.Match = "key" },
		"match on translated": func(r *importRequest) { r.Match = "field:title" },
		"match on long text": func(r *importRequest) {
			r.Columns = append(r.Columns, column{Target: "field", Field: "text"})
			r.Match = "field:text"
		},
		"match empty": func(r *importRequest) { r.Match = "" },
	} {
		request := baseRequest()
		change(&request)
		var refused textError
		if _, err := newJob(context.Background(), &fakeHost{}, bundletest.UserAccess(t, 7, false), request, []string{"de", "en"}, same); !errors.As(err, &refused) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}
