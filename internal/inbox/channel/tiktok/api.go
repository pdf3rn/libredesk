package tiktok

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/ssrf"
)

// MaxDownloadBytes caps a customer's attachment download.
const MaxDownloadBytes = 50 * 1024 * 1024

// rateLimitWait is TikTok's cooldown after a rate limit.
const rateLimitWait = 5 * time.Minute

// ErrTooLarge is returned when an attachment exceeds the download cap.
var ErrTooLarge = errors.New("tiktok attachment too large")

// APIError is an error reply from the API: a non-zero code in the envelope, or an HTTP error.
type APIError struct {
	StatusCode int
	Code       int
	Message    string
}

func (e *APIError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("tiktok api error %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("tiktok api error: HTTP %d: %s", e.StatusCode, e.Message)
}

// IsRateLimit reports whether TikTok asked to slow down.
func (e *APIError) IsRateLimit() bool {
	switch e.Code {
	case 40100, 40064, 51065:
		return true
	}
	return e.StatusCode == http.StatusTooManyRequests
}

// Transient reports whether the same call may succeed later.
func (e *APIError) Transient() bool {
	return e.IsRateLimit() || e.StatusCode >= http.StatusInternalServerError || e.Code == 50000 || e.Code == 50002
}

// RetryAfterDuration is the wait before trying again after a rate limit.
func (e *APIError) RetryAfterDuration() time.Duration {
	if e.IsRateLimit() {
		return rateLimitWait
	}
	return 0
}

// IsAuthError reports whether the access token was refused (expired, revoked or wrong).
func (e *APIError) IsAuthError() bool {
	switch e.Code {
	case 40102, 40104, 40105:
		return true
	}
	return e.StatusCode == http.StatusUnauthorized
}

// cdnSuffixes are the hosts TikTok serves message media from. Webhooks are signed, but a leaked
// app secret must not let anyone make Libredesk fetch arbitrary URLs.
var cdnSuffixes = []string{"tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com", "byteoversea.com", "ibytedtos.com", "byteimg.com", "ibyteimg.com"}

// Client calls the TikTok API for Business.
type Client struct {
	base     string
	http     *http.Client
	download *http.Client
	// testHost is the host of an overridden API URL, whose media is also accepted.
	testHost string
}

// NewClient returns a client of the API at apiURL, or of TikTok's when empty.
func NewClient(apiURL string) *Client {
	apiURL = strings.TrimRight(strings.TrimSpace(apiURL), "/")
	c := &Client{http: &http.Client{Timeout: 2 * time.Minute}}
	if apiURL == "" || apiURL == DefaultAPIURL {
		c.base = DefaultAPIURL
		c.download = &http.Client{
			Timeout:   2 * time.Minute,
			Transport: ssrf.NewTransport(ssrf.NewControl(true, nil, nil), 10*time.Second),
			// Media links are fetched as given; a redirect could lead anywhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		return c
	}
	c.base = apiURL
	if u, err := url.Parse(apiURL); err == nil {
		c.testHost = strings.ToLower(u.Hostname())
	}
	c.download = &http.Client{Timeout: 2 * time.Minute}
	return c
}

// BaseURL is the API root the client calls.
func (c *Client) BaseURL() string { return c.base }

// call sends a request and decodes the envelope's data into out.
func (c *Client) call(ctx context.Context, method, path, token string, query url.Values, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Access-Token", token)
	}
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if jerr := json.Unmarshal(raw, &env); jerr != nil || resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(raw))
		if env.Message != "" {
			msg = env.Message
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if resp.StatusCode < 400 {
			return &APIError{StatusCode: resp.StatusCode, Message: "unreadable response: " + msg}
		}
		return &APIError{StatusCode: resp.StatusCode, Code: env.Code, Message: msg}
	}
	if env.Code != 0 {
		return &APIError{StatusCode: resp.StatusCode, Code: env.Code, Message: env.Message}
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("decoding tiktok response: %w", err)
		}
	}
	return nil
}

// Token is an access token of a business account.
type Token struct {
	AccessToken           string `json:"access_token"`
	RefreshToken          string `json:"refresh_token"`
	ExpiresIn             int64  `json:"expires_in"`
	RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	OpenID                string `json:"open_id"`
	Scope                 string `json:"scope"`
}

// ExpiresAt is when the access token expires, counted from now.
func (t Token) ExpiresAt(now time.Time) time.Time {
	if t.ExpiresIn <= 0 {
		return now.Add(24 * time.Hour)
	}
	return now.Add(time.Duration(t.ExpiresIn) * time.Second)
}

// RefreshExpiresAt is when the refresh token expires, or zero when unknown.
func (t Token) RefreshExpiresAt(now time.Time) time.Time {
	if t.RefreshTokenExpiresIn <= 0 {
		return time.Time{}
	}
	return now.Add(time.Duration(t.RefreshTokenExpiresIn) * time.Second)
}

