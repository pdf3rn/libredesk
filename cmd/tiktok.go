package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/attachment"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/inbox"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/valyala/fasthttp"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/fastglue"
)

const (
	tiktokEventTimeout       = 3 * time.Minute
	tiktokCallTimeout        = 30 * time.Second
	tiktokTokenMargin        = 10 * time.Minute
	tiktokDefaultContactName = "Contact"
	tiktokOAuthStatePrefix   = "inbox_tiktok_oauth:"
	tiktokOAuthStateTTL      = 15 * time.Minute
)

var tiktokLocks = &keyedLock{entries: make(map[string]*keyedLockEntry)}

// newTikTokClient returns a TikTok API client. tiktok.api_url, for tests, points it elsewhere.
func newTikTokClient() *tiktok.Client {
	return tiktok.NewClient(ko.String("tiktok.api_url"))
}

// tiktokTestAPI reports whether tiktok.api_url points at a test server instead of TikTok.
func tiktokTestAPI() bool {
	u := strings.TrimRight(strings.TrimSpace(ko.String("tiktok.api_url")), "/")
	return u != "" && u != tiktok.DefaultAPIURL
}

// tiktokWebhookURLFromRoot is the callback URL of the app's DIRECT_MESSAGE webhook. TikTok
// subscribes an app, not an account, so every TikTok inbox shares it.
func tiktokWebhookURLFromRoot(root string) string {
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "/") + "/webhooks/tiktok"
}

func tiktokCallbackURL(app *App) string {
	root, _ := app.setting.GetAppRootURL()
	if root == "" {
		root = app.consts.Load().(*constants).AppBaseURL
	}
	return strings.TrimRight(root, "/") + "/api/v1/inboxes/tiktok/callback"
}

func decodeTikTokConfig(raw json.RawMessage) (tiktok.Config, error) {
	var cfg tiktok.Config
	if len(raw) == 0 {
		return cfg, nil
	}
	err := json.Unmarshal(raw, &cfg)
	return cfg, err
}

// initTikTokInbox builds a TikTok inbox.
func initTikTokInbox(app *App, rec imodels.Inbox) (inbox.Inbox, error) {
	lo := initLogger("tiktok_inbox")
	cfg, err := decodeTikTokConfig(rec.Config)
	if err != nil {
		return nil, fmt.Errorf("unmarshalling tiktok config for inbox %q: %w", rec.Name, err)
	}
	inboxID := rec.ID
	opts := tiktok.Opts{ID: inboxID, Name: rec.Name, Config: cfg, Lo: lo, Client: newTikTokClient()}
	if app != nil {
		opts.Tokens = func(ctx context.Context) (string, error) { return tiktokAccessToken(ctx, app, inboxID) }
		opts.AuthStatus = func(id int, ok bool) { setTikTokAuthStatus(app, id, ok, nil) }
	}
	inb, err := tiktok.New(opts)
	if err != nil {
		return nil, fmt.Errorf("initializing `%s` inbox: `%s` error: %w", rec.Channel, rec.Name, err)
	}
	lo.Info("inbox initialized", "inbox_id", inboxID, "channel", rec.Channel, "connected", cfg.Connected())
	return inb, nil
}

// setTikTokAuthStatus flags or clears an inbox whose token TikTok refused, so the inbox list
// asks for the account to be connected again.
func setTikTokAuthStatus(app *App, inboxID int, ok bool, cause error) {
	if ok {
		app.inboxAuthErrors.Delete(inboxID)
		return
	}
	if _, flagged := app.inboxAuthErrors.LoadOrStore(inboxID, time.Now()); !flagged {
		app.lo.Error("tiktok refused the account token, connect the account again", "inbox_id", inboxID, "error", cause)
	}
}

