package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/attachment"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok/tkfake"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/jmoiron/sqlx"
	"github.com/redis/go-redis/v9"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

// newTikTokTestApp returns an app whose TikTok API is a fake, and whose stored messages are
// recorded with their attachments.
func newTikTokTestApp(t *testing.T) (*App, *sqlx.DB, *tkfake.Server, *[]cmodels.Message) {
	t.Helper()
	app, db := newMetaTestApp(t)
	app.consts.Store(&constants{MaxFileUploadSizeMB: 10})
	fake := tkfake.New()
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)
	fake.URL = api.URL
	old := ko.String("tiktok.api_url")
	_ = ko.Set("tiktok.api_url", api.URL+"/open_api/v1.3")
	t.Cleanup(func() { _ = ko.Set("tiktok.api_url", old) })

	var mu sync.Mutex
	stored := &[]cmodels.Message{}
	store := storeTikTokMessage
	storeTikTokMessage = func(app *App, msg cmodels.Message, _ bool) error {
		mu.Lock()
		*stored = append(*stored, msg)
		mu.Unlock()
		_, err := db.Exec(`INSERT INTO conversation_messages (conversation_id, sender_id, sender_type, type, status, content, text_content, content_type, source_id)
			VALUES ($1, $2, 'contact', 'incoming', 'received', $3, $3, 'text', $4)`, msg.ConversationID, msg.SenderID, msg.Content, msg.SourceID)
		return err
	}
	t.Cleanup(func() { storeTikTokMessage = store })
	return app, db, fake, stored
}

func createTikTokInbox(t *testing.T, app *App, cfg tiktok.Config) imodels.Inbox {
	t.Helper()
	raw, _ := json.Marshal(cfg)
	inb, err := app.inbox.Create(imodels.Inbox{Channel: tiktok.ChannelTikTok, Name: "TikTok " + cfg.BusinessID, Enabled: true, Config: raw})
	if err != nil {
		t.Fatal(err)
	}
	return inb
}

