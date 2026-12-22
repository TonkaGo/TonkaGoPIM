package tonkagopim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/TonkaGo/TonkaGoCore/bundle"
	"github.com/TonkaGo/TonkaGoCore/bundle/bundletest"
	"github.com/TonkaGo/TonkaGoPIM/importer"
	"github.com/TonkaGo/TonkaGoPIM/migrations"
)

var channelClass = &bundle.ClassDetail{ID: 1, Key: "product", Name: "Product", Fields: []bundle.ClassField{
	{Name: "title", Type: "input", Localized: true, Required: true}, {Name: "price", Type: "number"},
	{Name: "active", Type: "checkbox"}, {Name: "image", Type: "asset"}, {Name: "tags", Type: "multiselect"}, {Name: "secret", Type: "password"},
}}

// channelFake has a complete, an incomplete and an empty product.
type channelFake struct {
	bundle.Host
	fakeHost
	query bundle.ObjectQuery
}

func (h *channelFake) EachObject(_ context.Context, _ bundle.Access, query bundle.ObjectQuery, visit func(bundle.Object) bool) error {
	h.query = query
	for i, raw := range []string{
		`{"title": {"de": "Zelt", "en": "=Tent", "fr": "Tente"}, "price": -5, "active": false, "image": 7, "tags": ["a", "b"], "secret": "x"}`,
		`{"title": {"de": "Seil", "en": " "}, "price": 0, "image": 8}`,
		`{}`,
	} {
		var data map[string]any
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&data); err != nil {
			return err
		}
		if !visit(bundle.Object{ID: int64(i + 1), Key: fmt.Sprintf("p%d", i+1), Path: fmt.Sprintf("/shop/p%d", i+1), Data: data}) {
			return nil
		}
	}
	return nil
}

func (h *channelFake) GetAsset(_ context.Context, _ bundle.Access, id int64) (*bundle.Asset, error) {
	if id == 7 {
		return &bundle.Asset{ID: 7, Path: "/img/tent.jpg"}, nil
	}
	return nil, bundle.ErrForbidden
}

func TestCheckChannel(t *testing.T) {
	good := channel{Name: " Web ", Fields: []string{"price", "title", "secret", "nope"}, Required: []string{"title", "active"}, Languages: []string{"en", "xx", "de"}}
	got, err := checkChannel(good, channelClass, []string{"de", "en"}, same)
	if err != nil || fmt.Sprint(got.Name, got.Fields, got.Required, got.Languages) != "Web[title price] [title] [de en]" {
		t.Fatalf("%+v, %v", got, err)
	}
	for name, change := range map[string]func(*channel){
		"name": func(c *channel) { c.Name = " " }, "long name": func(c *channel) { c.Name = strings.Repeat("ä", 101) },
		"fields": func(c *channel) { c.Fields = []string{"secret"} }, "languages": func(c *channel) { c.Languages = nil },
	} {
		c := good
		change(&c)
		var refused textError
		if _, err := checkChannel(c, channelClass, []string{"de"}, same); !errors.As(err, &refused) {
			t.Errorf("%s = %v", name, err)
		}
	}
	// Without a translated field the languages do not matter.
	if got, err := checkChannel(channel{Name: "x", Fields: []string{"price"}, Languages: []string{"de"}}, channelClass, []string{"de"}, same); err != nil || len(got.Languages) != 0 {
		t.Errorf("%+v, %v", got, err)
	}
}

func testOutput() output {
	return newOutput(channel{Fields: []string{"title", "price", "active", "image", "tags", "gone", "secret"}, Required: []string{"title", "price"}, Languages: []string{"de", "en", "xx"}}, channelClass, []string{"de", "en", "fr"})
}

