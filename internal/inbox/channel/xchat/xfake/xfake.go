//go:build xchat

// Package xfake is a stand-in for the X API in tests: OAuth, users, X Chat public and
// conversation keys, messages, message requests, webhooks and activity subscriptions. Its
// customers are real Chat XDK identities, so what Libredesk encrypts and decrypts against it
// is real X Chat cryptography. The wire encoding of delivered events follows the Chat XDK's
// own tests.
package xfake

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xdevplatform/chat-xdk/go/chatxdk"
)

const keyVersion = "1"

// Party is an X account with real X Chat keys.
type Party struct {
	ID       string
	Name     string
	Username string
	// ReceivesYourChat is what X answers for receives_your_chat: encrypted (default),
	// unencrypted or none.
	ReceivesYourChat string
	chat             *chatxdk.Chat
	reg              chatxdk.PublicKeyRegistration
}

// Sent is a message the business account sent.
type Sent struct {
	RestID    string
	From      string
	To        string
	Text      string
	Plain     bool
	MessageID string
}

// Server is the fake X API.
type Server struct {
	mu sync.Mutex

	Business *Party
	parties  map[string]*Party

	ClientID     string
	ClientSecret string
	Bearer       string
	// Code is the authorization code the fake authorize step hands out.
	Code         string
	accessToken  string
	refreshToken string
	TokenTTL     int

	convKeys      map[string][]json.RawMessage // canonical id -> key records
	seq           int64
	Sent          []Sent
	Accepted      []string
	Requests      []string
	Webhooks      map[string]string // id -> url
	Subscriptions []map[string]any
	// FailNextSend answers the next message send with this problem type, once.
	FailNextSend string
	Refreshes    int
}

// New returns a server whose business account is businessID.
func New(businessID, businessUsername string) (*Server, error) {
	s := &Server{
		parties:      map[string]*Party{},
		convKeys:     map[string][]json.RawMessage{},
		Webhooks:     map[string]string{},
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		Bearer:       "app-bearer",
		Code:         "auth-code",
		accessToken:  "user-token-1",
		refreshToken: "refresh-1",
		TokenTTL:     7200,
		seq:          2100000000000000000,
	}
	b, err := s.AddParty(businessID, "Business", businessUsername)
	if err != nil {
		return nil, err
	}
	s.Business = b
	return s, nil
}

// AddParty creates an account with fresh X Chat keys.
func (s *Server) AddParty(id, name, username string) (*Party, error) {
	chat := chatxdk.New()
	reg, err := chat.GenerateKeypairs()
	if err != nil {
		return nil, err
	}
	if err := chat.SetIdentity(chatxdk.SetIdentityParams{UserID: id, SigningKeyVersion: keyVersion}); err != nil {
		return nil, err
	}
	chat.SetCacheKeys(true)
	p := &Party{ID: id, Name: name, Username: username, ReceivesYourChat: "encrypted", chat: chat, reg: reg.PublicKey}
	chat.SetResolvePublicKeys(func(ids []string) (map[string][]chatxdk.PublicKeyRecord, error) {
		out := map[string][]chatxdk.PublicKeyRecord{}
		for _, uid := range ids {
			if q := s.party(uid); q != nil {
				out[uid] = []chatxdk.PublicKeyRecord{q.record()}
			}
		}
		return out, nil
	})
	chat.SetResolveConversationKeys(func(restID string, versions []string) ([]chatxdk.ConversationKeyRecord, error) {
		var out []chatxdk.ConversationKeyRecord
		for _, raw := range s.keys(canonical(restID), versions) {
			var rec chatxdk.ConversationKeyRecord
			if err := json.Unmarshal(raw, &rec); err == nil {
				out = append(out, rec)
			}
		}
		return out, nil
	})
	s.mu.Lock()
	s.parties[id] = p
	s.mu.Unlock()
	return p, nil
}

// KeyBlob exports a party's private keys, as Libredesk stores them.
func (p *Party) KeyBlob() []byte {
	b, _ := p.chat.ExportKeys()
	return b
}

