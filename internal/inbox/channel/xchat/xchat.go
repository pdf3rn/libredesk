package xchat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	"github.com/google/uuid"
	"github.com/zerodha/logf"
)

const sendTimeout = 2 * time.Minute

var (
	// ErrNotReady means the setup is unfinished: no connected account or no keys.
	ErrNotReady = errors.New("x inbox setup is not finished: connect the account and add its X Chat keys")
	// ErrAttachmentsUnsupported is returned for replies with files, which X Chat needs
	// encrypted uploads for.
	ErrAttachmentsUnsupported = errors.New("x inbox cannot send attachments yet")
	// ErrNotMessageable means X does not let the account message the recipient.
	ErrNotMessageable = errors.New("x does not allow messaging this user (closed inbox or blocked)")
)

// TokenSource returns a valid user access token for the account, refreshing it when needed.
type TokenSource func(ctx context.Context) (string, error)

// Opts configure an X inbox.
type Opts struct {
	ID      int
	Name    string
	Config  Config
	Lo      *logf.Logger
	Client  *Client
	Tokens  TokenSource
	Session Session
}

// X is an X inbox. Messages arrive by webhook and are decrypted with its session.
type X struct {
	id      int
	name    string
	cfg     Config
	lo      *logf.Logger
	client  *Client
	tokens  TokenSource
	session Session
}

// New returns an X inbox. Session may be nil while the setup is unfinished.
func New(opts Opts) (*X, error) {
	if opts.Client == nil {
		return nil, errors.New("x inbox needs an api client")
	}
	return &X{
		id:      opts.ID,
		name:    opts.Name,
		cfg:     opts.Config,
		lo:      opts.Lo,
		client:  opts.Client,
		tokens:  opts.Tokens,
		session: opts.Session,
	}, nil
}

func (x *X) Identifier() int          { return x.id }
func (x *X) Name() string             { return x.name }
func (x *X) FromAddress() string      { return x.fromAddress() }
func (x *X) FromNameTemplate() string { return "" }
func (x *X) ReplyToAddress() string   { return "" }
func (x *X) Channel() string          { return ChannelX }
func (x *X) Config() Config           { return x.cfg }

func (x *X) fromAddress() string {
	if x.cfg.Username == "" {
		return ""
	}
	return "@" + x.cfg.Username
}

// Close releases the session's keys.
func (x *X) Close() error {
	if x.session != nil {
		x.session.Close()
	}
	return nil
}

// Receive waits: X pushes messages to the webhook.
func (x *X) Receive(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Ready reports whether the inbox can decrypt and send.
func (x *X) Ready() bool { return x.session != nil && x.tokens != nil && x.cfg.UserID != "" }

// Decrypt decrypts a delivered chat payload.
func (x *X) Decrypt(p ChatPayload) (Message, error) {
	if x.session == nil {
		return Message{}, ErrNotReady
	}
	return x.session.Decrypt(p.ConversationKeyChangeEvent, p.EncodedEvent)
}

// Send delivers an agent reply to the X user whose id is in To[0].
func (x *X) Send(m models.OutboundMessage) error {
	if !x.Ready() {
		return ErrNotReady
	}
	if len(m.To) == 0 || m.To[0] == "" {
		return errors.New("x recipient id missing")
	}
	if len(m.Attachments) > 0 {
		return ErrAttachmentsUnsupported
	}
	text := strings.TrimSpace(outboundText(m))
	if text == "" {
		return errors.New("x message is empty")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	for _, chunk := range splitText(text, MaxTextLen) {
		if err := x.SendText(ctx, m.To[0], chunk); err != nil {
			return err
		}
	}
	return nil
}

// SendText sends one text message to recipient, starting the conversation's encryption when
// it has none yet.
func (x *X) SendText(ctx context.Context, recipient, text string) error {
	token, err := x.tokens(ctx)
	if err != nil {
		return fmt.Errorf("getting x access token: %w", err)
	}
	conv := CanonicalConversationID(x.cfg.UserID, recipient)

	out, err := x.session.Encrypt(conv, text)
	if errors.Is(err, ErrNoConversationKey) {
		out, err = x.startConversation(ctx, token, recipient, conv, text)
	}
	if err != nil {
		return err
	}
	_, err = x.client.SendChatMessage(ctx, token, out.RestConversationID, out.Body)
	if err == nil {
		return nil
	}

	// A rotated conversation key or a participant's new public key: recover once and retry.
	problem := ""
	switch {
	case IsProblem(err, ProblemConversationKeyOutOfDate):
		problem = ProblemConversationKeyOutOfDate
	case IsProblem(err, ProblemRecipientKeyChanged):
		problem = ProblemRecipientKeyChanged
	case IsProblem(err, ProblemRecipientNotMessageable):
		return ErrNotMessageable
	default:
		return fmt.Errorf("sending x chat message: %w", err)
	}
	x.lo.Warn("x chat refused the message, recovering", "inbox_id", x.id, "problem", problem)
	change, rerr := x.session.Recover(conv, problem)
	if rerr != nil {
		return fmt.Errorf("sending x chat message: %w (recovery: %v)", err, rerr)
	}
	if change != nil {
		if err := x.client.AddConversationKeys(ctx, token, change.RestConversationID, change.Body); err != nil {
			return fmt.Errorf("posting rotated x chat conversation key: %w", err)
		}
	}
	out, err = x.session.Encrypt(conv, text)
	if err != nil {
		return err
	}
	if _, err := x.client.SendChatMessage(ctx, token, out.RestConversationID, out.Body); err != nil {
		return fmt.Errorf("sending x chat message after recovery: %w", err)
	}
	return nil
}

// startConversation readies a conversation with no key: it accepts a pending message request
// from the recipient, then creates the conversation key, or prepares a plain-text message
// when X says the recipient cannot receive encrypted chats from the account.
func (x *X) startConversation(ctx context.Context, token, recipient, conv, text string) (Outgoing, error) {
	if err := x.client.AcceptMessageRequest(ctx, token, recipient); err != nil {
		x.lo.Warn("could not accept x message request", "inbox_id", x.id, "error", err)
	}
	user, err := x.client.User(ctx, token, recipient)
	if err != nil {
		return Outgoing{}, fmt.Errorf("looking up x recipient: %w", err)
	}
	switch user.ReceivesYourChat {
	case "none":
		return Outgoing{}, ErrNotMessageable
	case "unencrypted":
		return Outgoing{
			RestConversationID: RestConversationID(conv),
			Body:               PlainMessageBody(uuid.NewString(), text),
		}, nil
	}
	change, err := x.session.PrepareKeyChange(conv)
	if err != nil {
		return Outgoing{}, err
	}
	if err := x.client.AddConversationKeys(ctx, token, change.RestConversationID, change.Body); err != nil {
		return Outgoing{}, fmt.Errorf("posting x chat conversation key: %w", err)
	}
	return x.session.Encrypt(conv, text)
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

// splitText cuts text into pieces of at most n runes, preferring line breaks.
func splitText(s string, n int) []string {
	var out []string
	for utf8.RuneCountInString(s) > n {
		r := []rune(s)
		head := string(r[:n])
		cut := n
		if i := strings.LastIndex(head, "\n"); i > 0 {
			cut = utf8.RuneCountInString(head[:i])
		}
		out = append(out, strings.TrimSpace(string(r[:cut])))
		s = strings.TrimSpace(string(r[cut:]))
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}
