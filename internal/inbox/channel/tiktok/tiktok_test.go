package tiktok_test

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/attachment"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/inbox"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok/tkfake"
	"github.com/zerodha/logf"
)

func TestSignature(t *testing.T) {
	body := []byte(`{"event":"im_receive_msg"}`)
	now := time.Unix(1_800_000_000, 0)
	h := tiktok.Sign("secret", now, body)
	if !strings.HasPrefix(h, "t=1800000000,s=") || len(h) != len("t=1800000000,s=")+64 {
		t.Fatalf("header %q", h)
	}
	if err := tiktok.VerifySignature("secret", h, body, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		secret, header string
		body           []byte
		at             time.Time
	}{
		"other secret":  {"other", h, body, now},
		"changed body":  {"secret", h, []byte(`{"event":"im_send_msg"}`), now},
		"too old":       {"secret", h, body, now.Add(tiktok.SignatureTolerance + time.Second)},
		"from future":   {"secret", h, body, now.Add(-tiktok.SignatureTolerance - time.Second)},
		"no header":     {"secret", "", body, now},
		"no timestamp":  {"secret", "s=" + strings.Repeat("a", 64), body, now},
		"not hex":       {"secret", "t=1800000000,s=zz", body, now},
		"no secret":     {"", h, body, now},
		"garbled parts": {"secret", "t1800000000;s", body, now},
	} {
		if tiktok.VerifySignature(tc.secret, tc.header, tc.body, tc.at) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseEvent(t *testing.T) {
	// Ids as numbers, content double encoded.
	body := []byte(`{"client_key":"ck","event":"im_receive_msg","user_openid":"biz","create_time":1800000000,
		"content":"{\"message_id\":7301,\"conversation_id\":\"c-1\",\"timestamp\":1800000000123,\"message_type\":\"TEXT\",\"from_user\":{\"id\":\"u-1\",\"display_name\":\"Ana\"},\"text\":{\"body\":\"Hola\"}}"}`)
	ev, m, err := tiktok.ParseEvent(body)
	if err != nil || m == nil {
		t.Fatalf("%v %v", m, err)
	}
	if ev.UserOpenID != "biz" || m.MessageID != "7301" || m.ConversationID != "c-1" || m.Kind() != "text" || m.SenderID() != "u-1" || m.Text.Body != "Hola" {
		t.Fatalf("parsed %+v %+v", ev, m)
	}
	now := time.Unix(1_900_000_000, 0)
	if got := m.SentAt(now); !got.Equal(time.UnixMilli(1800000000123)) {
		t.Fatalf("sent at %v", got)
	}
	m.Timestamp = "1800000000"
	if got := m.SentAt(now); !got.Equal(time.Unix(1800000000, 0)) {
		t.Fatalf("seconds: %v", got)
	}
	m.Timestamp = "2000000000"
	if got := m.SentAt(now); !got.Equal(now) {
		t.Fatalf("future: %v", got)
	}

	// Other events carry no message; broken ones are errors.
	for _, b := range []string{`{"event":"im_mark_read_msg","content":"{}"}`, `{"event":"im_receive_msg_eu","content":"x"}`} {
		if _, m, err := tiktok.ParseEvent([]byte(b)); err != nil || m != nil {
			t.Errorf("%s: %v %v", b, m, err)
		}
	}
	for _, b := range []string{`{"event":"im_receive_msg"}`, `{"event":"im_receive_msg","content":"{\"message_id\":\"1\"}"}`, `{"event":"im_receive_msg","content":"nope"}`, `nope`} {
		if _, _, err := tiktok.ParseEvent([]byte(b)); err == nil {
			t.Errorf("%s: accepted", b)
		}
	}

	// The fake builds what TikTok sends.
	srv := tkfake.New()
	_, m, err = tiktok.ParseEvent(srv.CustomerMessage("c-9", "u-9", "Luis", "image", "", "media-x"))
	if err != nil || m.Kind() != "image" || m.SenderID() != "u-9" || m.FromUser.DisplayName != "Luis" {
		t.Fatalf("fake event: %+v %v", m, err)
	}
	if id, kind := m.MediaID(); id != "media-x" || kind != "IMAGE" {
		t.Fatalf("media %s %s", id, kind)
	}
}

func setup(t *testing.T) (*tkfake.Server, *tiktok.Client) {
	t.Helper()
	srv := tkfake.New()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	srv.URL = ts.URL
	return srv, tiktok.NewClient(ts.URL + "/open_api/v1.3")
}

func TestClient(t *testing.T) {
	srv, c := setup(t)
	ctx := context.Background()

	if _, err := c.ExchangeCode(ctx, srv.ClientID, srv.ClientSecret, "wrong", "https://x/cb"); err == nil {
		t.Fatal("a wrong code was accepted")
	}
	tok, err := c.ExchangeCode(ctx, srv.ClientID, srv.ClientSecret, srv.Code, "https://x/cb")
	if err != nil || tok.OpenID != srv.BusinessID || tok.AccessToken == "" || tok.RefreshToken == "" {
		t.Fatalf("exchange %+v %v", tok, err)
	}
	now := time.Now()
	if exp := tok.ExpiresAt(now); exp.Sub(now) != 24*time.Hour {
		t.Fatalf("expires %v", exp)
	}
	refreshed, err := c.RefreshToken(ctx, srv.ClientID, srv.ClientSecret, tok.RefreshToken)
	if err != nil || refreshed.AccessToken == tok.AccessToken || refreshed.RefreshToken == tok.RefreshToken {
		t.Fatalf("refresh %+v %v", refreshed, err)
	}
	if _, err := c.RefreshToken(ctx, srv.ClientID, srv.ClientSecret, tok.RefreshToken); err == nil {
		t.Fatal("a rotated refresh token was accepted")
	}

	token := srv.AccessToken()
	b, err := c.GetBusiness(ctx, token, srv.BusinessID)
	if err != nil || b.Username != "tienda" || b.DisplayName != "Tienda" {
		t.Fatalf("business %+v %v", b, err)
	}
	var apiErr *tiktok.APIError
	if _, err := c.GetBusiness(ctx, "old", srv.BusinessID); !errors.As(err, &apiErr) || !apiErr.IsAuthError() || apiErr.Transient() {
		t.Fatalf("old token: %v", err)
	}

	id, err := c.SendText(ctx, token, srv.BusinessID, "c-1", "Hola")
	if err != nil || id == "" {
		t.Fatalf("send %q %v", id, err)
	}
	srv.FailNextSend = 40100
	_, err = c.SendText(ctx, token, srv.BusinessID, "c-1", "Otra")
	if !errors.As(err, &apiErr) || !apiErr.IsRateLimit() || !inbox.IsTransientSendError(err) || inbox.SendRetryAfter(err) != 5*time.Minute {
		t.Fatalf("rate limit: %v", err)
	}

	png := []byte("\x89PNG\r\n\x1a\nfake")
	mediaID, err := c.UploadImage(ctx, token, srv.BusinessID, "a.png", "image/png", png)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendImage(ctx, token, srv.BusinessID, "c-1", mediaID); err != nil {
		t.Fatal(err)
	}
	sent := srv.SentTo("c-1")
	if len(sent) != 2 || sent[0].Text != "Hola" || string(sent[1].Image) != string(png) {
		t.Fatalf("sent %+v", sent)
	}

	// A customer's photo: a short-lived link, then the bytes.
	photo := srv.AddMedia([]byte("\xff\xd8\xffjpeg"))
	link, err := c.MediaURL(ctx, token, srv.BusinessID, "c-1", "m-1", photo, "image")
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := c.Download(ctx, link, token, 1024)
	if err != nil || string(data) != "\xff\xd8\xffjpeg" {
		t.Fatalf("download %q %v", data, err)
	}
	if _, _, err := c.Download(ctx, link, token, 3); !errors.Is(err, tiktok.ErrTooLarge) {
		t.Fatalf("cap: %v", err)
	}
	if _, _, err := c.Download(ctx, "https://evil.example/x.jpg", token, 1024); err == nil {
		t.Fatal("a non-TikTok host was fetched")
	}
	// TikTok's own client fetches only its CDNs.
	real := tiktok.NewClient("")
	if _, _, err := real.Download(ctx, "http://p16.tiktokcdn.com/x.jpg", token, 1024); err == nil {
		t.Fatal("plain http accepted")
	}
}

func TestInboxSend(t *testing.T) {
	srv, c := setup(t)
	lo := logf.New(logf.Opts{Writer: io.Discard})
	var authOK []bool
	inb, _ := tiktok.New(tiktok.Opts{
		ID: 7, Name: "TikTok", Lo: &lo, Client: c,
		Config: tiktok.Config{BusinessID: srv.BusinessID, AccessToken: "x", Username: "tienda"},
		Tokens: func(context.Context) (string, error) { return srv.AccessToken(), nil },
		AuthStatus: func(_ int, ok bool) {
			authOK = append(authOK, ok)
		},
	})
	if inb.FromAddress() != "@tienda" || inb.Channel() != "tiktok" {
		t.Fatal(inb.FromAddress())
	}
	long := strings.Repeat("palabra ", 1000) // 8000 characters
	err := inb.Send(cmodels.OutboundMessage{To: []string{"c-2"}, ContentType: cmodels.ContentTypeHTML, Content: "<p>Hola <strong>Ana</strong></p><p>" + long + "</p>",
		Attachments: attachment.Attachments{{Name: "a.png", ContentType: "image/png", Content: []byte("\x89PNG")}}})
	if err != nil {
		t.Fatal(err)
	}
	sent := srv.SentTo("c-2")
	if len(sent) != 3 || !strings.HasPrefix(sent[0].Text, "Hola *Ana*") || len([]rune(sent[0].Text)) > tiktok.MaxTextLen || sent[2].Type != "IMAGE" {
		t.Fatalf("sent %d: %+v", len(sent), sent)
	}
	if len(authOK) != 1 || !authOK[0] {
		t.Fatalf("auth status %v", authOK)
	}

	for _, att := range []attachment.Attachment{
		{Name: "a.pdf", ContentType: "application/pdf", Content: []byte("%PDF")},
		{Name: "big.jpg", ContentType: "image/jpeg", Content: make([]byte, tiktok.MaxImageBytes+1)},
	} {
		if err := inb.Send(cmodels.OutboundMessage{To: []string{"c-2"}, Content: "x", Attachments: attachment.Attachments{att}}); !errors.Is(err, tiktok.ErrAttachmentUnsupported) {
			t.Errorf("%s: %v", att.Name, err)
		}
	}
	if len(srv.SentTo("c-2")) != 3 {
		t.Fatal("a refused reply sent part of it")
	}

	// A revoked token is reported.
	bad, _ := tiktok.New(tiktok.Opts{ID: 7, Lo: &lo, Client: c, Config: tiktok.Config{BusinessID: srv.BusinessID, AccessToken: "x"},
		Tokens:     func(context.Context) (string, error) { return "revoked", nil },
		AuthStatus: func(_ int, ok bool) { authOK = append(authOK, ok) }})
	if err := bad.Send(cmodels.OutboundMessage{To: []string{"c-2"}, Content: "x"}); err == nil || authOK[len(authOK)-1] {
		t.Fatalf("revoked: %v %v", err, authOK)
	}
	notConnected, _ := tiktok.New(tiktok.Opts{ID: 8, Lo: &lo, Client: c})
	if err := notConnected.Send(cmodels.OutboundMessage{To: []string{"c-2"}, Content: "x"}); !errors.Is(err, tiktok.ErrNotConnected) {
		t.Fatal(err)
	}
}

func TestConfig(t *testing.T) {
	now := time.Now()
	c := tiktok.Config{AccessToken: "a", RefreshToken: "r", BusinessID: "b", TokenExpiresAt: now.Add(3 * time.Minute).Format(time.RFC3339)}
	if !c.Connected() || !c.NeedsRefresh(now, 5*time.Minute) || c.NeedsRefresh(now, time.Minute) {
		t.Fatal("refresh margin")
	}
	c.RefreshToken = ""
	if c.NeedsRefresh(now, time.Hour) {
		t.Fatal("refresh without a refresh token")
	}
	if !tiktok.SendableImage("image/jpeg; charset=binary", 10) || tiktok.SendableImage("image/gif", 10) || tiktok.SendableImage("image/png", 0) {
		t.Fatal("sendable image")
	}
}
