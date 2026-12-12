package xchat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCanonicalConversationID(t *testing.T) {
	cases := []struct{ a, b, want string }{
		{"1000", "200", "200:1000"},
		{"200", "1000", "200:1000"},
		{"1215441834412953600", "1843439638876491776", "1215441834412953600:1843439638876491776"},
		{"1843439638876491776", "1215441834412953600", "1215441834412953600:1843439638876491776"},
		{"99", "100", "99:100"},
	}
	for _, c := range cases {
		if got := CanonicalConversationID(c.a, c.b); got != c.want {
			t.Errorf("CanonicalConversationID(%s,%s) = %s, want %s", c.a, c.b, got, c.want)
		}
	}
	if got := RestConversationID("200:1000"); got != "200-1000" {
		t.Errorf("RestConversationID = %s", got)
	}
	if got := OtherParticipant("200:1000", "1000"); got != "200" {
		t.Errorf("OtherParticipant = %s", got)
	}
	if got := OtherParticipant("200-1000", "200"); got != "1000" {
		t.Errorf("OtherParticipant rest form = %s", got)
	}
	if got := OtherParticipant("200:1000", "7"); got != "" {
		t.Errorf("OtherParticipant of a stranger = %s", got)
	}
}

func TestConfigState(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	cfg := Config{AccessToken: "a", RefreshToken: "r", UserID: "1", TokenExpiresAt: now.Add(10 * time.Minute).Format(time.RFC3339)}
	if !cfg.Connected() || cfg.HasKeys() || cfg.Receiving() {
		t.Fatalf("state %+v", StatusOf(cfg))
	}
	if cfg.NeedsRefresh(now, 5*time.Minute) {
		t.Error("refresh 10 minutes early")
	}
	if !cfg.NeedsRefresh(now, 15*time.Minute) {
		t.Error("no refresh within the margin")
	}
	cfg.TokenExpiresAt = ""
	if !cfg.NeedsRefresh(now, time.Minute) {
		t.Error("unknown expiry must refresh")
	}
	cfg.RefreshToken = ""
	if cfg.NeedsRefresh(now, time.Minute) {
		t.Error("refresh without a refresh token")
	}
}

