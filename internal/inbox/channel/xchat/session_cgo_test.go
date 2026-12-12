//go:build xchat && cgo && (linux || darwin) && (amd64 || arm64)

package xchat_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/abhinavxd/libredesk/internal/attachment"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat"
	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat/xfake"
	"github.com/zerodha/logf"
)

// newInbox returns an X inbox of the fake server's business account, as cmd builds it.
func newInbox(t *testing.T, srv *xfake.Server, url string) *xchat.X {
	t.Helper()
	client := xchat.NewClient(url)
	tokens := func(context.Context) (string, error) { return srv.AccessToken(), nil }
	sess, err := xchat.NewSession(xchat.SessionOpts{
		UserID:     srv.Business.ID,
		KeyVersion: srv.Business.KeyVersion(),
		KeyBlob:    srv.Business.KeyBlob(),
		ResolvePublicKeys: func(ids []string) (map[string][]json.RawMessage, error) {
			out := map[string][]json.RawMessage{}
			for _, id := range ids {
				recs, err := client.PublicKeys(context.Background(), srv.AccessToken(), id)
				if err != nil {
					return nil, err
				}
				for _, r := range recs {
					out[id] = append(out[id], r.Raw)
				}
			}
			return out, nil
		},
		ResolveConversationKeys: func(restID string, versions []string) ([]json.RawMessage, error) {
			return client.ConversationKeys(context.Background(), srv.AccessToken(), restID, versions)
		},
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	lo := logf.New(logf.Opts{Writer: io.Discard})
	x, err := xchat.New(xchat.Opts{
		ID: 1, Name: "X", Lo: &lo, Client: client, Tokens: tokens, Session: sess,
		Config: xchat.Config{UserID: srv.Business.ID, Username: srv.Business.Username},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	return x
}

func setup(t *testing.T) (*xfake.Server, *httptest.Server, *xchat.X) {
	t.Helper()
	// No calls to X: the SDK reads its feature switches from an address that refuses at once.
	t.Setenv("CHAT_XDK_API_BASE_URL", "http://127.0.0.1:1/")
	srv, err := xfake.New("1000", "tienda")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, ts, newInbox(t, srv, ts.URL)
}

func decryptDelivery(t *testing.T, x *xchat.X, body []byte) (xchat.Event, xchat.Message) {
	t.Helper()
	evs, err := xchat.ParseDelivery(body)
	if err != nil || len(evs) != 1 {
		t.Fatalf("ParseDelivery: %v %d", err, len(evs))
	}
	msg, err := x.Decrypt(evs[0].Payload)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	return evs[0], msg
}

func TestReceiveAndReply(t *testing.T) {
	srv, _, x := setup(t)
	ana, err := srv.AddParty("200", "Ana", "ana")
	if err != nil {
		t.Fatal(err)
	}

	// The customer writes first: the delivery carries the key change and the message.
	body, err := srv.CustomerMessage(ana, "Hola, ¿tenéis envío a Canarias?")
	if err != nil {
		t.Fatal(err)
	}
	ev, msg := decryptDelivery(t, x, body)
	if ev.EventType != xchat.EventChatReceived || ev.Payload.ConversationKeyChangeEvent == "" {
		t.Fatalf("unexpected event %+v", ev)
	}
	if !msg.IsMessage || msg.Text != "Hola, ¿tenéis envío a Canarias?" || msg.SenderID != "200" || msg.ID == "" || !msg.Verified {
		t.Fatalf("unexpected message %+v", msg)
	}
	if msg.ConversationID != "200:1000" {
		t.Fatalf("conversation id %q", msg.ConversationID)
	}

	// A second message reuses the cached key; the payload has no key change.
	body, _ = srv.CustomerMessage(ana, "Gracias")
	ev, msg = decryptDelivery(t, x, body)
	if ev.Payload.ConversationKeyChangeEvent != "" || msg.Text != "Gracias" {
		t.Fatalf("second message %+v %+v", ev.Payload, msg)
	}

	// The agent's reply is encrypted with the conversation key; the customer decrypts it.
	if err := x.Send(cmodels.OutboundMessage{To: []string{"200"}, Content: "<p>Sí, <b>en 48 h</b></p>", ContentType: cmodels.ContentTypeHTML}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	sent := srv.SentTo("200")
	if len(sent) != 1 || sent[0].Text == "" || sent[0].Plain {
		t.Fatalf("sent %+v", sent)
	}
	if sent[0].Text != "Sí, *en 48 h*" {
		t.Fatalf("customer decrypted %q", sent[0].Text)
	}
}

func TestColdSessionFetchesKeys(t *testing.T) {
	srv, ts, x := setup(t)
	ana, _ := srv.AddParty("200", "Ana", "ana")
	body, _ := srv.CustomerMessage(ana, "primero")
	decryptDelivery(t, x, body)

	// Another node, or a restart: a new session has nothing cached. A message without the
	// key change still decrypts, and a reply still encrypts, by fetching the key.
	body, _ = srv.CustomerMessage(ana, "segundo")
	cold := newInbox(t, srv, ts.URL)
	_, msg := decryptDelivery(t, cold, body)
	if msg.Text != "segundo" {
		t.Fatalf("cold decrypt %+v", msg)
	}
	cold2 := newInbox(t, srv, ts.URL)
	if err := cold2.SendText(context.Background(), "200", "respuesta en frío"); err != nil {
		t.Fatalf("cold send: %v", err)
	}
	if s := srv.SentTo("200"); len(s) != 1 || s[0].Text != "respuesta en frío" {
		t.Fatalf("sent %+v", s)
	}
}

func TestFirstMessageToNewContactCreatesKey(t *testing.T) {
	srv, _, x := setup(t)
	if _, err := srv.AddParty("300", "Bea", "bea"); err != nil {
		t.Fatal(err)
	}
	// No conversation yet: the inbox accepts a possible message request, creates the key
	// and sends encrypted.
	if err := x.SendText(context.Background(), "300", "Hola Bea"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if s := srv.SentTo("300"); len(s) != 1 || s[0].Text != "Hola Bea" || s[0].Plain {
		t.Fatalf("sent %+v", s)
	}
	if len(srv.Accepted) != 1 || srv.Accepted[0] != "300" {
		t.Fatalf("accepted %v", srv.Accepted)
	}
	// The key is now cached: the next send creates no new key.
	if err := x.SendText(context.Background(), "300", "¿Sigues ahí?"); err != nil {
		t.Fatal(err)
	}
	if len(srv.Accepted) != 1 {
		t.Fatalf("accepted again %v", srv.Accepted)
	}
}

func TestPlainTextWhenRecipientCannotDecrypt(t *testing.T) {
	srv, _, x := setup(t)
	p, _ := srv.AddParty("400", "Carla", "carla")
	p.ReceivesYourChat = "unencrypted"
	if err := x.SendText(context.Background(), "400", "Te escribo sin cifrar"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if s := srv.SentTo("400"); len(s) != 1 || !s[0].Plain || s[0].Text != "Te escribo sin cifrar" {
		t.Fatalf("sent %+v", s)
	}

	q, _ := srv.AddParty("500", "Dani", "dani")
	q.ReceivesYourChat = "none"
	if err := x.SendText(context.Background(), "500", "hola"); !errors.Is(err, xchat.ErrNotMessageable) {
		t.Fatalf("want ErrNotMessageable, got %v", err)
	}
}

func TestRecoverFromKeyOutOfDate(t *testing.T) {
	srv, _, x := setup(t)
	ana, _ := srv.AddParty("200", "Ana", "ana")
	body, _ := srv.CustomerMessage(ana, "hola")
	decryptDelivery(t, x, body)
	if err := srv.RotateKey(ana); err != nil {
		t.Fatal(err)
	}
	if err := x.SendText(context.Background(), "200", "tras recuperar"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if s := srv.SentTo("200"); len(s) != 1 || s[0].Text != "tras recuperar" {
		t.Fatalf("sent %+v", s)
	}
}

func TestSendRefusesAttachmentsAndUnfinishedSetup(t *testing.T) {
	_, _, x := setup(t)
	err := x.Send(cmodels.OutboundMessage{To: []string{"200"}, Content: "hola", Attachments: attachment.Attachments{{Name: "a.pdf"}}})
	if !errors.Is(err, xchat.ErrAttachmentsUnsupported) {
		t.Fatalf("want ErrAttachmentsUnsupported, got %v", err)
	}
	lo := logf.New(logf.Opts{Writer: io.Discard})
	bare, _ := xchat.New(xchat.Opts{Lo: &lo, Client: xchat.NewClient("http://127.0.0.1:1")})
	if err := bare.Send(cmodels.OutboundMessage{To: []string{"200"}, Content: "hola"}); !errors.Is(err, xchat.ErrNotReady) {
		t.Fatalf("want ErrNotReady, got %v", err)
	}
}

func TestCheckKeys(t *testing.T) {
	srv, _, _ := setup(t)
	if err := xchat.CheckKeys(srv.Business.KeyBlob(), "1", srv.Business.RecordJSON()); err != nil {
		t.Fatalf("CheckKeys: %v", err)
	}
	other, _ := srv.AddParty("200", "Ana", "ana")
	if err := xchat.CheckKeys(srv.Business.KeyBlob(), "1", other.RecordJSON()); err == nil {
		t.Fatal("keys of another account accepted")
	}
	if err := xchat.CheckKeys([]byte("not a blob"), "1", srv.Business.RecordJSON()); err == nil {
		t.Fatal("garbage blob accepted")
	}
}
