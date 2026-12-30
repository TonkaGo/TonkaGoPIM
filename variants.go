package tonkagopim

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/TonkaGo/TonkaGoCore/bundle"
)

// Variants are objects below a product of the same class. They inherit
// every value that they do not set themselves.

// maxVariants is the number of variants of one request.
const maxVariants = 200

// variantHost is what the variants need from the core.
type variantHost interface {
	importHost
	bundle.ObjectStateHost
}

type variantAxis struct {
	Name    string         `json:"name"`
	Title   string         `json:"title"`
	Options []optionChoice `json:"options"`
}

type optionChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type variantInfo struct {
	ID        int64          `json:"id"`
	Key       string         `json:"key"`
	Path      string         `json:"path"`
	Published bool           `json:"published"`
	Locked    bool           `json:"locked"`
	Values    map[string]any `json:"values"`
	Own       map[string]any `json:"own"`
}

type productView struct {
	Product     variantInfo   `json:"product"`
	Class       string        `json:"class"`
	Inheritance bool          `json:"inheritance"`
	Axes        []variantAxis `json:"axes"`
	Fields      []fieldInfo   `json:"fields"`
	Variants    []variantInfo `json:"variants"`
}

// product is a checked parent of variants with its class.
type product struct {
	state  *bundle.ObjectState
	class  *bundle.ClassDetail
	axes   []variantAxis
	fields []fieldInfo
}

// loadProduct returns a textError for an object that cannot have variants.
func loadProduct(ctx context.Context, host bundle.Host, states variantHost, access bundle.Access, id int64, translate func(string) string) (*product, error) {
	refuse := func(text string) (*product, error) { return nil, textError{translate(text)} }
	state, err := states.ObjectState(ctx, access, id)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return refuse("Choose a product.")
	}
	if state.Inherits {
		return refuse("This object is a variant itself. Choose its product.")
	}
	classes, err := host.Classes(ctx)
	if err != nil {
		return nil, err
	}
	result := &product{state: state, axes: []variantAxis{}, fields: []fieldInfo{}}
	for _, class := range classes {
		if class.Key != state.ClassKey {
			continue
		}
		if result.class, err = states.ClassDetail(ctx, access, class.ID); err != nil && !errors.Is(err, bundle.ErrForbidden) {
			return nil, err
		}
	}
	if result.class == nil {
		return refuse("Choose a product.")
	}
	for _, field := range result.class.Fields {
		// A language version of a field belongs to the object editor.
		if field.Localized || field.Locked {
			continue
		}
		title := cmp.Or(field.Title, field.Name)
		switch {
		case field.Type == "select" && len(field.Options) > 0:
			axis := variantAxis{Name: field.Name, Title: title}
			for _, option := range field.Options {
				axis.Options = append(axis.Options, optionChoice(option))
			}
			result.axes = append(result.axes, axis)
		case matchable(field.Type):
			result.fields = append(result.fields, fieldInfo{Name: field.Name, Title: title, Type: field.Type})
		}
	}
	return result, nil
}

// view keeps the values that the page shows and leaves out all others.
func (p *product) view(state bundle.ObjectState) variantInfo {
	info := variantInfo{
		ID: state.ID, Key: state.Key, Path: state.Path, Published: state.Published, Locked: state.Locked,
		Values: map[string]any{}, Own: map[string]any{},
	}
	for name := range p.names() {
		if value, ok := state.Data[name]; ok {
			info.Values[name] = value
		}
		if value, ok := state.Own[name]; ok {
			info.Own[name] = value
		}
	}
	return info
}

func (p *product) names() map[string]bool {
	names := map[string]bool{}
	for _, axis := range p.axes {
		names[axis.Name] = true
	}
	for _, field := range p.fields {
		names[field.Name] = true
	}
	return names
}

// variants returns the children that are variants, by id.
func (p *product) variants(ctx context.Context, states variantHost, access bundle.Access) ([]bundle.ObjectState, error) {
	children, err := states.ChildStates(ctx, access, p.state.ID)
	if errors.Is(err, bundle.ErrForbidden) {
		return nil, nil
	}
	return slices.DeleteFunc(children, func(child bundle.ObjectState) bool {
		return !child.Inherits || child.ClassKey != p.state.ClassKey
	}), err
}

func (b *pimBundle) variantCaller(w http.ResponseWriter, r *http.Request) (bundle.Host, variantHost, bundle.Access, bool) {
	host, imports, access, ok := b.caller(w, r)
	if !ok {
		return nil, nil, access, false
	}
	states, ok := imports.(variantHost)
	if !ok {
		internalError(w, r, errors.New("the core has no object states, update TonkaGoCore"))
	}
	return host, states, access, ok
}