// tiktokAccessToken returns the account's access token, refreshing it first when it is about
// to expire. The refresh runs under the inbox row lock: TikTok rotates the refresh token, so
// two nodes refreshing at once would leave one holding a dead token.
func tiktokAccessToken(ctx context.Context, app *App, inboxID int) (string, error) {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return "", err
	}
	cfg, err := decodeTikTokConfig(rec.Config)
	if err != nil {
		return "", err
	}
	if !cfg.Connected() {
		return "", tiktok.ErrNotConnected
	}
	if !cfg.NeedsRefresh(time.Now(), tiktokTokenMargin) {
		return cfg.AccessToken, nil
	}
	out, err := app.inbox.UpdateConfigLocked(inboxID, func(current json.RawMessage) (json.RawMessage, error) {
		c, err := decodeTikTokConfig(current)
		if err != nil {
			return nil, err
		}
		if !c.NeedsRefresh(time.Now(), tiktokTokenMargin) {
			return nil, nil
		}
		tok, err := newTikTokClient().RefreshToken(ctx, c.ClientID, c.ClientSecret, c.RefreshToken)
		if err != nil {
			return nil, err
		}
		applyTikTokToken(&c, tok, time.Now())
		return json.Marshal(c)
	})
	if err != nil {
		// TikTok refusing the refresh token (revoked, expired after a year, another app) means
		// the account must be connected again; rate limits and outages do not.
		var apiErr *tiktok.APIError
		if errors.As(err, &apiErr) && !apiErr.Transient() {
			setTikTokAuthStatus(app, inboxID, false, err)
		}
		return "", fmt.Errorf("refreshing tiktok access token: %w", err)
	}
	app.inboxAuthErrors.Delete(inboxID)
	c, err := decodeTikTokConfig(out)
	if err != nil {
		return "", err
	}
	return c.AccessToken, nil
}

func applyTikTokToken(c *tiktok.Config, tok tiktok.Token, now time.Time) {
	c.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		c.RefreshToken = tok.RefreshToken
	}
	c.TokenExpiresAt = tok.ExpiresAt(now).UTC().Format(time.RFC3339)
	if exp := tok.RefreshExpiresAt(now); !exp.IsZero() {
		c.RefreshExpiresAt = exp.UTC().Format(time.RFC3339)
	}
}

// handleTikTokWebhook receives the app's DIRECT_MESSAGE deliveries. The signature is checked
// with the secret of the app the delivery names, and the message goes to the inbox of the
// business account it is about.
func handleTikTokWebhook(r *fastglue.Request) error {
	app := r.Context.(*App)
	body := r.RequestCtx.PostBody()
	sig := string(r.RequestCtx.Request.Header.Peek(tiktok.SignatureHeader))
	ev, msg, perr := tiktok.ParseEvent(body)

	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "retry later", nil, envelope.GeneralError)
	}
	verified, target := false, 0
	for _, rec := range inboxes {
		if rec.Channel != inbox.ChannelTikTok {
			continue
		}
		cfg, err := decodeTikTokConfig(rec.Config)
		if err != nil || cfg.ClientSecret == "" || (ev.ClientKey != "" && cfg.ClientID != ev.ClientKey) {
			continue
		}
		if tiktok.VerifySignature(cfg.ClientSecret, sig, body, time.Now()) != nil {
			continue
		}
		verified = true
		if cfg.BusinessID != "" && cfg.BusinessID == string(ev.UserOpenID) && rec.Enabled {
			target = rec.ID
		}
	}
	if !verified {
		app.lo.Warn("tiktok webhook rejected: no inbox of this app verifies the signature", "client_key", ev.ClientKey)
		return r.SendErrorEnvelope(fasthttp.StatusUnauthorized, "invalid signature", nil, envelope.PermissionError)
	}
	if perr != nil {
		app.lo.Warn("dropping unparseable tiktok delivery", "error", perr)
		return r.SendEnvelope(map[string]string{"status": "ignored"})
	}
	if ev.Event == tiktok.EventReceiveEU {
		app.lo.Warn("ignoring a tiktok message from the EEA, Switzerland or the UK: TikTok does not offer its messaging API there", "business_id", string(ev.UserOpenID))
		return r.SendEnvelope(map[string]string{"status": "ignored"})
	}
	if msg == nil || ev.Event != tiktok.EventReceive || target == 0 {
		return r.SendEnvelope(map[string]string{"status": "ignored"})
	}
	job := inboundJob{Kind: inboundKindTikTok, InboxID: target, Body: append([]byte(nil), body...)}
	if err := enqueueOrProcess(app, job); err != nil {
		app.lo.Error("error processing tiktok delivery, asking tiktok to retry", "inbox_id", target, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "retry later", nil, envelope.GeneralError)
	}
	return r.SendEnvelope(map[string]string{"status": "ok"})
}

