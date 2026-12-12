package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/inbox"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/valyala/fasthttp"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/fastglue"
)

const (
	xEventTimeout       = 2 * time.Minute
	xCallTimeout        = 30 * time.Second
	xTokenMargin        = 5 * time.Minute
	xDefaultContactName = "Contact"
	xOAuthStatePrefix   = "inbox_x_oauth:"
	xOAuthStateTTL      = 15 * time.Minute
)

var xLocks = &keyedLock{entries: make(map[string]*keyedLockEntry)}

// newXClient returns an X API client. x.api_url, for tests, points it elsewhere.
func newXClient() *xchat.Client {
	return xchat.NewClient(ko.String("x.api_url"))
}

// xTestAPI reports whether x.api_url points at something other than the X API (a test
// server). Then the webhook URL need not be public HTTPS.
func xTestAPI() bool {
	u := strings.TrimRight(strings.TrimSpace(ko.String("x.api_url")), "/")
	return u != "" && u != xchat.DefaultAPIURL
}

// configureXSDK points the Chat XDK's own reads (its feature switches) at x.api_url when that
// replaces the X API, so a test setup makes no calls to X.
func configureXSDK() {
	if xTestAPI() && os.Getenv("CHAT_XDK_API_BASE_URL") == "" {
		_ = os.Setenv("CHAT_XDK_API_BASE_URL", strings.TrimRight(strings.TrimSpace(ko.String("x.api_url")), "/")+"/")
	}
}

func xAuthorizeEndpoint() string {
	if u := strings.TrimSpace(ko.String("x.authorize_url")); u != "" {
		return u
	}
	return xchat.DefaultAuthorizeURL
}

func xWebhookURLFromRoot(root string, inboxID int) string {
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "/") + "/webhooks/x/" + strconv.Itoa(inboxID)
}

func xCallbackURL(app *App) string {
	root, _ := app.setting.GetAppRootURL()
	if root == "" {
		root = app.consts.Load().(*constants).AppBaseURL
	}
	return strings.TrimRight(root, "/") + "/api/v1/inboxes/x/callback"
}

func decodeXConfig(raw json.RawMessage) (xchat.Config, error) {
	var cfg xchat.Config
	if len(raw) == 0 {
		return cfg, nil
	}
	err := json.Unmarshal(raw, &cfg)
	return cfg, err
}

// initXInbox builds an X inbox. With the account connected and its keys stored, the inbox
// holds a Chat XDK session that decrypts deliveries and encrypts replies.
func initXInbox(app *App, rec imodels.Inbox) (inbox.Inbox, error) {
	lo := initLogger("x_inbox")
	cfg, err := decodeXConfig(rec.Config)
	if err != nil {
		return nil, fmt.Errorf("unmarshalling x config for inbox %q: %w", rec.Name, err)
	}
	client := newXClient()
	inboxID := rec.ID
	var tokens xchat.TokenSource
	if app != nil {
		tokens = func(ctx context.Context) (string, error) { return xAccessToken(ctx, app, inboxID) }
	}

	var sess xchat.Session
	switch {
	case !cfg.Connected() || !cfg.HasKeys() || tokens == nil:
	case !xchat.Available():
		lo.Error("x inbox cannot run: this build has no X Chat support, use the Docker image or build with `make build-xchat`", "inbox_id", inboxID)
	default:
		blob, err := base64.StdEncoding.DecodeString(cfg.KeyBlob)
		if err != nil {
			lo.Error("x inbox keys are unreadable, add them again", "inbox_id", inboxID, "error", err)
			break
		}
		sess, err = xchat.NewSession(xchat.SessionOpts{
			UserID:                  cfg.UserID,
			KeyVersion:              cfg.KeyVersion,
			KeyBlob:                 blob,
			ResolvePublicKeys:       xPublicKeysHook(client, tokens),
			ResolveConversationKeys: xConversationKeysHook(client, tokens),
		})
		if err != nil {
			lo.Error("error loading x chat keys, add them again", "inbox_id", inboxID, "error", err)
			sess = nil
		}
	}

	inb, err := xchat.New(xchat.Opts{
		ID:      inboxID,
		Name:    rec.Name,
		Config:  cfg,
		Lo:      lo,
		Client:  client,
		Tokens:  tokens,
		Session: sess,
	})
	if err != nil {
		if sess != nil {
			sess.Close()
		}
		return nil, fmt.Errorf("initializing `%s` inbox: `%s` error: %w", rec.Channel, rec.Name, err)
	}
	lo.Info("inbox initialized", "inbox_id", inboxID, "channel", rec.Channel, "ready", inb.Ready())
	return inb, nil
}