// KeyVersion is the party's registered public_key_version.
func (p *Party) KeyVersion() string { return keyVersion }

func (p *Party) record() chatxdk.PublicKeyRecord {
	return chatxdk.PublicKeyRecord{
		PublicKeyVersion:           keyVersion,
		PublicKey:                  p.reg.PublicKey,
		SigningPublicKey:           p.reg.SigningPublicKey,
		IdentityPublicKeySignature: p.reg.IdentityPublicKeySignature,
	}
}

// RecordJSON is the party's public key record as the API returns it.
func (p *Party) RecordJSON() json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"public_key_version":            keyVersion,
		"public_key":                    p.reg.PublicKey,
		"signing_public_key":            p.reg.SigningPublicKey,
		"identity_public_key_signature": p.reg.IdentityPublicKeySignature,
		"juicebox_config":               map[string]any{"realms": []any{}},
	})
	return raw
}

func (s *Server) party(id string) *Party {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parties[id]
}

func (s *Server) keys(conv string, versions []string) []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs := s.convKeys[conv]
	if len(recs) == 0 {
		return nil
	}
	if len(versions) == 0 {
		return []json.RawMessage{recs[len(recs)-1]}
	}
	var out []json.RawMessage
	for _, r := range recs {
		var head struct {
			KeyVersion string `json:"key_version"`
		}
		_ = json.Unmarshal(r, &head)
		for _, v := range versions {
			if v == head.KeyVersion {
				out = append(out, r)
			}
		}
	}
	return out
}

func (s *Server) nextSeq() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return strconv.FormatInt(s.seq, 10)
}

// AccessToken is the user token currently valid.
func (s *Server) AccessToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accessToken
}

// CustomerMessage builds the chat.received webhook body of a message from a customer to the
// business, starting the conversation's encryption when it has none.
func (s *Server) CustomerMessage(from *Party, text string) ([]byte, error) {
	conv := canonicalOf(from.ID, s.Business.ID)
	keyChange := ""
	if len(s.keys(conv, nil)) == 0 {
		prep, err := from.chat.PrepareConversationKeyChange(chatxdk.ConversationKeyChangeParams{ConversationID: conv})
		if err != nil {
			return nil, fmt.Errorf("preparing key: %w", err)
		}
		ev, err := deliveredAction(prep.ActionSignatures[0], from.ID, conv, s.nextSeq())
		if err != nil {
			return nil, err
		}
		s.storeKey(conv, prep.ConversationKeyVersion, ev)
		keyChange = ev
	}
	msg, err := from.chat.EncryptMessage(chatxdk.EncryptMessageParams{ConversationID: conv, Text: text})
	if err != nil {
		return nil, fmt.Errorf("encrypting: %w", err)
	}
	encoded, err := delivered(msg.EventB64, s.nextSeq())
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"id":                       msg.MessageID,
		"conversation_id":          conv,
		"sender_id":                from.ID,
		"created_at_msec":          strconv.FormatInt(time.Now().UnixMilli(), 10),
		"conversation_key_version": msg.ConversationKeyVersion,
		"encoded_event":            encoded,
		"conversation_token":       "token",
	}
	if keyChange != "" {
		payload["conversation_key_change_event"] = keyChange
	}
	return s.event("chat.received", payload)
}

func (s *Server) event(kind string, payload map[string]any) ([]byte, error) {
	return json.Marshal(map[string]any{"data": map[string]any{
		"event_uuid": s.nextSeq(),
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"filter":     map[string]string{"user_id": s.Business.ID},
		"event_type": kind,
		"tag":        "libredesk",
		"payload":    payload,
	}})
}

func (s *Server) storeKey(conv, version, encoded string) {
	rec, _ := json.Marshal(map[string]string{"key_version": version, "conversation_id": conv, "encoded_event": encoded})
	s.mu.Lock()
	s.convKeys[conv] = append(s.convKeys[conv], rec)
	s.mu.Unlock()
}