func TestSplitText(t *testing.T) {
	if got := splitText("hola", 10); len(got) != 1 || got[0] != "hola" {
		t.Fatalf("%q", got)
	}
	long := strings.Repeat("a", 8) + "\n" + strings.Repeat("ñ", 8)
	got := splitText(long, 10)
	if len(got) != 2 || got[0] != strings.Repeat("a", 8) || got[1] != strings.Repeat("ñ", 8) {
		t.Fatalf("%q", got)
	}
	if got := splitText("", 10); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

func TestCRCResponse(t *testing.T) {
	secret := "client-secret"
	token := strings.Repeat("aB3_", 12)
	sig := Sign(secret, []byte("crc_token="+token+"&nonce=n1"))

	got, err := CRCResponse(secret, token, "n1", sig)
	if err != nil || got != Sign(secret, []byte(token)) {
		t.Fatalf("CRCResponse = %q, %v", got, err)
	}
	// X's documented example: HMAC-SHA256 of the token, base64, with the sha256= prefix.
	if !strings.HasPrefix(got, "sha256=") {
		t.Fatalf("missing prefix: %s", got)
	}
	// Unsigned requests are answered when the token has the right form.
	if _, err := CRCResponse(secret, token, "n1", ""); err != nil {
		t.Fatalf("unsigned: %v", err)
	}
	for name, tc := range map[string]struct{ token, sig string }{
		"bad signature":     {token, Sign("other", []byte("crc_token="+token+"&nonce=n1"))},
		"short token":       {"abc", ""},
		"event body":        {`{"data":{"event_type":"chat.received"}}`, ""},
		"token with spaces": {strings.Repeat("a b ", 12), ""},
	} {
		if _, err := CRCResponse(secret, tc.token, "n1", tc.sig); !errors.Is(err, ErrInvalidCRC) {
			t.Errorf("%s: want ErrInvalidCRC, got %v", name, err)
		}
	}
	if _, err := CRCResponse("", token, "n1", ""); err == nil {
		t.Error("answered without a secret")
	}
}

func TestValidSignature(t *testing.T) {
	body := []byte(`{"data":{}}`)
	sig := Sign("s3cret", body)
	if !ValidSignature("s3cret", body, sig) {
		t.Fatal("valid signature refused")
	}
	if ValidSignature("s3cret", []byte(`{"data":{"x":1}}`), sig) || ValidSignature("other", body, sig) || ValidSignature("s3cret", body, "") || ValidSignature("", body, sig) {
		t.Fatal("invalid signature accepted")
	}
}

func TestParseDelivery(t *testing.T) {
	body := []byte(`{"data":{"event_uuid":"8511","event_type":"chat.received","filter":{"user_id":"1000"},
		"payload":{"id":"e4f4","conversation_id":"200:1000","sender_id":"200","created_at_msec":"1784841183370",
		"conversation_key_version":"1768236281331","encoded_event":"AAA","conversation_key_change_event":"BBB"}}}`)
	evs, err := ParseDelivery(body)
	if err != nil || len(evs) != 1 {
		t.Fatalf("%v %d", err, len(evs))
	}
	p := evs[0].Payload
	if evs[0].EventType != EventChatReceived || evs[0].Filter.UserID != "1000" || p.SenderID != "200" || p.EncodedEvent != "AAA" || p.ConversationKeyChangeEvent != "BBB" || p.IsMessageRequest {
		t.Fatalf("%+v", evs[0])
	}
	now := time.UnixMilli(1884841183370)
	if got := p.CreatedAt(now); got.UnixMilli() != 1784841183370 {
		t.Fatalf("CreatedAt %v", got)
	}
	if got := p.CreatedAt(time.UnixMilli(1000)); got.UnixMilli() != 1000 {
		t.Fatalf("future time not clamped: %v", got)
	}

	// A message request: plain text, no key fields, numeric time.
	evs, err = ParseDelivery([]byte(`{"data":[{"event_type":"chat.received","payload":{"sender_id":"9","is_message_request":true,"created_at_msec":1700000000000}}]}`))
	if err != nil || len(evs) != 1 || !evs[0].Payload.IsMessageRequest || evs[0].Payload.CreatedAt(time.Now()).UnixMilli() != 1700000000000 {
		t.Fatalf("%v %+v", err, evs)
	}
	if evs, err := ParseDelivery([]byte(`{}`)); err != nil || len(evs) != 0 {
		t.Fatalf("%v %v", err, evs)
	}
	if _, err := ParseDelivery([]byte(`not json`)); err == nil {
		t.Fatal("bad json accepted")
	}
}

func TestClientErrorsAndCalls(t *testing.T) {
	var lastAuth, lastBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		lastBody = string(b)
		switch {
		case r.URL.Path == "/2/oauth2/token":
			user, pass, _ := r.BasicAuth()
			if user != "cid" || pass != "csec" {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":"unauthorized_client","error_description":"Missing valid authorization header"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"at2","refresh_token":"rt2","expires_in":7200}`))
		case r.URL.Path == "/2/users/me":
			_, _ = w.Write([]byte(`{"data":{"id":"1000","name":"Tienda","username":"tienda"}}`))
		case r.URL.Path == "/2/users/1000/public_keys":
			_, _ = w.Write([]byte(`{"data":[{"public_key_version":1765382634817,"public_key":"pk","juicebox_config":{"realms":[]}}]}`))
		case strings.HasSuffix(r.URL.Path, "/messages"):
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"type":"https://api.x.com/2/problems/conversation-key-out-of-date","title":"Bad Request","detail":"rotated"}`))
		case strings.HasSuffix(r.URL.Path, "/accept"):
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"type":"https://api.x.com/2/problems/resource-not-found","title":"Not Found"}`))
		case r.URL.Path == "/2/activity/subscriptions":
			_, _ = w.Write([]byte(`{"data":{"subscription_id":"s1","event_type":"chat.received","webhook_id":"w1"}}`))
		default:
			w.WriteHeader(500)
			_, _ = w.Write([]byte("boom"))
		}
	}))
	defer ts.Close()
	c := NewClient(ts.URL + "/")
	ctx := context.Background()

	tok, err := c.RefreshToken(ctx, "cid", "csec", "rt1")
	if err != nil || tok.AccessToken != "at2" || tok.RefreshToken != "rt2" || !strings.Contains(lastBody, "grant_type=refresh_token") {
		t.Fatalf("RefreshToken %+v %v %s", tok, err, lastBody)
	}
	if _, err := c.RefreshToken(ctx, "cid", "wrong", "rt1"); !IsAuthError(err) || !strings.Contains(err.Error(), "unauthorized_client") {
		t.Fatalf("want auth error, got %v", err)
	}
	me, err := c.Me(ctx, "at2")
	if err != nil || me.ID != "1000" || me.Username != "tienda" || lastAuth != "Bearer at2" {
		t.Fatalf("Me %+v %v %s", me, err, lastAuth)
	}
	recs, err := c.PublicKeys(ctx, "at2", "1000")
	if err != nil || len(recs) != 1 || recs[0].PublicKeyVersion != "1765382634817" || string(recs[0].JuiceboxConfig) != `{"realms":[]}` {
		t.Fatalf("PublicKeys %+v %v", recs, err)
	}
	var raw map[string]any
	if json.Unmarshal(recs[0].Raw, &raw) != nil || raw["public_key"] != "pk" {
		t.Fatalf("raw record %s", recs[0].Raw)
	}
	_, err = c.SendChatMessage(ctx, "at2", "200-1000", []byte(`{}`))
	if !IsProblem(err, ProblemConversationKeyOutOfDate) || !IsProblem(err, "conversation-key-out-of-date") || IsProblem(err, ProblemRecipientKeyChanged) {
		t.Fatalf("problem not recognized: %v", err)
	}
	if err := c.AcceptMessageRequest(ctx, "at2", "200"); err != nil {
		t.Fatalf("404 on accept must be ignored: %v", err)
	}
	sub, err := c.CreateSubscription(ctx, "at2", EventChatReceived, "1000", "w1")
	if err != nil || sub.ID != "s1" || !strings.Contains(lastBody, `"tag":"libredesk"`) || !strings.Contains(lastBody, `"user_id":"1000"`) {
		t.Fatalf("CreateSubscription %+v %v %s", sub, err, lastBody)
	}
	if _, err := c.ListWebhooks(ctx, "b"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("plain error body lost: %v", err)
	}
	body := string(PlainMessageBody("m1", "hola"))
	if body != `{"content":{"message":{"text":"hola"}},"message_id":"m1"}` {
		t.Fatalf("plain body %s", body)
	}
}

func TestStubOrSessionAvailability(t *testing.T) {
	// Without the xchat build tag the session reports itself unavailable; with it, available.
	_, err := NewSession(SessionOpts{})
	if Available() {
		if err == nil || errors.Is(err, ErrUnavailable) {
			t.Fatalf("empty options must fail with a real error, got %v", err)
		}
		return
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
	if ok, _ := IsInvalidPIN(errors.New("x")); ok {
		t.Fatal("IsInvalidPIN true in stub")
	}
}
