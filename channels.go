package tonkagopim

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/TonkaGo/TonkaGoCore/bundle"
	"github.com/TonkaGo/TonkaGoPIM/migrations"
)

// A channel says which fields and languages an output needs, for example a
// web shop or a printed catalog. It only reads published objects.

const (
	maxChannels       = 100
	maxChannelName    = 100
	maxIncompleteRows = 200
	maxExportBytes    = 64 << 20
)

var _ bundle.MigrationProvider = (*pimBundle)(nil)

// Migrations implements bundle.MigrationProvider.
func (*pimBundle) Migrations() fs.FS { return migrations.FS }

type channel struct {
	ID        int64    `json:"id"`
	Version   int      `json:"version"`
	Name      string   `json:"name"`
	ClassID   int64    `json:"class_id"`
	Fields    []string `json:"fields"`
	Required  []string `json:"required"`
	Languages []string `json:"languages"`
}

func listChannels(ctx context.Context, db bundle.DB, id int64) ([]channel, error) {
	rows, err := db.Query(ctx, `SELECT id, version, name, class_id, fields, required, languages
		FROM pim_channels WHERE $1::bigint = 0 OR id = $1 ORDER BY lower(name)`, id)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer rows.Close()
	channels := []channel{}
	for rows.Next() {
		var c channel
		if err := rows.Scan(&c.ID, &c.Version, &c.Name, &c.ClassID, &c.Fields, &c.Required, &c.Languages); err != nil {
			return nil, fmt.Errorf("read channel: %w", err)
		}
		channels = append(channels, c)
	}
	return channels, rows.Err()
}

// visibleClass returns nil for a class that the user may not use.
func visibleClass(ctx context.Context, host importHost, access bundle.Access, id int64) (*bundle.ClassDetail, error) {
	class, err := host.ClassDetail(ctx, access, id)
	if errors.Is(err, bundle.ErrForbidden) {
		return nil, nil
	}
	return class, err
}

// loadChannel returns a textError for a channel that the user cannot use.
func loadChannel(ctx context.Context, host bundle.Host, imports importHost, access bundle.Access, id int64, translate func(string) string) (channel, *bundle.ClassDetail, error) {
	missing := textError{translate("The channel does not exist.")}
	if id < 1 {
		return channel{}, nil, missing
	}
	found, err := listChannels(ctx, host.DB(), id)
	if err != nil {
		return channel{}, nil, err
	}
	if len(found) == 0 {
		return channel{}, nil, missing
	}
	class, err := visibleClass(ctx, imports, access, found[0].ClassID)
	if err != nil {
		return channel{}, nil, err
	}
	if class == nil {
		return channel{}, nil, missing
	}
	return found[0], class, nil
}

// checkChannel returns the cleaned channel or a textError.
func checkChannel(c channel, class *bundle.ClassDetail, languages []string, translate func(string) string) (channel, error) {
	refuse := func(text string) (channel, error) { return channel{}, textError{translate(text)} }
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > maxChannelName {
		return refuse("Enter a name with at most 100 characters.")
	}
	chosen, required := map[string]bool{}, map[string]bool{}
	for _, name := range c.Fields {
		chosen[name] = true
	}
	for _, name := range c.Required {
		required[name] = true
	}
	// The fields keep the order of the class; unknown names are dropped.
	c.Fields, c.Required = []string{}, []string{}
	localized := false
	for _, field := range class.Fields {
		if !chosen[field.Name] || !importable(field) {
			continue
		}
		c.Fields = append(c.Fields, field.Name)
		localized = localized || field.Localized
		if required[field.Name] {
			c.Required = append(c.Required, field.Name)
		}
	}
	if len(c.Fields) == 0 {
		return refuse("Choose at least one field.")
	}
	wanted := c.Languages
	c.Languages = []string{}
	for _, language := range languages {
		if localized && slices.Contains(wanted, language) {
			c.Languages = append(c.Languages, language)
		}
	}
	if localized && len(c.Languages) == 0 {
		return refuse("Choose at least one language.")
	}
	return c, nil
}

