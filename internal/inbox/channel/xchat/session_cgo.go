//go:build xchat && cgo && (linux || darwin) && (amd64 || arm64)

package xchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/xdevplatform/chat-xdk/go/chatxdk"
)

// Available reports whether this build can encrypt and decrypt X Chat messages.
func Available() bool { return true }

type session struct {
	mu   sync.Mutex
	chat *chatxdk.Chat
	self string
}

// NewSession loads the account's keys into a Chat XDK session that verifies and decrypts its
// conversations, and fetches the public and conversation keys it lacks through the hooks.
func NewSession(opts SessionOpts) (Session, error) {
	if opts.UserID == "" || opts.KeyVersion == "" || len(opts.KeyBlob) == 0 {
		return nil, errors.New("x chat session needs the user id, key version and keys")
	}
	chat := chatxdk.New()
	if err := chat.ImportKeys(chatxdk.ImportKeysParams{Keys: opts.KeyBlob, SigningKeyVersion: opts.KeyVersion}); err != nil {
		chat.Close()
		return nil, fmt.Errorf("importing x chat keys: %w", err)
	}
	if err := chat.SetIdentity(chatxdk.SetIdentityParams{UserID: opts.UserID, SigningKeyVersion: opts.KeyVersion}); err != nil {
		chat.Close()
		return nil, fmt.Errorf("setting x chat identity: %w", err)
	}
	chat.SetCacheKeys(true)
	if opts.ResolvePublicKeys != nil {
		resolve := opts.ResolvePublicKeys
		chat.SetResolvePublicKeys(func(userIDs []string) (map[string][]chatxdk.PublicKeyRecord, error) {
			raw, err := resolve(userIDs)
			if err != nil {
				return nil, err
			}
			out := make(map[string][]chatxdk.PublicKeyRecord, len(raw))
			for id, recs := range raw {
				for _, r := range recs {
					var rec chatxdk.PublicKeyRecord
					if err := json.Unmarshal(r, &rec); err != nil {
						return nil, fmt.Errorf("decoding public key of %s: %w", id, err)
					}
					out[id] = append(out[id], rec)
				}
			}
			return out, nil
		})
	}
	if opts.ResolveConversationKeys != nil {
		resolve := opts.ResolveConversationKeys
		chat.SetResolveConversationKeys(func(restID string, versions []string) ([]chatxdk.ConversationKeyRecord, error) {
			raw, err := resolve(restID, versions)
			if err != nil {
				return nil, err
			}
			out := make([]chatxdk.ConversationKeyRecord, 0, len(raw))
			for _, r := range raw {
				var rec chatxdk.ConversationKeyRecord
				if err := json.Unmarshal(r, &rec); err != nil {
					return nil, fmt.Errorf("decoding conversation key: %w", err)
				}
				out = append(out, rec)
			}
			return out, nil
		})
	}
	return &session{chat: chat, self: opts.UserID}, nil
}

func (s *session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat != nil {
		s.chat.Close()
		s.chat = nil
	}
}

func (s *session) Decrypt(keyChange, encoded string) (Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat == nil {
		return Message{}, errors.New("x chat session closed")
	}
	// One batch: the key change is verified and cached before the message, and the signing
	// and conversation keys the batch lacks are fetched through the hooks.
	events := []string{}
	if keyChange != "" {
		events = append(events, keyChange)
	}
	events = append(events, encoded)
	res, err := s.chat.DecryptEvents(chatxdk.DecryptEventsParams{Events: events})
	if err != nil {
		return Message{}, fmt.Errorf("decrypting x chat event: %w", err)
	}
	msgIndex := strconv.Itoa(len(events) - 1)
	if reason, ok := res.Errors[msgIndex]; ok {
		return Message{}, fmt.Errorf("decrypting x chat event: %s", reason)
	}
	for _, row := range res.Events {
		if row.Event.Type == "KeyChange" {
			continue
		}
		m := row.Event.AsMessage()
		if m == nil {
			// Typing, read receipts and other actions carry nothing to store.
			if row.OriginalB64 == encoded || len(res.Events) == 1 {
				return Message{}, nil
			}
			continue
		}
		out := Message{
			IsMessage:   true,
			Text:        m.Text(),
			Attachments: len(m.Attachments) + len(m.MediaHashes),
			Verified:    m.Verified,
		}
		if m.ID != nil {
			out.ID = *m.ID
		}
		if m.SenderID != nil {
			out.SenderID = *m.SenderID
		}
		if m.ConversationID != nil {
			out.ConversationID = *m.ConversationID
		}
		if m.CreatedAtMsec != nil && *m.CreatedAtMsec > 0 {
			out.CreatedAt = time.UnixMilli(*m.CreatedAtMsec)
		}
		if m.Content.ContentType != "" && m.Content.ContentType != "Text" {
			// Reactions and edits are not stored as messages.
			out.IsMessage = false
		}
		return out, nil
	}
	return Message{}, nil
}