// ExchangeCode trades the authorization code of a business account for its tokens.
func (c *Client) ExchangeCode(ctx context.Context, clientID, clientSecret, code, redirectURI string) (Token, error) {
	var tok Token
	err := c.call(ctx, http.MethodPost, "/tt_user/oauth2/token/", "", nil, map[string]string{
		"client_id":     clientID,
		"client_secret": clientSecret,
		"grant_type":    "authorization_code",
		"auth_code":     code,
		"redirect_uri":  redirectURI,
	}, &tok)
	if err == nil && tok.AccessToken == "" {
		err = &APIError{Message: "no access token in the response"}
	}
	return tok, err
}

// RefreshToken gets a new access token. TikTok rotates the refresh token.
func (c *Client) RefreshToken(ctx context.Context, clientID, clientSecret, refreshToken string) (Token, error) {
	var tok Token
	err := c.call(ctx, http.MethodPost, "/tt_user/oauth2/refresh_token/", "", nil, map[string]string{
		"client_id":     clientID,
		"client_secret": clientSecret,
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
	}, &tok)
	if err == nil && tok.AccessToken == "" {
		err = &APIError{Message: "no access token in the response"}
	}
	return tok, err
}

// Business is the profile of a business account.
type Business struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// GetBusiness returns the account's profile. It also proves the token works.
func (c *Client) GetBusiness(ctx context.Context, token, businessID string) (Business, error) {
	var b Business
	q := url.Values{"business_id": {businessID}, "fields": {`["username","display_name"]`}}
	err := c.call(ctx, http.MethodGet, "/business/get/", token, q, nil, &b)
	return b, err
}

type sendResponse struct {
	Message struct {
		MessageID string `json:"message_id"`
	} `json:"message"`
	MessageID string `json:"message_id"`
}

func (r sendResponse) id() string {
	if r.Message.MessageID != "" {
		return r.Message.MessageID
	}
	return r.MessageID
}

// SendText sends a text message in a conversation.
func (c *Client) SendText(ctx context.Context, token, businessID, conversationID, text string) (string, error) {
	var out sendResponse
	err := c.call(ctx, http.MethodPost, "/business/message/send/", token, nil, map[string]any{
		"business_id":    businessID,
		"recipient_type": "CONVERSATION",
		"recipient":      conversationID,
		"message_type":   "TEXT",
		"text":           map[string]string{"body": text},
	}, &out)
	return out.id(), err
}

// SendImage sends an uploaded image in a conversation.
func (c *Client) SendImage(ctx context.Context, token, businessID, conversationID, mediaID string) (string, error) {
	var out sendResponse
	err := c.call(ctx, http.MethodPost, "/business/message/send/", token, nil, map[string]any{
		"business_id":    businessID,
		"recipient_type": "CONVERSATION",
		"recipient":      conversationID,
		"message_type":   "IMAGE",
		"image":          map[string]string{"media_id": mediaID},
	}, &out)
	return out.id(), err
}

// UploadImage uploads an image to send in a message and returns its media id.
func (c *Client) UploadImage(ctx context.Context, token, businessID, name, contentType string, data []byte) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("business_id", businessID)
	_ = w.WriteField("media_type", "IMAGE")
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, name))
	h.Set("Content-Type", contentType)
	part, err := w.CreatePart(h)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/business/message/media/upload/", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Access-Token", token)
	var out struct {
		MediaID string `json:"media_id"`
	}
	if err := c.do(req, &out); err != nil {
		return "", err
	}
	if out.MediaID == "" {
		return "", &APIError{Message: "no media id in the upload response"}
	}
	return out.MediaID, nil
}

// MediaURL returns a short-lived link to the image or video of a received message.
func (c *Client) MediaURL(ctx context.Context, token, businessID, conversationID, messageID, mediaID, mediaType string) (string, error) {
	var out struct {
		DownloadURL string `json:"download_url"`
	}
	err := c.call(ctx, http.MethodPost, "/business/message/media/download/", token, nil, map[string]string{
		"business_id":     businessID,
		"conversation_id": conversationID,
		"message_id":      messageID,
		"media_id":        mediaID,
		"media_type":      strings.ToUpper(mediaType),
	}, &out)
	if err == nil && out.DownloadURL == "" {
		err = &APIError{Message: "no download url in the response"}
	}
	return out.DownloadURL, err
}

// Download fetches media from TikTok's CDN, at most limit bytes.
func (c *Client) Download(ctx context.Context, fileURL, token string, limit int64) ([]byte, string, error) {
	u, err := url.Parse(fileURL)
	if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && c.testHost != "")) {
		return nil, "", fmt.Errorf("invalid media url")
	}
	if !c.isMediaHost(u.Hostname()) {
		return nil, "", fmt.Errorf("media host %q is not a TikTok CDN", u.Hostname())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("X-User", token)
	resp, err := c.download.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("downloading media: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > limit {
		return nil, "", ErrTooLarge
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func (c *Client) isMediaHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	if c.testHost != "" && host == c.testHost {
		return true
	}
	for _, s := range cdnSuffixes {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	return false
}