func storedTikTokConfig(t *testing.T, app *App, id int) tiktok.Config {
	t.Helper()
	rec, err := app.inbox.GetDBRecord(id)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := decodeTikTokConfig(rec.Config)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func connectedTikTokConfig(fake *tkfake.Server, businessID string) tiktok.Config {
	return tiktok.Config{
		ClientID: fake.ClientID, ClientSecret: fake.ClientSecret, AuthorizeURL: fake.URL + "/authorize",
		AccessToken: fake.AccessToken(), RefreshToken: "rft.1", TokenExpiresAt: time.Now().Add(20 * time.Hour).UTC().Format(time.RFC3339),
		BusinessID: businessID, Username: "tienda",
	}
}

func tiktokWebhook(app *App, body []byte, secret string, at time.Time) int {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod("POST")
	ctx.Request.SetBody(body)
	ctx.Request.Header.Set(tiktok.SignatureHeader, tiktok.Sign(secret, at, body))
	_ = handleTikTokWebhook(&fastglue.Request{RequestCtx: ctx, Context: app})
	return ctx.Response.StatusCode()
}

func tiktokAdminRequest(app *App, method, id string, query url.Values) *fastglue.Request {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod(method)
	if query != nil {
		ctx.Request.SetRequestURI("/x?" + query.Encode())
	}
	ctx.SetUserValue("id", id)
	return &fastglue.Request{RequestCtx: ctx, Context: app}
}

// One webhook serves every account of the app: each message lands in its account's inbox, once.
func TestTikTokWebhookRoutesAndStores(t *testing.T) {
	app, db, fake, stored := newTikTokTestApp(t)
	shop := createTikTokInbox(t, app, connectedTikTokConfig(fake, fake.BusinessID))
	other := createTikTokInbox(t, app, connectedTikTokConfig(fake, "other-business"))
	// Another app's inbox must not verify this app's deliveries.
	createTikTokInbox(t, app, tiktok.Config{ClientID: "other-app", ClientSecret: "other-secret", AuthorizeURL: "https://x.test/a", BusinessID: fake.BusinessID, AccessToken: "a"})

	body := fake.CustomerMessage("conv-1", "user-1", "Ana", "text", "Hola, ¿tienen talla M?", "")
	if code := tiktokWebhook(app, body, "forged", time.Now()); code != 401 {
		t.Fatalf("forged: HTTP %d", code)
	}
	if code := tiktokWebhook(app, body, fake.ClientSecret, time.Now().Add(-10*time.Minute)); code != 401 {
		t.Fatalf("replayed old delivery: HTTP %d", code)
	}
	for i := 0; i < 2; i++ { // TikTok retries; the second delivery is a duplicate.
		if code := tiktokWebhook(app, body, fake.ClientSecret, time.Now()); code != 200 {
			t.Fatalf("delivery: HTTP %d", code)
		}
	}
	if len(*stored) != 1 {
		t.Fatalf("%d messages stored, want 1", len(*stored))
	}
	msg := (*stored)[0]
	if msg.InboxID != shop.ID || msg.Content != "Hola, ¿tienen talla M?" || msg.Channel != "tiktok" {
		t.Fatalf("stored %+v", msg)
	}
	var name, identity string
	var inboundAt *time.Time
	if err := db.QueryRow(`SELECT u.first_name, ci.identifier, c.last_inbound_at FROM conversations c JOIN users u ON u.id = c.contact_id
		JOIN contact_channel_identities ci ON ci.contact_id = u.id AND ci.channel = 'tiktok' WHERE c.id = $1`, msg.ConversationID).Scan(&name, &identity, &inboundAt); err != nil {
		t.Fatal(err)
	}
	if name != "Ana" || identity != "conv-1" || inboundAt == nil || time.Since(*inboundAt) > time.Minute {
		t.Fatalf("contact %q identity %q inbound at %v", name, identity, inboundAt)
	}

	// The same customer writes again: same conversation.
	_ = tiktokWebhook(app, fake.CustomerMessage("conv-1", "user-1", "Ana", "text", "¿Y en azul?", ""), fake.ClientSecret, time.Now())
	if len(*stored) != 2 || (*stored)[1].ConversationID != msg.ConversationID {
		t.Fatalf("second message: %+v", *stored)
	}

	// A photo is downloaded as an attachment.
	photo := fake.AddMedia([]byte("\xff\xd8\xffphoto"))
	_ = tiktokWebhook(app, fake.CustomerMessage("conv-1", "user-1", "Ana", "image", "", photo), fake.ClientSecret, time.Now())
	if len(*stored) != 3 {
		t.Fatalf("photo not stored: %d", len(*stored))
	}
	if atts := (*stored)[2].Attachments; len(atts) != 1 || string(atts[0].Content) != "\xff\xd8\xffphoto" || atts[0].Disposition != attachment.DispositionAttachment || (*stored)[2].Content != "" {
		t.Fatalf("photo: %+v", (*stored)[2])
	}
	// A photo that cannot be fetched leaves a placeholder.
	_ = tiktokWebhook(app, fake.CustomerMessage("conv-1", "user-1", "Ana", "image", "", "gone"), fake.ClientSecret, time.Now())
	if m := (*stored)[3]; len(m.Attachments) != 0 || m.Content != "[image]" {
		t.Fatalf("missing photo: %+v", m)
	}

	// The other account of the app gets its own messages.
	otherMsg := strings.Replace(string(fake.CustomerMessage("conv-2", "user-2", "Luis", "text", "Hola", "")), fake.BusinessID, "other-business", -1)
	_ = tiktokWebhook(app, []byte(otherMsg), fake.ClientSecret, time.Now())
	if m := (*stored)[4]; m.InboxID != other.ID {
		t.Fatalf("routed to inbox %d, want %d", m.InboxID, other.ID)
	}

	// Nothing is stored for an unknown account, the business's own messages, EU messages or read receipts.
	ignored := [][]byte{
		[]byte(strings.Replace(string(fake.CustomerMessage("conv-3", "user-3", "X", "text", "a", "")), fake.BusinessID, "unknown", -1)),
		[]byte(strings.Replace(string(fake.CustomerMessage("conv-1", "user-1", "Ana", "text", "eco", "")), tiktok.EventReceive, tiktok.EventSend, 1)),
		[]byte(strings.Replace(string(fake.CustomerMessage("conv-1", "user-1", "Ana", "text", "eu", "")), tiktok.EventReceive, tiktok.EventReceiveEU, 1)),
		[]byte(`{"client_key":"tt-client","event":"im_mark_read_msg","user_openid":"biz-open-id","content":"{}"}`),
	}
	for _, b := range ignored {
		if code := tiktokWebhook(app, b, fake.ClientSecret, time.Now()); code != 200 {
			t.Fatalf("HTTP %d for %s", code, b)
		}
	}
	if len(*stored) != 5 {
		t.Fatalf("%d messages stored, want 5", len(*stored))
	}

	// A disabled inbox drops its account's messages.
	if _, err := db.Exec(`UPDATE inboxes SET enabled = false WHERE id = $1`, shop.ID); err != nil {
		t.Fatal(err)
	}
	_ = tiktokWebhook(app, fake.CustomerMessage("conv-1", "user-1", "Ana", "text", "¿hola?", ""), fake.ClientSecret, time.Now())
	if len(*stored) != 5 {
		t.Fatal("a disabled inbox stored a message")
	}
}

// The token is refreshed once under the row lock; a refused refresh flags the inbox.
func TestTikTokAccessTokenRefresh(t *testing.T) {
	app, _, fake, _ := newTikTokTestApp(t)
	cfg := connectedTikTokConfig(fake, fake.BusinessID)
	cfg.TokenExpiresAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	inb := createTikTokInbox(t, app, cfg)

	var wg sync.WaitGroup
	tokens := make([]string, 4)
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := tiktokAccessToken(context.Background(), app, inb.ID)
			if err != nil {
				t.Error(err)
			}
			tokens[i] = tok
		}()
	}
	wg.Wait()
	if fake.Refreshes != 1 {
		t.Fatalf("%d refreshes, want 1", fake.Refreshes)
	}
	for _, tok := range tokens {
		if tok != fake.AccessToken() {
			t.Fatalf("tokens %v, want %s", tokens, fake.AccessToken())
		}
	}
	got := storedTikTokConfig(t, app, inb.ID)
	if got.RefreshToken != "rft.2" || got.RefreshExpiresAt == "" || got.NeedsRefresh(time.Now(), tiktokTokenMargin) {
		t.Fatalf("stored %+v", got)
	}

	// The refresh token was revoked: the inbox is flagged.
	_, _ = app.inbox.UpdateConfigLocked(inb.ID, func(c json.RawMessage) (json.RawMessage, error) {
		cfg, _ := decodeTikTokConfig(c)
		cfg.TokenExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
		cfg.RefreshToken = "revoked"
		return json.Marshal(cfg)
	})
	if _, err := tiktokAccessToken(context.Background(), app, inb.ID); err == nil {
		t.Fatal("expected an error")
	}
	if _, flagged := app.inboxAuthErrors.Load(inb.ID); !flagged {
		t.Fatal("inbox not flagged after tiktok refused the refresh token")
	}
}

