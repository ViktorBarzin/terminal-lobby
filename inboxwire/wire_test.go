package inboxwire

import (
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// keys returns the JSON object keys of v, sorted.
func keys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func wantKeys(t *testing.T, v any, want ...string) {
	t.Helper()
	sort.Strings(want)
	if got := keys(t, v); !reflect.DeepEqual(got, want) {
		t.Errorf("%T keys %v, want %v", v, got, want)
	}
}

// The field names are the socket contract (contracts/agent-api-inbox-socket.md);
// the homelab CLI decodes them by name.
func TestWireShapesFollowTheContract(t *testing.T) {
	now := time.Date(2026, 12, 21, 14, 2, 0, 0, time.UTC)
	wantKeys(t, Contact{}, "user", "display")
	// owner.last-sender: a send or reply names the T3 thread it came from.
	wantKeys(t, SendRequest{}, "to", "text", "person", "tool", "session", "t3_thread")
	wantKeys(t, ReplyRequest{}, "message", "text", "person", "tool", "session", "t3_thread")
	// send.says-how-to-watch
	wantKeys(t, SendResult{}, "conversation", "message", "hop", "watch", "with_display")
	// list.inbox: a page of conversations, how many more there are, and each
	// conversation's latest messages with its counts.
	wantKeys(t, ListResult{}, "conversations", "more")
	wantKeys(t, ListConversation{}, "id", "with", "with_display", "topic", "unread", "total", "messages")
	wantKeys(t, ListMessage{}, "id", "sender", "created_at", "read_at", "first_line")
	wantKeys(t, ReadRequest{}, "ids", "tool", "session")
	// read.once-per-person: more says how many messages a read left unread.
	wantKeys(t, ReadResult{}, "messages", "more")
	wantKeys(t, Message{Read: &ReadState{At: now}}, "id", "conversation", "topic", "sender", "sender_display", "sender_tool", "recipient", "hop", "by_person", "created_at", "body", "read", "files")
	wantKeys(t, ReadState{}, "at", "tool", "session", "first")
	// store.files-30-days: a live file carries data, an expired one says so.
	wantKeys(t, File{Name: "a", Size: 1, Mime: "text/plain", Data: []byte("x")}, "name", "size", "mime", "data")
	wantKeys(t, File{Name: "a", Size: 1, Mime: "text/plain", Expired: true}, "name", "size", "mime", "expired")
	wantKeys(t, WatchLine{Type: WatchMessage, ID: 1, Conversation: 2, Sender: "a", SenderDisplay: "A", FirstLine: "x"}, "type", "id", "conversation", "sender", "sender_display", "first_line")
	// owner.last-sender, auto.thread-per-conversation: a message line names
	// the recipient's owning T3 thread, whether the recipient has sent in the
	// conversation, and its topic.
	wantKeys(t, WatchLine{Type: WatchMessage, ID: 1, Conversation: 2, Sender: "a", SenderDisplay: "A", FirstLine: "x", OwnerT3Thread: "th", RecipientSent: true, Topic: "t"},
		"type", "id", "conversation", "sender", "sender_display", "first_line", "owner_t3_thread", "recipient_sent", "topic")
	wantKeys(t, WatchLine{Type: WatchHeartbeat}, "type")
	// watch.resume: the first line names the id the watch starts after.
	wantKeys(t, WatchLine{Type: WatchStart, After: 42}, "type", "after")
	wantKeys(t, Refusal{Code: CodeBadRequest, Message: "m"}, "error", "message")
	wantKeys(t, Refusal{Code: CodeRateLimited, Message: "m", RetryAfterS: 3}, "error", "message", "retry_after_s")
}

func TestFileDataIsBase64(t *testing.T) {
	// read.saves-files: file bytes cross as base64 in the read JSON.
	raw, err := json.Marshal(File{Name: "a", Size: 3, Mime: "text/plain", Data: []byte("abc")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"data":"YWJj"`) {
		t.Fatalf("%s", raw)
	}
}

func TestRefusalStatus(t *testing.T) {
	cases := map[Code]int{
		CodeBadRequest:        422,
		CodeNotMember:         403,
		CodeUnknownMember:     422,
		CodeSelf:              422,
		CodeNotFound:          404,
		CodeNotInConversation: 422,
		CodeLoopCap:           422,
		CodeRateLimited:       422,
		CodeTooLarge:          413,
		CodeStoreUnavailable:  503,
	}
	for code, want := range cases {
		if got := code.Status(); got != want {
			t.Errorf("%s: %d, want %d", code, got, want)
		}
	}
	if got := Code("other").Status(); got != http.StatusUnprocessableEntity {
		t.Errorf("unknown code: %d", got)
	}
	r := Refuse(CodeSelf, "to %s", "you")
	if r.Error() != "self: to you" || r.Message != "to you" {
		t.Fatalf("%+v", r)
	}
}

func TestWatchCommand(t *testing.T) {
	// send.says-how-to-watch: the result names the command that watches the
	// conversation from the new message on.
	if got := WatchCommand(7, 42); got != "homelab inbox watch --conversation 7 --after 42" {
		t.Fatalf("%q", got)
	}
}

func TestCheckText(t *testing.T) {
	// send.text-limit: 1 to 100,000 characters, counted as characters.
	for _, empty := range []string{"", " \n\t"} {
		if r := CheckText(empty); r == nil || r.Code != CodeBadRequest {
			t.Fatalf("empty %q: %v", empty, r)
		}
	}
	if r := CheckText(strings.Repeat("é", MaxTextChars)); r != nil {
		t.Fatalf("100,000 two-byte characters refused: %v", r)
	}
	if r := CheckText(strings.Repeat("a", MaxTextChars+1)); r == nil || r.Code != CodeBadRequest {
		t.Fatalf("over the limit: %v", r)
	}
	// Postgres text holds neither invalid UTF-8 nor NUL.
	if r := CheckText("a\x00b"); r == nil || r.Code != CodeBadRequest {
		t.Fatalf("NUL: %v", r)
	}
	if r := CheckText("a\xffb"); r == nil || r.Code != CodeBadRequest {
		t.Fatalf("invalid UTF-8: %v", r)
	}
}

func TestCheckActor(t *testing.T) {
	// ToolLobby: lobby.open-in-panel, lobby.reply-as-person.
	for _, tool := range []Tool{ToolClaude, ToolT3, ToolPi, ToolCodex, ToolTerminal, ToolLobby} {
		if r := CheckActor(tool, "abc-123"); r != nil {
			t.Errorf("%s refused: %v", tool, r)
		}
	}
	if r := CheckActor("vim", ""); r == nil || r.Code != CodeBadRequest {
		t.Errorf("unknown tool: %v", r)
	}
	if r := CheckActor(ToolPi, strings.Repeat("x", MaxSessionBytes+1)); r == nil || r.Code != CodeBadRequest {
		t.Errorf("long session: %v", r)
	}
	if r := CheckActor(ToolPi, "a\x00"); r == nil || r.Code != CodeBadRequest {
		t.Errorf("NUL session: %v", r)
	}
}

func TestFirstLine(t *testing.T) {
	// spec Assumptions: the topic is the first line of the first message, cut
	// to 60 characters.
	if got := Topic("  Does tv still use the old host?\nmore"); got != "Does tv still use the old host?" {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("ж", 70)
	if got := Topic(long); got != strings.Repeat("ж", TopicChars) {
		t.Errorf("%q", got)
	}
	if got := Topic("\n\n  second\n"); got != "second" {
		t.Errorf("blank first lines: %q", got)
	}
	// watch.line-is-notice: the first line, cut with an ellipsis.
	if got := FirstLine(strings.Repeat("a", FirstLineChars+5)); got != strings.Repeat("a", FirstLineChars)+"…" {
		t.Errorf("%q", got)
	}
	if got := FirstLine("short\nrest"); got != "short" {
		t.Errorf("%q", got)
	}
}

func TestCheckFileName(t *testing.T) {
	// data-model.md inbox_file.name: base name only, no "/".
	if r := CheckFileName("screenshot.png"); r != nil {
		t.Fatalf("%v", r)
	}
	for _, bad := range []string{"", ".", "..", "a/b", strings.Repeat("x", MaxFileName+1), "a\x00", "a\xff"} {
		if r := CheckFileName(bad); r == nil || r.Code != CodeBadRequest {
			t.Errorf("%q: %v", bad, r)
		}
	}
}

func TestCheckT3Thread(t *testing.T) {
	t.Run("owner.last-sender: a T3 thread id is empty or a storable id of at most 200 bytes", func(t *testing.T) {
		for _, ok := range []string{"", "thread-1", strings.Repeat("a", MaxSessionBytes)} {
			if ref := CheckT3Thread(ok); ref != nil {
				t.Errorf("%q refused: %v", ok, ref)
			}
		}
		for _, bad := range []string{strings.Repeat("a", MaxSessionBytes+1), "a\x00b", "\xff"} {
			if ref := CheckT3Thread(bad); ref == nil || ref.Code != CodeBadRequest || ref.Message == "" {
				t.Errorf("%q: %v, want bad_request", bad, ref)
			}
		}
	})
}