// RotateKey makes the customer rotate the conversation key, as after a participant's key
// change, and refuses the business's next send as X does with the old key.
func (s *Server) RotateKey(from *Party) error {
	conv := canonicalOf(from.ID, s.Business.ID)
	prep, err := from.chat.PrepareConversationKeyChange(chatxdk.ConversationKeyChangeParams{ConversationID: conv})
	if err != nil {
		return err
	}
	ev, err := deliveredAction(prep.ActionSignatures[0], from.ID, conv, s.nextSeq())
	if err != nil {
		return err
	}
	s.storeKey(conv, prep.ConversationKeyVersion, ev)
	s.mu.Lock()
	s.FailNextSend = "https://api.x.com/2/problems/conversation-key-out-of-date"
	s.mu.Unlock()
	return nil
}

// Deliver posts a webhook body to url, signed with the client secret as X signs it.
func (s *Server) Deliver(hookURL string, body []byte) (int, error) {
	req, err := http.NewRequest(http.MethodPost, hookURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Twitter-Webhooks-Signature-OAuth2", sign(s.ClientSecret, body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// CRC runs X's challenge-response check against url and reports whether it passed.
func (s *Server) CRC(hookURL string) error {
	token := strings.Repeat("aB3_", 12)
	nonce := "n0nce"
	u := hookURL + "?crc_token=" + url.QueryEscape(token) + "&nonce=" + nonce
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("X-Twitter-Webhooks-Signature-OAuth2", sign(s.ClientSecret, []byte("crc_token="+token+"&nonce="+nonce)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct {
		ResponseToken string `json:"response_token"`
	}
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &out) != nil {
		return fmt.Errorf("crc answered %d: %s", resp.StatusCode, data)
	}
	if out.ResponseToken != sign(s.ClientSecret, []byte(token)) {
		return errors.New("crc response_token is wrong")
	}
	return nil
}

// SentTo returns the texts the business sent to a party, decrypted by that party.
func (s *Server) SentTo(id string) []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Sent
	for _, m := range s.Sent {
		if m.To == id {
			out = append(out, m)
		}
	}
	return out
}

// ServeHTTP implements the X API.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	s.mu.Lock()
	s.Requests = append(s.Requests, r.Method+" "+path)
	s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)

	switch {
	case path == "/2/chat/features":
		writeJSON(w, 200, map[string]any{"data": map[string]any{}})
		return
	case path == "/2/oauth2/token" && r.Method == http.MethodPost:
		s.handleToken(w, r, body)
		return
	case path == "/authorize":
		// The consent page: X redirects back with the code at once.
		q := r.URL.Query()
		redirect := q.Get("redirect_uri") + "?code=" + url.QueryEscape(s.Code) + "&state=" + url.QueryEscape(q.Get("state"))
		http.Redirect(w, r, redirect, http.StatusFound)
		return
	}

	if strings.HasPrefix(path, "/2/webhooks") {
		if r.Header.Get("Authorization") != "Bearer "+s.Bearer {
			problem(w, 401, "https://api.x.com/2/problems/not-authorized-for-resource", "Unauthorized")
			return
		}
		s.handleWebhooks(w, r, body)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.AccessToken() {
		problem(w, 401, "https://api.x.com/2/problems/not-authorized-for-resource", "Unauthorized")
		return
	}

	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/2/users/me":
		writeJSON(w, 200, map[string]any{"data": map[string]string{"id": s.Business.ID, "name": s.Business.Name, "username": s.Business.Username}})
	case len(parts) == 3 && parts[1] == "users":
		p := s.party(parts[2])
		if p == nil {
			problem(w, 404, "https://api.x.com/2/problems/resource-not-found", "Not Found")
			return
		}
		writeJSON(w, 200, map[string]any{"data": map[string]string{"id": p.ID, "name": p.Name, "username": p.Username, "receives_your_chat": p.ReceivesYourChat}})
	case len(parts) == 4 && parts[1] == "users" && parts[3] == "public_keys":
		p := s.party(parts[2])
		if p == nil {
			writeJSON(w, 200, map[string]any{"data": []any{}})
			return
		}
		writeJSON(w, 200, map[string]any{"data": []json.RawMessage{p.RecordJSON()}})
	case len(parts) == 5 && parts[1] == "chat" && parts[2] == "conversations" && parts[4] == "keys" && r.Method == http.MethodGet:
		var versions []string
		if v := r.URL.Query().Get("key_versions"); v != "" {
			versions = strings.Split(v, ",")
		}
		recs := s.keys(s.conversationFor(parts[3]), versions)
		if recs == nil {
			recs = []json.RawMessage{}
		}
		writeJSON(w, 200, map[string]any{"data": recs})
	case len(parts) == 5 && parts[1] == "chat" && parts[2] == "conversations" && parts[4] == "keys" && r.Method == http.MethodPost:
		s.handleAddKeys(w, parts[3], body)
	case len(parts) == 5 && parts[1] == "chat" && parts[2] == "conversations" && parts[4] == "messages" && r.Method == http.MethodPost:
		s.handleSend(w, parts[3], body)
	case len(parts) == 5 && parts[1] == "chat" && parts[2] == "message_requests" && parts[4] == "accept":
		s.mu.Lock()
		s.Accepted = append(s.Accepted, parts[3])
		s.mu.Unlock()
		problem(w, 404, "https://api.x.com/2/problems/resource-not-found", "No pending message request")
	case path == "/2/activity/subscriptions" && r.Method == http.MethodPost:
		var sub map[string]any
		_ = json.Unmarshal(body, &sub)
		s.mu.Lock()
		sub["subscription_id"] = "sub-" + strconv.Itoa(len(s.Subscriptions)+1)
		s.Subscriptions = append(s.Subscriptions, sub)
		s.mu.Unlock()
		writeJSON(w, 200, map[string]any{"data": sub})
	case path == "/2/activity/subscriptions" && r.Method == http.MethodGet:
		s.mu.Lock()
		subs := append([]map[string]any(nil), s.Subscriptions...)
		s.mu.Unlock()
		writeJSON(w, 200, map[string]any{"data": subs})
	default:
		problem(w, 404, "https://api.x.com/2/problems/resource-not-found", "Not Found: "+r.Method+" "+path)
	}
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request, body []byte) {
	id, secret, ok := r.BasicAuth()
	if !ok || id != s.ClientID || secret != s.ClientSecret {
		writeJSON(w, 401, map[string]string{"error": "unauthorized_client", "error_description": "bad client credentials"})
		return
	}
	form, _ := url.ParseQuery(string(body))
	s.mu.Lock()
	defer s.mu.Unlock()
	switch form.Get("grant_type") {
	case "authorization_code":
		if form.Get("code") != s.Code || form.Get("code_verifier") == "" {
			writeJSON(w, 400, map[string]string{"error": "invalid_request", "error_description": "bad code"})
			return
		}
	case "refresh_token":
		if form.Get("refresh_token") != s.refreshToken {
			writeJSON(w, 400, map[string]string{"error": "invalid_request", "error_description": "bad refresh token"})
			return
		}
		s.Refreshes++
		s.accessToken = "user-token-" + strconv.Itoa(s.Refreshes+1)
		s.refreshToken = "refresh-" + strconv.Itoa(s.Refreshes+1)
	default:
		writeJSON(w, 400, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	writeJSON(w, 200, map[string]any{"token_type": "bearer", "access_token": s.accessToken, "refresh_token": s.refreshToken, "expires_in": s.TokenTTL, "scope": "dm.read dm.write"})
}

func (s *Server) handleWebhooks(w http.ResponseWriter, r *http.Request, body []byte) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		var list []map[string]any
		ids := make([]string, 0, len(s.Webhooks))
		for id := range s.Webhooks {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			list = append(list, map[string]any{"id": id, "url": s.Webhooks[id], "valid": true})
		}
		s.mu.Unlock()
		if list == nil {
			list = []map[string]any{}
		}
		writeJSON(w, 200, map[string]any{"data": list})
	case http.MethodPost:
		var in struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(body, &in)
		// X checks the URL with a CRC before registering it.
		if err := s.CRC(in.URL); err != nil {
			problem(w, 400, "https://api.x.com/2/problems/invalid-request", "CrcValidationFailed: "+err.Error())
			return
		}
		s.mu.Lock()
		id := "wh-" + strconv.Itoa(len(s.Webhooks)+1)
		s.Webhooks[id] = in.URL
		s.mu.Unlock()
		writeJSON(w, 200, map[string]any{"data": map[string]any{"id": id, "url": in.URL, "valid": true}})
	case http.MethodPut:
		writeJSON(w, 200, map[string]any{"data": map[string]bool{"valid": true}})
	default:
		problem(w, 405, "https://api.x.com/2/problems/invalid-request", "method")
	}
}

