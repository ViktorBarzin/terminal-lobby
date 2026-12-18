package inboxwire

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func testSigner(t *testing.T, fill byte) *Signer {
	t.Helper()
	s, err := NewSigner(bytes.Repeat([]byte{fill}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var sampleToken = Token{
	Recipient: "ivan", First: "t-ivan-inbox", FirstInbox: true,
	ReplyUser: "wizard", ReplyThread: "t-wizard", Hop: 2,
}

func TestNewSigner(t *testing.T) {
	t.Run("reply.from-any-own-thread: a key that is not 32 bytes is refused", func(t *testing.T) {
		for _, n := range []int{0, 16, 31, 33} {
			if _, err := NewSigner(make([]byte, n)); err == nil {
				t.Errorf("NewSigner with %d-byte key = nil error", n)
			}
		}
	})
	t.Run("reply.from-any-own-thread: the signer copies its key", func(t *testing.T) {
		key := bytes.Repeat([]byte{1}, KeySize)
		s, err := NewSigner(key)
		if err != nil {
			t.Fatal(err)
		}
		tok := s.Sign(sampleToken)
		key[0] = 9
		if _, err := s.Verify(tok); err != nil {
			t.Fatalf("Verify after caller changed key slice: %v", err)
		}
	})
}

func TestSignVerify(t *testing.T) {
	s := testSigner(t, 1)
	t.Run("reply.from-any-own-thread: Sign then Verify returns the same token", func(t *testing.T) {
		got, err := s.Verify(s.Sign(sampleToken))
		if err != nil || got != sampleToken {
			t.Fatalf("Verify = %+v, %v", got, err)
		}
	})
	t.Run("reply.follows-last-speaker: the token names the sending thread as reply address", func(t *testing.T) {
		got, err := s.Verify(s.Sign(sampleToken))
		if err != nil || got.ReplyTo() != (Address{"wizard", "t-wizard"}) {
			t.Fatalf("ReplyTo = %+v, %v", got.ReplyTo(), err)
		}
	})
	t.Run("reply.from-any-own-thread: surrounding whitespace is trimmed", func(t *testing.T) {
		if _, err := s.Verify("  " + s.Sign(sampleToken) + "\n"); err != nil {
			t.Fatal(err)
		}
	})

	good := s.Sign(sampleToken)
	payload, mac, _ := strings.Cut(good, ".")
	enc := base64.RawURLEncoding
	// resign signs an arbitrary payload with the same key, as a forger
	// holding the key would, to reach the checks after the MAC.
	resign := func(raw string) string {
		p := enc.EncodeToString([]byte(raw))
		m := hmac.New(sha256.New, bytes.Repeat([]byte{1}, KeySize))
		m.Write([]byte(p))
		return p + "." + enc.EncodeToString(m.Sum(nil))
	}
	other := testSigner(t, 2)
	tamperedPayload := enc.EncodeToString(bytes.Replace(mustDecode(t, payload), []byte(`"ivan"`), []byte(`"mallo"`), 1))
	flippedMAC := []byte(mac)
	if flippedMAC[0] == 'A' {
		flippedMAC[0] = 'B'
	} else {
		flippedMAC[0] = 'A'
	}
	hop := func(h int) string { tk := sampleToken; tk.Hop = h; return s.Sign(tk) }
	blank := func(f func(*Token)) string { tk := sampleToken; f(&tk); return s.Sign(tk) }

	bad := []struct{ name, tok string }{
		{"reply.from-any-own-thread: a tampered payload is refused", tamperedPayload + "." + mac},
		{"reply.from-any-own-thread: a tampered MAC is refused", payload + "." + string(flippedMAC)},
		{"reply.from-any-own-thread: a token from another key is refused", other.Sign(sampleToken)},
		{"deliver.header: a token with no dot is refused", payload + mac},
		{"deliver.header: a token with two dots is refused", good + ".x"},
		{"deliver.header: an empty token is refused", ""},
		{"deliver.header: a MAC that is not base64url is refused", payload + ".!!!"},
		{"loop.cap-six: hop 0 is refused", hop(0)},
		{"loop.cap-six: hop 7 is refused", hop(MaxHops + 1)},
		{"deliver.header: an empty recipient is refused", blank(func(tk *Token) { tk.Recipient = "" })},
		{"deliver.header: an empty first thread is refused", blank(func(tk *Token) { tk.First = "" })},
		{"deliver.header: an empty reply user is refused", blank(func(tk *Token) { tk.ReplyUser = "" })},
		{"deliver.header: an empty reply thread is refused", blank(func(tk *Token) { tk.ReplyThread = "" })},
		{"deliver.header: an unknown JSON field is refused even when signed", resign(`{"rcpt":"ivan","first":"f","ru":"w","rt":"t","hop":1,"x":1}`)},
		{"deliver.header: trailing JSON is refused even when signed", resign(`{"rcpt":"ivan","first":"f","ru":"w","rt":"t","hop":1}{}`)},
		{"deliver.header: a payload that is not JSON is refused even when signed", resign(`nope`)},
		{"deliver.header: a backtick-wrapped token is refused", "`" + good + "`"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.Verify(tc.tok); !errors.Is(err, ErrBadToken) {
				t.Fatalf("Verify(%q) = %v, want ErrBadToken", tc.tok, err)
			}
		})
	}
	t.Run("loop.cap-six: hops 1 through 6 verify", func(t *testing.T) {
		for h := 1; h <= MaxHops; h++ {
			if _, err := s.Verify(hop(h)); err != nil {
				t.Fatalf("hop %d: %v", h, err)
			}
		}
	})
}

func mustDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
