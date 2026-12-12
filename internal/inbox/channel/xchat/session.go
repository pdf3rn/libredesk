package xchat

import (
	"encoding/json"
	"errors"
	"time"
)

// ErrNoConversationKey means the conversation has no key yet: the first reply to a message
// request, or a conversation nobody started.
var ErrNoConversationKey = errors.New("x chat conversation has no key")

// Message is a decrypted incoming message.
type Message struct {
	// IsMessage is false for other events (typing, read receipts, key changes, reactions).
	IsMessage      bool
	ID             string
	SenderID       string
	ConversationID string
	Text           string
	// Attachments counts the files the message carries.
	Attachments int
	CreatedAt   time.Time
	// Verified is false for plain-text message requests.
	Verified bool
}

// Outgoing is a prepared request: a message or a conversation key change, ready to post.
type Outgoing struct {
	RestConversationID string
	Body               []byte
	MessageID          string
}

// Session decrypts and encrypts the X Chat messages of one account. Implementations are
// safe for concurrent use.
type Session interface {
	// Decrypt verifies and decrypts a delivered event. keyChange is the payload's
	// conversation_key_change_event, verified first when present.
	Decrypt(keyChange, encoded string) (Message, error)
	// Encrypt prepares a text message. It fetches the conversation key when not cached, and
	// returns ErrNoConversationKey when the conversation has none.
	Encrypt(conversationID, text string) (Outgoing, error)
	// PrepareKeyChange prepares a new conversation key for a one-to-one conversation.
	PrepareKeyChange(conversationID string) (Outgoing, error)
	// Recover handles a send refused with a conversation-key-out-of-date or
	// recipient-key-changed problem. It returns a key change to post first, if any.
	Recover(conversationID, problem string) (*Outgoing, error)
	Close()
}

// SessionOpts configure a session. The hooks fetch what the session lacks from the X API.
type SessionOpts struct {
	UserID     string
	KeyVersion string
	// KeyBlob is the Chat XDK key export (raw bytes).
	KeyBlob []byte
	// ResolvePublicKeys returns the public key records (raw API JSON) of the given users.
	ResolvePublicKeys func(userIDs []string) (map[string][]json.RawMessage, error)
	// ResolveConversationKeys returns the key records (raw API JSON) of a conversation, by
	// its URL-form id: the latest when versions is empty.
	ResolveConversationKeys func(restID string, versions []string) ([]json.RawMessage, error)
}
