package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

func createXInbox(t *testing.T, app *App, cfg xchat.Config) imodels.Inbox {
	t.Helper()
	raw, _ := json.Marshal(cfg)
	inb, err := app.inbox.Create(imodels.Inbox{Channel: xchat.ChannelX, Name: "X " + cfg.ClientID, Enabled: true, Config: raw})
	if err != nil {
		t.Fatal(err)
	}
	return inb
}

func storedXConfig(t *testing.T, app *App, id int) xchat.Config {
	t.Helper()
	rec, err := app.inbox.GetDBRecord(id)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := decodeXConfig(rec.Config)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func xRequest(app *App, method string, inboxID int, body []byte, secret string) *fastglue.Request {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod(method)
	ctx.SetUserValue("inbox_id", strconv.Itoa(inboxID))
	if body != nil {
		ctx.Request.SetBody(body)
		ctx.Request.Header.Set(xchat.SignatureHeader, xchat.Sign(secret, body))
	}
	return &fastglue.Request{RequestCtx: ctx, Context: app}
}

func TestXWebhookCRCAndSignature(t *testing.T) {
	app, _ := newMetaTestApp(t)
	inb := createXInbox(t, app, xchat.Config{ClientID: "cid", ClientSecret: "csecret", BearerToken: "bearer"})

	token := strings.Repeat("a", 48)
	r := xRequest(app, "GET", inb.ID, nil, "")
	r.RequestCtx.QueryArgs().Set("crc_token", token)
	_ = handleXWebhookCRC(r)
	if r.RequestCtx.Response.StatusCode() != 200 {
		t.Fatalf("crc: HTTP %d %s", r.RequestCtx.Response.StatusCode(), r.RequestCtx.Response.Body())
	}
	var got map[string]string
	if err := json.Unmarshal(r.RequestCtx.Response.Body(), &got); err != nil {
		t.Fatalf("crc body is not the bare json X expects: %s", r.RequestCtx.Response.Body())
	}
	mac := hmac.New(sha256.New, []byte("csecret"))
	mac.Write([]byte(token))
	if want := "sha256=" + base64.StdEncoding.EncodeToString(mac.Sum(nil)); got["response_token"] != want {
		t.Fatalf("response_token %q, want %q", got["response_token"], want)
	}

	for _, bad := range []string{"", "short", strings.Repeat("a", 47) + "!"} {
		r := xRequest(app, "GET", inb.ID, nil, "")
		r.RequestCtx.QueryArgs().Set("crc_token", bad)
		_ = handleXWebhookCRC(r)
		if r.RequestCtx.Response.StatusCode() != 400 {
			t.Errorf("crc token %q: HTTP %d", bad, r.RequestCtx.Response.StatusCode())
		}
	}
	r = xRequest(app, "GET", 2147480000, nil, "")
	r.RequestCtx.QueryArgs().Set("crc_token", token)
	_ = handleXWebhookCRC(r)
	if r.RequestCtx.Response.StatusCode() != 404 {
		t.Errorf("crc of a missing inbox: HTTP %d %s", r.RequestCtx.Response.StatusCode(), r.RequestCtx.Response.Body())
	}

	body := []byte(`{"data":{"event_type":"chat.received","filter":{"user_id":"1"},"payload":{"id":"9","sender_id":"2","conversation_id":"1:2","encoded_event":"x"}}}`)
	r = xRequest(app, "POST", inb.ID, body, "forged")
	_ = handleXWebhookEvent(r)
	if r.RequestCtx.Response.StatusCode() != 401 {
		t.Fatalf("forged signature: HTTP %d", r.RequestCtx.Response.StatusCode())
	}
	// Signed but the inbox is not connected yet: acknowledged and dropped.
	r = xRequest(app, "POST", inb.ID, body, "csecret")
	_ = handleXWebhookEvent(r)
	if r.RequestCtx.Response.StatusCode() != 200 {
		t.Fatalf("signed delivery: HTTP %d %s", r.RequestCtx.Response.StatusCode(), r.RequestCtx.Response.Body())
	}
}

// Editing an inbox changes only the app credentials: tokens refreshed while the form was open survive.
func TestXInboxUpdateKeepsTheConnection(t *testing.T) {
	app, _ := newMetaTestApp(t)
	inb := createXInbox(t, app, xchat.Config{
		ClientID: "cid", ClientSecret: "csecret", BearerToken: "bearer",
		AccessToken: "fresh-access", RefreshToken: "fresh-refresh", TokenExpiresAt: "2030-01-01T00:00:00Z",
		UserID: "1000", Username: "tienda", KeyBlob: "a2V5cw==", KeyVersion: "3", WebhookID: "w1", SubscriptionID: "s1",
	})

	form, _ := json.Marshal(map[string]string{
		"client_id": "cid", "client_secret": "••••••", "bearer_token": "",
		"access_token": "stale", "refresh_token": "stale", "token_expires_at": "2020-01-01T00:00:00Z", "user_id": "666", "key_blob": "",
	})
	if _, err := app.inbox.Update(inb.ID, imodels.Inbox{Channel: xchat.ChannelX, Name: inb.Name, Enabled: true, Config: form}); err != nil {
		t.Fatal(err)
	}
	got := storedXConfig(t, app, inb.ID)
	if got.ClientSecret != "csecret" || got.BearerToken != "bearer" || got.AccessToken != "fresh-access" || got.RefreshToken != "fresh-refresh" ||
		got.TokenExpiresAt != "2030-01-01T00:00:00Z" || got.UserID != "1000" || got.KeyBlob != "a2V5cw==" || got.WebhookID != "w1" {
		t.Fatalf("connection lost on update: %+v", got)
	}

	// Another app: the old app's tokens and subscription no longer apply, the keys still do.
	form, _ = json.Marshal(map[string]string{"client_id": "other", "client_secret": "s2", "bearer_token": "b2"})
	if _, err := app.inbox.Update(inb.ID, imodels.Inbox{Channel: xchat.ChannelX, Name: inb.Name, Enabled: true, Config: form}); err != nil {
		t.Fatal(err)
	}
	got = storedXConfig(t, app, inb.ID)
	if got.ClientID != "other" || got.ClientSecret != "s2" || got.AccessToken != "" || got.RefreshToken != "" || got.SubscriptionID != "" || got.KeyBlob != "a2V5cw==" {
		t.Fatalf("after changing the app: %+v", got)
	}

	// Secrets are not served back.
	rec, _ := app.inbox.GetDBRecord(inb.ID)
	rec.ClearPasswords()
	if strings.Contains(string(rec.Config), "a2V5cw==") || strings.Contains(string(rec.Config), "s2") {
		t.Fatalf("secrets in the masked config: %s", rec.Config)
	}
}

// Tokens are refreshed once under the row lock, and the rotated refresh token is stored.
func TestXAccessTokenRefresh(t *testing.T) {
	app, _ := newMetaTestApp(t)
	var refreshes atomic.Int32
	reject := atomic.Bool{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/oauth2/token" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		if reject.Load() {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"Value passed for the token was invalid."}`))
			return
		}
		n := refreshes.Add(1)
		if r.PostForm.Get("refresh_token") != "refresh-"+strconv.Itoa(int(n)-1) {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
			return
		}
		time.Sleep(50 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{"token_type": "bearer", "access_token": "access-" + strconv.Itoa(int(n)),
			"refresh_token": "refresh-" + strconv.Itoa(int(n)), "expires_in": 7200})
	}))
	t.Cleanup(api.Close)
	old := ko.String("x.api_url")
	_ = ko.Set("x.api_url", api.URL)
	t.Cleanup(func() { _ = ko.Set("x.api_url", old) })

	inb := createXInbox(t, app, xchat.Config{ClientID: "cid", ClientSecret: "csecret", BearerToken: "b",
		AccessToken: "access-0", RefreshToken: "refresh-0", TokenExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339), UserID: "1000"})

	var wg sync.WaitGroup
	tokens := make([]string, 4)
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := xAccessToken(context.Background(), app, inb.ID)
			if err != nil {
				t.Error(err)
			}
			tokens[i] = tok
		}()
	}
	wg.Wait()
	if refreshes.Load() != 1 {
		t.Fatalf("%d refreshes, want 1", refreshes.Load())
	}
	for _, tok := range tokens {
		if tok != "access-1" {
			t.Fatalf("tokens %v", tokens)
		}
	}
	got := storedXConfig(t, app, inb.ID)
	if got.RefreshToken != "refresh-1" || got.NeedsRefresh(time.Now(), xTokenMargin) {
		t.Fatalf("stored %+v", got)
	}
	// A token that is still valid is not refreshed.
	if tok, _ := xAccessToken(context.Background(), app, inb.ID); tok != "access-1" || refreshes.Load() != 1 {
		t.Fatalf("valid token refreshed: %s %d", tok, refreshes.Load())
	}

	// X refuses the refresh token: the inbox is flagged so the admin reconnects it.
	_, _ = app.inbox.UpdateConfigLocked(inb.ID, func(c json.RawMessage) (json.RawMessage, error) {
		cfg, _ := decodeXConfig(c)
		cfg.TokenExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
		return json.Marshal(cfg)
	})
	reject.Store(true)
	if _, err := xAccessToken(context.Background(), app, inb.ID); err == nil {
		t.Fatal("expected an error")
	}
	if _, flagged := app.inboxAuthErrors.Load(inb.ID); !flagged {
		t.Fatal("inbox not flagged after x refused the refresh token")
	}
}

func TestXCreateNeedsAppCredentials(t *testing.T) {
	app, _ := newMetaTestApp(t)
	inb := imodels.Inbox{Channel: xchat.ChannelX, Config: json.RawMessage(`{"client_id":" cid ","client_secret":"s","bearer_token":"b","access_token":"injected","key_blob":"injected"}`)}
	err := prepareXInbox(app, &inb, false)
	if !xchat.Available() {
		if err == nil {
			t.Fatal("a build without X Chat support accepted an X inbox")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(inb.Config), "injected") || !strings.Contains(string(inb.Config), `"client_id":"cid"`) {
		t.Fatalf("config %s", inb.Config)
	}
	for _, missing := range []string{`{"client_id":"","client_secret":"s","bearer_token":"b"}`, `{"client_id":"c","client_secret":"","bearer_token":"b"}`, `{"client_id":"c","client_secret":"s","bearer_token":""}`} {
		inb := imodels.Inbox{Channel: xchat.ChannelX, Config: json.RawMessage(missing)}
		if prepareXInbox(app, &inb, false) == nil {
			t.Errorf("accepted %s", missing)
		}
	}
}