// processTikTokDelivery turns a customer's TikTok message into a contact, conversation and
// message. The inbox is loaded again because it may have changed since the delivery was queued.
func processTikTokDelivery(ctx context.Context, app *App, inboxID int, body []byte) error {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != inbox.ChannelTikTok {
		app.lo.Warn("dropping tiktok delivery for a missing inbox", "inbox_id", inboxID, "error", err)
		return nil
	}
	if !rec.Enabled {
		return nil
	}
	cfg, err := decodeTikTokConfig(rec.Config)
	if err != nil {
		return fmt.Errorf("decoding tiktok config: %w", err)
	}
	ev, m, err := tiktok.ParseEvent(body)
	if err != nil || m == nil || ev.Event != tiktok.EventReceive {
		return nil
	}
	sender := m.SenderID()
	// Another account of the app, or the business's own message.
	if cfg.BusinessID == "" || string(ev.UserOpenID) != cfg.BusinessID || sender == cfg.BusinessID {
		return nil
	}
	convRef := string(m.ConversationID)
	sourceID := "tiktok:" + string(m.MessageID)

	defer tiktokLocks.lock(convRef + ":" + strconv.Itoa(rec.ID))()
	if exists, err := app.conversation.MessageExists(sourceID); err != nil {
		return fmt.Errorf("checking duplicate: %w", err)
	} else if exists {
		return nil
	}

	contactID, err := upsertTikTokContact(app, convRef, m.FromUser.DisplayName)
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

	attachments := fetchTikTokAttachments(ctx, app, rec.ID, cfg, m)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	content := tiktokTextPreview(m, len(attachments) > 0)
	preview := content
	if preview == "" {
		preview = "[" + m.Kind() + "]"
	}
	sentAt := m.SentAt(time.Now())

	isNew := false
	conversationID, conversationUUID, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) && rec.ReopenWindowHours > 0 {
		conversationID, conversationUUID, err = app.conversation.GetReopenableConversationForContact(contactID, rec.ID, rec.ReopenWindowHours)
	}
	if errors.Is(err, sql.ErrNoRows) {
		conversationID, conversationUUID, err = app.conversation.CreateConversation(
			contactID, rec.ID, preview, sentAt, "", false, nil, nil, 0, 0,
		)
		if err != nil {
			return fmt.Errorf("creating conversation: %w", err)
		}
		isNew = true
	} else if err != nil {
		return fmt.Errorf("looking up conversation: %w", err)
	}

	in := cmodels.Message{
		Channel:          inbox.ChannelTikTok,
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
		Attachments:      attachments,
	}
	if err := storeTikTokMessage(app, in, isNew); err != nil {
		return fmt.Errorf("processing tiktok message: %w", err)
	}
	// The customer's message opens TikTok's 48 hour reply window, which the reply box counts
	// down. The message is stored either way, so a failure here is only logged.
	_ = app.conversation.UpdateConversationLastInboundAt(conversationID, sentAt)
	return nil
}

// storeTikTokMessage stores a message and runs the incoming message hooks.
var storeTikTokMessage = func(app *App, msg cmodels.Message, isNew bool) error {
	_, err := app.conversation.ProcessIncomingChannelMessage(msg, isNew)
	return err
}

