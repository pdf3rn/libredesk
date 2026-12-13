// Package tkfake is a fake of the TikTok Business Messaging API for tests: OAuth for a
// business account, the profile, message sends, media upload and download, and signed
// webhook deliveries of customers' messages.
package tkfake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok"
)

// Sent is a message the business sent.
type Sent struct {
	Conversation string
	Type         string
	Text         string
	Image        []byte
}

// Server is the fake API. Serve it with httptest or http.ListenAndServe.
type Server struct {
	mu sync.Mutex

	ClientID     string
	ClientSecret string
	Code         string
	BusinessID   string
	Username     string
	DisplayName  string
	TokenTTL     int

	accessToken  string
	refreshToken string
	Refreshes    int
	media        map[string][]byte
	seq          int
	Sent         []Sent
	// FailNextSend answers the next send with this error code, once.
	FailNextSend int
	// URL is where the server is reachable, for the media links it hands out.
	URL string
}

// New returns a server for one business account.
func New() *Server {
	return &Server{
		ClientID: "tt-client", ClientSecret: "tt-secret", Code: "tt-code",
		BusinessID: "biz-open-id", Username: "tienda", DisplayName: "Tienda",
		TokenTTL: 86400, accessToken: "act.1", refreshToken: "rft.1",
		media: map[string][]byte{},
	}
}

// AccessToken is the valid access token.
func (s *Server) AccessToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accessToken
}

// AddMedia stores a customer's file and returns its media id.
func (s *Server) AddMedia(data []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := "media-" + strconv.Itoa(s.seq)
	s.media[id] = data
	return id
}

// CustomerMessage builds the webhook body of a customer's message. kind is text or image.
func (s *Server) CustomerMessage(conversationID, userID, name, kind, text, mediaID string) []byte {
	s.mu.Lock()
	s.seq++
	msgID := "msg-" + strconv.Itoa(s.seq)
	s.mu.Unlock()
	msg := map[string]any{
		"message_id":      msgID,
		"conversation_id": conversationID,
		"timestamp":       time.Now().UnixMilli(),
		"type":            kind,
		"from":            userID,
		"to":              s.BusinessID,
		"from_user":       map[string]string{"id": userID, "role": "personal_account", "display_name": name},
		"to_user":         map[string]string{"id": s.BusinessID, "role": "business_account"},
	}
	switch kind {
	case "text":
		msg["text"] = map[string]string{"body": text}
	case "image":
		msg["image"] = map[string]string{"media_id": mediaID}
	}
	content, _ := json.Marshal(msg)
	body, _ := json.Marshal(map[string]any{
		"client_key":  s.ClientID,
		"event":       tiktok.EventReceive,
		"user_openid": s.BusinessID,
		"create_time": time.Now().Unix(),
		"content":     string(content),
	})
	return body
}