// conversationFor turns a URL id (a user id or A-B) into the canonical id.
func (s *Server) conversationFor(id string) string {
	if strings.Contains(id, "-") {
		return canonical(id)
	}
	return canonicalOf(id, s.Business.ID)
}

func (s *Server) handleAddKeys(w http.ResponseWriter, id string, body []byte) {
	var in struct {
		ConversationKeyVersion string                    `json:"conversation_key_version"`
		ActionSignatures       []chatxdk.ActionSignature `json:"action_signatures"`
	}
	if err := json.Unmarshal(body, &in); err != nil || len(in.ActionSignatures) == 0 || in.ConversationKeyVersion == "" {
		problem(w, 400, "https://api.x.com/2/problems/invalid-request", "action_signatures are required")
		return
	}
	conv := s.conversationFor(id)
	ev, err := deliveredAction(in.ActionSignatures[0], s.Business.ID, conv, s.nextSeq())
	if err != nil {
		problem(w, 400, "https://api.x.com/2/problems/invalid-request", err.Error())
		return
	}
	s.storeKey(conv, in.ConversationKeyVersion, ev)
	writeJSON(w, 200, map[string]any{"data": map[string]string{"conversation_id": strings.Replace(conv, ":", "-", 1), "sequence_id": s.nextSeq()}})
}