// upsertTikTokContact finds the contact of a TikTok conversation. Replies go to the
// conversation, so it is the contact's identity on the channel.
func upsertTikTokContact(app *App, conversationID, displayName string) (int, error) {
	first := strings.TrimSpace(displayName)
	if first == "" {
		first = tiktokDefaultContactName
	}
	contact := umodels.User{Type: umodels.UserTypeContact, FirstName: first}
	id, err := app.user.UpsertContactByChannelIdentity(inbox.ChannelTikTok, conversationID, &contact)
	if err != nil {
		return 0, err
	}
	if first != tiktokDefaultContactName {
		if err := app.user.UpdateContactNameIfDefault(id, first, "", tiktokDefaultContactName); err != nil {
			app.lo.Error("error updating tiktok contact name", "user_id", id, "error", err)
		}
	}
	return id, nil
}

// fetchTikTokAttachments downloads the image or video of a message. Failures leave a text
// placeholder instead of blocking the message.
func fetchTikTokAttachments(ctx context.Context, app *App, inboxID int, cfg tiktok.Config, m *tiktok.Message) attachment.Attachments {
	mediaID, mediaType := m.MediaID()
	if mediaID == "" {
		return nil
	}
	maxBytes := int64(app.consts.Load().(*constants).MaxFileUploadSizeMB) * 1024 * 1024
	if maxBytes <= 0 || maxBytes > tiktok.MaxDownloadBytes {
		maxBytes = tiktok.MaxDownloadBytes
	}
	dlCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	warn := func(err error) attachment.Attachments {
		app.lo.Warn("could not download tiktok media, storing placeholder", "inbox_id", inboxID, "kind", mediaType, "error", err)
		return nil
	}
	token, err := tiktokAccessToken(dlCtx, app, inboxID)
	if err != nil {
		return warn(err)
	}
	client := newTikTokClient()
	link, err := client.MediaURL(dlCtx, token, cfg.BusinessID, string(m.ConversationID), string(m.MessageID), mediaID, mediaType)
	if err != nil {
		return warn(err)
	}
	data, contentType, err := client.Download(dlCtx, link, token, maxBytes)
	if err != nil {
		return warn(err)
	}
	if len(data) == 0 {
		return nil
	}
	kind := strings.ToLower(mediaType)
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = "image/jpeg"
		if kind == "video" {
			contentType = "video/mp4"
		}
	}
	return attachment.Attachments{{
		Name:        defaultMediaFilename(kind, contentType),
		ContentType: contentType,
		Content:     data,
		Size:        len(data),
		Disposition: attachment.DispositionAttachment,
	}}
}

// tiktokTextPreview is the text stored for a message: its text, or a placeholder for content
// Libredesk shows as a link or could not download.
func tiktokTextPreview(m *tiktok.Message, hasAttachment bool) string {
	switch m.Kind() {
	case "text":
		if t := strings.TrimSpace(m.Text.Body); t != "" {
			return t
		}
	case "image", "video":
		if hasAttachment {
			return ""
		}
		return "[" + m.Kind() + "]"
	case "sticker":
		return strings.TrimSpace("[sticker] " + m.Sticker.URL)
	case "emoji":
		return strings.TrimSpace("[emoji] " + m.Emoji.URL)
	case "share_post":
		return strings.TrimSpace("[post] " + m.SharePost.EmbedURL)
	}
	return "[tiktok message]"
}

// prepareTikTokInbox checks the app credentials of a new or edited TikTok inbox.
func prepareTikTokInbox(app *App, inb *imodels.Inbox, isUpdate bool) error {
	cfg, err := decodeTikTokConfig(inb.Config)
	if err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.T("validation.invalidValue"), nil)
	}
	cfg.Trim()
	missing := func(v string) bool { return v == "" || strings.Contains(v, stringutil.PasswordDummy) }
	if cfg.ClientID == "" {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`client_id`"), nil)
	}
	if !isUpdate && missing(cfg.ClientSecret) {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`client_secret`"), nil)
	}
	if cfg.AuthorizeURL == "" {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`authorize_url`"), nil)
	}
	if u, err := url.Parse(cfg.AuthorizeURL); err != nil || u.Host == "" || (u.Scheme != "https" && !(tiktokTestAPI() && u.Scheme == "http")) {
		return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.tiktok.error.authorizeURL"), nil)
	}
	raw, err := json.Marshal(map[string]string{
		"client_id":     cfg.ClientID,
		"client_secret": cfg.ClientSecret,
		"authorize_url": cfg.AuthorizeURL,
	})
	if err != nil {
		return err
	}
	inb.Config = raw
	return nil
}