func xPublicKeysHook(client *xchat.Client, tokens xchat.TokenSource) func([]string) (map[string][]json.RawMessage, error) {
	return func(ids []string) (map[string][]json.RawMessage, error) {
		ctx, cancel := context.WithTimeout(context.Background(), xCallTimeout)
		defer cancel()
		token, err := tokens(ctx)
		if err != nil {
			return nil, err
		}
		out := make(map[string][]json.RawMessage, len(ids))
		for _, id := range ids {
			recs, err := client.PublicKeys(ctx, token, id)
			if err != nil {
				// A user left out is reported as still missing.
				continue
			}
			for _, r := range recs {
				out[id] = append(out[id], r.Raw)
			}
		}
		return out, nil
	}
}

func xConversationKeysHook(client *xchat.Client, tokens xchat.TokenSource) func(string, []string) ([]json.RawMessage, error) {
	return func(restID string, versions []string) ([]json.RawMessage, error) {
		ctx, cancel := context.WithTimeout(context.Background(), xCallTimeout)
		defer cancel()
		token, err := tokens(ctx)
		if err != nil {
			return nil, err
		}
		return client.ConversationKeys(ctx, token, restID, versions)
	}
}

// xAccessToken returns the account's access token, refreshing it first when it is about to
// expire. The refresh runs under the inbox row lock: X rotates the refresh token, so two
// nodes refreshing at once would leave one holding a dead token.
func xAccessToken(ctx context.Context, app *App, inboxID int) (string, error) {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return "", err
	}
	cfg, err := decodeXConfig(rec.Config)
	if err != nil {
		return "", err
	}
	if cfg.AccessToken == "" {
		return "", xchat.ErrNotReady
	}
	if !cfg.NeedsRefresh(time.Now(), xTokenMargin) {
		return cfg.AccessToken, nil
	}
	out, err := app.inbox.UpdateConfigLocked(inboxID, func(current json.RawMessage) (json.RawMessage, error) {
		c, err := decodeXConfig(current)
		if err != nil {
			return nil, err
		}
		if !c.NeedsRefresh(time.Now(), xTokenMargin) {
			return nil, nil
		}
		tok, err := newXClient().RefreshToken(ctx, c.ClientID, c.ClientSecret, c.RefreshToken)
		if err != nil {
			return nil, err
		}
		c.AccessToken = tok.AccessToken
		if tok.RefreshToken != "" {
			c.RefreshToken = tok.RefreshToken
		}
		c.TokenExpiresAt = tok.ExpiresAt(time.Now()).UTC().Format(time.RFC3339)
		return json.Marshal(c)
	})
	if err != nil {
		if xchat.IsAuthError(err) || strings.Contains(err.Error(), "invalid_request") {
			if _, flagged := app.inboxAuthErrors.LoadOrStore(inboxID, time.Now()); !flagged {
				app.lo.Error("x refused to refresh the account token, connect the account again", "inbox_id", inboxID, "error", err)
			}
		}
		return "", fmt.Errorf("refreshing x access token: %w", err)
	}
	app.inboxAuthErrors.Delete(inboxID)
	c, err := decodeXConfig(out)
	if err != nil {
		return "", err
	}
	return c.AccessToken, nil
}