func (s *Server) handleSend(w http.ResponseWriter, id string, body []byte) {
	s.mu.Lock()
	fail := s.FailNextSend
	s.FailNextSend = ""
	s.mu.Unlock()
	if fail != "" {
		problem(w, 400, fail, "refused once by the test")
		return
	}
	conv := s.conversationFor(id)
	to := otherOf(conv, s.Business.ID)
	p := s.party(to)
	if p == nil {
		problem(w, 403, "https://api.x.com/2/problems/recipient-not-messageable", "unknown recipient")
		return
	}
	var in struct {
		MessageID                    string `json:"message_id"`
		EncodedMessageCreateEvent    string `json:"encoded_message_create_event"`
		EncodedMessageEventSignature string `json:"encoded_message_event_signature"`
		Content                      *struct {
			Message struct {
				Text string `json:"text"`
			} `json:"message"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.MessageID == "" {
		problem(w, 400, "https://api.x.com/2/problems/invalid-request", "message_id is required")
		return
	}
	sent := Sent{RestID: id, From: s.Business.ID, To: to, MessageID: in.MessageID}
	switch {
	case in.Content != nil:
		if p.ReceivesYourChat != "unencrypted" {
			problem(w, 400, "https://api.x.com/2/problems/encryption-required", "send it encrypted")
			return
		}
		sent.Text, sent.Plain = in.Content.Message.Text, true
	default:
		ev, err := deliveredMessage(s.nextSeq(), in.MessageID, s.Business.ID, conv, in.EncodedMessageCreateEvent, in.EncodedMessageEventSignature)
		if err != nil {
			problem(w, 400, "https://api.x.com/2/problems/invalid-request", err.Error())
			return
		}
		// The recipient decrypts what was sent, as its X app would.
		res, err := p.chat.DecryptEvents(chatxdk.DecryptEventsParams{Events: []string{ev}})
		if err != nil || len(res.Events) == 0 || res.Events[0].Event.AsMessage() == nil {
			problem(w, 400, "https://api.x.com/2/problems/invalid-request", fmt.Sprintf("recipient cannot decrypt: %v %v", err, res))
			return
		}
		sent.Text = res.Events[0].Event.AsMessage().Text()
	}
	s.mu.Lock()
	s.Sent = append(s.Sent, sent)
	s.mu.Unlock()
	writeJSON(w, 201, map[string]any{"data": map[string]any{"encoded_message_event": "", "is_message_request": false}})
}

func canonical(restID string) string {
	a, b, ok := strings.Cut(restID, "-")
	if !ok {
		return restID
	}
	return canonicalOf(a, b)
}

func canonicalOf(a, b string) string {
	if len(b) < len(a) || (len(a) == len(b) && b < a) {
		a, b = b, a
	}
	return a + ":" + b
}

func otherOf(conv, self string) string {
	a, b, _ := strings.Cut(conv, ":")
	if a == self {
		return b
	}
	return a
}

func sign(secret string, msg []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(msg)
	return "sha256=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": typ, "title": http.StatusText(status), "detail": detail, "status": status})
}

// Thrift wire encoding of delivered events (as in the Chat XDK's tests).

func thriftString(id uint16, v string) []byte {
	f := binary.BigEndian.AppendUint16([]byte{11}, id)
	f = binary.BigEndian.AppendUint32(f, uint32(len(v)))
	return append(f, v...)
}

func thriftStruct(id uint16, body []byte) []byte {
	return append(binary.BigEndian.AppendUint16([]byte{12}, id), body...)
}

// delivered prepends the server's sequence id to an event the sender built.
func delivered(eventB64, seq string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(eventB64)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(thriftString(1, seq), raw...)), nil
}

func deliveredAction(a chatxdk.ActionSignature, sender, conv, seq string) (string, error) {
	detail, err := base64.StdEncoding.DecodeString(a.EncodedMessageEventDetail)
	if err != nil {
		return "", err
	}
	sig := a.MessageEventSignature
	var signature []byte
	signature = append(signature, thriftString(1, sig.Signature)...)
	signature = append(signature, thriftString(2, sig.PublicKeyVersion)...)
	signature = append(signature, thriftString(3, sig.SignatureVersion)...)
	signature = append(signature, 0)
	var ev []byte
	ev = append(ev, thriftString(1, seq)...)
	ev = append(ev, thriftString(2, a.MessageID)...)
	ev = append(ev, thriftString(3, sender)...)
	ev = append(ev, thriftString(4, conv)...)
	ev = append(ev, thriftStruct(7, detail)...)
	ev = append(ev, thriftStruct(9, signature)...)
	ev = append(ev, 0)
	return base64.StdEncoding.EncodeToString(ev), nil
}

// deliveredMessage rebuilds the event of a posted message: the create event inside the
// event detail, then its signature.
func deliveredMessage(seq, messageID, sender, conv, createB64, sigB64 string) (string, error) {
	create, err := base64.StdEncoding.DecodeString(createB64)
	if err != nil {
		return "", err
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return "", err
	}
	var ev []byte
	ev = append(ev, thriftString(1, seq)...)
	ev = append(ev, thriftString(2, messageID)...)
	ev = append(ev, thriftString(3, sender)...)
	ev = append(ev, thriftString(4, conv)...)
	detail := append(thriftStruct(1, create), 0)
	ev = append(ev, thriftStruct(7, detail)...)
	ev = append(ev, thriftStruct(9, sig)...)
	ev = append(ev, 0)
	return base64.StdEncoding.EncodeToString(ev), nil
}
