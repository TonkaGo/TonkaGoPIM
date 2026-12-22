package tonkagopim

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/TonkaGo/TonkaGoCore/bundle"
	"github.com/TonkaGo/TonkaGoCore/bundle/bundletest"
)

// variantFake is a product with the variant 11, the variant 20 of another
// product and an object 12 that does not inherit.
type variantFake struct {
	bundle.Host
	fakeHost
	inheritance bool
	draft       bool
}

func (h *variantFake) Classes(context.Context) ([]bundle.ClassInfo, error) {
	return []bundle.ClassInfo{{ID: 3, Key: "other"}, {ID: 1, Key: "product"}}, nil
}

func (h *variantFake) ClassDetail(context.Context, bundle.Access, int64) (*bundle.ClassDetail, error) {
	return &bundle.ClassDetail{ID: 1, Key: "product", Name: "Product", AllowInheritance: h.inheritance, Fields: []bundle.ClassField{
		{Name: "size", Title: "Size", Type: "select", Options: []bundle.ClassOption{{Value: "s", Label: "Small"}, {Value: "m", Label: "Medium"}}},
		{Name: "label", Type: "select", Localized: true, Options: []bundle.ClassOption{{Value: "a", Label: "A"}}},
		{Name: "price", Type: "number"}, {Name: "erp", Type: "input", Locked: true}, {Name: "title", Type: "input", Localized: true},
	}}, nil
}

func (h *variantFake) ObjectState(_ context.Context, _ bundle.Access, id int64) (*bundle.ObjectState, error) {
	switch id {
	case 10:
		return &bundle.ObjectState{Object: bundle.Object{ID: 10, Key: "tent", Path: "/tent", ClassKey: "product", Published: !h.draft, Data: map[string]any{"price": 5, "erp": "secret"}}}, nil
	case 11:
		return &bundle.ObjectState{Object: bundle.Object{ID: 11, ClassKey: "product"}, Inherits: true}, nil
	}
	return nil, nil
}

func (h *variantFake) ChildStates(context.Context, bundle.Access, int64) ([]bundle.ObjectState, error) {
	return []bundle.ObjectState{
		{Object: bundle.Object{ID: 11, Key: "tent-s", ClassKey: "product", Data: map[string]any{"size": "s", "price": 5, "erp": "x"}}, Inherits: true, Own: map[string]any{"size": "s"}},
		{Object: bundle.Object{ID: 12, ClassKey: "product"}},
	}, nil
}

func TestSaveVariantsChecksAllRowsFirst(t *testing.T) {
	access := bundletest.UserAccess(t, 7, false, permissionManage)
	save := func(host *variantFake, request variantRequest) ([]rowResult, error) {
		request.ProductID = 10
		return saveVariants(context.Background(), host, host, access, request, same)
	}
	rows := []variantRow{{ID: 11, Values: map[string]any{"price": 9}}, {Key: "tent-m", Values: map[string]any{"size": "m"}}}

	host := &variantFake{inheritance: true}
	results, err := save(host, variantRequest{Variants: rows, Publish: true})
	if err != nil || len(results) != 2 || results[0].Status != "update" || results[1].Status != "create" || results[1].Path != "/tent/tent-m" {
		t.Fatalf("results = %+v, %v", results, err)
	}
	if fmt.Sprint(host.dry) != "[true true false false]" || host.imports[3].ParentPath != "/tent" || !host.imports[3].Publish {
		t.Fatalf("calls = %v %+v", host.dry, host.imports)
	}

	// One refused row keeps the others from being written.
	host = &variantFake{inheritance: true}
	host.answer = func(row bundle.ObjectImport) (bundle.ObjectImportResult, error) {
		if row.Key == "tent-m" {
			return bundle.ObjectImportResult{Problems: map[string][]string{"price": {"min"}}}, bundle.ErrInvalid
		}
		return bundle.ObjectImportResult{Action: "update"}, nil
	}
	results, err = save(host, variantRequest{Variants: rows})
	if err != nil || results[1].Status != "error" || results[1].Problems[0].Field != "price" || fmt.Sprint(host.dry) != "[true true]" {
		t.Fatalf("results = %+v, %v, calls %v", results, err, host.dry)
	}

	host = &variantFake{inheritance: true}
	results, err = save(host, variantRequest{Variants: []variantRow{{Key: "tent-m"}, {Key: " Tent-M "}}})
	if err != nil || results[0].Status != "create" || results[1].Status != "error" || fmt.Sprint(host.dry) != "[true]" {
		t.Fatalf("same key = %+v, %v, calls %v", results, err, host.dry)
	}

	for name, request := range map[string]variantRequest{
		"no rows":              {},
		"too many rows":        {Variants: make([]variantRow, maxVariants+1)},
		"other product":        {Variants: []variantRow{{ID: 20}}},
		"child without parent": {Variants: []variantRow{{ID: 12}}},
		"locked field":         {Variants: []variantRow{{ID: 11, Values: map[string]any{"erp": "1"}}}},
		"translated field":     {Variants: []variantRow{{ID: 11, Values: map[string]any{"title": "x"}}}},
	} {
		host := &variantFake{inheritance: true}
		var refused textError
		if _, err := save(host, request); !errors.As(err, &refused) || len(host.dry) != 0 {
			t.Errorf("%s: %v, calls %v", name, err, host.dry)
		}
	}
	var refused textError
	if _, err := save(&variantFake{inheritance: true, draft: true}, variantRequest{Variants: rows, Publish: true}); !errors.As(err, &refused) || !strings.Contains(refused.text, "first") {
		t.Errorf("draft product: %v", err)
	}
	if _, err := save(&variantFake{}, variantRequest{Variants: rows}); !errors.As(err, &refused) || !strings.Contains(refused.text, "inheritance") {
		t.Errorf("class without inheritance: %v", err)
	}
}

func TestLoadProductShowsOnlyFieldsOfThePage(t *testing.T) {
	host := &variantFake{inheritance: true}
	access := bundletest.UserAccess(t, 7, false, permissionManage)
	p, err := loadProduct(context.Background(), host, host, access, 10, same)
	if err != nil || len(p.axes) != 1 || p.axes[0].Options[1].Label != "Medium" || len(p.fields) != 1 || p.fields[0].Name != "price" {
		t.Fatalf("product = %+v, %v", p, err)
	}
	children, err := p.variants(context.Background(), host, access)
	if err != nil || len(children) != 1 || fmt.Sprint(p.view(children[0]).Values, p.view(children[0]).Own) != "map[price:5 size:s] map[size:s]" {
		t.Fatalf("variants = %+v, %v", children, err)
	}
	for _, id := range []int64{0, 11, 99} {
		var refused textError
		if _, err := loadProduct(context.Background(), host, host, access, id, same); !errors.As(err, &refused) {
			t.Errorf("object %d: %v", id, err)
		}
	}
}
