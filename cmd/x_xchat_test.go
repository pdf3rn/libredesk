//go:build xchat && cgo && (linux || darwin) && (amd64 || arm64)

package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat/xfake"
	"github.com/abhinavxd/libredesk/internal/setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

// serveFastglue exposes fastglue handlers over net/http for the fake X server to call.
func serveFastglue(app *App, routes map[string]fastglue.FastRequestHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(r.Method)
		ctx.Request.SetRequestURI(r.URL.RequestURI())
		for k, vs := range r.Header {
			for _, v := range vs {
				ctx.Request.Header.Add(k, v)
			}
		}
		ctx.Request.SetBody(body)
		var handler fastglue.FastRequestHandler
		for prefix, h := range routes {
			if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok {
				ctx.SetUserValue("inbox_id", rest)
				ctx.SetUserValue("id", rest)
				handler = h
			}
		}
		if handler == nil {
			http.NotFound(w, r)
			return
		}
		_ = handler(&fastglue.Request{RequestCtx: ctx, Context: app})
		ctx.Response.Header.VisitAll(func(k, v []byte) { w.Header().Set(string(k), string(v)) })
		w.WriteHeader(ctx.Response.StatusCode())
		_, _ = w.Write(ctx.Response.Body())
	})
}

func adminRequest(app *App, method string, id string, query url.Values, body []byte) *fastglue.Request {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod(method)
	if query != nil {
		ctx.Request.SetRequestURI("/x?" + query.Encode())
	}
	ctx.SetUserValue("id", id)
	if body != nil {
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBody(body)
	}
	return &fastglue.Request{RequestCtx: ctx, Context: app}
}