// tiktokInboxFromRequest loads the TikTok inbox named in the path.
func tiktokInboxFromRequest(r *fastglue.Request) (imodels.Inbox, tiktok.Config, error) {
	app := r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil || id <= 0 {
		return imodels.Inbox{}, tiktok.Config{}, envelope.NewError(envelope.InputError, app.i18n.T("globals.messages.badRequest"), nil)
	}
	rec, err := app.inbox.GetDBRecord(id)
	if err != nil {
		return imodels.Inbox{}, tiktok.Config{}, err
	}
	if rec.Channel != inbox.ChannelTikTok {
		return imodels.Inbox{}, tiktok.Config{}, envelope.NewError(envelope.InputError, app.i18n.T("globals.messages.badRequest"), nil)
	}
	cfg, err := decodeTikTokConfig(rec.Config)
	if err != nil {
		return imodels.Inbox{}, tiktok.Config{}, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return rec, cfg, nil
}

// tiktokStatusResponse is the setup state the admin page shows.
type tiktokStatusResponse struct {
	tiktok.Status
	WebhookURL  string `json:"webhook_url"`
	CallbackURL string `json:"callback_url"`
}

// handleTikTokInfo returns the URLs to register in TikTok's developer portal.
func handleTikTokInfo(r *fastglue.Request) error {
	app := r.Context.(*App)
	root, _ := app.setting.GetAppRootURL()
	return r.SendEnvelope(tiktokStatusResponse{WebhookURL: tiktokWebhookURLFromRoot(root), CallbackURL: tiktokCallbackURL(app)})
}

// handleTikTokStatus returns the setup state of a TikTok inbox.
func handleTikTokStatus(r *fastglue.Request) error {
	app := r.Context.(*App)
	_, cfg, err := tiktokInboxFromRequest(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	root, _ := app.setting.GetAppRootURL()
	return r.SendEnvelope(tiktokStatusResponse{
		Status:      tiktok.StatusOf(cfg),
		WebhookURL:  tiktokWebhookURLFromRoot(root),
		CallbackURL: tiktokCallbackURL(app),
	})
}

// handleTikTokAuthorize returns the link that connects the business account: the app's
// authorization link from TikTok's portal, with Libredesk's state and callback.
func handleTikTokAuthorize(r *fastglue.Request) error {
	app := r.Context.(*App)
	rec, cfg, err := tiktokInboxFromRequest(r)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.AuthorizeURL == "" {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.Ts("globals.messages.required", "name", "`client_id`, `client_secret`, `authorize_url`"), nil))
	}
	u, err := url.Parse(cfg.AuthorizeURL)
	if err != nil || u.Host == "" {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.tiktok.error.authorizeURL"), nil))
	}
	state, err := stringutil.RandomAlphanumeric(32)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	redirectURI := tiktokCallbackURL(app)
	key := tiktokOAuthStatePrefix + state
	if err := app.redis.HSet(ctx, key, map[string]any{"inbox_id": rec.ID, "redirect_uri": redirectURI}).Err(); err != nil {
		app.lo.Error("error storing tiktok oauth state", "error", err)
		return sendErrorEnvelope(r, envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil))
	}
	app.redis.Expire(ctx, key, tiktokOAuthStateTTL)

	q := u.Query()
	q.Set("state", state)
	q.Set("redirect_uri", redirectURI)
	if q.Get("client_key") == "" && q.Get("app_id") == "" {
		q.Set("client_key", cfg.ClientID)
	}
	if q.Get("scope") == "" {
		q.Set("scope", tiktok.Scopes)
	}
	if q.Get("response_type") == "" {
		q.Set("response_type", "code")
	}
	u.RawQuery = q.Encode()
	return r.SendEnvelope(u.String())
}

