package xchat

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"time"
)

// Webhook signature headers. The OAuth 2.0 one is signed with the client secret.
const (
	SignatureHeader       = "X-Twitter-Webhooks-Signature-OAuth2"
	LegacySignatureHeader = "X-Twitter-Webhooks-Signature"
)

// crcTokenPattern is the only form of a genuine CRC token. Anything else is never signed, so
// the endpoint cannot be used to sign a forged event body.
var crcTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{48}$`)

// Sign returns "sha256=" and the base64 HMAC-SHA256 of message under secret.
func Sign(secret string, message []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(message)
	return "sha256=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// ValidSignature reports whether header is the signature of message under secret.
func ValidSignature(secret string, message []byte, header string) bool {
	if secret == "" || header == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(Sign(secret, message)), []byte(header)) == 1
}

// ErrInvalidCRC is returned for a CRC request that does not come from X.
var ErrInvalidCRC = errors.New("invalid crc request")

// CRCResponse answers X's challenge-response check: the token signed with the client secret.
// The token's form is checked first and, when X signed the request (it always does), the
// signature over "crc_token=...&nonce=..." too.
func CRCResponse(secret, crcToken, nonce, signature string) (string, error) {
	if secret == "" || !crcTokenPattern.MatchString(crcToken) {
		return "", ErrInvalidCRC
	}
	if signature != "" && !ValidSignature(secret, []byte("crc_token="+crcToken+"&nonce="+nonce), signature) {
		return "", ErrInvalidCRC
	}
	return Sign(secret, []byte(crcToken)), nil
}

// Event is one X Activity API delivery.
type Event struct {
	EventUUID string `json:"event_uuid"`
	EventType string `json:"event_type"`
	CreatedAt string `json:"created_at"`
	Filter    struct {
		UserID string `json:"user_id"`
	} `json:"filter"`
	Payload ChatPayload `json:"payload"`
}

// ChatPayload is the payload of chat.received and chat.sent. The message itself is in
// EncodedEvent, encrypted except for a plain-text message request.
type ChatPayload struct {
	ID                         string          `json:"id"`
	ConversationID             string          `json:"conversation_id"`
	SenderID                   string          `json:"sender_id"`
	CreatedAtMsec              json.RawMessage `json:"created_at_msec"`
	ConversationKeyVersion     json.RawMessage `json:"conversation_key_version"`
	EncodedEvent               string          `json:"encoded_event"`
	ConversationKeyChangeEvent string          `json:"conversation_key_change_event"`
	IsMessageRequest           bool            `json:"is_message_request"`
}

// CreatedAt is when the message was sent; now when the payload has no valid time. A time in
// the future is clamped to now.
func (p ChatPayload) CreatedAt(now time.Time) time.Time {
	ms, err := strconv.ParseInt(jsonScalar(p.CreatedAtMsec), 10, 64)
	if err != nil || ms <= 0 {
		return now
	}
	t := time.UnixMilli(ms)
	if t.After(now) {
		return now
	}
	return t
}

// ParseDelivery reads the events of a webhook body: {"data": event} or {"data": [events]}.
func ParseDelivery(body []byte) ([]Event, error) {
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, err
	}
	data := bytes.TrimSpace(env.Data)
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}
	if data[0] == '[' {
		var evs []Event
		if err := json.Unmarshal(data, &evs); err != nil {
			return nil, err
		}
		return evs, nil
	}
	var ev Event
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, err
	}
	return []Event{ev}, nil
}
