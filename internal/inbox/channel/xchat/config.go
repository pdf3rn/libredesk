// Package xchat implements an X (formerly Twitter) inbox over the X Chat API: end-to-end
// encrypted direct messages received through an X Activity API webhook and answered with the
// Chat XDK. Legacy unencrypted DMs end on 2027-01-01, so this channel only speaks X Chat.
package xchat

import (
	"errors"
	"strings"
	"time"
)

// ChannelX is the channel name of X inboxes.
const ChannelX = "x"

const (
	// DefaultAPIURL is the X API. x.api_url in the config points elsewhere, for tests.
	DefaultAPIURL = "https://api.x.com"
	// DefaultAuthorizeURL is where the account owner authorizes the developer app.
	DefaultAuthorizeURL = "https://x.com/i/oauth2/authorize"

	// Scopes asks for DM access and a refresh token (offline.access); media is needed to
	// download X Chat attachments.
	Scopes = "tweet.read users.read dm.read dm.write media offline.access"

	// SubscriptionTag marks the activity subscriptions this channel creates.
	SubscriptionTag = "libredesk"
	// EventChatReceived is the X Activity API event of an incoming X Chat message.
	EventChatReceived = "chat.received"

	// MaxTextLen is the longest text sent in one message.
	MaxTextLen = 10000
)

// SecretFields are the config fields encrypted at rest and masked in API responses.
var SecretFields = []string{"client_secret", "bearer_token", "access_token", "refresh_token", "key_blob"}

// KeptFields keep their stored value when an inbox update leaves them empty or masked. Only
// the app credentials are edited in the form; the rest is filled by the connection steps.
var KeptFields = []string{
	"client_secret", "bearer_token", "access_token", "refresh_token", "token_expires_at",
	"user_id", "username", "key_blob", "key_version", "webhook_id", "subscription_id",
}

// Config is the inbox config stored in the DB.
type Config struct {
	// ClientID and ClientSecret are the developer app's OAuth 2.0 credentials. The client
	// secret also signs webhook deliveries and answers X's challenge-response checks.
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// BearerToken is the app-only token that registers the webhook.
	BearerToken string `json:"bearer_token"`

	// The account's OAuth 2.0 tokens, set when the owner connects the account.
	AccessToken    string `json:"access_token,omitempty"`
	RefreshToken   string `json:"refresh_token,omitempty"`
	TokenExpiresAt string `json:"token_expires_at,omitempty"`
	UserID         string `json:"user_id,omitempty"`
	Username       string `json:"username,omitempty"`

	// KeyBlob is the account's X Chat private keys (Chat XDK export, base64) and KeyVersion
	// their registered public_key_version.
	KeyBlob    string `json:"key_blob,omitempty"`
	KeyVersion string `json:"key_version,omitempty"`

	WebhookID      string `json:"webhook_id,omitempty"`
	SubscriptionID string `json:"subscription_id,omitempty"`
}

// Connected reports whether the account authorized the app.
func (c Config) Connected() bool { return c.AccessToken != "" && c.UserID != "" }

// HasKeys reports whether the account's X Chat keys are stored.
func (c Config) HasKeys() bool { return c.KeyBlob != "" && c.KeyVersion != "" }

// Receiving reports whether messages are delivered to the webhook.
func (c Config) Receiving() bool { return c.WebhookID != "" && c.SubscriptionID != "" }

// ExpiresAt is when the access token expires; zero when unknown.
func (c Config) ExpiresAt() time.Time {
	t, err := time.Parse(time.RFC3339, c.TokenExpiresAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

// NeedsRefresh reports whether the access token expires within margin.
func (c Config) NeedsRefresh(now time.Time, margin time.Duration) bool {
	if c.RefreshToken == "" {
		return false
	}
	exp := c.ExpiresAt()
	return exp.IsZero() || !now.Add(margin).Before(exp)
}

// Status summarizes the setup steps for the admin page.
type Status struct {
	Available bool   `json:"available"`
	Connected bool   `json:"connected"`
	Username  string `json:"username"`
	HasKeys   bool   `json:"has_keys"`
	Receiving bool   `json:"receiving"`
}

// StatusOf returns the setup status of cfg.
func StatusOf(cfg Config) Status {
	return Status{
		Available: Available(),
		Connected: cfg.Connected(),
		Username:  cfg.Username,
		HasKeys:   cfg.HasKeys(),
		Receiving: cfg.Receiving(),
	}
}

// ErrUnavailable is returned where X Chat encryption is needed and this build has no Chat XDK.
var ErrUnavailable = errors.New("this Libredesk build has no X Chat support (built without cgo)")

// CanonicalConversationID is the X Chat id of the one-to-one conversation of a and b: the
// lower user id, a colon, the higher one. User ids are numeric strings.
func CanonicalConversationID(a, b string) string {
	if lessID(b, a) {
		a, b = b, a
	}
	return a + ":" + b
}

// RestConversationID turns a canonical id into the form used in URL paths.
func RestConversationID(id string) string { return strings.Replace(id, ":", "-", 1) }

// OtherParticipant returns the participant of a one-to-one conversation id that is not self.
func OtherParticipant(conversationID, self string) string {
	sep := ":"
	if !strings.Contains(conversationID, sep) {
		sep = "-"
	}
	a, b, ok := strings.Cut(conversationID, sep)
	if !ok {
		return ""
	}
	if a == self {
		return b
	}
	if b == self {
		return a
	}
	return ""
}

// lessID compares numeric ids without parsing them: a shorter id is the smaller number.
func lessID(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}
