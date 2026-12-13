package main

import (
	"bytes"
	"encoding/csv"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/macro"
	"github.com/abhinavxd/libredesk/internal/macro/models"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

const importNSMacros = "macros"

// macroCSVColumns are the columns of the macros CSV. Lists (inboxes, visible_when) are comma
// separated inside their cell.
var macroCSVColumns = []string{"name", "shortcut", "category", "content", "visibility", "team", "inboxes", "visible_when"}

// macroUsageMaxDays is the longest period of a usage report.
const macroUsageMaxDays = 366

// handleGetMacroUsage returns how often each macro was used between from and to (dates, both
// included, in the app's timezone), the last 30 days by default.
func handleGetMacroUsage(r *fastglue.Request) error {
	var (
		app  = r.Context.(*App)
		args = r.RequestCtx.QueryArgs()
	)
	loc := macroNow(app).Location()
	today := time.Now().In(loc)
	to := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	from := to.AddDate(0, 0, -30)
	if v := string(args.Peek("from")); v != "" {
		d, err := time.ParseInLocation("2006-01-02", v, loc)
		if err != nil {
			return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("macro.invalidPeriod"), nil, envelope.InputError)
		}
		from = d
	}
	if v := string(args.Peek("to")); v != "" {
		d, err := time.ParseInLocation("2006-01-02", v, loc)
		if err != nil {
			return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("macro.invalidPeriod"), nil, envelope.InputError)
		}
		to = d.AddDate(0, 0, 1)
	}
	if !from.Before(to) || to.Sub(from) > macroUsageMaxDays*24*time.Hour {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("macro.invalidPeriod"), nil, envelope.InputError)
	}
	usage, err := app.macro.UsageStats(from, to)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(usage)
}

// handleExportMacros sends the shared macros (not agents' personal ones) as CSV.
func handleExportMacros(r *fastglue.Request) error {
	var app = r.Context.(*App)
	macros, err := app.macro.GetAll()
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	teams, err := app.team.GetAll()
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	teamNames := map[int]string{}
	for _, t := range teams {
		teamNames[t.ID] = t.Name
	}
	inboxNames := map[int]string{}
	for _, in := range inboxes {
		inboxNames[in.ID] = in.Name
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(macroCSVColumns)
	for _, m := range macros {
		if m.Visibility == models.VisibilityUser {
			continue
		}
		team := ""
		if m.TeamID != nil {
			team = teamNames[*m.TeamID]
		}
		var names []string
		for _, id := range m.InboxIDs {
			if n, ok := inboxNames[int(id)]; ok {
				names = append(names, n)
			}
		}
		_ = w.Write([]string{
			csvSafe(m.Name), m.Shortcut, csvSafe(m.Category), csvSafe(m.MessageContent), m.Visibility, csvSafe(team),
			csvSafe(strings.Join(names, ", ")), strings.Join(m.VisibleWhen, ", "),
		})
	}
	w.Flush()
	r.RequestCtx.Response.Header.Set("Content-Disposition", `attachment; filename="macros.csv"`)
	r.RequestCtx.SetContentType("text/csv; charset=utf-8")
	r.RequestCtx.SetBody(buf.Bytes())
	return nil
}

// csvUnsafe undoes csvSafe.
func csvUnsafe(s string) string {
	if len(s) > 1 && s[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(s[1])) {
		return s[1:]
	}
	return s
}

// handleImportMacros imports shared macros from a CSV in the background; the status endpoint
// reports progress. A row whose shortcut, or else whose name, matches a shared macro of the
// same scope updates it.
func handleImportMacros(r *fastglue.Request) error {
	var app = r.Context.(*App)
	file, err := r.RequestCtx.FormFile("file")
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.Ts("globals.messages.required", "name", "{globals.terms.file}"), nil, envelope.InputError)
	}
	fileContent, err := file.Open()
	if err != nil {
		app.lo.Error("error opening uploaded file", "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusInternalServerError, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.GeneralError)
	}
	defer fileContent.Close()

	reader := csv.NewReader(fileContent)
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("validation.invalidCsvFile"), nil, envelope.InputError)
	}
	if len(records) < 2 {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("importer.csvMustContainHeadersAndData"), nil, envelope.InputError)
	}
	header := map[string]int{}
	for i, h := range records[0] {
		header[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, col := range []string{"name", "content"} {
		if _, ok := header[col]; !ok {
			return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.Ts("macro.import.missingColumn", "name", col), nil, envelope.InputError)
		}
	}
	if err := app.importer.Submit(importNSMacros, func() error {
		return processMacroImport(app, header, records[1:])
	}); err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusConflict, app.i18n.T("importer.importAlreadyInProgress"), nil, envelope.GeneralError)
	}
	return r.SendEnvelope(true)
}

func handleGetMacroImportStatus(r *fastglue.Request) error {
	var app = r.Context.(*App)
	status, err := app.importer.GetStatus(importNSMacros)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(status)
}