// handleXWebhookCRC answers X's challenge-response check with the client secret.
func handleXWebhookCRC(r *fastglue.Request) error {
	app := r.Context.(*App)
	cfg, rec, ok, err := xWebhookInbox(app, r)
	if !ok {
		return err
	}
	args := r.RequestCtx.QueryArgs()
	sig := string(r.RequestCtx.Request.Header.Peek(xchat.SignatureHeader))
	token, err := xchat.CRCResponse(cfg.ClientSecret, string(args.Peek("crc_token")), string(args.Peek("nonce")), sig)
	if err != nil {
		app.lo.Warn("x webhook crc rejected", "inbox_id", rec.ID)
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid crc request", nil, envelope.InputError)
	}
	body, _ := json.Marshal(map[string]string{"response_token": token})
	r.RequestCtx.SetStatusCode(fasthttp.StatusOK)
	r.RequestCtx.SetContentType("application/json")
	r.RequestCtx.SetBody(body)
	return nil
}

// handleXWebhookEvent receives X Activity API deliveries, checks their signature and queues them.
func handleXWebhookEvent(r *fastglue.Request) error {
	app := r.Context.(*App)
	cfg, rec, ok, err := xWebhookInbox(app, r)
	if !ok {
		return err
	}
	body := r.RequestCtx.PostBody()
	sig := string(r.RequestCtx.Request.Header.Peek(xchat.SignatureHeader))
	if !xchat.ValidSignature(cfg.ClientSecret, body, sig) {
		app.lo.Warn("x webhook rejected: signature mismatch", "inbox_id", rec.ID)
		return r.SendErrorEnvelope(fasthttp.StatusUnauthorized, "invalid signature", nil, envelope.PermissionError)
	}
	if !rec.Enabled {
		return r.SendEnvelope(map[string]string{"status": "ignored"})
	}
	if _, err := xchat.ParseDelivery(body); err != nil {
		app.lo.Warn("dropping unparseable x delivery", "inbox_id", rec.ID, "error", err)
		return r.SendEnvelope(map[string]string{"status": "ignored"})
	}
	job := inboundJob{Kind: inboundKindX, InboxID: rec.ID, Body: append([]byte(nil), body...)}
	if err := enqueueOrProcess(app, job); err != nil {
		app.lo.Error("error processing x delivery, asking x to retry", "inbox_id", rec.ID, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "retry later", nil, envelope.GeneralError)
	}
	return r.SendEnvelope(map[string]string{"status": "ok"})
}

// xWebhookInbox loads the inbox of a webhook request. When ok is false the error response
// has been sent and the handler returns err.
func xWebhookInbox(app *App, r *fastglue.Request) (cfg xchat.Config, rec imodels.Inbox, ok bool, err error) {
	inboxID, perr := inboxIDFromPath(r)
	if perr != nil {
		return cfg, rec, false, r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid inbox id", nil, envelope.InputError)
	}
	rec, gerr := app.inbox.GetDBRecord(inboxID)
	if gerr != nil || rec.Channel != xchat.ChannelX {
		return cfg, rec, false, r.SendErrorEnvelope(fasthttp.StatusNotFound, "inbox not found", nil, envelope.NotFoundError)
	}
	cfg, derr := decodeXConfig(rec.Config)
	if derr != nil || cfg.ClientSecret == "" {
		return cfg, rec, false, r.SendErrorEnvelope(fasthttp.StatusNotFound, "inbox not configured", nil, envelope.NotFoundError)
	}
	return cfg, rec, true, nil
}

// processXDelivery processes a queued delivery. The inbox is loaded again because it may have
// changed since the delivery was queued.
func processXDelivery(ctx context.Context, app *App, inboxID int, body []byte) error {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != xchat.ChannelX {
		app.lo.Warn("dropping x delivery for a missing inbox", "inbox_id", inboxID, "error", err)
		return nil
	}
	if !rec.Enabled {
		return nil
	}
	events, err := xchat.ParseDelivery(body)
	if err != nil {
		app.lo.Warn("dropping unparseable x delivery", "inbox_id", inboxID, "error", err)
		return nil
	}
	for _, ev := range events {
		if err := processXEvent(ctx, app, rec, ev); err != nil {
			return err
		}
	}
	return nil
}