// saveChannel creates a channel without an id and changes one with an id.
func saveChannel(ctx context.Context, db bundle.DB, c channel, userID int64, translate func(string) string) (int64, error) {
	if c.ID == 0 {
		rows, err := db.Query(ctx, `INSERT INTO pim_channels (name, class_id, fields, required, languages, updated_by)
			SELECT $1, $2, $3, $4, $5, $6 WHERE (SELECT count(*) FROM pim_channels) < $7
			ON CONFLICT DO NOTHING RETURNING id`, c.Name, c.ClassID, c.Fields, c.Required, c.Languages, userID, maxChannels)
		if err != nil {
			return 0, fmt.Errorf("create channel: %w", err)
		}
		defer rows.Close()
		var id int64
		for rows.Next() {
			if err := rows.Scan(&id); err != nil {
				return 0, fmt.Errorf("create channel: %w", err)
			}
		}
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("create channel: %w", err)
		}
		if id == 0 {
			return 0, textError{translate("There is already a channel with this name, or there are too many channels.")}
		}
		return id, nil
	}
	tag, err := db.Exec(ctx, `UPDATE pim_channels SET name = $3, fields = $4, required = $5, languages = $6,
		updated_by = $7, updated_at = now(), version = version + 1 WHERE id = $1 AND version = $2`,
		c.ID, c.Version, c.Name, c.Fields, c.Required, c.Languages, userID)
	var state interface{ SQLState() string }
	if errors.As(err, &state) && state.SQLState() == "23505" {
		return 0, textError{translate("There is already a channel with this name, or there are too many channels.")}
	}
	if err != nil {
		return 0, fmt.Errorf("change channel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, textError{translate("The channel was changed in the meantime. Load the page again.")}
	}
	return c.ID, nil
}

// output is a channel with what is left of its fields and languages.
type output struct {
	channel   channel
	class     *bundle.ClassDetail
	fields    []bundle.ClassField
	languages []string
	// gone are fields that the class no longer has.
	gone []string
}

func newOutput(c channel, class *bundle.ClassDetail, active []string) output {
	o := output{channel: c, class: class, gone: []string{}}
	localized := false
	for _, name := range c.Fields {
		i := slices.IndexFunc(class.Fields, func(f bundle.ClassField) bool { return f.Name == name && importable(f) })
		if i < 0 {
			o.gone = append(o.gone, name)
			continue
		}
		o.fields = append(o.fields, class.Fields[i])
		localized = localized || class.Fields[i].Localized
	}
	if localized {
		for _, language := range c.Languages {
			if slices.Contains(active, language) {
				o.languages = append(o.languages, language)
			}
		}
	}
	if len(o.languages) == 0 {
		o.languages = []string{""}
	}
	return o
}

func (o output) value(data map[string]any, field bundle.ClassField, language string) any {
	value := data[field.Name]
	if field.Localized {
		values, _ := value.(map[string]any)
		return values[language]
	}
	return value
}

