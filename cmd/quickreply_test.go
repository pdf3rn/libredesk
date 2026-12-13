package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	amodels "github.com/abhinavxd/libredesk/internal/auth/models"
	"github.com/abhinavxd/libredesk/internal/authz"
	"github.com/abhinavxd/libredesk/internal/importer"
	"github.com/abhinavxd/libredesk/internal/macro"
	mcmodels "github.com/abhinavxd/libredesk/internal/macro/models"
	"github.com/abhinavxd/libredesk/internal/media"
	fs "github.com/abhinavxd/libredesk/internal/media/stores/localfs"
	"github.com/abhinavxd/libredesk/internal/setting"
	"github.com/abhinavxd/libredesk/internal/team"
	"github.com/jmoiron/sqlx"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

type macroTestEnv struct {
	app                    *App
	db                     *sqlx.DB
	uploads                string
	agent, other, admin    int
	convUUID, hiddenConvID string
}

// newMacroTestApp returns an app with two agents who do not manage macros, one who does, a
// conversation every agent reads and one only the admin reads.
func newMacroTestApp(t *testing.T) macroTestEnv {
	t.Helper()
	app, db := newMetaTestApp(t)
	var err error
	if app.macro, err = macro.New(macro.Opts{DB: db, Lo: app.lo, I18n: app.i18n}); err != nil {
		t.Fatal(err)
	}
	if app.setting, err = setting.New(setting.Opts{DB: db, Lo: app.lo}); err != nil {
		t.Fatal(err)
	}
	if app.team, err = team.New(team.Opts{DB: db, Lo: app.lo, I18n: app.i18n}); err != nil {
		t.Fatal(err)
	}
	if app.authz, err = authz.NewEnforcer(app.lo, app.i18n); err != nil {
		t.Fatal(err)
	}
	app.importer = importer.New(importer.Opts{Lo: app.lo, I18n: app.i18n})
	uploads := t.TempDir()
	store, _ := fs.New(fs.Opts{UploadURI: media.PublicURI, UploadPath: uploads, RootURL: func() string { return "http://desk.test" }, SigningKey: "k", Expiry: time.Hour})
	if app.media, err = media.New(media.Opts{Store: store, Lo: app.lo, DB: db, I18n: app.i18n, RootURL: func() string { return "http://desk.test" }}); err != nil {
		t.Fatal(err)
	}

	env := macroTestEnv{app: app, db: db, uploads: uploads}
	role := func(name string, perms ...string) int {
		var id int
		if err := db.Get(&id, `INSERT INTO roles (name, permissions) VALUES ($1, $2) RETURNING id`, name, "{"+strings.Join(perms, ",")+"}"); err != nil {
			t.Fatal(err)
		}
		return id
	}
	agentRole := role("qr-agent", "conversations:read", "conversations:read_all")
	limitedRole := role("qr-limited", "conversations:read")
	adminRole := role("qr-admin", "conversations:read", "conversations:read_all", permMacrosManage)
	agent := func(first, email string, roleID int) int {
		var id int
		if err := db.Get(&id, `INSERT INTO users (type, first_name, last_name, email) VALUES ('agent', $1, 'Pérez', $2) RETURNING id`, first, email); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO user_roles (user_id, role_id) VALUES ($1, $2)`, id, roleID); err != nil {
			t.Fatal(err)
		}
		return id
	}
	env.agent = agent("Laura", "laura@desk.test", agentRole)
	env.other = agent("Marta", "marta@desk.test", limitedRole)
	env.admin = agent("Admin", "admin@desk.test", adminRole)

	var contactID, inboxID, convID int
	if err := db.Get(&contactID, `INSERT INTO users (type, first_name, last_name, phone_number, custom_attributes)
		VALUES ('contact', 'Ana', 'López', '+34600111222', '{"plan":"Pro"}') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	if err := db.Get(&inboxID, `INSERT INTO inboxes (name, channel, config, "from") VALUES ('Tienda', 'email', '{}', 'tienda@desk.test') RETURNING id`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO conversations (contact_id, inbox_id, status_id, subject)
		VALUES ($1, $2, (SELECT id FROM conversation_statuses LIMIT 1), 'Pedido 77') RETURNING id, uuid`, contactID, inboxID).Scan(&convID, &env.convUUID); err != nil {
		t.Fatal(err)
	}
	_ = convID
	return env
}

// macroCall runs a macro handler as the agent and returns the HTTP status and the envelope data.
func macroCall(app *App, userID int, h fastglue.FastRequestHandler, id string, body any, query string) (int, json.RawMessage) {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.SetRequestURI("/x?" + query)
	if body != nil {
		b, _ := json.Marshal(body)
		ctx.Request.SetBody(b)
		ctx.Request.Header.SetContentType("application/json")
	}
	ctx.SetUserValue("user", amodels.User{ID: userID})
	if id != "" {
		ctx.SetUserValue("id", id)
	}
	_ = h(&fastglue.Request{RequestCtx: ctx, Context: app})
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(ctx.Response.Body(), &out)
	return ctx.Response.StatusCode(), out.Data
}

// uploadMacroFile stores a file as the agent's upload for macros.
func uploadMacroFile(t *testing.T, env macroTestEnv, userID int, name, contentType, content string) int {
	t.Helper()
	uuid := "00000000-0000-4000-8000-" + strconv.FormatInt(time.Now().UnixNano()%1e12, 10)
	uuid = uuid[:24] + strings.Repeat("0", 36-len(uuid)) + uuid[24:]
	if err := os.WriteFile(filepath.Join(env.uploads, uuid), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := env.db.Get(&id, `INSERT INTO media (store, filename, content_type, size, model_type, uuid, private, uploaded_by, disposition, content_id, meta)
		VALUES ('fs', $1, $2, $3, 'macros', $4, true, $5, 'attachment', '', '{}') RETURNING id`, name, contentType, len(content), uuid, userID); err != nil {
		t.Fatal(err)
	}
	return id
}

func decodeMacro(t *testing.T, raw json.RawMessage) mcmodels.Macro {
	t.Helper()
	var m mcmodels.Macro
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return m
}

// An agent who does not manage macros keeps personal quick replies only they see and change.
func TestPersonalQuickReplies(t *testing.T) {
	env := newMacroTestApp(t)
	app := env.app

	body := map[string]any{"name": "Saludo", "message_content": "<p>Hola</p>", "visibility": "all", "visible_when": []string{"replying"}, "shortcut": "/Hola", "category": "General"}
	code, raw := macroCall(app, env.agent, handleCreateMacro, "", body, "")
	if code != 200 {
		t.Fatalf("create: HTTP %d %s", code, raw)
	}
	m := decodeMacro(t, raw)
	if m.Visibility != "user" || m.UserID == nil || *m.UserID != env.agent || m.Shortcut != "hola" {
		t.Fatalf("an agent's macro must be theirs: %+v", m)
	}
	id := strconv.Itoa(m.ID)

	// Another agent does not see, change or delete it; a macro manager sees it.
	if code, _ := macroCall(app, env.other, handleGetMacro, id, nil, ""); code != 404 {
		t.Fatalf("other agent read: HTTP %d", code)
	}
	if code, _ := macroCall(app, env.other, handleUpdateMacro, id, body, ""); code != 404 {
		t.Fatalf("other agent update: HTTP %d", code)
	}
	if code, _ := macroCall(app, env.other, handleDeleteMacro, id, nil, ""); code != 404 {
		t.Fatalf("other agent delete: HTTP %d", code)
	}
	if code, _ := macroCall(app, env.admin, handleGetMacro, id, nil, ""); code != 200 {
		t.Fatalf("admin read: HTTP %d", code)
	}
	_, raw = macroCall(app, env.other, handleGetMacros, "", nil, "")
	if strings.Contains(string(raw), "Saludo") {
		t.Fatalf("the list showed another agent's quick reply: %s", raw)
	}
	_, raw = macroCall(app, env.other, handleSearchMacros, "", nil, "q=hola")
	if strings.Contains(string(raw), "Saludo") {
		t.Fatalf("search showed another agent's quick reply: %s", raw)
	}
	_, raw = macroCall(app, env.agent, handleSearchMacros, "", nil, "q=/hol&view=replying")
	if !strings.Contains(string(raw), `"shortcut":"hola"`) {
		t.Fatalf("the owner's search missed it: %s", raw)
	}
	_, raw = macroCall(app, env.agent, handleGetMyMacros, "", nil, "")
	if !strings.Contains(string(raw), "Saludo") {
		t.Fatalf("mine: %s", raw)
	}

	// The owner cannot make it shared, and a second quick reply cannot take the shortcut.
	body["visibility"] = "all"
	body["name"] = "Saludo 2"
	code, raw = macroCall(app, env.agent, handleUpdateMacro, id, body, "")
	if code != 200 || decodeMacro(t, raw).Visibility != "user" {
		t.Fatalf("owner update: HTTP %d %s", code, raw)
	}
	body["name"] = "Otro"
	if code, raw := macroCall(app, env.agent, handleCreateMacro, "", body, ""); code != 409 {
		t.Fatalf("taken shortcut: HTTP %d %s", code, raw)
	}
	body["shortcut"] = "a b"
	if code, _ := macroCall(app, env.agent, handleCreateMacro, "", body, ""); code != 400 {
		t.Fatalf("bad shortcut: HTTP %d", code)
	}
	// A macro manager creates shared macros.
	body["shortcut"], body["name"] = "envio", "Envíos"
	code, raw = macroCall(app, env.admin, handleCreateMacro, "", body, "")
	if code != 200 || decodeMacro(t, raw).Visibility != "all" {
		t.Fatalf("admin create: HTTP %d %s", code, raw)
	}
	// Nor can an agent change a shared one.
	if code, _ := macroCall(app, env.agent, handleUpdateMacro, strconv.Itoa(decodeMacro(t, raw).ID), body, ""); code != 404 {
		t.Fatalf("agent updated a shared macro: HTTP %d", code)
	}

	if code, _ := macroCall(app, env.agent, handleDeleteMacro, id, nil, ""); code != 200 {
		t.Fatalf("owner delete: HTTP %d", code)
	}
}

// Rendering fills the variables for the conversation, copies the files for the reply and
// counts the use.
func TestRenderQuickReply(t *testing.T) {
	env := newMacroTestApp(t)
	app := env.app
	mine := uploadMacroFile(t, env, env.agent, "catalogo.pdf", "application/pdf", "%PDF-1.4 catálogo")
	theirs := uploadMacroFile(t, env, env.other, "ajeno.pdf", "application/pdf", "%PDF ajeno")

	body := map[string]any{
		"name": "Seguimiento", "visibility": "user", "visible_when": []string{"replying"}, "shortcut": "seg",
		"message_content":  "<p>Hola {{contact.first_name|cliente}}, soy {{agent.first_name}}. Pedido {{conversation.subject}} ({{contact.attr.plan}}). {{contact.email|sin correo}} {{foo}}</p>",
		"attachment_ids":   []int{mine, theirs},
		"actions":          []any{},
		"inbox_ids":        []int{},
		"category":         "",
		"team_id":          nil,
		"user_id":          nil,
		"conversation_ref": "",
	}
	code, raw := macroCall(app, env.agent, handleCreateMacro, "", body, "")
	if code != 200 {
		t.Fatalf("create: HTTP %d %s", code, raw)
	}
	m := decodeMacro(t, raw)
	if len(m.Attachments) != 1 || m.Attachments[0].ID != mine {
		t.Fatalf("only the agent's own upload is the macro's: %+v", m.Attachments)
	}
	id := strconv.Itoa(m.ID)

	code, raw = macroCall(app, env.agent, handleRenderMacro, id, map[string]string{"conversation_uuid": env.convUUID}, "")
	if code != 200 {
		t.Fatalf("render: HTTP %d %s", code, raw)
	}
	var out renderedMacro
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	want := "<p>Hola Ana, soy Laura. Pedido Pedido 77 (Pro). sin correo {{foo}}</p>"
	if out.Content != want {
		t.Fatalf("content\n got %q\nwant %q", out.Content, want)
	}
	if len(out.Unknown) != 1 || out.Unknown[0] != "foo" || len(out.Missing) != 0 {
		t.Fatalf("missing %v unknown %v", out.Missing, out.Unknown)
	}
	if len(out.Attachments) != 1 {
		t.Fatalf("attachments %+v", out.Attachments)
	}
	cp := out.Attachments[0]
	var uploadedBy int
	_ = env.db.Get(&uploadedBy, `SELECT COALESCE(uploaded_by, 0) FROM media WHERE id = $1`, cp.ID)
	if cp.ID == mine || cp.Model.Valid || uploadedBy != env.agent || cp.Filename != "catalogo.pdf" {
		t.Fatalf("the copy must be a fresh upload of the agent: %+v", cp)
	}
	if b, err := os.ReadFile(filepath.Join(env.uploads, cp.UUID)); err != nil || string(b) != "%PDF-1.4 catálogo" {
		t.Fatalf("copied file: %q %v", b, err)
	}
	var uses, withConv int
	_ = env.db.Get(&uses, `SELECT usage_count FROM macros WHERE id = $1`, m.ID)
	_ = env.db.Get(&withConv, `SELECT COUNT(*) FROM macro_usages WHERE macro_id = $1 AND user_id = $2 AND conversation_id IS NOT NULL`, m.ID, env.agent)
	if uses != 1 || withConv != 1 {
		t.Fatalf("usage count %d, usages with conversation %d", uses, withConv)
	}

	// Without a conversation the contact variables take their fallback.
	_, raw = macroCall(app, env.agent, handleRenderMacro, id, nil, "")
	_ = json.Unmarshal(raw, &out)
	if !strings.HasPrefix(out.Content, "<p>Hola cliente, soy Laura.") {
		t.Fatalf("no conversation: %q", out.Content)
	}

	// Another agent cannot render it; an agent cannot render into a conversation they do not read.
	if code, _ := macroCall(app, env.other, handleRenderMacro, id, nil, ""); code != 404 {
		t.Fatalf("other agent render: HTTP %d", code)
	}
	body["visibility"], body["shortcut"], body["attachment_ids"] = "all", "seg2", []int{}
	code, raw = macroCall(app, env.admin, handleCreateMacro, "", body, "")
	if code != 200 {
		t.Fatalf("shared create: HTTP %d %s", code, raw)
	}
	shared := strconv.Itoa(decodeMacro(t, raw).ID)
	if code, _ := macroCall(app, env.other, handleRenderMacro, shared, map[string]string{"conversation_uuid": env.convUUID}, ""); code != 403 {
		t.Fatalf("render into an unreadable conversation: HTTP %d", code)
	}

	// The usage report counts the render, by agent; a bad period is refused.
	code, raw = macroCall(app, env.admin, handleGetMacroUsage, "", nil, "")
	if code != 200 || !strings.Contains(string(raw), `"name":"Laura Pérez","uses":2`) {
		t.Fatalf("usage: HTTP %d %s", code, raw)
	}
	for _, q := range []string{"from=2026-13-01", "from=2026-05-02&to=2026-05-01", "from=2020-01-01&to=2026-01-01"} {
		if code, _ := macroCall(app, env.admin, handleGetMacroUsage, "", nil, q); code != 400 {
			t.Fatalf("usage %s: HTTP %d", q, code)
		}
	}

	// Removing a file releases it for the sweep.
	body["attachment_ids"], body["visibility"], body["shortcut"] = []int{}, "user", "seg"
	if code, raw := macroCall(app, env.agent, handleUpdateMacro, id, body, ""); code != 200 || len(decodeMacro(t, raw).Attachments) != 0 {
		t.Fatalf("remove file: HTTP %d %s", code, raw)
	}
}

// Shared macros go out to CSV and come back in, updating the macro of the same shortcut.
func TestMacroCSVRoundTrip(t *testing.T) {
	env := newMacroTestApp(t)
	app := env.app
	body := map[string]any{"name": "Horario", "message_content": "<p>Abrimos de 9 a 18</p>", "visibility": "all", "visible_when": []string{"replying"}, "shortcut": "horario", "category": "=Info"}
	if code, raw := macroCall(app, env.admin, handleCreateMacro, "", body, ""); code != 200 {
		t.Fatalf("create: HTTP %d %s", code, raw)
	}
	personal := map[string]any{"name": "Privada", "message_content": "<p>x</p>", "visibility": "user", "visible_when": []string{"replying"}}
	macroCall(app, env.agent, handleCreateMacro, "", personal, "")

	ctx := &fasthttp.RequestCtx{}
	_ = handleExportMacros(&fastglue.Request{RequestCtx: ctx, Context: app})
	csvOut := string(ctx.Response.Body())
	if !strings.Contains(csvOut, "horario") || !strings.Contains(csvOut, "'=Info") || strings.Contains(csvOut, "Privada") {
		t.Fatalf("export:\n%s", csvOut)
	}

	csvIn := "name,shortcut,category,content,visibility,team,inboxes,visible_when\n" +
		"Horario nuevo,horario,'=Info,\"Abrimos de 10 a 19\nSábados cerrado\",all,,Tienda,\n" +
		"Devoluciones,devol,Ventas,<p>30 días</p>,,,,\n" +
		"Mala,x y,,texto,,,,\n" +
		"Sin bandeja,ok-1,,texto,,,Nope,\n"
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("file", "macros.csv")
	_, _ = fw.Write([]byte(csvIn))
	_ = w.Close()
	ctx = &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.Header.SetContentType(w.FormDataContentType())
	ctx.Request.SetBody(buf.Bytes())
	_ = handleImportMacros(&fastglue.Request{RequestCtx: ctx, Context: app})
	if ctx.Response.StatusCode() != 200 {
		t.Fatalf("import: HTTP %d %s", ctx.Response.StatusCode(), ctx.Response.Body())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := app.importer.GetStatus(importNSMacros)
		if st.Success+st.Errors == 4 {
			if st.Success != 2 || st.Errors != 2 {
				t.Fatalf("import status %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("import did not finish: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var name, content, category string
	var inboxes int
	if err := env.db.QueryRow(`SELECT name, message_content, category, cardinality(inbox_ids) FROM macros WHERE shortcut = 'horario'`).Scan(&name, &content, &category, &inboxes); err != nil {
		t.Fatal(err)
	}
	if name != "Horario nuevo" || content != "<p>Abrimos de 10 a 19<br>Sábados cerrado</p>" || category != "=Info" || inboxes != 1 {
		t.Fatalf("updated macro: %q %q %q %d", name, content, category, inboxes)
	}
	var n int
	_ = env.db.Get(&n, `SELECT COUNT(*) FROM macros WHERE visibility = 'all'`)
	if n != 2 {
		t.Fatalf("%d shared macros, want 2", n)
	}
}

// Assistants find quick replies and get their text filled for a conversation; nothing is counted.
func TestQuickReplyMCPTools(t *testing.T) {
	env := newMacroTestApp(t)
	app := env.app
	body := map[string]any{"name": "Gracias", "visibility": "all", "visible_when": []string{"replying"}, "shortcut": "gracias",
		"message_content": "<p>Gracias, {{contact.first_name}}. Atentamente, {{agent.full_name}}</p>"}
	code, raw := macroCall(app, env.admin, handleCreateMacro, "", body, "")
	if code != 200 {
		t.Fatalf("create: HTTP %d %s", code, raw)
	}
	id := decodeMacro(t, raw).ID
	user, err := app.user.GetAgentCachedOrLoad(env.agent)
	if err != nil {
		t.Fatal(err)
	}
	res, rerr := mcpCall(t, app, user, "tools/call", map[string]any{"name": "list_quick_replies", "arguments": map[string]any{"query": "/grac"}})
	b, _ := json.Marshal(res)
	if rerr != nil || !strings.Contains(string(b), `\"shortcut\":\"gracias\"`) {
		t.Fatalf("list: %s %+v", b, rerr)
	}
	res, _ = mcpCall(t, app, user, "tools/call", map[string]any{"name": "render_quick_reply", "arguments": map[string]any{"id": id, "uuid": env.convUUID}})
	b, _ = json.Marshal(res)
	if !strings.Contains(string(b), "Gracias, Ana. Atentamente, Laura Pérez") {
		t.Fatalf("render: %s", b)
	}
	var uses int
	_ = env.db.Get(&uses, `SELECT usage_count FROM macros WHERE id = $1`, id)
	if uses != 0 {
		t.Fatalf("an assistant's look counted %d uses", uses)
	}
}
