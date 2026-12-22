package tonkagopim

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TonkaGo/TonkaGoCore/bundle"
	pimadmin "github.com/TonkaGo/TonkaGoPIM/admin"
	"github.com/TonkaGo/TonkaGoPIM/importer"
)

// maxImportBody is one batch of rows as JSON.
const maxImportBody = 40 << 20

func (b *pimBundle) serveAdmin(w http.ResponseWriter, r *http.Request) {
	switch path := strings.Trim(strings.TrimPrefix(r.URL.Path, adminRoute), "/"); path {
	case "", "variants", "channels":
		if allowMethod(w, r, http.MethodGet) {
			servePage(w, r, path)
		}
	case "static/pim.css":
		serveStatic(w, "pim.css", "text/css; charset=utf-8")
	case "static/common.js", "static/import.js", "static/variants.js", "static/channels.js":
		serveStatic(w, strings.TrimPrefix(path, "static/"), "text/javascript; charset=utf-8")
	case "api/classes":
		if allowMethod(w, r, http.MethodGet) {
			b.serveClasses(w, r)
		}
	case "api/read":
		if allowMethod(w, r, http.MethodPost) {
			b.serveRead(w, r)
		}
	case "api/import":
		if allowMethod(w, r, http.MethodPost) {
			b.serveImport(w, r)
		}
	case "api/product":
		if allowMethod(w, r, http.MethodGet) {
			b.serveProduct(w, r)
		}
	case "api/variants":
		if allowMethod(w, r, http.MethodPost) {
			b.serveVariants(w, r)
		}
	case "api/channels":
		if allowMethod(w, r, http.MethodGet) {
			b.serveChannels(w, r)
		}
	case "api/channels/save":
		if allowMethod(w, r, http.MethodPost) {
			b.serveChannelSave(w, r)
		}
	case "api/channels/delete":
		if allowMethod(w, r, http.MethodPost) {
			b.serveChannelDelete(w, r)
		}
	case "api/channels/report":
		if allowMethod(w, r, http.MethodGet) {
			b.serveChannelReport(w, r)
		}
	case "api/channels/export":
		if allowMethod(w, r, http.MethodGet) {
			b.serveChannelExport(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func allowMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	respondError(w, http.StatusMethodNotAllowed, bundle.Translator(r)("Method not allowed."))
	return false
}

// scriptTextPattern matches the texts that the admin script translates.
var scriptTextPattern = regexp.MustCompile(`\bt\(("(?:[^"\\]|\\.)*")`)

// scriptTexts lists the English texts used in the scripts.
var scriptTexts = sync.OnceValue(func() []string {
	var texts []string
	for _, name := range []string{"common.js", "import.js", "variants.js", "channels.js"} {
		script, err := fs.ReadFile(pimadmin.Files, "static/"+name)
		if err != nil {
			panic(err)
		}
		for _, match := range scriptTextPattern.FindAllSubmatch(script, -1) {
			var text string
			if err := json.Unmarshal(match[1], &text); err != nil {
				panic(err)
			}
			texts = append(texts, text)
		}
	}
	return texts
})

// adminPage is one page of the bundle; Key names its template and script.
type adminPage struct{ Path, Key, Title, Icon string }

func (p adminPage) Route() string { return strings.TrimRight(adminRoute+"/"+p.Path, "/") }

var adminPages = []adminPage{
	{Key: "import", Title: "Import objects", Icon: "upload_file"},
	{Path: "variants", Key: "variants", Title: "Variants", Icon: "grid_on"},
	{Path: "channels", Key: "channels", Title: "Output channels", Icon: "output"},
}

func servePage(w http.ResponseWriter, r *http.Request, path string) {
	current := adminPages[slices.IndexFunc(adminPages, func(p adminPage) bool { return p.Path == path })]
	t := bundle.Translator(r)
	dictionary := map[string]string{}
	for _, text := range scriptTexts() {
		dictionary[text] = t(text)
	}
	// json.Marshal escapes <, > and &, so no text can close the script tag.
	texts, err := json.Marshal(dictionary)
	if err != nil {
		http.Error(w, t("Could not render template."), http.StatusInternalServerError)
		return
	}
	page, err := template.New("layout.html").Funcs(template.FuncMap{
		"t":    t,
		"lang": func() string { return cmp.Or(r.Header.Get("X-Tonkago-Language"), "en") },
	}).ParseFS(pimadmin.Files, "templates/layout.html", "templates/"+current.Key+".html")
	var output bytes.Buffer
	if err == nil {
		err = page.Execute(&output, map[string]any{
			"Version": Version, "Texts": template.JS(texts), "Page": current, "Pages": adminPages,
			"MaxMB": importer.MaxFileBytes >> 20, "MaxRows": importer.MaxRows, "MaxVariants": maxVariants,
		})
	}
	if err != nil {
		slog.Error("pim page", "error", err)
		http.Error(w, t("Could not render template."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(output.Bytes())
}

func serveStatic(w http.ResponseWriter, name, contentType string) {
	data, err := fs.ReadFile(pimadmin.Files, "static/"+name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(data)
}

func respondJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func respondError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// internalError logs the reason and hides it from the browser.
func internalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "pim request", "path", r.URL.Path, "error", err)
	respondError(w, http.StatusInternalServerError, bundle.Translator(r)("The server could not finish the request."))
}

// caller returns the host and the user, or answers the request.
func (b *pimBundle) caller(w http.ResponseWriter, r *http.Request) (bundle.Host, importHost, bundle.Access, bool) {
	host := b.boundHost()
	imports, ok := host.(importHost)
	if !ok {
		internalError(w, r, errors.New("the core has no object import, update TonkaGoCore"))
		return nil, nil, bundle.Access{}, false
	}
	access, err := host.AccessFromRequest(r)
	if err != nil {
		respondError(w, http.StatusForbidden, bundle.Translator(r)("You do not have the right for this."))
		return nil, nil, bundle.Access{}, false
	}
	return host, imports, access, true
}

type fieldInfo struct {
	Name      string `json:"name"`
	Title     string `json:"title"`
	Type      string `json:"type"`
	Localized bool   `json:"localized"`
	Required  bool   `json:"required"`
	Match     bool   `json:"match"`
}

type classInfo struct {
	ID     int64       `json:"id"`
	Key    string      `json:"key"`
	Name   string      `json:"name"`
	Fields []fieldInfo `json:"fields"`
}

func (b *pimBundle) serveClasses(w http.ResponseWriter, r *http.Request) {
	host, imports, access, ok := b.caller(w, r)
	if !ok {
		return
	}
	all, err := host.Classes(r.Context())
	if err != nil {
		internalError(w, r, err)
		return
	}
	classes := []classInfo{}
	for _, item := range all {
		detail, err := imports.ClassDetail(r.Context(), access, item.ID)
		if errors.Is(err, bundle.ErrForbidden) || (err == nil && detail == nil) {
			continue
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		class := classInfo{ID: detail.ID, Key: detail.Key, Name: detail.Name, Fields: []fieldInfo{}}
		for _, field := range detail.Fields {
			if importable(field) {
				class.Fields = append(class.Fields, fieldInfo{
					Name: field.Name, Title: cmp.Or(field.Title, field.Name), Type: field.Type, Localized: field.Localized,
					Required: field.Required, Match: !field.Localized && matchable(field.Type),
				})
			}
		}
		classes = append(classes, class)
	}
	languages, err := languageCodes(r, host)
	if err != nil {
		internalError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"classes": classes, "languages": languages})
}

func matchable(fieldType string) bool {
	for _, candidate := range matchTypes {
		if candidate == fieldType {
			return true
		}
	}
	return false
}

func languageCodes(r *http.Request, host bundle.Host) ([]string, error) {
	all, err := host.Languages(r.Context())
	if err != nil {
		return nil, err
	}
	codes := []string{}
	for _, language := range all {
		if language.Active {
			codes = append(codes, language.Code)
		}
	}
	return codes, nil
}

// serveRead parses the file of the request body and returns its table.
func (b *pimBundle) serveRead(w http.ResponseWriter, r *http.Request) {
	host, _, _, ok := b.caller(w, r)
	if !ok {
		return
	}
	t := bundle.Translator(r)
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, importer.MaxFileBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		respondError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf(t("The file is larger than %d MB."), importer.MaxFileBytes>>20))
		return
	}
	if err != nil {
		respondError(w, http.StatusBadRequest, t("The request is not valid."))
		return
	}
	languages, err := languageCodes(r, host)
	if err != nil {
		internalError(w, r, err)
		return
	}
	select {
	case b.reading <- struct{}{}:
		defer func() { <-b.reading }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), maxReadTime)
	defer cancel()
	table, err := importer.Read(ctx, r.URL.Query().Get("name"), content, languages, r.URL.Query().Get("sheet"))
	var problem *importer.Error
	if errors.As(err, &problem) {
		respondError(w, http.StatusBadRequest, fmt.Sprintf(t(problem.Text), problem.Args...))
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, table)
}

// maxReadTime ends the reading of a file that takes too long.
const maxReadTime = 30 * time.Second

// serveImport checks or imports one batch of rows.
func (b *pimBundle) serveImport(w http.ResponseWriter, r *http.Request) {
	host, imports, access, ok := b.caller(w, r)
	if !ok {
		return
	}
	t := bundle.Translator(r)
	var request importRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImportBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondError(w, http.StatusBadRequest, t("The request is not valid."))
		return
	}
	languages, err := languageCodes(r, host)
	if err != nil {
		internalError(w, r, err)
		return
	}
	j, err := newJob(r.Context(), imports, access, request, languages, t)
	var refused textError
	if errors.As(err, &refused) {
		respondError(w, http.StatusBadRequest, refused.text)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	results, err := j.run(r.Context())
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !request.DryRun {
		logImport(j, results)
	}
	respondJSON(w, http.StatusOK, map[string]any{"results": results})
}
