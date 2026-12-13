package tiktok

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader carries the webhook signature: "t=<unix seconds>,s=<hex HMAC-SHA256 of
// "<t>.<raw body>" with the app secret>".
const SignatureHeader = "Tiktok-Signature"

// SignatureTolerance is how old a signature may be. TikTok signs each delivery when it sends
// it; the margin allows for clock drift, and a replayed delivery is dropped as a duplicate.
const SignatureTolerance = 5 * time.Minute

// Webhook events of Business Messaging.
const (
	EventReceive = "im_receive_msg"
	// EventReceiveEU is a message from a user in the EEA, Switzerland or the UK, which the API
	// does not let businesses read.
	EventReceiveEU = "im_receive_msg_eu"
	// EventSend is a message the business sent, from Libredesk or the TikTok app.
	EventSend = "im_send_msg"
)

// ErrBadSignature is returned for a delivery whose signature does not verify.
var ErrBadSignature = errors.New("invalid tiktok signature")

// Sign returns the signature header TikTok sends for body at t.
func Sign(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",s=" + signature(secret, ts, body)
}

func signature(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature checks the signature header of a delivery received at now.
func VerifySignature(secret, header string, body []byte, now time.Time) error {
	if secret == "" || header == "" {
		return ErrBadSignature
	}
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return ErrBadSignature
		}
		switch k {
		case "t":
			ts = v
		case "s":
			sig = v
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		return ErrBadSignature
	}
	age := now.Sub(time.Unix(sec, 0))
	if age > SignatureTolerance || age < -SignatureTolerance {
		return ErrBadSignature
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return ErrBadSignature
	}
	want, _ := hex.DecodeString(signature(secret, ts, body))
	if !hmac.Equal(got, want) {
		return ErrBadSignature
	}
	return nil
}

// ID is an id TikTok may send as a JSON string or number.
type ID string

func (i *ID) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*i = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*i = ID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*i = ID(n.String())
	return nil
}

// Event is a webhook delivery.
type Event struct {
	ClientKey string `json:"client_key"`
	Event     string `json:"event"`
	// UserOpenID is the business account the event is about.
	UserOpenID ID `json:"user_openid"`
	CreateTime ID `json:"create_time"`
	// Content is the message, as a JSON string.
	Content string `json:"content"`
}

// Actor is a participant of a message.
type Actor struct {
	ID          ID     `json:"id"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
}

type mediaRef struct {
	MediaID ID `json:"media_id"`
}

// Message is the content of a message event.
type Message struct {
	MessageID      ID     `json:"message_id"`
	ConversationID ID     `json:"conversation_id"`
	Timestamp      ID     `json:"timestamp"`
	Type           string `json:"type"`
	MessageType    string `json:"message_type"`
	From           ID     `json:"from"`
	To             ID     `json:"to"`
	FromUser       Actor  `json:"from_user"`
	ToUser         Actor  `json:"to_user"`
	Text           struct {
		Body string `json:"body"`
	} `json:"text"`
	Image   mediaRef `json:"image"`
	Video   mediaRef `json:"video"`
	Sticker struct {
		URL string `json:"url"`
	} `json:"sticker"`
	Emoji struct {
		URL string `json:"url"`
	} `json:"emoji"`
	SharePost struct {
		ItemID   ID     `json:"item_id"`
		EmbedURL string `json:"embed_url"`
	} `json:"share_post"`
}

// Kind is the message type, lower case: text, image, video, sticker, emoji, share_post...
func (m Message) Kind() string {
	k := m.Type
	if k == "" {
		k = m.MessageType
	}
	return strings.ToLower(k)
}

// SenderID is the id of who sent the message.
func (m Message) SenderID() string {
	if m.FromUser.ID != "" {
		return string(m.FromUser.ID)
	}
	return string(m.From)
}

// MediaID is the id of the image or video of the message, with its type.
func (m Message) MediaID() (id, mediaType string) {
	switch {
	case m.Image.MediaID != "":
		return string(m.Image.MediaID), "IMAGE"
	case m.Video.MediaID != "":
		return string(m.Video.MediaID), "VIDEO"
	}
	return "", ""
}

// SentAt is when the message was sent; TikTok gives seconds or milliseconds. Missing or
// future times are now.
func (m Message) SentAt(now time.Time) time.Time {
	n, err := strconv.ParseInt(string(m.Timestamp), 10, 64)
	if err != nil || n <= 0 {
		return now
	}
	t := time.Unix(n, 0)
	if n > 1e12 {
		t = time.UnixMilli(n)
	}
	if t.After(now) {
		return now
	}
	return t
}

// ParseEvent decodes a delivery and, for message events, its message.
func ParseEvent(body []byte) (Event, *Message, error) {
	var ev Event
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, nil, err
	}
	if ev.Event != EventReceive && ev.Event != EventSend {
		return ev, nil, nil
	}
	if ev.Content == "" {
		return ev, nil, errors.New("tiktok message event without content")
	}
	var m Message
	if err := json.Unmarshal([]byte(ev.Content), &m); err != nil {
		return ev, nil, err
	}
	if m.MessageID == "" || m.ConversationID == "" {
		return ev, nil, errors.New("tiktok message event without message or conversation id")
	}
	return ev, &m, nil
}