// processXEvent turns an incoming X Chat message into a contact, conversation and message.
func processXEvent(ctx context.Context, app *App, rec imodels.Inbox, ev xchat.Event) error {
	if ev.EventType != xchat.EventChatReceived {
		return nil
	}
	cfg, err := decodeXConfig(rec.Config)
	if err != nil {
		return fmt.Errorf("decoding x config: %w", err)
	}
	p := ev.Payload
	self := cfg.UserID
	// Another account subscribed through the same app, or the account's own message.
	if self == "" || (ev.Filter.UserID != "" && ev.Filter.UserID != self) || p.SenderID == "" || p.SenderID == self {
		return nil
	}
	if strings.HasPrefix(p.ConversationID, "g") {
		app.lo.Debug("ignoring x group conversation", "inbox_id", rec.ID)
		return nil
	}
	if p.EncodedEvent == "" {
		return nil
	}
	ref := p.ID
	if ref == "" {
		ref = ev.EventUUID
	}
	sourceID := "x:" + ref

	defer xLocks.lock(p.SenderID + ":" + strconv.Itoa(rec.ID))()
	if exists, err := app.conversation.MessageExists(sourceID); err != nil {
		return fmt.Errorf("checking duplicate: %w", err)
	} else if exists {
		return nil
	}

	inb, err := app.inbox.Get(rec.ID)
	if err != nil {
		return fmt.Errorf("x inbox %d not running: %w", rec.ID, err)
	}
	xi, ok := inb.(*xchat.X)
	if !ok || !xi.Ready() {
		app.lo.Error("dropping x message: the inbox setup is not finished (account and X Chat keys)", "inbox_id", rec.ID)
		return nil
	}
	msg, err := xi.Decrypt(p)
	if err != nil {
		return fmt.Errorf("decrypting x message: %w", err)
	}
	if !msg.IsMessage {
		return nil
	}

	contactID, err := upsertXContact(ctx, app, rec.ID, p.SenderID)
	if err != nil {
		return fmt.Errorf("resolving contact: %w", err)
	}
	contact, err := app.user.GetContactOrVisitor(contactID, "")
	if err != nil {
		return fmt.Errorf("checking contact: %w", err)
	}
	if !contact.Enabled {
		return nil
	}

	content := strings.TrimSpace(msg.Text)
	if msg.Attachments > 0 {
		note := "[attachment]"
		if msg.Attachments > 1 {
			note = fmt.Sprintf("[%d attachments]", msg.Attachments)
		}
		content = strings.TrimSpace(content + "\n" + note)
	}
	if content == "" {
		content = "[x message]"
	}

	isNew := false
	conversationID, conversationUUID, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) && rec.ReopenWindowHours > 0 {
		conversationID, conversationUUID, err = app.conversation.GetReopenableConversationForContact(contactID, rec.ID, rec.ReopenWindowHours)
	}
	if errors.Is(err, sql.ErrNoRows) {
		conversationID, conversationUUID, err = app.conversation.CreateConversation(
			contactID, rec.ID, content, p.CreatedAt(time.Now()), "", false, nil, nil, 0, 0,
		)
		if err != nil {
			return fmt.Errorf("creating conversation: %w", err)
		}
		isNew = true
	} else if err != nil {
		return fmt.Errorf("looking up conversation: %w", err)
	}

	in := cmodels.Message{
		Channel:          xchat.ChannelX,
		ConversationID:   conversationID,
		ConversationUUID: conversationUUID,
		SenderID:         contactID,
		SenderType:       cmodels.SenderTypeContact,
		Type:             cmodels.MessageIncoming,
		Status:           cmodels.MessageStatusReceived,
		InboxID:          rec.ID,
		Content:          content,
		ContentType:      cmodels.ContentTypeText,
		SourceID:         null.StringFrom(sourceID),
	}
	if err := storeXMessage(app, in, isNew); err != nil {
		return fmt.Errorf("processing x message: %w", err)
	}
	return nil
}

