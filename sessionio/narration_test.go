package sessionio

import (
	"encoding/base64"
	"strings"
	"testing"
)

// signature builds a thinking block's signature of the given kind, laid out as
// Claude Code 2.1.353 writes it: a short protobuf head that names the kind
// ("thinking" or "narration"), then opaque bytes.
func signature(kind string) string {
	head := []byte{0x08, 0x04, 0x12, 0xa1, 0x07, 0x0a, 0x11, 0x08, 0x24, 0x18, 0x02, 0x38, 0x01, 0x42, byte(len(kind))}
	b := append(append(head, kind...), 0x12, 0x0c, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c)
	return base64.StdEncoding.EncodeToString(b)
}

// Opus 5.5 writes a short note to the reader between its calls, in the
// reader's language, and stores it as a thinking block of kind narration.
// Claude's Terminal draws it as Claude's words ("● ... · summary") and keeps
// the reasoning folded; the Text view drew it as one more "Thought" among the
// English reasoning (emo, 2026-12-20). It is Claude's words, so it is text.
func TestNarrationIsClaudesWords(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"Weighing the serial port next.","signature":"` + signature("thinking") + `"},` +
		`{"type":"thinking","thinking":"The converter is found; checking its path next.\n","signature":"` + signature("narration") + `"}]},` +
		`"timestamp":"2026-12-20T09:00:00.000Z"}`
	evs := (&Normalizer{}).Line([]byte(line))
	if len(evs) != 2 {
		t.Fatalf("got %d events, want 2: %+v", len(evs), evs)
	}
	if evs[0].Kind != KindThinking || evs[0].Body != "Weighing the serial port next." {
		t.Errorf("reasoning = %s %q, want a thought", evs[0].Kind, evs[0].Body)
	}
	if evs[1].Kind != KindText || strings.TrimSpace(evs[1].Body) != "The converter is found; checking its path next." {
		t.Errorf("narration = %s %q, want Claude's words", evs[1].Kind, evs[1].Body)
	}
}

// The mod forwards the same block, its signature cut to the mod's string cap
// at worst, which keeps the head that names the kind.
func TestModNarrationIsClaudesWords(t *testing.T) {
	fs := NewModSource("s", "", nil)
	fs.Feed(modRow(t, "user", "user", "prompt", []map[string]any{{"type": "text", "text": "check it"}}))
	fs.Feed(modRow(t, "assistant", "assistant", "response", []map[string]any{
		{"type": "thinking", "thinking": "Checking the port.", "signature": signature("narration")},
	}))
	fs.Feed(modRow(t, "assistant", "assistant", "response", []map[string]any{
		{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "ls"}},
	}))
	if got, want := strings.Join(modKinds(fs.Replay(0)), ","), "user,text,tool_use"; got != want {
		t.Fatalf("kinds = %s, want %s", got, want)
	}
}

// A signature that is missing, short or not base64 says nothing: the block
// stays a thought, as before narration was read.
func TestUnreadableSignatureStaysAThought(t *testing.T) {
	for _, sig := range []string{"", "s", "x", "!!not base64!!", signature("thinking")} {
		line := `{"type":"assistant","message":{"role":"assistant","content":[` +
			`{"type":"thinking","thinking":"weighing","signature":"` + sig + `"}]},"timestamp":"2026-12-20T09:00:00.000Z"}`
		evs := (&Normalizer{}).Line([]byte(line))
		if len(evs) != 1 || evs[0].Kind != KindThinking {
			t.Errorf("signature %q: got %+v, want one thought", sig, evs)
		}
	}
}