func TestChannelReport(t *testing.T) {
	host := &channelFake{}
	report, err := testOutput().report(context.Background(), host, bundletest.UserAccess(t, 7, false))
	if err != nil {
		t.Fatal(err)
	}
	if !host.query.Inherited || host.query.Published == nil || !*host.query.Published || host.query.ClassID != 1 {
		t.Errorf("query = %+v", host.query)
	}
	// Zero and false are values, blanks are not.
	want := "3 1 [{de 66 [] 2} {en 50 [] 1}] [gone secret] [{2 /shop/p2 [{de 100 [] 0} {en 50 [title] 0}]} {3 /shop/p3 [{de 0 [title price] 0} {en 0 [title price] 0}]}]"
	if got := fmt.Sprint(report.Total, report.Complete, report.Languages, report.Gone, report.Incomplete); got != want {
		t.Errorf("report\n%s\nwant\n%s", got, want)
	}
}

func TestChannelExport(t *testing.T) {
	host := &channelFake{}
	export := func() *exporter {
		return &exporter{output: testOutput(), host: host, access: bundletest.UserAccess(t, 7, false), paths: map[string]string{}}
	}
	content, err := export().csv(context.Background(), host, false)
	want := "\ufeffid,key,parent,title.de,title.en,price,active,image,tags\n1,p1,/shop,Zelt,'=Tent,-5,false,/img/tent.jpg,a|b\n2,p2,/shop,Seil, ,0,,8,\n3,p3,/shop,,,,,,\n"
	if strings.ReplaceAll(string(content), `" "`, " ") != want || err != nil {
		t.Errorf("csv\n%q\n%v", content, err)
	}
	if table, err := importer.Read(t.Context(), "a.csv", content, []string{"de", "en"}, ""); err != nil || len(table.Rows) != 3 {
		t.Errorf("the import cannot read the export: %+v, %v", table, err)
	}
	content, err = export().json(context.Background(), host, true)
	want = `[{"active":false,"id":1,"image":"/img/tent.jpg","key":"p1","parent":"/shop","price":-5,"tags":["a","b"],"title":{"de":"Zelt","en":"=Tent"}}]`
	if strings.ReplaceAll(string(content), "\n", "") != want || err != nil {
		t.Errorf("json\n%s\n%v", content, err)
	}
}

func TestChannelStore(t *testing.T) {
	db := bundletest.DB(t, "pim", migrations.FS)
	ctx := context.Background()
	var classID, userID int64
	if err := db.QueryRow(ctx, `INSERT INTO object_classes (key, name, definition) VALUES ('product', 'Product', '{"fields": []}') RETURNING id`).Scan(&classID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, display_name) VALUES ('editor', 'e@example.com', 'x', 'E') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	c := channel{Name: "Web", ClassID: classID, Fields: []string{"title"}, Required: []string{}, Languages: []string{"de"}}
	id, err := saveChannel(ctx, db, c, userID, same)
	if err != nil {
		t.Fatal(err)
	}
	var refused textError
	c.Name = "WEB"
	if _, err := saveChannel(ctx, db, c, userID, same); !errors.As(err, &refused) {
		t.Errorf("same name = %v", err)
	}
	c.Name = "Print"
	second, err := saveChannel(ctx, db, c, userID, same)
	if err != nil {
		t.Fatal(err)
	}
	c.ID, c.Version, c.Name = second, 1, "web"
	if _, err := saveChannel(ctx, db, c, userID, same); !errors.As(err, &refused) {
		t.Errorf("rename to a used name = %v", err)
	}
	c.Name, c.Required = "Catalog", []string{"title"}
	if _, err := saveChannel(ctx, db, c, userID, same); err != nil {
		t.Fatal(err)
	}
	if _, err := saveChannel(ctx, db, c, userID, same); !errors.As(err, &refused) {
		t.Errorf("old version = %v", err)
	}
	list, err := listChannels(ctx, db, 0)
	if err != nil || len(list) != 2 || list[0].Name != "Catalog" || list[0].Version != 2 || fmt.Sprint(list[0].Required) != "[title]" || list[1].ID != id {
		t.Errorf("list = %+v, %v", list, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM object_classes WHERE id = $1`, classID); err != nil {
		t.Fatal(err)
	}
	if list, err := listChannels(ctx, db, 0); err != nil || len(list) != 0 {
		t.Errorf("after the class = %+v, %v", list, err)
	}
}