// Editing the inbox changes only the app credentials; another app drops the account's tokens.
func TestTikTokInboxUpdateKeepsTheConnection(t *testing.T) {
	app, _, fake, _ := newTikTokTestApp(t)
	inb := createTikTokInbox(t, app, connectedTikTokConfig(fake, fake.BusinessID))
	update := func(form map[string]string) tiktok.Config {
		t.Helper()
		raw, _ := json.Marshal(form)
		if _, err := app.inbox.Update(inb.ID, imodels.Inbox{Channel: tiktok.ChannelTikTok, Name: inb.Name, Enabled: true, Config: raw}); err != nil {
			t.Fatal(err)
		}
		return storedTikTokConfig(t, app, inb.ID)
	}
	got := update(map[string]string{"client_id": fake.ClientID, "client_secret": "••••", "authorize_url": "https://www.tiktok.com/new",
		"access_token": "stale", "business_id": "injected"})
	if got.ClientSecret != fake.ClientSecret || got.AccessToken != fake.AccessToken() || got.BusinessID != fake.BusinessID || got.AuthorizeURL != "https://www.tiktok.com/new" {
		t.Fatalf("after editing: %+v", got)
	}
	got = update(map[string]string{"client_id": "new-app", "client_secret": "new-secret", "authorize_url": "https://www.tiktok.com/new"})
	if got.ClientSecret != "new-secret" || got.AccessToken != "" || got.RefreshToken != "" || got.Connected() {
		t.Fatalf("after changing the app: %+v", got)
	}
	rec, _ := app.inbox.GetDBRecord(inb.ID)
	rec.ClearPasswords()
	if strings.Contains(string(rec.Config), "new-secret") {
		t.Fatalf("secret served back: %s", rec.Config)
	}
}

