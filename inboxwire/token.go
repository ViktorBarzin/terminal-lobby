package inboxwire

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Token is the signed payload of a reply token (research R3). JSON keys
// are short because it is pasted into every header.
type Token struct {
	Recipient   string `json:"rcpt"`         // OS user the message was delivered to; only this user may reply with it (reply.from-any-own-thread)
	First       string `json:"first"`        // thread on Recipient's T3 the message was delivered to
	FirstInbox  bool   `json:"fi,omitempty"` // First is an Inbox thread (only then may inbox.archives-after-takeover archive it)
	ReplyUser   string `json:"ru"`           // reply address user = the sender
	ReplyThread string `json:"rt"`           // reply address thread = the sending thread (reply.follows-last-speaker)
	ReplyInbox  bool   `json:"ri,omitempty"` // ReplyThread is an Inbox thread on ReplyUser's side; becomes FirstInbox of the token on the answer
	Hop         int    `json:"hop"`          // 1..MaxHops, hop of the message carrying it
}

// ReplyTo is the address a reply with this token goes to.
func (t Token) ReplyTo() Address { return Address{t.ReplyUser, t.ReplyThread} }

// ErrBadToken is the error every failed Verify wraps.
var ErrBadToken = errors.New("inboxwire: reply token is not valid")

// KeySize is the length of the HMAC key in bytes.
const KeySize = 32

// Signer signs and verifies reply tokens with one HMAC-SHA256 key.
type Signer struct{ key []byte }

// NewSigner returns a Signer holding a copy of key, which must be KeySize
// bytes.
func NewSigner(key []byte) (*Signer, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("inboxwire: key is %d bytes, want %d", len(key), KeySize)
	}
	return &Signer{key: bytes.Clone(key)}, nil
}

var b64 = base64.RawURLEncoding

// Sign renders base64url(json(t)) "." base64url(HMAC-SHA256(key, payload)).
// The MAC covers the base64 payload string, so Verify never re-marshals.
func (s *Signer) Sign(t Token) string {
	raw, err := json.Marshal(t)
	if err != nil {
		// Token holds only strings, ints and bools: Marshal cannot fail.
		panic(err)
	}
	payload := b64.EncodeToString(raw)
	return payload + "." + b64.EncodeToString(s.mac(payload))
}

func (s *Signer) mac(payload string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// Verify checks tok's MAC and fields and returns its payload. Only
// surrounding whitespace is trimmed. Every failure wraps ErrBadToken.
func (s *Signer) Verify(tok string) (Token, error) {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) != 2 {
		return Token{}, fmt.Errorf("%w: want payload.mac", ErrBadToken)
	}
	payload, macText := parts[0], parts[1]
	mac, err := b64.DecodeString(macText)
	if err != nil || !hmac.Equal(mac, s.mac(payload)) {
		return Token{}, fmt.Errorf("%w: signature does not match", ErrBadToken)
	}
	raw, err := b64.DecodeString(payload)
	if err != nil {
		return Token{}, fmt.Errorf("%w: payload is not base64url", ErrBadToken)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var t Token
	if err := dec.Decode(&t); err != nil {
		return Token{}, fmt.Errorf("%w: payload: %v", ErrBadToken, err)
	}
	if dec.More() {
		return Token{}, fmt.Errorf("%w: trailing data after payload", ErrBadToken)
	}
	if t.Recipient == "" || t.First == "" || t.ReplyUser == "" || t.ReplyThread == "" {
		return Token{}, fmt.Errorf("%w: missing field", ErrBadToken)
	}
	if t.Hop < 1 || t.Hop > MaxHops {
		return Token{}, fmt.Errorf("%w: hop %d outside 1..%d", ErrBadToken, t.Hop, MaxHops)
	}
	return t, nil
}
