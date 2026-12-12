//go:build !(xchat && cgo && (linux || darwin) && (amd64 || arm64))

package xchat

import "encoding/json"

// Available reports whether this build can encrypt and decrypt X Chat messages. The Chat
// XDK is a C library, so it needs cgo on linux or macOS, amd64 or arm64.
func Available() bool { return false }

// NewSession needs the Chat XDK, which this build lacks.
func NewSession(SessionOpts) (Session, error) { return nil, ErrUnavailable }

// UnlockWithPIN needs the Chat XDK, which this build lacks.
func UnlockWithPIN(json.RawMessage, []byte) ([]byte, error) { return nil, ErrUnavailable }

// CheckKeys needs the Chat XDK, which this build lacks.
func CheckKeys([]byte, string, json.RawMessage) error { return ErrUnavailable }

// IsInvalidPIN is always false in this build.
func IsInvalidPIN(error) (bool, int) { return false, -1 }