func (s *session) Encrypt(conversationID, text string) (Outgoing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat == nil {
		return Outgoing{}, errors.New("x chat session closed")
	}
	p, err := s.chat.EncryptMessage(chatxdk.EncryptMessageParams{ConversationID: conversationID, Text: text})
	if err != nil {
		if noKey(err) {
			return Outgoing{}, ErrNoConversationKey
		}
		return Outgoing{}, fmt.Errorf("encrypting x chat message: %w", err)
	}
	return Outgoing{RestConversationID: p.RestConversationID, Body: p.RequestBody, MessageID: p.MessageID}, nil
}

func (s *session) PrepareKeyChange(conversationID string) (Outgoing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat == nil {
		return Outgoing{}, errors.New("x chat session closed")
	}
	p, err := s.chat.PrepareConversationKeyChange(chatxdk.ConversationKeyChangeParams{ConversationID: conversationID})
	if err != nil {
		return Outgoing{}, fmt.Errorf("preparing x chat conversation key: %w", err)
	}
	return Outgoing{RestConversationID: p.RestConversationID, Body: p.RequestBody}, nil
}

func (s *session) Recover(conversationID, problem string) (*Outgoing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat == nil {
		return nil, errors.New("x chat session closed")
	}
	var p chatxdk.SendProblem
	switch lastSegment(problem) {
	case lastSegment(ProblemConversationKeyOutOfDate):
		p = chatxdk.SendProblemConversationKeyOutOfDate
	case lastSegment(ProblemRecipientKeyChanged):
		p = chatxdk.SendProblemRecipientKeyChanged
	default:
		return nil, fmt.Errorf("no recovery for x chat problem %q", problem)
	}
	rec, err := s.chat.RecoverSend(chatxdk.RecoverSendParams{ConversationID: conversationID, Problem: p})
	if err != nil {
		return nil, fmt.Errorf("recovering x chat send: %w", err)
	}
	if rec.KeyChange == nil {
		return nil, nil
	}
	return &Outgoing{RestConversationID: rec.KeyChange.RestConversationID, Body: rec.KeyChange.RequestBody}, nil
}

// noKey reports whether an encrypt failed for want of a conversation key.
func noKey(err error) bool {
	var ce *chatxdk.Error
	if !errors.As(err, &ce) {
		return false
	}
	return ce.Kind == chatxdk.ErrorKindInvalidState || ce.Kind == chatxdk.ErrorKindDecryption
}

// UnlockWithPIN recovers the account's private keys from X's secure key backup with its X
// Chat PIN, once, and returns them exported. The PIN is not kept.
func UnlockWithPIN(juiceboxConfig json.RawMessage, pin []byte) ([]byte, error) {
	if len(juiceboxConfig) == 0 || string(juiceboxConfig) == "null" {
		return nil, errors.New("the account's public key record has no juicebox_config")
	}
	chat, err := chatxdk.NewWithJuiceboxConfig(string(juiceboxConfig))
	if err != nil {
		return nil, err
	}
	defer chat.Close()
	if err := chat.Unlock(pin); err != nil {
		return nil, err
	}
	return chat.ExportKeys()
}

// IsInvalidPIN reports whether err is a PIN the key backup refused, and the guesses left
// when the backup reports them (-1 otherwise).
func IsInvalidPIN(err error) (bool, int) {
	var ce *chatxdk.Error
	if !errors.As(err, &ce) || ce.Kind != chatxdk.ErrorKindInvalidPin {
		return false, -1
	}
	if ce.GuessesRemaining == nil {
		return true, -1
	}
	return true, *ce.GuessesRemaining
}

// CheckKeys verifies that exported keys import and are the ones registered in record.
func CheckKeys(blob []byte, version string, record json.RawMessage) error {
	chat := chatxdk.New()
	defer chat.Close()
	if err := chat.ImportKeys(chatxdk.ImportKeysParams{Keys: blob, SigningKeyVersion: version}); err != nil {
		return fmt.Errorf("the keys do not import: %w", err)
	}
	var rec struct {
		PublicKey string `json:"public_key"`
	}
	if err := json.Unmarshal(record, &rec); err != nil || rec.PublicKey == "" {
		return errors.New("the account's public key record has no public_key")
	}
	ok, err := chat.MatchesRegisteredKey(rec.PublicKey)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the keys are not the account's registered X Chat keys")
	}
	return nil
}