// storeXMessage stores a message and runs the incoming message hooks.
var storeXMessage = func(app *App, msg cmodels.Message, isNew bool) error {
	_, err := app.conversation.ProcessIncomingChannelMessage(msg, isNew)
	return err
}

// upsertXContact finds the contact of an X user, creating it with the user's name from X.
func upsertXContact(ctx context.Context, app *App, inboxID int, userID string) (int, error) {
	if id, err := app.user.GetContactIDByChannelIdentity(xchat.ChannelX, userID); err == nil {
		return id, nil
	}
	first, last := xDefaultContactName, ""
	if token, err := xAccessToken(ctx, app, inboxID); err == nil {
		cctx, cancel := context.WithTimeout(ctx, xCallTimeout)
		u, err := newXClient().User(cctx, token, userID)
		cancel()
		switch {
		case err != nil:
			app.lo.Warn("could not look up x user, using a default name", "user_id", userID, "error", err)
		case strings.TrimSpace(u.Name) != "":
			first = strings.TrimSpace(u.Name)
			if u.Username != "" {
				last = "(@" + u.Username + ")"
			}
		case u.Username != "":
			first = "@" + u.Username
		}
	}
	contact := umodels.User{Type: umodels.UserTypeContact, FirstName: first, LastName: last}
	return app.user.UpsertContactByChannelIdentity(xchat.ChannelX, userID, &contact)
}

// prepareXInbox checks the app credentials of a new or edited X inbox.
func prepareXInbox(app *App, inb *imodels.Inbox, isUpdate bool) error {
	if !xchat.Available() {
		return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.unavailable"), nil)
	}
	cfg, err := decodeXConfig(inb.Config)
	if err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.T("validation.invalidValue"), nil)
	}
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.BearerToken = strings.TrimSpace(cfg.BearerToken)
	missing := func(v string) bool { return v == "" || strings.Contains(v, stringutil.PasswordDummy) }
	if cfg.ClientID == "" {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`client_id`"), nil)
	}
	if !isUpdate && missing(cfg.ClientSecret) {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`client_secret`"), nil)
	}
	if !isUpdate && missing(cfg.BearerToken) {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`bearer_token`"), nil)
	}
	// The connection steps fill in the rest; on update the stored values are kept.
	raw, err := json.Marshal(map[string]string{
		"client_id":     cfg.ClientID,
		"client_secret": cfg.ClientSecret,
		"bearer_token":  cfg.BearerToken,
	})
	if err != nil {
		return err
	}
	inb.Config = raw
	return nil
}

