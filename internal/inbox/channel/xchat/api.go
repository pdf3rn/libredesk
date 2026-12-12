package xchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxResponseBytes = 4 << 20
	defaultTimeout   = 30 * time.Second

	// Problem types of the X API that the channel acts on.
	ProblemConversationKeyOutOfDate = "https://api.x.com/2/problems/conversation-key-out-of-date"
	ProblemRecipientKeyChanged      = "https://api.x.com/2/problems/recipient-key-changed"
	ProblemEncryptionRequired       = "https://api.x.com/2/problems/encryption-required"
	ProblemRecipientNotMessageable  = "https://api.x.com/2/problems/recipient-not-messageable"
)

// APIError is an error answer of the X API.
type APIError struct {
	Status int
	Type   string
	Title  string
	Detail string
}

func (e *APIError) Error() string {
	msg := strings.TrimSpace(e.Title + ": " + e.Detail)
	msg = strings.Trim(msg, ": ")
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("x api: %d %s", e.Status, msg)
}

// IsProblem reports whether err is an X API error of the given problem type. The type is
// matched by its last path segment, so "conversation-key-out-of-date" works too.
func IsProblem(err error, problem string) bool {
	var ae *APIError
	if !errors.As(err, &ae) || ae.Type == "" {
		return false
	}
	return ae.Type == problem || strings.HasSuffix(ae.Type, "/"+lastSegment(problem))
}

// IsAuthError reports whether X refused the credentials.
func IsAuthError(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized)
}

func lastSegment(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// Client calls the X API. Every call takes the token it authenticates with: the account's
// user token for chat and subscription calls, the app's bearer token for webhook calls.
type Client struct {
	base string
	hc   *http.Client
}

// NewClient returns a client of the X API at base (DefaultAPIURL when empty).
func NewClient(base string) *Client {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = DefaultAPIURL
	}
	return &Client{base: base, hc: &http.Client{Timeout: defaultTimeout}}
}

// BaseURL is the API root the client calls.
func (c *Client) BaseURL() string { return c.base }

// Token is an OAuth 2.0 token answer.
type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

// ExpiresAt is when the token expires, counted from now.
func (t Token) ExpiresAt(now time.Time) time.Time {
	if t.ExpiresIn <= 0 {
		return now.Add(2 * time.Hour)
	}
	return now.Add(time.Duration(t.ExpiresIn) * time.Second)
}

// ExchangeCode trades an authorization code for the account's tokens.
func (c *Client) ExchangeCode(ctx context.Context, clientID, clientSecret, code, redirectURI, verifier string) (Token, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"client_id":     {clientID},
	}
	return c.token(ctx, clientID, clientSecret, form)
}

// RefreshToken trades a refresh token for new tokens. X rotates the refresh token.
func (c *Client) RefreshToken(ctx context.Context, clientID, clientSecret, refreshToken string) (Token, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	}
	return c.token(ctx, clientID, clientSecret, form)
}

func (c *Client) token(ctx context.Context, clientID, clientSecret string, form url.Values) (Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/2/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(clientID), url.QueryEscape(clientSecret))
	var tok Token
	if err := c.do(req, &tok); err != nil {
		return Token{}, err
	}
	if tok.AccessToken == "" {
		return Token{}, errors.New("x api: token answer has no access_token")
	}
	return tok, nil
}

// User is an X account.
type User struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Username         string `json:"username"`
	ProfileImageURL  string `json:"profile_image_url"`
	ReceivesYourChat string `json:"receives_your_chat"`
}

// Me returns the account the token belongs to.
func (c *Client) Me(ctx context.Context, token string) (User, error) {
	var out struct {
		Data User `json:"data"`
	}
	if err := c.get(ctx, token, "/2/users/me?user.fields=name,username,profile_image_url", &out); err != nil {
		return User{}, err
	}
	if out.Data.ID == "" {
		return User{}, errors.New("x api: users/me returned no id")
	}
	return out.Data, nil
}