// Deliver posts a webhook body to hookURL, signed as TikTok signs it.
func (s *Server) Deliver(hookURL string, body []byte) (int, error) {
	req, err := http.NewRequest(http.MethodPost, hookURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tiktok.SignatureHeader, tiktok.Sign(s.ClientSecret, time.Now(), body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// SentTo returns the messages sent in a conversation.
func (s *Server) SentTo(conversationID string) []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Sent
	for _, m := range s.Sent {
		if m.Conversation == conversationID {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/open_api/v1.3")
	switch {
	case path == "/authorize":
		q := r.URL.Query()
		redirect := q.Get("redirect_uri") + "?code=" + url.QueryEscape(s.Code) + "&state=" + url.QueryEscape(q.Get("state"))
		http.Redirect(w, r, redirect, http.StatusFound)
		return
	case path == "/tt_user/oauth2/token/":
		s.handleToken(w, r, false)
		return
	case path == "/tt_user/oauth2/refresh_token/":
		s.handleToken(w, r, true)
		return
	case strings.HasPrefix(path, "/media/"):
		if r.Header.Get("X-User") != s.AccessToken() {
			http.Error(w, "forbidden", 403)
			return
		}
		s.mu.Lock()
		data := s.media[strings.TrimPrefix(path, "/media/")]
		s.mu.Unlock()
		if data == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(data))
		_, _ = w.Write(data)
		return
	}
	if r.Header.Get("Access-Token") != s.AccessToken() {
		writeEnvelope(w, 40105, "Access token is incorrect or has been revoked.", nil)
		return
	}
	switch path {
	case "/business/get/":
		if r.URL.Query().Get("business_id") != s.BusinessID {
			writeEnvelope(w, 40002, "business_id is invalid", nil)
			return
		}
		writeEnvelope(w, 0, "OK", map[string]string{"business_id": s.BusinessID, "username": s.Username, "display_name": s.DisplayName})
	case "/business/message/send/":
		var in struct {
			BusinessID    string            `json:"business_id"`
			RecipientType string            `json:"recipient_type"`
			Recipient     string            `json:"recipient"`
			MessageType   string            `json:"message_type"`
			Text          map[string]string `json:"text"`
			Image         map[string]string `json:"image"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.BusinessID != s.BusinessID || in.RecipientType != "CONVERSATION" || in.Recipient == "" {
			writeEnvelope(w, 40002, "invalid parameters", nil)
			return
		}
		s.mu.Lock()
		if code := s.FailNextSend; code != 0 {
			s.FailNextSend = 0
			s.mu.Unlock()
			writeEnvelope(w, code, "send refused", nil)
			return
		}
		sent := Sent{Conversation: in.Recipient, Type: in.MessageType}
		switch in.MessageType {
		case "TEXT":
			sent.Text = in.Text["body"]
		case "IMAGE":
			sent.Image = s.media[in.Image["media_id"]]
		default:
			s.mu.Unlock()
			writeEnvelope(w, 40002, "invalid message_type", nil)
			return
		}
		s.Sent = append(s.Sent, sent)
		s.seq++
		id := "sent-" + strconv.Itoa(s.seq)
		s.mu.Unlock()
		writeEnvelope(w, 0, "OK", map[string]any{"message": map[string]string{"message_id": id}})
	case "/business/message/media/upload/":
		if err := r.ParseMultipartForm(8 << 20); err != nil || r.FormValue("business_id") != s.BusinessID || r.FormValue("media_type") != "IMAGE" {
			writeEnvelope(w, 40002, "invalid upload", nil)
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			writeEnvelope(w, 40002, "file missing", nil)
			return
		}
		data, _ := io.ReadAll(f)
		writeEnvelope(w, 0, "OK", map[string]string{"media_id": s.AddMedia(data)})
	case "/business/message/media/download/":
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		_, ok := s.media[in["media_id"]]
		s.mu.Unlock()
		if !ok || in["business_id"] != s.BusinessID || in["conversation_id"] == "" || in["message_id"] == "" {
			writeEnvelope(w, 40002, "media not found", nil)
			return
		}
		writeEnvelope(w, 0, "OK", map[string]string{"download_url": s.URL + "/media/" + in["media_id"]})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request, refresh bool) {
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	if in["client_id"] != s.ClientID || in["client_secret"] != s.ClientSecret {
		writeEnvelope(w, 40001, "invalid client", nil)
		return
	}
	if refresh {
		if in["grant_type"] != "refresh_token" || in["refresh_token"] != s.refreshToken {
			writeEnvelope(w, 40007, "invalid refresh token", nil)
			return
		}
		s.Refreshes++
		s.accessToken = fmt.Sprintf("act.%d", s.Refreshes+1)
		s.refreshToken = fmt.Sprintf("rft.%d", s.Refreshes+1)
	} else if in["grant_type"] != "authorization_code" || in["auth_code"] != s.Code || in["redirect_uri"] == "" {
		writeEnvelope(w, 40007, "invalid auth code", nil)
		return
	}
	writeEnvelope(w, 0, "OK", map[string]any{
		"access_token": s.accessToken, "refresh_token": s.refreshToken, "expires_in": s.TokenTTL,
		"refresh_token_expires_in": 31536000, "open_id": s.BusinessID, "scope": tiktok.Scopes, "token_type": "Bearer",
	})
}

func writeEnvelope(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg, "request_id": "req", "data": data})
}
