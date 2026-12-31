// Package tonkagopim is the PIM bundle of TonkaGo: it imports objects from
// CSV, Excel and JSON files, creates the variants of a product and exports
// objects for output channels.
//
// Register it in the project binary with
//
//	tonkago.WithBundle(tonkagopim.Bundle())
package tonkagopim

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/TonkaGo/TonkaGoCore"
	"github.com/TonkaGo/TonkaGoCore/bundle"
)

// Version of the bundle, shown in the Studio.
const Version = "2026.12.2-beta"

const (
	adminRoute       = "/admin/plugins/pim"
	permissionManage = "pim.manage"
)

// BundleManifest is the public description of the bundle.
var BundleManifest = tonkago.BundleManifest{
	Key:               "pim",
	Name:              "TonkaGoPIM",
	Version:           Version,
	MinCore:           "2026.12.0",
	MinStudio:         "2026.12.0",
	Description:       "Product data for TonkaGo: import with preview, variants and output channels",
	Permissions:       []string{permissionManage},
	PermissionCatalog: []tonkago.BundlePermission{{Key: permissionManage, Label: "Manage PIM"}},
	Navigation: []tonkago.BundleNavigationItem{
		{Key: "pim", Label: "PIM", PageLabel: "Product import", Icon: "inventory_2", Route: adminRoute, Sidebar: true, Group: "structure"},
		{Key: "pim-variants", Label: "Product variants", Icon: "grid_on", Route: adminRoute + "/variants", Parent: "pim"},
		{Key: "pim-channels", Label: "Output channels", Icon: "output", Route: adminRoute + "/channels", Parent: "pim"},
	},
	Routes: []tonkago.BundleRoute{
		{Method: "GET", Path: adminRoute},
		{Method: "GET", Path: adminRoute + "/variants"},
		{Method: "GET", Path: adminRoute + "/api/product"},
		{Method: "POST", Path: adminRoute + "/api/variants"},
		{Method: "GET", Path: adminRoute + "/channels"},
		{Method: "GET", Path: adminRoute + "/api/channels"},
		{Method: "POST", Path: adminRoute + "/api/channels/save"},
		{Method: "POST", Path: adminRoute + "/api/channels/delete"},
		{Method: "GET", Path: adminRoute + "/api/channels/report"},
		{Method: "GET", Path: adminRoute + "/api/channels/export"},
		{Method: "GET", Path: adminRoute + "/api/classes"},
		{Method: "POST", Path: adminRoute + "/api/read"},
		{Method: "POST", Path: adminRoute + "/api/import"},
	},
}

var (
	_ tonkago.Bundle        = (*pimBundle)(nil)
	_ tonkago.LabelProvider = (*pimBundle)(nil)
	_ bundle.HostAware      = (*pimBundle)(nil)
)

type pimBundle struct {
	mu   sync.Mutex
	host bundle.Host
	// reading limits how many files are unpacked at the same time.
	reading chan struct{}
	// exporting limits how many exports are held in memory.
	exporting chan struct{}
}

// Bundle returns the bundle for registration with tonkago.WithBundle.
func Bundle() tonkago.Bundle {
	return &pimBundle{reading: make(chan struct{}, 2), exporting: make(chan struct{}, 2)}
}

func (b *pimBundle) Manifest() tonkago.BundleManifest { return BundleManifest }

func (b *pimBundle) AdminHandler() http.Handler { return http.HandlerFunc(b.serveAdmin) }

// BindHost receives the core host.
func (b *pimBundle) BindHost(host bundle.Host) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.host = host
}

func (b *pimBundle) boundHost() bundle.Host {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.host
}

//go:embed translations/studio.json
var labelsJSON []byte

var labelLanguages = []string{"de", "fr", "it", "es"}

// labels maps the English source to German, French, Italian and Spanish.
var labels = sync.OnceValue(func() map[string][4]string {
	var rows map[string][4]string
	if err := json.Unmarshal(labelsJSON, &rows); err != nil {
		panic(err)
	}
	return rows
})

// Labels implements tonkago.LabelProvider.
func (*pimBundle) Labels() map[string]map[string]string {
	out := map[string]map[string]string{}
	for i, language := range labelLanguages {
		out[language] = map[string]string{}
		for text, row := range labels() {
			out[language][text] = row[i]
		}
	}
	return out
}
