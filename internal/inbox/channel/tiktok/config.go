// Package tiktok implements TikTok inboxes on TikTok's Business Messaging API: a business
// account's direct messages arrive on the developer app's signed DIRECT_MESSAGE webhook, and
// replies go through the API with the account's access token, inside TikTok's reply window.
//
// TikTok's reference pages are rendered in the browser; the shapes used here (endpoints,
// fields, signature) follow what the published integrations of the API agree on.
package tiktok

import (
	"strings"
	"time"
)

const (
	ChannelTikTok = "tiktok"

	// DefaultAPIURL is the TikTok API for Business.
	DefaultAPIURL = "https://business-api.tiktok.com/open_api/v1.3"

	// Scopes the business account grants: reading and sending messages and the profile.
	Scopes = "message.list.read,message.list.send,user.info.basic,user.account.type"

	// MaxTextLen is the longest text message TikTok takes, in characters.
	MaxTextLen = 6000
	// MaxImageBytes is the largest image TikTok takes in a message; JPEG and PNG only.
	MaxImageBytes = 3 * 1024 * 1024
	// ReplyWindow is how long after the customer's last message the business may answer.
	ReplyWindow = 48 * time.Hour
)

// Config is the inbox config stored in the DB.
type Config struct {
	// The developer app: its client key (app id) and secret. The secret also signs webhooks.
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// AuthorizeURL is the business account authorization link TikTok's developer portal
	// generates for the app. Libredesk adds its state and callback to it.
	AuthorizeURL string `json:"authorize_url"`

	// Filled in by connecting the account.
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	TokenExpiresAt   string `json:"token_expires_at"`
	RefreshExpiresAt string `json:"refresh_expires_at"`
	// BusinessID is the account's open_id, which the API takes as business_id.
	BusinessID  string `json:"business_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// Connected reports whether an account is connected.
func (c Config) Connected() bool { return c.AccessToken != "" && c.BusinessID != "" }

// ExpiresAt is when the access token expires, or zero when unknown.
func (c Config) ExpiresAt() time.Time {
	t, _ := time.Parse(time.RFC3339, c.TokenExpiresAt)
	return t
}

// NeedsRefresh reports whether the access token expires within margin and can be refreshed.
func (c Config) NeedsRefresh(now time.Time, margin time.Duration) bool {
	exp := c.ExpiresAt()
	return c.RefreshToken != "" && !exp.IsZero() && now.Add(margin).After(exp)
}

// Status is the setup state shown to admins.
type Status struct {
	Connected   bool   `json:"connected"`
	BusinessID  string `json:"business_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// StatusOf returns the setup state of cfg.
func StatusOf(cfg Config) Status {
	return Status{Connected: cfg.Connected(), BusinessID: cfg.BusinessID, Username: cfg.Username, DisplayName: cfg.DisplayName}
}

// Trim removes surrounding spaces from the fields admins type.
func (c *Config) Trim() {
	c.ClientID = strings.TrimSpace(c.ClientID)
	c.ClientSecret = strings.TrimSpace(c.ClientSecret)
	c.AuthorizeURL = strings.TrimSpace(c.AuthorizeURL)
}