// User returns an account, with whether it can receive encrypted chats from the token's account.
func (c *Client) User(ctx context.Context, token, id string) (User, error) {
	var out struct {
		Data User `json:"data"`
	}
	path := "/2/users/" + url.PathEscape(id) + "?user.fields=name,username,profile_image_url,receives_your_chat"
	if err := c.get(ctx, token, path, &out); err != nil {
		return User{}, err
	}
	return out.Data, nil
}

// PublicKeyRecord is one registered X Chat key of a user, as the API returns it. Raw is the
// record itself, for the Chat XDK.
type PublicKeyRecord struct {
	PublicKeyVersion string
	JuiceboxConfig   json.RawMessage
	Raw              json.RawMessage
}

// PublicKeys returns a user's registered X Chat keys. None means the user never set up X Chat.
func (c *Client) PublicKeys(ctx context.Context, token, userID string) ([]PublicKeyRecord, error) {
	var out struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := c.get(ctx, token, "/2/users/"+url.PathEscape(userID)+"/public_keys", &out); err != nil {
		return nil, err
	}
	recs := make([]PublicKeyRecord, 0, len(out.Data))
	for _, raw := range out.Data {
		var head struct {
			Version        json.RawMessage `json:"public_key_version"`
			JuiceboxConfig json.RawMessage `json:"juicebox_config"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			return nil, fmt.Errorf("decoding public key record: %w", err)
		}
		recs = append(recs, PublicKeyRecord{
			PublicKeyVersion: jsonScalar(head.Version),
			JuiceboxConfig:   head.JuiceboxConfig,
			Raw:              raw,
		})
	}
	return recs, nil
}

// ConversationKeys returns the key records of a conversation: the latest one, or the given
// versions. restID is the conversation id in URL form.
func (c *Client) ConversationKeys(ctx context.Context, token, restID string, versions []string) ([]json.RawMessage, error) {
	path := "/2/chat/conversations/" + url.PathEscape(restID) + "/keys"
	if len(versions) > 0 {
		path += "?key_versions=" + url.QueryEscape(strings.Join(versions, ","))
	}
	var out struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := c.get(ctx, token, path, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// AddConversationKeys posts a key change the Chat XDK prepared.
func (c *Client) AddConversationKeys(ctx context.Context, token, restID string, body []byte) error {
	return c.post(ctx, token, "/2/chat/conversations/"+url.PathEscape(restID)+"/keys", body, nil)
}

// SendResult is the answer to a sent chat message.
type SendResult struct {
	EncodedMessageEvent string `json:"encoded_message_event"`
	IsMessageRequest    bool   `json:"is_message_request"`
}

// SendChatMessage posts a message: an encrypted one the Chat XDK prepared, or a plain-text one.
func (c *Client) SendChatMessage(ctx context.Context, token, restID string, body []byte) (SendResult, error) {
	var out struct {
		Data SendResult `json:"data"`
	}
	err := c.post(ctx, token, "/2/chat/conversations/"+url.PathEscape(restID)+"/messages", body, &out)
	return out.Data, err
}

// PlainMessageBody is the body of a plain-text message, allowed only to recipients whose
// receives_your_chat is "unencrypted".
func PlainMessageBody(messageID, text string) []byte {
	body, _ := json.Marshal(map[string]any{
		"message_id": messageID,
		"content":    map[string]any{"message": map[string]any{"text": text}},
	})
	return body
}

// AcceptMessageRequest moves a pending message request from otherID into the inbox. A
// request that is not pending (already accepted, or never one) is not an error.
func (c *Client) AcceptMessageRequest(ctx context.Context, token, otherID string) error {
	err := c.post(ctx, token, "/2/chat/message_requests/"+url.PathEscape(otherID)+"/accept", []byte("{}"), nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// Webhook is a registered webhook of the app.
type Webhook struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Valid bool   `json:"valid"`
}

// ListWebhooks returns the app's webhooks.
func (c *Client) ListWebhooks(ctx context.Context, bearer string) ([]Webhook, error) {
	var out struct {
		Data []Webhook `json:"data"`
	}
	if err := c.get(ctx, bearer, "/2/webhooks", &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// CreateWebhook registers hookURL. X checks it at once with a CRC request.
func (c *Client) CreateWebhook(ctx context.Context, bearer, hookURL string) (Webhook, error) {
	body, _ := json.Marshal(map[string]string{"url": hookURL})
	var out struct {
		Data Webhook `json:"data"`
	}
	if err := c.post(ctx, bearer, "/2/webhooks", body, &out); err != nil {
		return Webhook{}, err
	}
	if out.Data.ID == "" {
		return Webhook{}, errors.New("x api: webhook answer has no id")
	}
	return out.Data, nil
}

// ValidateWebhook asks X to check the webhook again, re-enabling it when it passes.
func (c *Client) ValidateWebhook(ctx context.Context, bearer, id string) error {
	return c.send(ctx, http.MethodPut, bearer, "/2/webhooks/"+url.PathEscape(id), nil, nil)
}

// Subscription is an X Activity API subscription.
type Subscription struct {
	ID        string `json:"subscription_id"`
	EventType string `json:"event_type"`
	WebhookID string `json:"webhook_id"`
	Tag       string `json:"tag"`
	Filter    struct {
		UserID string `json:"user_id"`
	} `json:"filter"`
}

// CreateSubscription subscribes the webhook to an event of the token's account.
func (c *Client) CreateSubscription(ctx context.Context, token, eventType, userID, webhookID string) (Subscription, error) {
	body, _ := json.Marshal(map[string]any{
		"event_type": eventType,
		"filter":     map[string]string{"user_id": userID},
		"webhook_id": webhookID,
		"tag":        SubscriptionTag,
	})
	var out struct {
		Data Subscription `json:"data"`
	}
	if err := c.post(ctx, token, "/2/activity/subscriptions", body, &out); err != nil {
		return Subscription{}, err
	}
	return out.Data, nil
}

// ListSubscriptions returns the app's subscriptions.
func (c *Client) ListSubscriptions(ctx context.Context, token string) ([]Subscription, error) {
	var out struct {
		Data []Subscription `json:"data"`
	}
	if err := c.get(ctx, token, "/2/activity/subscriptions", &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// DeleteSubscription removes a subscription; one already gone is not an error.
func (c *Client) DeleteSubscription(ctx context.Context, token, id string) error {
	err := c.send(ctx, http.MethodDelete, token, "/2/activity/subscriptions/"+url.PathEscape(id), nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}

func (c *Client) get(ctx context.Context, token, path string, out any) error {
	return c.send(ctx, http.MethodGet, token, path, nil, out)
}

func (c *Client) post(ctx context.Context, token, path string, body []byte, out any) error {
	return c.send(ctx, http.MethodPost, token, path, body, out)
}

func (c *Client) send(ctx context.Context, method, token, path string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return parseAPIError(resp.StatusCode, data)
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("x api: decoding answer: %w", err)
	}
	return nil
}

// parseAPIError reads a problem document ({type,title,detail}), an errors list, or an OAuth
// error ({error,error_description}).
func parseAPIError(status int, data []byte) error {
	ae := &APIError{Status: status}
	var doc struct {
		Type             string `json:"type"`
		Title            string `json:"title"`
		Detail           string `json:"detail"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Errors           []struct {
			Type    string `json:"type"`
			Title   string `json:"title"`
			Detail  string `json:"detail"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(data, &doc) == nil {
		ae.Type, ae.Title, ae.Detail = doc.Type, doc.Title, doc.Detail
		if ae.Title == "" && doc.Error != "" {
			ae.Title, ae.Detail = doc.Error, doc.ErrorDescription
		}
		if ae.Type == "" && ae.Title == "" && len(doc.Errors) > 0 {
			e := doc.Errors[0]
			ae.Type, ae.Title, ae.Detail = e.Type, e.Title, e.Detail
			if ae.Detail == "" {
				ae.Detail = e.Message
			}
		}
	}
	if ae.Title == "" && ae.Detail == "" {
		ae.Detail = strings.TrimSpace(string(data))
		if len(ae.Detail) > 300 {
			ae.Detail = ae.Detail[:300]
		}
	}
	return ae
}

// jsonScalar returns a JSON string or number as text.
func jsonScalar(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}