// macroImportRow is one CSV row turned into macro fields, or the reason it cannot be.
func macroImportRow(app *App, header map[string]int, rec []string, teams, inboxes map[string]int) (macro.Fields, string) {
	get := func(col string) string { return csvUnsafe(getField(rec, header, col)) }
	f := macro.Fields{
		Name:           get("name"),
		MessageContent: textToHTML(get("content")),
		Shortcut:       get("shortcut"),
		Category:       get("category"),
		Visibility:     strings.ToLower(get("visibility")),
		Actions:        []byte(`[]`),
		InboxIDs:       []int{},
	}
	if f.Name == "" || f.MessageContent == "" {
		return f, app.i18n.T("macro.import.nameAndContentRequired")
	}
	if f.Visibility == "" {
		f.Visibility = models.VisibilityAll
	}
	if team := get("team"); team != "" {
		id, ok := teams[strings.ToLower(team)]
		if !ok {
			return f, app.i18n.Ts("macro.import.unknownTeam", "name", team)
		}
		f.TeamID = &id
		if f.Visibility == models.VisibilityAll {
			f.Visibility = models.VisibilityTeam
		}
	}
	if f.Visibility != models.VisibilityAll && f.Visibility != models.VisibilityTeam {
		return f, app.i18n.T("macro.import.sharedOnly")
	}
	if f.Visibility == models.VisibilityAll {
		f.TeamID = nil
	}
	for _, name := range parseList(get("inboxes")) {
		id, ok := inboxes[strings.ToLower(name)]
		if !ok {
			return f, app.i18n.Ts("macro.import.unknownInbox", "name", name)
		}
		f.InboxIDs = append(f.InboxIDs, id)
	}
	f.VisibleWhen = parseList(get("visible_when"))
	if len(f.VisibleWhen) == 0 {
		f.VisibleWhen = []string{models.VisibleWhenReplying, models.VisibleWhenStartingConversation, models.VisibleWhenAddingPrivateNote}
	}
	for _, v := range f.VisibleWhen {
		if !slices.Contains([]string{models.VisibleWhenReplying, models.VisibleWhenStartingConversation, models.VisibleWhenAddingPrivateNote}, v) {
			return f, app.i18n.Ts("macro.import.unknownVisibleWhen", "name", v)
		}
	}
	if err := validateMacro(app, f); err != nil {
		return f, err.Error()
	}
	return f, ""
}

func processMacroImport(app *App, header map[string]int, rows [][]string) error {
	teams, inboxes := map[string]int{}, map[string]int{}
	if all, err := app.team.GetAll(); err == nil {
		for _, t := range all {
			teams[strings.ToLower(t.Name)] = t.ID
		}
	}
	if all, err := app.inbox.GetAll(); err == nil {
		for _, in := range all {
			inboxes[strings.ToLower(in.Name)] = in.ID
		}
	}
	existing, err := app.macro.GetAll()
	if err != nil {
		return err
	}

	app.importer.UpdateCounts(importNSMacros, len(rows), 0, 0)
	app.importer.AddLog(importNSMacros, app.i18n.Ts("importer.startingImport", "count", strconv.Itoa(len(rows)), "type", importNSMacros))
	for i, rec := range rows {
		row := strconv.Itoa(i + 2)
		f, problem := macroImportRow(app, header, rec, teams, inboxes)
		if problem != "" {
			app.importer.UpdateCounts(importNSMacros, 0, 0, 1)
			app.importer.AddLog(importNSMacros, app.i18n.Ts("macro.import.rowError", "row", row, "error", problem))
			continue
		}
		var saved models.Macro
		if id := matchMacro(existing, f); id > 0 {
			saved, err = app.macro.Update(id, f)
		} else {
			saved, err = app.macro.Create(f)
		}
		if err != nil {
			app.importer.UpdateCounts(importNSMacros, 0, 0, 1)
			app.importer.AddLog(importNSMacros, app.i18n.Ts("macro.import.rowError", "row", row, "error", err.Error()))
			continue
		}
		existing = slices.DeleteFunc(existing, func(m models.Macro) bool { return m.ID == saved.ID })
		existing = append(existing, saved)
		app.importer.UpdateCounts(importNSMacros, 0, 1, 0)
		app.importer.AddLog(importNSMacros, app.i18n.Ts("macro.import.rowSaved", "row", row, "name", f.Name))
	}
	status, _ := app.importer.GetStatus(importNSMacros)
	app.importer.AddLog(importNSMacros, app.i18n.Ts("importer.importComplete",
		"success", strconv.Itoa(status.Success), "total", strconv.Itoa(status.Total), "errors", strconv.Itoa(status.Errors)))
	return nil
}

// matchMacro returns the shared macro of the same scope a row updates: the one with its
// shortcut, else the one with its name; 0 when there is none.
func matchMacro(existing []models.Macro, f macro.Fields) int {
	sameScope := func(m models.Macro) bool {
		if m.Visibility != f.Visibility {
			return false
		}
		return f.Visibility != models.VisibilityTeam || (m.TeamID != nil && f.TeamID != nil && *m.TeamID == *f.TeamID)
	}
	if sc := macro.NormalizeShortcut(f.Shortcut); sc != "" {
		for _, m := range existing {
			if sameScope(m) && m.Shortcut == sc {
				return m.ID
			}
		}
	}
	for _, m := range existing {
		if sameScope(m) && strings.EqualFold(strings.TrimSpace(m.Name), f.Name) {
			return m.ID
		}
	}
	return 0
}

var htmlTagRe = regexp.MustCompile(`<[a-zA-Z][^>]*>`)

// textToHTML keeps HTML as it is and turns plain text into paragraphs, a line break per new line.
func textToHTML(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || htmlTagRe.MatchString(s) {
		return s
	}
	var b strings.Builder
	for _, para := range regexp.MustCompile(`\r?\n\s*\r?\n`).Split(s, -1) {
		lines := strings.Split(strings.TrimSpace(para), "\n")
		for i := range lines {
			lines[i] = html.EscapeString(strings.TrimRight(lines[i], "\r"))
		}
		b.WriteString("<p>" + strings.Join(lines, "<br>") + "</p>")
	}
	return b.String()
}