func empty(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// missing lists the required fields without a value in one language.
func (o output) missing(data map[string]any, language string) []string {
	names := []string{}
	for _, field := range o.fields {
		if slices.Contains(o.channel.Required, field.Name) && empty(o.value(data, field, language)) {
			names = append(names, field.Name)
		}
	}
	return names
}

func (o output) complete(data map[string]any) bool {
	return !slices.ContainsFunc(o.languages, func(language string) bool { return len(o.missing(data, language)) > 0 })
}

// each visits the published objects of the class that the user may view.
func (o output) each(ctx context.Context, host importHost, access bundle.Access, visit func(bundle.Object) bool) error {
	published := true
	return host.EachObject(ctx, access, bundle.ObjectQuery{ClassID: o.class.ID, Published: &published, Inherited: true}, visit)
}

type languageRate struct {
	Language string `json:"language"`
	Percent  int    `json:"percent"`
	// Missing are the names of the fields without a value.
	Missing []string `json:"missing,omitempty"`
	// Complete counts the objects without a gap.
	Complete int `json:"complete"`
}

type incompleteRow struct {
	ID        int64          `json:"id"`
	Path      string         `json:"path"`
	Languages []languageRate `json:"languages"`
}

type channelReport struct {
	Total      int             `json:"total"`
	Complete   int             `json:"complete"`
	Languages  []languageRate  `json:"languages"`
	Gone       []string        `json:"gone"`
	Incomplete []incompleteRow `json:"incomplete"`
}

func (o output) report(ctx context.Context, host importHost, access bundle.Access) (channelReport, error) {
	report := channelReport{Gone: o.gone, Incomplete: []incompleteRow{}}
	required := 0
	for _, field := range o.fields {
		if slices.Contains(o.channel.Required, field.Name) {
			required++
		}
	}
	filled := make([]int, len(o.languages))
	complete := make([]int, len(o.languages))
	err := o.each(ctx, host, access, func(object bundle.Object) bool {
		report.Total++
		row, gaps := incompleteRow{ID: object.ID, Path: object.Path}, 0
		for i, language := range o.languages {
			missing := o.missing(object.Data, language)
			gaps += len(missing)
			filled[i] += required - len(missing)
			if len(missing) == 0 {
				complete[i]++
			}
			row.Languages = append(row.Languages, languageRate{Language: language, Percent: percent(required-len(missing), required), Missing: missing})
		}
		if gaps == 0 {
			report.Complete++
		} else if len(report.Incomplete) < maxIncompleteRows {
			report.Incomplete = append(report.Incomplete, row)
		}
		return true
	})
	for i, language := range o.languages {
		report.Languages = append(report.Languages, languageRate{Language: language, Percent: percent(filled[i], required*report.Total), Complete: complete[i]})
	}
	return report, err
}

// percent is rounded down: 100 only when nothing is missing.
func percent(filled, total int) int {
	if total == 0 {
		return 100
	}
	return filled * 100 / total
}

// exporter writes the objects of a channel.
type exporter struct {
	output
	host   bundle.Host
	access bundle.Access
	paths  map[string]string
}

var errExportTooLarge = errors.New("export too large")

// reference replaces the id of a file or an object by its path, when the
// user may view it.
func (e *exporter) reference(ctx context.Context, kind string, value any) (any, error) {
	if list, ok := value.([]any); ok {
		paths := make([]any, 0, len(list))
		for _, item := range list {
			path, err := e.reference(ctx, kind, item)
			if err != nil {
				return nil, err
			}
			paths = append(paths, path)
		}
		return paths, nil
	}
	number, ok := value.(json.Number)
	if !ok {
		return value, nil
	}
	id, err := number.Int64()
	if err != nil {
		return value, nil
	}
	key := kind + number.String()
	path, known := e.paths[key]
	if !known {
		if kind == "asset" {
			var asset *bundle.Asset
			if asset, err = e.host.GetAsset(ctx, e.access, id); asset != nil {
				path = asset.Path
			}
		} else {
			var object *bundle.Object
			if object, err = e.host.GetObject(ctx, e.access, id); object != nil {
				path = object.Path
			}
		}
		if err != nil && !errors.Is(err, bundle.ErrForbidden) && !errors.Is(err, bundle.ErrNotFound) {
			return nil, err
		}
		e.paths[key] = path
	}
	if path == "" {
		return value, nil
	}
	return path, nil
}

func (e *exporter) cell(ctx context.Context, data map[string]any, field bundle.ClassField, language string) (any, error) {
	value := e.value(data, field, language)
	switch field.Type {
	case "asset", "assets":
		return e.reference(ctx, "asset", value)
	case "relation", "relations":
		return e.reference(ctx, "object", value)
	}
	return value, nil
}

// csvText is the form that the import reads again. A spreadsheet does not run
// it as a formula.
func csvText(value any) string {
	if number, ok := value.(json.Number); ok {
		return number.String()
	}
	return bundle.CSVText(csvValue(value))
}

func csvValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case []any:
		if !slices.ContainsFunc(v, func(item any) bool { _, nested := item.(map[string]any); return nested }) {
			parts := make([]string, 0, len(v))
			for _, item := range v {
				parts = append(parts, csvValue(item))
			}
			return strings.Join(parts, "|")
		}
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func parentPath(path string) string { return cmp.Or(path[:max(strings.LastIndex(path, "/"), 0)], "/") }

func (e *exporter) csv(ctx context.Context, imports importHost, onlyComplete bool) ([]byte, error) {
	var buffer bytes.Buffer
	// Excel needs the mark to read UTF-8.
	buffer.WriteString("\ufeff")
	writer := csv.NewWriter(&buffer)
	header := []string{"id", "key", "parent"}
	for _, field := range e.fields {
		if !field.Localized {
			header = append(header, field.Name)
			continue
		}
		for _, language := range e.languages {
			header = append(header, field.Name+"."+language)
		}
	}
	_ = writer.Write(header)
	err := e.walk(ctx, imports, onlyComplete, func(object bundle.Object) error {
		record := []string{strconv.FormatInt(object.ID, 10), csvText(object.Key), csvText(parentPath(object.Path))}
		for _, field := range e.fields {
			for _, language := range e.languages {
				value, err := e.cell(ctx, object.Data, field, language)
				if err != nil {
					return err
				}
				record = append(record, csvText(value))
				if !field.Localized {
					break
				}
			}
		}
		_ = writer.Write(record)
		writer.Flush()
		return tooLarge(&buffer)
	})
	writer.Flush()
	return buffer.Bytes(), err
}

func (e *exporter) json(ctx context.Context, imports importHost, onlyComplete bool) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteString("[")
	err := e.walk(ctx, imports, onlyComplete, func(object bundle.Object) error {
		item := map[string]any{"id": object.ID, "key": object.Key, "parent": parentPath(object.Path)}
		for _, field := range e.fields {
			translations := map[string]any{}
			for _, language := range e.languages {
				value, err := e.cell(ctx, object.Data, field, language)
				if err != nil {
					return err
				}
				if !field.Localized {
					item[field.Name] = value
					break
				}
				if value != nil {
					translations[language] = value
				}
			}
			if field.Localized {
				item[field.Name] = translations
			}
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if buffer.Len() > 1 {
			buffer.WriteString(",")
		}
		buffer.WriteString("\n")
		buffer.Write(encoded)
		return tooLarge(&buffer)
	})
	buffer.WriteString("\n]\n")
	return buffer.Bytes(), err
}

func tooLarge(buffer *bytes.Buffer) error {
	if buffer.Len() > maxExportBytes {
		return errExportTooLarge
	}
	return nil
}

// walk stops at the first error of write.
func (e *exporter) walk(ctx context.Context, imports importHost, onlyComplete bool, write func(bundle.Object) error) error {
	var writeErr error
	err := e.each(ctx, imports, e.access, func(object bundle.Object) bool {
		if !onlyComplete || e.complete(object.Data) {
			writeErr = write(object)
		}
		return writeErr == nil
	})
	return cmp.Or(writeErr, err)
}

// channelCaller is caller plus a database.
func (b *pimBundle) channelCaller(w http.ResponseWriter, r *http.Request) (bundle.Host, importHost, bundle.Access, bool) {
	host, imports, access, ok := b.caller(w, r)
	if ok && host.DB() == nil {
		internalError(w, r, errors.New("channels need a database"))
		return nil, nil, access, false
	}
	return host, imports, access, ok
}

// serveChannels lists the channels of the classes that the user may use.
func (b *pimBundle) serveChannels(w http.ResponseWriter, r *http.Request) {
	host, imports, access, ok := b.channelCaller(w, r)
	if !ok {
		return
	}
	all, err := listChannels(r.Context(), host.DB(), 0)
	if err != nil {
		internalError(w, r, err)
		return
	}
	classes, visible := map[int64]bool{}, []channel{}
	for _, c := range all {
		if _, known := classes[c.ClassID]; !known {
			class, err := visibleClass(r.Context(), imports, access, c.ClassID)
			if err != nil {
				internalError(w, r, err)
				return
			}
			classes[c.ClassID] = class != nil
		}
		if classes[c.ClassID] {
			visible = append(visible, c)
		}
	}
	respondJSON(w, http.StatusOK, map[string]any{"channels": visible})
}

func (b *pimBundle) serveChannelSave(w http.ResponseWriter, r *http.Request) {
	host, imports, access, ok := b.channelCaller(w, r)
	if !ok {
		return
	}
	t := bundle.Translator(r)
	var request channel
	if !decodeSmall(w, r, &request) {
		return
	}
	var class *bundle.ClassDetail
	var err error
	if request.ID == 0 {
		class, err = visibleClass(r.Context(), imports, access, request.ClassID)
		if err == nil && class == nil {
			err = textError{t("Choose a class.")}
		}
	} else {
		// The class of a channel stays.
		_, class, err = loadChannel(r.Context(), host, imports, access, request.ID, t)
	}
	var languages []string
	if err == nil {
		languages, err = languageCodes(r, host)
	}
	if err == nil {
		request, err = checkChannel(request, class, languages, t)
	}
	var id int64
	if err == nil {
		id, err = saveChannel(r.Context(), host.DB(), request, access.UserID(), t)
	}
	if err != nil {
		refused(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "pim channel saved", "channel", id, "user", access.UserID())
	respondJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (b *pimBundle) serveChannelDelete(w http.ResponseWriter, r *http.Request) {
	host, imports, access, ok := b.channelCaller(w, r)
	if !ok {
		return
	}
	var request struct {
		ID int64 `json:"id"`
	}
	if !decodeSmall(w, r, &request) {
		return
	}
	_, _, err := loadChannel(r.Context(), host, imports, access, request.ID, bundle.Translator(r))
	if err == nil {
		_, err = host.DB().Exec(r.Context(), `DELETE FROM pim_channels WHERE id = $1`, request.ID)
	}
	if err != nil {
		refused(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "pim channel deleted", "channel", request.ID, "user", access.UserID())
	respondJSON(w, http.StatusOK, map[string]any{"id": request.ID})
}

func decodeSmall(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		respondError(w, http.StatusBadRequest, bundle.Translator(r)("The request is not valid."))
		return false
	}
	return true
}

// requestedOutput reads the channel of the address.
func (b *pimBundle) requestedOutput(w http.ResponseWriter, r *http.Request) (bundle.Host, importHost, bundle.Access, output, bool) {
	host, imports, access, ok := b.channelCaller(w, r)
	if !ok {
		return nil, nil, access, output{}, false
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	c, class, err := loadChannel(r.Context(), host, imports, access, id, bundle.Translator(r))
	var languages []string
	if err == nil {
		languages, err = languageCodes(r, host)
	}
	if err != nil {
		refused(w, r, err)
		return nil, nil, access, output{}, false
	}
	return host, imports, access, newOutput(c, class, languages), true
}

func (b *pimBundle) serveChannelReport(w http.ResponseWriter, r *http.Request) {
	_, imports, access, o, ok := b.requestedOutput(w, r)
	if !ok {
		return
	}
	report, err := o.report(r.Context(), imports, access)
	if err != nil {
		internalError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, report)
}

func (b *pimBundle) serveChannelExport(w http.ResponseWriter, r *http.Request) {
	host, imports, access, o, ok := b.requestedOutput(w, r)
	if !ok {
		return
	}
	t := bundle.Translator(r)
	// An export holds its file in memory, so only a few run together.
	select {
	case b.exporting <- struct{}{}:
		defer func() { <-b.exporting }()
	case <-r.Context().Done():
		return
	}
	e := &exporter{output: o, host: host, access: access, paths: map[string]string{}}
	write, extension, contentType := e.csv, "csv", "text/csv; charset=utf-8"
	switch r.URL.Query().Get("format") {
	case "csv":
	case "json":
		write, extension, contentType = e.json, "json", "application/json; charset=utf-8"
	default:
		respondError(w, http.StatusBadRequest, t("The request is not valid."))
		return
	}
	content, err := write(r.Context(), imports, r.URL.Query().Get("complete") == "1")
	if errors.Is(err, errExportTooLarge) {
		respondError(w, http.StatusBadRequest, fmt.Sprintf(t("The file would be larger than %d MB. Choose fewer fields or languages."), maxExportBytes>>20))
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "pim channel export", "channel", o.channel.ID, "user", access.UserID(), "format", extension, "bytes", len(content))
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="channel-%d.%s"`, o.channel.ID, extension))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(content)
}