func TestTikTokPrepareInbox(t *testing.T) {
	app, _, _, _ := newTikTokTestApp(t)
	inb := imodels.Inbox{Channel: tiktok.ChannelTikTok, Config: json.RawMessage(`{"client_id":" ck ","client_secret":"s","authorize_url":"https://www.tiktok.com/auth?x=1","access_token":"injected"}`)}
	if err := prepareTikTokInbox(app, &inb, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(inb.Config), "injected") || !strings.Contains(string(inb.Config), `"client_id":"ck"`) {
		t.Fatalf("config %s", inb.Config)
	}
	for _, bad := range []string{
		`{"client_id":"","client_secret":"s","authorize_url":"https://a.test/x"}`,
		`{"client_id":"c","client_secret":"","authorize_url":"https://a.test/x"}`,
		`{"client_id":"c","client_secret":"s","authorize_url":""}`,
		`{"client_id":"c","client_secret":"s","authorize_url":"javascript:alert(1)"}`,
		`{"client_id":"c","client_secret":"s","authorize_url":"not a url"}`,
	} {
		inb := imodels.Inbox{Channel: tiktok.ChannelTikTok, Config: json.RawMessage(bad)}
		if prepareTikTokInbox(app, &inb, false) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// On update the secret may stay masked.
	inb = imodels.Inbox{Channel: tiktok.ChannelTikTok, Config: json.RawMessage(`{"client_id":"c","client_secret":"••••","authorize_url":"https://a.test/x"}`)}
	if err := prepareTikTokInbox(app, &inb, true); err != nil {
		t.Fatal(err)
	}
}

// Connecting the account: the portal's link gets Libredesk's state and callback, and the
// callback stores the tokens and profile.
func TestTikTokConnectAccount(t *testing.T) {
	app, db, fake, _ := newTikTokTestApp(t)
	mr := miniredis.RunT(t)
	app.redis = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { app.redis.Close() })
	var err error
	if app.setting, err = setting.New(setting.Opts{DB: db, Lo: app.lo}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE settings SET value = '"https://desk.example.com"' WHERE key = 'app.root_url'`); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"app.log_level": "fatal", "app.env": "dev"} {
		old := ko.String(k)
		_ = ko.Set(k, v)
		t.Cleanup(func() { _ = ko.Set(k, old) })
	}
	inb := createTikTokInbox(t, app, tiktok.Config{ClientID: fake.ClientID, ClientSecret: fake.ClientSecret, AuthorizeURL: fake.URL + "/authorize?app_id=portal"})
	id := strconv.Itoa(inb.ID)

	r := tiktokAdminRequest(app, "POST", id, nil)
	_ = handleTikTokAuthorize(r)
	var out struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(r.RequestCtx.Response.Body(), &out)
	u, err := url.Parse(out.Data)
	if err != nil || u.Query().Get("app_id") != "portal" || u.Query().Get("state") == "" || u.Query().Get("client_key") != "" ||
		u.Query().Get("redirect_uri") != "https://desk.example.com/api/v1/inboxes/tiktok/callback" {
		t.Fatalf("authorize url %q", out.Data)
	}

	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(out.Data)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	back, _ := url.Parse(resp.Header.Get("Location"))
	cb := tiktokAdminRequest(app, "GET", "", back.Query())
	_ = handleTikTokCallback(cb)
	if loc := string(cb.RequestCtx.Response.Header.Peek("Location")); !strings.HasSuffix(loc, "/edit?tiktok=connected") {
		t.Fatalf("callback redirected to %q", loc)
	}
	cb = tiktokAdminRequest(app, "GET", "", back.Query())
	_ = handleTikTokCallback(cb)
	if loc := string(cb.RequestCtx.Response.Header.Peek("Location")); !strings.Contains(loc, "tiktok_oauth_failed") {
		t.Fatalf("a replayed state was accepted: %q", loc)
	}
	cfg := storedTikTokConfig(t, app, inb.ID)
	if !cfg.Connected() || cfg.BusinessID != fake.BusinessID || cfg.Username != "tienda" || cfg.DisplayName != "Tienda" || cfg.RefreshToken == "" {
		t.Fatalf("after connecting: %+v", cfg)
	}

	st := tiktokAdminRequest(app, "GET", id, nil)
	_ = handleTikTokStatus(st)
	if body := string(st.RequestCtx.Response.Body()); !strings.Contains(body, `"connected":true`) || !strings.Contains(body, `"webhook_url":"https://desk.example.com/webhooks/tiktok"`) {
		t.Fatalf("status %s", body)
	}

	// A denied authorization goes back to the inbox.
	r = tiktokAdminRequest(app, "POST", id, nil)
	_ = handleTikTokAuthorize(r)
	_ = json.Unmarshal(r.RequestCtx.Response.Body(), &out)
	u, _ = url.Parse(out.Data)
	cb = tiktokAdminRequest(app, "GET", "", url.Values{"state": {u.Query().Get("state")}, "error": {"access_denied"}})
	_ = handleTikTokCallback(cb)
	if loc := string(cb.RequestCtx.Response.Header.Peek("Location")); !strings.HasSuffix(loc, "/edit?tiktok=denied") {
		t.Fatalf("denied redirected to %q", loc)
	}
}
