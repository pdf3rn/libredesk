package tiktok

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	"github.com/zerodha/logf"
)

const sendTimeout = 2 * time.Minute

var (
	// ErrNotConnected is returned while no account is connected.
	ErrNotConnected = errors.New("tiktok account not connected")
	// ErrAttachmentUnsupported is returned for files TikTok cannot take in a message.
	ErrAttachmentUnsupported = errors.New("tiktok messages take JPEG or PNG images of up to 3 MB only")
)

// TokenSource returns a valid access token, refreshing it when needed.
type TokenSource func(ctx context.Context) (string, error)

type Opts struct {
	ID     int
	Name   string
	Config Config
	Lo     *logf.Logger
	Client *Client
	Tokens TokenSource
	// AuthStatus is told whether TikTok accepted the account's token.
	AuthStatus func(inboxID int, ok bool)
}

// Inbox is a TikTok inbox.
type Inbox struct {
	id         int
	name       string
	cfg        Config
	lo         *logf.Logger
	client     *Client
	tokens     TokenSource
	authStatus func(int, bool)
}

func New(opts Opts) (*Inbox, error) {
	if opts.Client == nil {
		opts.Client = NewClient("")
	}
	return &Inbox{
		id: opts.ID, name: opts.Name, cfg: opts.Config, lo: opts.Lo,
		client: opts.Client, tokens: opts.Tokens, authStatus: opts.AuthStatus,
	}, nil
}

func (i *Inbox) Identifier() int          { return i.id }
func (i *Inbox) Name() string             { return i.name }
func (i *Inbox) FromNameTemplate() string { return "" }
func (i *Inbox) ReplyToAddress() string   { return "" }
func (i *Inbox) Channel() string          { return ChannelTikTok }
func (i *Inbox) Close() error             { return nil }
func (i *Inbox) Config() Config           { return i.cfg }

func (i *Inbox) FromAddress() string {
	if i.cfg.Username != "" {
		return "@" + i.cfg.Username
	}
	return ""
}

// Receive has nothing to poll: messages arrive on the webhook.
func (i *Inbox) Receive(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Send delivers an agent reply in the TikTok conversation whose id is in To[0].
func (i *Inbox) Send(m models.OutboundMessage) error {
	if !i.cfg.Connected() || i.tokens == nil {
		return fmt.Errorf("tiktok inbox %d: %w", i.id, ErrNotConnected)
	}
	if len(m.To) == 0 || m.To[0] == "" {
		return fmt.Errorf("tiktok inbox %d: conversation id missing", i.id)
	}
	for _, att := range m.Attachments {
		if !SendableImage(att.ContentType, len(att.Content)) {
			return fmt.Errorf("tiktok inbox %d: %q: %w", i.id, att.Name, ErrAttachmentUnsupported)
		}
	}
	conv := m.To[0]
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	token, err := i.tokens(ctx)
	if err != nil {
		return fmt.Errorf("tiktok inbox %d: getting access token: %w", i.id, err)
	}
	for _, chunk := range splitText(strings.TrimSpace(outboundText(m)), MaxTextLen) {
		if _, err := i.client.SendText(ctx, token, i.cfg.BusinessID, conv, chunk); err != nil {
			return i.sendError("message", err)
		}
	}
	for _, att := range m.Attachments {
		mediaID, err := i.client.UploadImage(ctx, token, i.cfg.BusinessID, att.Name, att.ContentType, att.Content)
		if err != nil {
			return i.sendError(fmt.Sprintf("image %q", att.Name), err)
		}
		if _, err := i.client.SendImage(ctx, token, i.cfg.BusinessID, conv, mediaID); err != nil {
			return i.sendError(fmt.Sprintf("image %q", att.Name), err)
		}
	}
	if i.authStatus != nil {
		i.authStatus(i.id, true)
	}
	return nil
}

func (i *Inbox) sendError(what string, err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.IsAuthError() && i.authStatus != nil {
		i.authStatus(i.id, false)
	}
	return fmt.Errorf("tiktok inbox %d: sending %s: %w", i.id, what, err)
}

// SendableImage reports whether a file can go in a TikTok message.
func SendableImage(contentType string, size int) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return (ct == "image/jpeg" || ct == "image/jpg" || ct == "image/png") && size > 0 && size <= MaxImageBytes
}

func outboundText(m models.OutboundMessage) string {
	if m.ContentType == models.ContentTypeHTML && m.Content != "" {
		return stringutil.HTML2TextMarkdownLinks(m.Content)
	}
	if m.TextContent != "" {
		return m.TextContent
	}
	return m.Content
}

// splitText cuts text into pieces of at most n characters, preferring line breaks and spaces.
func splitText(s string, n int) []string {
	var out []string
	for utf8.RuneCountInString(s) > n {
		r := []rune(s)
		cut := n
		head := string(r[:n])
		if i := strings.LastIndex(head, "\n"); i > len(head)/2 {
			cut = utf8.RuneCountInString(head[:i])
		} else if i := strings.LastIndex(head, " "); i > len(head)/2 {
			cut = utf8.RuneCountInString(head[:i])
		}
		if piece := strings.TrimSpace(string(r[:cut])); piece != "" {
			out = append(out, piece)
		}
		s = strings.TrimSpace(string(r[cut:]))
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}