// The whole setup an admin goes through, then a customer's encrypted message and the reply.
func TestXInboxEndToEnd(t *testing.T) {
	app, db := newMetaTestApp(t)
	mr := miniredis.RunT(t)
	app.redis = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { app.redis.Close() })
	var err error
	if app.setting, err = setting.New(setting.Opts{DB: db, Lo: app.lo}); err != nil {
		t.Fatal(err)
	}
	app.inbox.SetMessageStore(app.conversation)
	app.inbox.SetUserStore(app.user)

	t.Setenv("CHAT_XDK_API_BASE_URL", "http://127.0.0.1:1/")
	fake, err := xfake.New("1000", "tienda")
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)
	for k, v := range map[string]string{"x.api_url": api.URL, "x.authorize_url": api.URL + "/authorize", "app.log_level": "fatal", "app.env": "dev"} {
		old := ko.String(k)
		_ = ko.Set(k, v)
		t.Cleanup(func() { _ = ko.Set(k, old) })
	}
	lib := httptest.NewServer(serveFastglue(app, map[string]fastglue.FastRequestHandler{
		"/webhooks/x/": func(r *fastglue.Request) error {
			if string(r.RequestCtx.Method()) == http.MethodGet {
				return handleXWebhookCRC(r)
			}
			return handleXWebhookEvent(r)
		},
	}))
	t.Cleanup(lib.Close)
	if _, err := db.Exec(`UPDATE settings SET value = $1 WHERE key = 'app.root_url'`, `"`+lib.URL+`"`); err != nil {
		t.Fatal(err)
	}

	inb := createXInbox(t, app, xchat.Config{ClientID: fake.ClientID, ClientSecret: fake.ClientSecret, BearerToken: fake.Bearer})
	id := strconv.Itoa(inb.ID)
	call := func(h fastglue.FastRequestHandler, r *fastglue.Request) []byte {
		t.Helper()
		_ = h(r)
		if r.RequestCtx.Response.StatusCode() >= 400 {
			t.Fatalf("HTTP %d %s", r.RequestCtx.Response.StatusCode(), r.RequestCtx.Response.Body())
		}
		return r.RequestCtx.Response.Body()
	}

	// 1. Connect the account: X's consent page sends the browser back with the code.
	var authURL struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(call(handleXAuthorize, adminRequest(app, "POST", id, nil, nil)), &authURL)
	u, _ := url.Parse(authURL.Data)
	if u.Query().Get("code_challenge_method") != "S256" || !strings.Contains(u.Query().Get("scope"), "dm.write") || !strings.Contains(u.Query().Get("scope"), "offline.access") {
		t.Fatalf("authorize url %s", authURL.Data)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(authURL.Data)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	back, _ := url.Parse(resp.Header.Get("Location"))
	cb := adminRequest(app, "GET", "", back.Query(), nil)
	_ = handleXCallback(cb)
	if loc := string(cb.RequestCtx.Response.Header.Peek("Location")); !strings.HasSuffix(loc, "/edit?x=connected") {
		t.Fatalf("callback redirected to %q", loc)
	}
	// The state is single use.
	cb = adminRequest(app, "GET", "", back.Query(), nil)
	_ = handleXCallback(cb)
	if loc := string(cb.RequestCtx.Response.Header.Peek("Location")); !strings.Contains(loc, "x_oauth_failed") {
		t.Fatalf("a replayed state was accepted: %q", loc)
	}
	cfg := storedXConfig(t, app, inb.ID)
	if cfg.UserID != "1000" || cfg.Username != "tienda" || cfg.AccessToken != fake.AccessToken() || cfg.RefreshToken == "" {
		t.Fatalf("after connecting: %+v", cfg)
	}

	// 2. Keys: a blob of another account is refused, the account's own is stored.
	other, _ := fake.AddParty("3000", "Otra", "otra")
	bad, _ := json.Marshal(map[string]string{"key_blob": base64.StdEncoding.EncodeToString(other.KeyBlob())})
	r := adminRequest(app, "POST", id, nil, bad)
	_ = handleXKeys(r)
	if r.RequestCtx.Response.StatusCode() != 400 {
		t.Fatalf("keys of another account: HTTP %d %s", r.RequestCtx.Response.StatusCode(), r.RequestCtx.Response.Body())
	}
	good, _ := json.Marshal(map[string]string{"key_blob": base64.StdEncoding.EncodeToString(fake.Business.KeyBlob())})
	var status struct {
		Data xStatusResponse `json:"data"`
	}
	_ = json.Unmarshal(call(handleXKeys, adminRequest(app, "POST", id, nil, good)), &status)
	if !status.Data.Connected || !status.Data.HasKeys || status.Data.Receiving {
		t.Fatalf("status after keys: %s", mustJSON(status.Data))
	}

	// 3. Activate: X checks the webhook with a CRC before accepting it.
	_ = json.Unmarshal(call(handleXActivate, adminRequest(app, "POST", id, nil, nil)), &status)
	if !status.Data.Receiving {
		t.Fatalf("status after activating: %s", mustJSON(status.Data))
	}
	hookURL := lib.URL + "/webhooks/x/" + id
	if len(fake.Webhooks) != 1 || len(fake.Subscriptions) != 1 {
		t.Fatalf("webhooks %v subscriptions %v", fake.Webhooks, fake.Subscriptions)
	}
	// Activating again reuses them.
	call(handleXActivate, adminRequest(app, "POST", id, nil, nil))
	if len(fake.Webhooks) != 1 || len(fake.Subscriptions) != 1 {
		t.Fatalf("activating twice duplicated: webhooks %v subscriptions %v", fake.Webhooks, fake.Subscriptions)
	}

	// 4. A customer writes: the message is decrypted and stored once.
	var stored []cmodels.Message
	store := storeXMessage
	storeXMessage = func(app *App, msg cmodels.Message, isNew bool) error {
		stored = append(stored, msg)
		_, err := db.Exec(`INSERT INTO conversation_messages (conversation_id, sender_id, sender_type, type, status, content, text_content, content_type, source_id)
			VALUES ($1, $2, 'contact', 'incoming', 'received', $3, $3, 'text', $4)`, msg.ConversationID, msg.SenderID, msg.Content, msg.SourceID)
		return err
	}
	t.Cleanup(func() { storeXMessage = store })
	ana, _ := fake.AddParty("2000", "Ana López", "ana")
	body, err := fake.CustomerMessage(ana, "Hola, ¿tenéis envío a Valencia?")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if code, err := fake.Deliver(hookURL, body); err != nil || code != 200 {
			t.Fatalf("delivery: %d %v", code, err)
		}
	}
	if len(stored) != 1 || stored[0].Content != "Hola, ¿tenéis envío a Valencia?" || stored[0].SourceID.String == "" {
		t.Fatalf("stored %+v", stored)
	}
	var name, identity string
	if err := db.QueryRow(`SELECT u.first_name || ' ' || u.last_name, ci.identifier FROM users u JOIN contact_channel_identities ci ON ci.contact_id = u.id AND ci.channel = 'x' WHERE u.id = $1`, stored[0].SenderID).Scan(&name, &identity); err != nil {
		t.Fatal(err)
	}
	if name != "Ana López (@ana)" || identity != "2000" {
		t.Fatalf("contact %q %q", name, identity)
	}

	// 5. The agent replies: the customer decrypts it.
	running, err := app.inbox.Get(inb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := running.Send(cmodels.OutboundMessage{To: []string{"2000"}, ContentType: cmodels.ContentTypeHTML, Content: "<p>Sí, en <strong>24 h</strong></p>"}); err != nil {
		t.Fatal(err)
	}
	sent := fake.SentTo("2000")
	if len(sent) != 1 || sent[0].Text != "Sí, en *24 h*" || sent[0].Plain {
		t.Fatalf("sent %+v", sent)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