// xInboxFromRequest loads the X inbox named in the path.
func xInboxFromRequest(r *fastglue.Request) (imodels.Inbox, xchat.Config, error) {
	app := r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil || id <= 0 {
		return imodels.Inbox{}, xchat.Config{}, envelope.NewError(envelope.InputError, app.i18n.T("globals.messages.badRequest"), nil)
	}
	rec, err := app.inbox.GetDBRecord(id)
	if err != nil {
		return imodels.Inbox{}, xchat.Config{}, err
	}
	if rec.Channel != xchat.ChannelX {
		return imodels.Inbox{}, xchat.Config{}, envelope.NewError(envelope.InputError, app.i18n.T("globals.messages.badRequest"), nil)
	}
	cfg, err := decodeXConfig(rec.Config)
	if err != nil {
		return imodels.Inbox{}, xchat.Config{}, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return rec, cfg, nil
}

// xStatusResponse is the setup state the admin page shows.
type xStatusResponse struct {
	xchat.Status
	WebhookURL  string `json:"webhook_url"`
	CallbackURL string `json:"callback_url"`
	TestMode    bool   `json:"-"`
}

// handleXAvailability says whether this build supports X and which callback URL to register.
func handleXAvailability(r *fastglue.Request) error {
	app := r.Context.(*App)
	return r.SendEnvelope(xStatusResponse{Status: xchat.Status{Available: xchat.Available()}, CallbackURL: xCallbackURL(app)})
}

// handleXStatus returns the setup state of an X inbox.
func handleXStatus(r *fastglue.Request) error {
	app := r.Context.(*App)
	rec, cfg, err := xInboxFromRequest(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	root, _ := app.setting.GetAppRootURL()
	return r.SendEnvelope(xStatusResponse{
		Status:      xchat.StatusOf(cfg),
		WebhookURL:  xWebhookURLFromRoot(root, rec.ID),
		CallbackURL: xCallbackURL(app),
	})
}

// handleXAuthorize starts the OAuth 2.0 authorization of the account that answers in the inbox.
func handleXAuthorize(r *fastglue.Request) error {
	app := r.Context.(*App)
	rec, cfg, err := xInboxFromRequest(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`client_id`, `client_secret`"), nil))
	}
	state, err := stringutil.RandomAlphanumeric(32)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	verifier, err := stringutil.RandomAlphanumeric(64)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	redirectURI := xCallbackURL(app)
	key := xOAuthStatePrefix + state
	if err := app.redis.HSet(ctx, key, map[string]any{"inbox_id": rec.ID, "verifier": verifier, "redirect_uri": redirectURI}).Err(); err != nil {
		app.lo.Error("error storing x oauth state", "error", err)
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	app.redis.Expire(ctx, key, xOAuthStateTTL)

	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {cfg.ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {xchat.Scopes},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	return r.SendEnvelope(xAuthorizeEndpoint() + "?" + q.Encode())
}

// handleXCallback finishes the authorization: it stores the account's tokens and identity.
func handleXCallback(r *fastglue.Request) error {
	app := r.Context.(*App)
	args := r.RequestCtx.QueryArgs()
	code, state := string(args.Peek("code")), string(args.Peek("state"))
	if state == "" {
		return r.Redirect("/admin/inboxes?error=x_oauth_failed", fasthttp.StatusFound, nil, "")
	}
	key := xOAuthStatePrefix + state
	data, err := app.redis.HGetAll(ctx, key).Result()
	if err != nil || len(data) == 0 {
		app.lo.Warn("x oauth callback rejected: state is invalid or expired")
		return r.Redirect("/admin/inboxes?error=x_oauth_failed", fasthttp.StatusFound, nil, "")
	}
	app.redis.Del(ctx, key)
	inboxID, _ := strconv.Atoi(data["inbox_id"])
	editURL := "/admin/inboxes/" + strconv.Itoa(inboxID) + "/edit"
	if code == "" {
		app.lo.Warn("x authorization denied", "inbox_id", inboxID, "error", string(args.Peek("error")))
		return r.Redirect(editURL+"?x=denied", fasthttp.StatusFound, nil, "")
	}
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != xchat.ChannelX {
		return r.Redirect("/admin/inboxes?error=inbox_not_found", fasthttp.StatusFound, nil, "")
	}
	cfg, err := decodeXConfig(rec.Config)
	if err != nil {
		return r.Redirect(editURL+"?x=failed", fasthttp.StatusFound, nil, "")
	}

	cctx, cancel := context.WithTimeout(context.Background(), xCallTimeout)
	defer cancel()
	client := newXClient()
	tok, err := client.ExchangeCode(cctx, cfg.ClientID, cfg.ClientSecret, code, data["redirect_uri"], data["verifier"])
	if err != nil {
		app.lo.Error("error exchanging x authorization code", "inbox_id", inboxID, "error", err)
		return r.Redirect(editURL+"?x=failed", fasthttp.StatusFound, nil, "")
	}
	me, err := client.Me(cctx, tok.AccessToken)
	if err != nil {
		app.lo.Error("error fetching the authorized x account", "inbox_id", inboxID, "error", err)
		return r.Redirect(editURL+"?x=failed", fasthttp.StatusFound, nil, "")
	}
	_, err = app.inbox.UpdateConfigLocked(inboxID, func(current json.RawMessage) (json.RawMessage, error) {
		c, err := decodeXConfig(current)
		if err != nil {
			return nil, err
		}
		if c.UserID != "" && c.UserID != me.ID {
			// Another account: its keys and subscription belonged to the previous one.
			c.KeyBlob, c.KeyVersion, c.SubscriptionID = "", "", ""
		}
		c.AccessToken, c.RefreshToken = tok.AccessToken, tok.RefreshToken
		c.TokenExpiresAt = tok.ExpiresAt(time.Now()).UTC().Format(time.RFC3339)
		c.UserID, c.Username = me.ID, me.Username
		return json.Marshal(c)
	})
	if err != nil {
		app.lo.Error("error saving the x account tokens", "inbox_id", inboxID, "error", err)
		return r.Redirect(editURL+"?x=failed", fasthttp.StatusFound, nil, "")
	}
	app.inboxAuthErrors.Delete(inboxID)
	if err := reloadInbox(app, inboxID); err != nil {
		app.lo.Error("error reloading x inbox", "inbox_id", inboxID, "error", err)
	}
	app.lo.Info("x account connected", "inbox_id", inboxID, "username", me.Username)
	return r.Redirect(editURL+"?x=connected", fasthttp.StatusFound, nil, "")
}

// handleXKeys stores the account's X Chat private keys: unlocked once from X's key backup
// with the account's PIN, which is not kept, or an exported key blob.
func handleXKeys(r *fastglue.Request) error {
	app := r.Context.(*App)
	rec, cfg, err := xInboxFromRequest(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if !xchat.Available() {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.unavailable"), nil))
	}
	if !cfg.Connected() {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.notConnected"), nil))
	}
	var req struct {
		PIN        string `json:"pin"`
		KeyBlob    string `json:"key_blob"`
		KeyVersion string `json:"key_version"`
	}
	if err := r.Decode(&req, "json"); err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("errors.parsingRequest"), nil, envelope.InputError)
	}
	pin := []byte(strings.TrimSpace(req.PIN))
	defer func() {
		for i := range pin {
			pin[i] = 0
		}
	}()
	req.KeyBlob = strings.TrimSpace(req.KeyBlob)
	if len(pin) == 0 && req.KeyBlob == "" {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "PIN"), nil))
	}

	cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	token, err := xAccessToken(cctx, app, rec.ID)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.notConnected"), nil))
	}
	recs, err := newXClient().PublicKeys(cctx, token, cfg.UserID)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.Ts("admin.inbox.x.error.api", "error", err.Error()), nil))
	}
	if len(recs) == 0 {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.noChatKeys"), nil))
	}
	latest := recs[0]
	for _, rc := range recs[1:] {
		if versionNewer(rc.PublicKeyVersion, latest.PublicKeyVersion) {
			latest = rc
		}
	}

	var blob []byte
	version := latest.PublicKeyVersion
	record := latest.Raw
	if req.KeyBlob != "" {
		blob, err = base64.StdEncoding.DecodeString(req.KeyBlob)
		if err != nil {
			blob, err = base64.RawStdEncoding.DecodeString(req.KeyBlob)
		}
		if err != nil {
			return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.badKeys"), nil))
		}
		if v := strings.TrimSpace(req.KeyVersion); v != "" {
			version, record = v, nil
			for _, rc := range recs {
				if rc.PublicKeyVersion == v {
					record = rc.Raw
				}
			}
			if record == nil {
				return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.badKeys"), nil))
			}
		}
	} else {
		blob, err = xchat.UnlockWithPIN(latest.JuiceboxConfig, pin)
		if err != nil {
			if bad, left := xchat.IsInvalidPIN(err); bad {
				msg := app.i18n.T("admin.inbox.x.error.badPin")
				if left >= 0 {
					msg = app.i18n.Ts("admin.inbox.x.error.badPinLeft", "count", strconv.Itoa(left))
				}
				return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, msg, nil))
			}
			app.lo.Error("error unlocking x chat keys", "inbox_id", rec.ID, "error", err)
			return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.Ts("admin.inbox.x.error.api", "error", err.Error()), nil))
		}
	}
	if err := xchat.CheckKeys(blob, version, record); err != nil {
		app.lo.Warn("x chat keys rejected", "inbox_id", rec.ID, "error", err)
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.badKeys"), nil))
	}
	encoded := base64.StdEncoding.EncodeToString(blob)
	for i := range blob {
		blob[i] = 0
	}
	if _, err := app.inbox.UpdateConfigLocked(rec.ID, func(current json.RawMessage) (json.RawMessage, error) {
		c, err := decodeXConfig(current)
		if err != nil {
			return nil, err
		}
		c.KeyBlob, c.KeyVersion = encoded, version
		return json.Marshal(c)
	}); err != nil {
		app.lo.Error("error saving x chat keys", "inbox_id", rec.ID, "error", err)
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	if err := reloadInbox(app, rec.ID); err != nil {
		app.lo.Error("error reloading x inbox", "inbox_id", rec.ID, "error", err)
	}
	return handleXStatus(r)
}