// refused answers a request that ended with an error.
func refused(w http.ResponseWriter, r *http.Request, err error) {
	if text, ok := errors.AsType[textError](err); ok {
		respondError(w, http.StatusBadRequest, text.text)
		return
	}
	internalError(w, r, err)
}

func (b *pimBundle) serveProduct(w http.ResponseWriter, r *http.Request) {
	host, states, access, ok := b.variantCaller(w, r)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	p, err := loadProduct(r.Context(), host, states, access, id, bundle.Translator(r))
	if err != nil {
		refused(w, r, err)
		return
	}
	children, err := p.variants(r.Context(), states, access)
	if err != nil {
		internalError(w, r, err)
		return
	}
	view := productView{
		Product: p.view(*p.state), Class: p.class.Name, Inheritance: p.class.AllowInheritance,
		Axes: p.axes, Fields: p.fields, Variants: []variantInfo{},
	}
	for _, child := range children {
		view.Variants = append(view.Variants, p.view(child))
	}
	respondJSON(w, http.StatusOK, view)
}

// variantRow creates a variant or, with an ID, changes it.
type variantRow struct {
	ID     int64          `json:"id"`
	Key    string         `json:"key"`
	Values map[string]any `json:"values"`
}

type variantRequest struct {
	ProductID int64        `json:"product_id"`
	Publish   bool         `json:"publish"`
	DryRun    bool         `json:"dry_run"`
	Variants  []variantRow `json:"variants"`
}

func (b *pimBundle) serveVariants(w http.ResponseWriter, r *http.Request) {
	host, states, access, ok := b.variantCaller(w, r)
	if !ok {
		return
	}
	t := bundle.Translator(r)
	var request variantRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		respondError(w, http.StatusBadRequest, t("The request is not valid."))
		return
	}
	results, err := saveVariants(r.Context(), host, states, access, request, t)
	if err != nil {
		refused(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"results": results})
}

// saveVariants checks every row before it writes the first one. A refused
// row therefore stops all of them, unless the data changed in between.
func saveVariants(ctx context.Context, host bundle.Host, states variantHost, access bundle.Access, request variantRequest, translate func(string) string) ([]rowResult, error) {
	if len(request.Variants) == 0 || len(request.Variants) > maxVariants {
		return nil, textError{translate("The request is not valid.")}
	}
	p, err := loadProduct(ctx, host, states, access, request.ProductID, translate)
	if err != nil {
		return nil, err
	}
	if !p.class.AllowInheritance {
		return nil, textError{translate("The class does not allow object inheritance.")}
	}
	if request.Publish && !p.state.Published {
		return nil, textError{translate("Publish the product first, then its variants.")}
	}
	children, err := p.variants(ctx, states, access)
	if err != nil {
		return nil, err
	}
	known := map[int64]bool{}
	for _, child := range children {
		known[child.ID] = true
	}
	names, keys := p.names(), map[string]bool{}
	for _, row := range request.Variants {
		for name := range row.Values {
			if !names[name] {
				return nil, textError{translate("The request is not valid.")}
			}
		}
		if row.ID != 0 && !known[row.ID] {
			return nil, textError{translate("A variant no longer belongs to this product. Load the product again.")}
		}
	}
	run := func(dryRun bool) (results []rowResult, failed bool, err error) {
		clear(keys)
		for i, row := range request.Variants {
			result := rowResult{Row: i}
			key := strings.TrimSpace(row.Key)
			if row.ID == 0 && keys[strings.ToLower(key)] {
				result.Status, result.Problems = "error", []rowProblem{{Message: translate("Two variants have the same key.")}}
			} else {
				keys[strings.ToLower(key)] = row.ID == 0
				outcome, writeErr := states.ImportObject(ctx, access, bundle.ObjectImport{
					ClassKey: p.class.Key, ID: row.ID, ParentPath: p.state.Path, Key: key, Data: row.Values, Publish: request.Publish,
				}, dryRun)
				result.Status, result.ID, result.Path, result.Changed = outcome.Action, outcome.ID, outcome.Path, outcome.Changed
				if writeErr != nil {
					result.Status = "error"
					if result.Problems, err = problemsOf(translate, outcome, writeErr); err != nil {
						return nil, false, err
					}
				}
			}
			failed = failed || result.Status == "error"
			results = append(results, result)
		}
		return results, failed, nil
	}
	results, failed, err := run(true)
	if err != nil || failed || request.DryRun {
		return results, err
	}
	results, _, err = run(false)
	if err == nil {
		slog.InfoContext(ctx, "pim variants", "product", p.state.ID, "user", access.UserID(), "rows", len(results))
	}
	return results, err
}