// handleTikTokCallback finishes the authorization: it stores the account's tokens and profile.
func handleTikTokCallback(r *fastglue.Request) error {
	app := r.Context.(*App)
	args := r.RequestCtx.QueryArgs()
	code, state := string(args.Peek("code")), string(args.Peek("state"))
	if code == "" {
		code = string(args.Peek("auth_code"))
	}
	if state == "" {
		return r.Redirect("/admin/inboxes?error=tiktok_oauth_failed", fasthttp.StatusFound, nil, "")
	}
	key := tiktokOAuthStatePrefix + state
	data, err := app.redis.HGetAll(ctx, key).Result()
	if err != nil || len(data) == 0 {
		app.lo.Warn("tiktok oauth callback rejected: state is invalid or expired")
		return r.Redirect("/admin/inboxes?error=tiktok_oauth_failed", fasthttp.StatusFound, nil, "")
	}
	app.redis.Del(ctx, key)
	inboxID, _ := strconv.Atoi(data["inbox_id"])
	editURL := "/admin/inboxes/" + strconv.Itoa(inboxID) + "/edit"
	if code == "" {
		app.lo.Warn("tiktok authorization denied", "inbox_id", inboxID, "error", string(args.Peek("error")))
		return r.Redirect(editURL+"?tiktok=denied", fasthttp.StatusFound, nil, "")
	}
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != inbox.ChannelTikTok {
		return r.Redirect("/admin/inboxes?error=inbox_not_found", fasthttp.StatusFound, nil, "")
	}
	cfg, err := decodeTikTokConfig(rec.Config)
	if err != nil {
		return r.Redirect(editURL+"?tiktok=failed", fasthttp.StatusFound, nil, "")
	}

	cctx, cancel := context.WithTimeout(context.Background(), tiktokCallTimeout)
	defer cancel()
	client := newTikTokClient()
	tok, err := client.ExchangeCode(cctx, cfg.ClientID, cfg.ClientSecret, code, data["redirect_uri"])
	if err != nil {
		app.lo.Error("error exchanging tiktok authorization code", "inbox_id", inboxID, "error", err)
		return r.Redirect(editURL+"?tiktok=failed", fasthttp.StatusFound, nil, "")
	}
	if tok.OpenID == "" {
		app.lo.Error("tiktok returned no account id with the token", "inbox_id", inboxID)
		return r.Redirect(editURL+"?tiktok=failed", fasthttp.StatusFound, nil, "")
	}
	biz, err := client.GetBusiness(cctx, tok.AccessToken, tok.OpenID)
	if err != nil {
		// The profile only names the account; the connection works without it.
		app.lo.Warn("could not fetch the tiktok account profile", "inbox_id", inboxID, "error", err)
	}
	_, err = app.inbox.UpdateConfigLocked(inboxID, func(current json.RawMessage) (json.RawMessage, error) {
		c, err := decodeTikTokConfig(current)
		if err != nil {
			return nil, err
		}
		applyTikTokToken(&c, tok, time.Now())
		c.BusinessID = tok.OpenID
		c.Username, c.DisplayName = biz.Username, biz.DisplayName
		return json.Marshal(c)
	})
	if err != nil {
		app.lo.Error("error saving the tiktok account tokens", "inbox_id", inboxID, "error", err)
		return r.Redirect(editURL+"?tiktok=failed", fasthttp.StatusFound, nil, "")
	}
	app.inboxAuthErrors.Delete(inboxID)
	if err := reloadInbox(app, inboxID); err != nil {
		app.lo.Error("error reloading tiktok inbox", "inbox_id", inboxID, "error", err)
	}
	app.lo.Info("tiktok account connected", "inbox_id", inboxID, "username", biz.Username)
	return r.Redirect(editURL+"?tiktok=connected", fasthttp.StatusFound, nil, "")
}