// handleXActivate registers the webhook with X and subscribes it to the account's incoming
// X Chat messages.
func handleXActivate(r *fastglue.Request) error {
	app := r.Context.(*App)
	rec, cfg, err := xInboxFromRequest(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if !cfg.Connected() {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.notConnected"), nil))
	}
	if !cfg.HasKeys() {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.noKeys"), nil))
	}
	root, _ := app.setting.GetAppRootURL()
	if !isPublicWebhookURL(root) && !xTestAPI() {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.x.error.webhookNeedsPublicURL"), nil))
	}
	hookURL := xWebhookURLFromRoot(root, rec.ID)

	cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := newXClient()
	apiErr := func(err error) error {
		app.lo.Error("error activating x inbox", "inbox_id", rec.ID, "error", err)
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.Ts("admin.inbox.x.error.api", "error", err.Error()), nil))
	}

	hooks, err := client.ListWebhooks(cctx, cfg.BearerToken)
	if err != nil {
		return apiErr(err)
	}
	webhookID := ""
	for _, h := range hooks {
		if h.URL == hookURL {
			webhookID = h.ID
			if !h.Valid {
				if err := client.ValidateWebhook(cctx, cfg.BearerToken, h.ID); err != nil {
					return apiErr(err)
				}
			}
		}
	}
	if webhookID == "" {
		h, err := client.CreateWebhook(cctx, cfg.BearerToken, hookURL)
		if err != nil {
			return apiErr(err)
		}
		webhookID = h.ID
	}

	token, err := xAccessToken(cctx, app, rec.ID)
	if err != nil {
		return apiErr(err)
	}
	subID := ""
	if subs, err := client.ListSubscriptions(cctx, token); err == nil {
		for _, s := range subs {
			if s.EventType == xchat.EventChatReceived && s.Filter.UserID == cfg.UserID && s.WebhookID == webhookID {
				subID = s.ID
			}
		}
	}
	if subID == "" {
		sub, err := client.CreateSubscription(cctx, token, xchat.EventChatReceived, cfg.UserID, webhookID)
		if err != nil {
			return apiErr(err)
		}
		subID = sub.ID
		if subID == "" {
			subID = "created"
		}
	}
	if _, err := app.inbox.UpdateConfigLocked(rec.ID, func(current json.RawMessage) (json.RawMessage, error) {
		c, err := decodeXConfig(current)
		if err != nil {
			return nil, err
		}
		c.WebhookID, c.SubscriptionID = webhookID, subID
		return json.Marshal(c)
	}); err != nil {
		app.lo.Error("error saving x webhook", "inbox_id", rec.ID, "error", err)
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	if err := reloadInbox(app, rec.ID); err != nil {
		app.lo.Error("error reloading x inbox", "inbox_id", rec.ID, "error", err)
	}
	app.lo.Info("x inbox receiving messages", "inbox_id", rec.ID, "webhook_id", webhookID)
	return handleXStatus(r)
}

// versionNewer compares numeric key versions.
func versionNewer(a, b string) bool {
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a > b
}
