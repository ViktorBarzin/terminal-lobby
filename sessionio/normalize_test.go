package sessionio

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// kinds is a compact view of an event slice, for readable failure messages.
func kinds(evs []Event) []Kind {
	out := make([]Kind, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

func TestNormalizeAssistantTextAndToolPairing(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"},{"type":"tool_use","id":"tu_1","name":"Bash","input":{"command":"ls"}}]},"uuid":"a1","timestamp":"2026-07-19T00:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_1","content":"file.txt","is_error":false}]},"uuid":"a2"}`))...)

	if len(out) != 3 {
		t.Fatalf("want 3 events (text, tool_use, tool_result), got %d: %+v", len(out), out)
	}
	if out[0].Kind != KindText || out[0].Body != "hi" {
		t.Fatalf("event0 = %+v", out[0])
	}
	if out[1].Kind != KindToolUse || out[1].Tool != "Bash" || out[1].ToolID != "tu_1" {
		t.Fatalf("event1 = %+v", out[1])
	}
	if out[2].Kind != KindToolResult || out[2].ToolID != "tu_1" || out[2].Body != "file.txt" || out[2].IsError {
		t.Fatalf("event2 = %+v", out[2])
	}
	// IDs are monotonic within a normalizer.
	if out[0].ID != 1 || out[1].ID != 2 || out[2].ID != 3 {
		t.Fatalf("ids not monotonic: %d %d %d", out[0].ID, out[1].ID, out[2].ID)
	}
}

func TestNormalizeToolResultAsBlockArray(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_9","content":[{"type":"text","text":"blockbody"}],"is_error":true}]}}`))
	if len(out) != 1 || out[0].Body != "blockbody" || !out[0].IsError {
		t.Fatalf("block-array tool_result = %+v", out)
	}
}

// A non-conversation record never becomes conversation. Since 2026-08-16 a few
// of them become session-lifecycle markers instead (see meta), so this asserts
// the part that has to stay true: nothing here is text, a tool call or a turn.
func TestNormalizeSkipsMetaLines(t *testing.T) {
	n := NewNormalizer("demo")
	for _, meta := range []string{
		`{"type":"mode","mode":"default","sessionId":"x"}`,
		`{"type":"permission-mode","permissionMode":"default","sessionId":"x"}`,
		`{"type":"last-prompt","leafUuid":"u","sessionId":"x"}`,
		`{"type":"attachment","attachment":{"type":"file"},"sessionId":"x"}`,
		`{"type":"ai-title","aiTitle":"a name","sessionId":"x"}`,
	} {
		for _, e := range n.Line([]byte(meta)) {
			if e.Kind != KindMeta {
				t.Fatalf("meta %q produced conversation: %+v", meta, e)
			}
		}
	}
	if got := n.Line([]byte(`{"type":"last-prompt","leafUuid":"u"}`)); len(got) != 0 {
		t.Fatalf("a record with nothing to say yields nothing, got %+v", got)
	}
}

func TestNormalizeIgnentsGarbage(t *testing.T) {
	n := NewNormalizer("demo")
	if got := n.Line([]byte(`not json`)); got != nil {
		t.Fatalf("garbage should yield nil, got %+v", got)
	}
}

// --- role, turn structure and timestamps -----------------------------------
//
// The renderer distinguishes the human's prompt from Claude's answer, folds
// finished turns, and stops showing "Working…" once a turn ends. All three read
// fields the normalizer must put on the wire: kind=user, turnId, turn_end, at.

// A typed prompt is the user's, not Claude's: it must arrive as kind "user" so
// the renderer draws a plain bubble instead of interpreting it as markdown.
func TestNormalizeUserPromptIsUserKind(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"![logo](/icons/icon-192.png)"}]},"promptSource":"sdk","uuid":"u1","timestamp":"2026-08-06T10:00:00.000Z"}`))
	if len(out) != 1 {
		t.Fatalf("want 1 event, got %d: %+v", len(out), out)
	}
	if out[0].Kind != KindUser {
		t.Fatalf("user prompt kind = %q, want %q (event=%+v)", out[0].Kind, KindUser, out[0])
	}
	if out[0].Body != "![logo](/icons/icon-192.png)" {
		t.Fatalf("user prompt body = %q, want the raw typed text verbatim", out[0].Body)
	}
}

// A plain-string user message is the same thing in another encoding.
func TestNormalizeUserPromptAsPlainString(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","message":{"role":"user","content":"say ok"},"timestamp":"2026-08-06T10:00:00Z"}`))
	if len(out) != 1 || out[0].Kind != KindUser || out[0].Body != "say ok" {
		t.Fatalf("string-content user prompt = %+v", out)
	}
}

// Assistant prose stays kind "text" — the renderer markdown-renders it.
func TestNormalizeAssistantTextStaysTextKind(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"text","text":"thinking out loud"}]},"timestamp":"2026-08-06T10:00:01Z"}`))
	if len(out) != 1 || out[0].Kind != KindText {
		t.Fatalf("assistant text = %+v, want kind %q", out, KindText)
	}
}

// tool_result rides in on a line typed "user" but is NOT the human speaking:
// it must stay a tool_result and must not open a new turn.
func TestNormalizeToolResultLineIsNotAUserPrompt(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"go"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{"command":"ls"}}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"file.txt"}]},"toolUseResult":{},"timestamp":"2026-08-06T10:00:02Z"}`))...)

	if got := kinds(out); len(got) != 3 || got[2] != KindToolResult {
		t.Fatalf("kinds = %v, want [user tool_use tool_result]", got)
	}
	if out[2].TurnID != out[0].TurnID {
		t.Fatalf("tool_result opened a new turn: %q vs prompt %q", out[2].TurnID, out[0].TurnID)
	}
}

// Skill/system text is injected as a user-typed line with isMeta — it is not a
// prompt and must not split the turn.
func TestNormalizeMetaUserLineIsNotAPrompt(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"real prompt"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"user","isMeta":true,"message":{"role":"user","content":[{"type":"text","text":"Base directory for this skill: /x"}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)

	if len(out) != 2 {
		t.Fatalf("want 2 events, got %d: %+v", len(out), out)
	}
	if out[1].Kind == KindUser {
		t.Fatalf("isMeta line was reported as a user prompt: %+v", out[1])
	}
	if out[1].TurnID != out[0].TurnID {
		t.Fatalf("isMeta line opened a new turn: %q vs %q", out[1].TurnID, out[0].TurnID)
	}
}

// Every event in a turn carries the same non-empty turnId; the next prompt
// starts a new one. Without this the renderer lumps a whole session into one
// synthetic turn that can never settle.
func TestNormalizeAssignsTurnIDAtUserBoundaries(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	for _, ln := range []string{
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"first"}]},"timestamp":"2026-08-06T10:00:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"one"}]},"timestamp":"2026-08-06T10:00:01Z"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"second"}]},"timestamp":"2026-08-06T10:00:02Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"two"}]},"timestamp":"2026-08-06T10:00:03Z"}`,
	} {
		out = append(out, n.Line([]byte(ln))...)
	}
	for _, e := range out {
		if e.TurnID == "" {
			t.Fatalf("event has empty turnId: %+v (all=%+v)", e, out)
		}
	}
	if out[0].TurnID != out[1].TurnID {
		t.Fatalf("prompt and its answer are in different turns: %q vs %q", out[0].TurnID, out[1].TurnID)
	}
	second := out[len(out)-1].TurnID
	if second == out[0].TurnID {
		t.Fatalf("the second prompt reused turn %q; a prompt must start a new turn", second)
	}
}

// A finished turn must announce itself, or the renderer keeps the turn "running"
// forever: no fold row, a permanent "Working…" row, and a composer stuck on Stop.
func TestNormalizeEmitsTurnEndWhenTheTurnEnds(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"say ok"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{}}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)

	for _, e := range out {
		if e.Kind == KindTurnEnd {
			t.Fatalf("turn_end emitted mid-turn (stop_reason=tool_use): %+v", out)
		}
	}

	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"ok"}]},"timestamp":"2026-08-06T10:00:02Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"OK."}]},"timestamp":"2026-08-06T10:00:03Z"}`))...)

	last := out[len(out)-1]
	if last.Kind != KindTurnEnd {
		t.Fatalf("last event = %v, want %q to close the turn (kinds=%v)", last.Kind, KindTurnEnd, kinds(out))
	}
	if last.TurnID != out[0].TurnID {
		t.Fatalf("turn_end carries turn %q, want the turn it closes (%q)", last.TurnID, out[0].TurnID)
	}
	if n := countKind(out, KindTurnEnd); n != 1 {
		t.Fatalf("got %d turn_end events for one turn, want exactly 1 (kinds=%v)", n, kinds(out))
	}
}

// Claude splits one reply across several transcript lines (thinking, then text)
// that all repeat stop_reason=end_turn. That is still one turn ending once.
func TestNormalizeEmitsTurnEndOncePerTurn(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"…"}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"hello"}]},"timestamp":"2026-08-06T10:00:02Z"}`))...)
	if got := countKind(out, KindTurnEnd); got != 1 {
		t.Fatalf("got %d turn_end events across one split reply, want 1 (kinds=%v)", got, kinds(out))
	}
	// …and the whole reply stays in the prompt's turn.
	for _, e := range out {
		if e.TurnID != out[0].TurnID {
			t.Fatalf("split reply spilled into turn %q, want %q (kinds=%v)", e.TurnID, out[0].TurnID, kinds(out))
		}
	}
}

// Work that resumes after a turn ended (a Stop hook continuing the agent) must
// open a fresh turn, otherwise it lands inside a turn already marked settled and
// the renderer shows no working row while Claude is in fact running.
func TestNormalizeContinuationAfterTurnEndOpensANewTurn(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)
	first := out[0].TurnID
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_2","role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_2","name":"Bash","input":{}}]},"timestamp":"2026-08-06T10:00:02Z"}`))...)
	resumed := out[len(out)-1]
	if resumed.TurnID == first {
		t.Fatalf("post-turn_end work stayed in the settled turn %q", first)
	}
	if resumed.TurnID == "" {
		t.Fatalf("post-turn_end work has no turn id: %+v", resumed)
	}
}

// `at` is what turns "Worked · 3 steps" into "Worked for 4s"; without it the
// renderer cannot compute a turn duration at all.
func TestNormalizePopulatesAtFromTimestamp(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"text","text":"hi"}]},"timestamp":"2026-08-06T10:00:03.500Z"}`))
	want := time.Date(2026, 8, 6, 10, 0, 3, 500_000_000, time.UTC).UnixMilli()
	if len(out) != 1 || out[0].At != want {
		t.Fatalf("at = %d, want %d (epoch ms of the line timestamp); event=%+v", out[0].At, want, out)
	}
}

// Every event of a real turn — synthesized turn_end included — carries `at`.
func TestNormalizeEveryEventOfATurnCarriesAt(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	for _, ln := range []string{
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"say ok"}]},"timestamp":"2026-08-06T10:00:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{}}]},"timestamp":"2026-08-06T10:00:01Z"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"ok"}]},"timestamp":"2026-08-06T10:00:02Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"OK."}]},"timestamp":"2026-08-06T10:00:04Z"}`,
	} {
		out = append(out, n.Line([]byte(ln))...)
	}
	for _, e := range out {
		if e.At == 0 {
			t.Fatalf("event without at: %+v (all kinds=%v)", e, kinds(out))
		}
	}
	// First-to-last spread is the turn duration the fold row shows.
	if d := out[len(out)-1].At - out[0].At; d != 4000 {
		t.Fatalf("turn spread = %dms, want 4000", d)
	}
}

// A line with no usable timestamp leaves `at` unset rather than inventing a
// wall-clock one — the normalizer must replay a transcript identically.
func TestNormalizeMissingTimestampLeavesAtUnset(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`))
	if len(out) != 1 || out[0].At != 0 {
		t.Fatalf("timestamp-less line = %+v, want at unset", out)
	}
}

// End-to-end shape of the wire for two complete turns — the exact thing the
// renderer needs to draw a user bubble, fold turn 1, and show no working row.
func TestNormalizeTwoTurnsWireShape(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	for _, ln := range []string{
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"say ok"}]},"timestamp":"2026-08-06T10:00:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{"command":"echo ok"}}]},"timestamp":"2026-08-06T10:00:01Z"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"ok"}]},"timestamp":"2026-08-06T10:00:02Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"OK."}]},"timestamp":"2026-08-06T10:00:03Z"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"again"}]},"timestamp":"2026-08-06T10:00:10Z"}`,
		`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"OK again."}]},"timestamp":"2026-08-06T10:00:12Z"}`,
	} {
		out = append(out, n.Line([]byte(ln))...)
	}
	want := []Kind{
		KindUser, KindToolUse, KindToolResult, KindText, KindTurnEnd,
		KindUser, KindText, KindTurnEnd,
	}
	got := kinds(out)
	if len(got) != len(want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kinds = %v, want %v", got, want)
		}
	}
	t1, t2 := out[0].TurnID, out[5].TurnID
	if t1 == "" || t2 == "" || t1 == t2 {
		t.Fatalf("turn ids = %q / %q, want two distinct non-empty ids", t1, t2)
	}
	for i, e := range out[:5] {
		if e.TurnID != t1 {
			t.Fatalf("event %d (%v) has turn %q, want %q", i, e.Kind, e.TurnID, t1)
		}
	}
	for i, e := range out[5:] {
		if e.TurnID != t2 {
			t.Fatalf("event %d (%v) has turn %q, want %q", i+5, e.Kind, e.TurnID, t2)
		}
	}
}

// --- interrupts -------------------------------------------------------------
//
// Pressing ESC at a permission prompt, or the composer's Stop, makes Claude
// append the interrupt notice to the transcript as a user-ROLE text line:
//
//	{"type":"user","message":{"role":"user","content":[
//	  {"type":"text","text":"[Request interrupted by user for tool use]"}]}}
//
// It carries no isMeta key, so the plain "role==user && has a text block" test
// reads it as the human speaking. That is wrong twice over: it renders the
// notice as the operator's own words in a right-hand bubble, and it OPENS a turn
// that nothing ever closes — the interrupted response stopped at
// stop_reason "tool_use", which endsTurn deliberately treats as a continuation.
// The renderer then shows a permanent "Working…" row and a composer stuck on
// Stop, while tmux already reports the session as idle.

// The interrupt notice belongs to the turn it interrupted, and closes it.
func TestNormalizeInterruptClosesTheInterruptedTurn(t *testing.T) {
	for _, notice := range []string{
		"[Request interrupted by user for tool use]",
		"[Request interrupted by user]",
	} {
		t.Run(notice, func(t *testing.T) {
			n := NewNormalizer("demo")
			var out []Event
			out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"count to 60"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
			out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{}}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)
			turn := out[0].TurnID
			at := len(out)
			out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"`+notice+`"}]},"timestamp":"2026-08-06T10:00:02Z"}`))...)

			produced := out[at:]
			if len(produced) == 0 {
				t.Fatalf("the interrupt line produced no events; the renderer needs one to settle the turn")
			}
			for _, e := range produced {
				if e.Kind == KindUser {
					t.Fatalf("interrupt notice classified as a user prompt: %+v", e)
				}
				if e.TurnID != turn {
					t.Fatalf("interrupt notice landed in turn %q, want the interrupted turn %q (kinds=%v)", e.TurnID, turn, kinds(out))
				}
			}
			if got := countKind(out, KindTurnEnd); got != 1 {
				t.Fatalf("got %d turn_end for the interrupted turn, want exactly 1 (kinds=%v)", got, kinds(out))
			}
			if last := out[len(out)-1]; last.Kind != KindTurnEnd {
				t.Fatalf("last event = %v, want %v to settle the turn (kinds=%v)", last.Kind, KindTurnEnd, kinds(out))
			}
			// The notice itself still reaches the renderer, as a meta line.
			body := ""
			for _, e := range produced {
				if e.Kind == KindState {
					body = e.Body
				}
			}
			if body != notice {
				t.Fatalf("notice body = %q, want %q carried on a %v event (produced=%+v)", body, notice, KindState, produced)
			}
			if got := countKind(produced, KindText); got != 0 {
				t.Fatalf("interrupt notice emitted %d text events; it must not read as assistant prose", got)
			}
		})
	}
}

// The next real prompt after an interrupt still opens its own turn.
func TestNormalizePromptAfterInterruptOpensANewTurn(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"count to 60"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{}}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)
	first := out[0].TurnID
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]},"timestamp":"2026-08-06T10:00:02Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"never mind, say hi"}]},"timestamp":"2026-08-06T10:00:09Z"}`))...)

	next := out[len(out)-1]
	if next.Kind != KindUser {
		t.Fatalf("prompt after an interrupt = %v, want %v (kinds=%v)", next.Kind, KindUser, kinds(out))
	}
	if next.TurnID == first || next.TurnID == "" {
		t.Fatalf("prompt after an interrupt reused turn %q (interrupted turn %q)", next.TurnID, first)
	}
}

// An interrupt whose turn already closed normally must not emit a second
// turn_end — one turn, one settlement.
func TestNormalizeInterruptAfterTurnEndDoesNotDoubleClose(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"timestamp":"2026-08-06T10:00:00Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"hello"}]},"timestamp":"2026-08-06T10:00:01Z"}`))...)
	out = append(out, n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]},"timestamp":"2026-08-06T10:00:02Z"}`))...)

	if got := countKind(out, KindTurnEnd); got != 1 {
		t.Fatalf("got %d turn_end, want 1 (kinds=%v)", got, kinds(out))
	}
	if got := countKind(out, KindUser); got != 1 {
		t.Fatalf("got %d user events, want 1 — the interrupt notice is not a prompt (kinds=%v)", got, kinds(out))
	}
}

func countKind(evs []Event, k Kind) int {
	n := 0
	for _, e := range evs {
		if e.Kind == k {
			n++
		}
	}
	return n
}

// --- interrupts that never reach the transcript ------------------------------
//
// Interrupt AFTER Claude has started streaming and the transcript carries the
// notice above, which settles the turn. Interrupt BEFORE the first token —
// reliably reproducible at ~1.2 s — and Claude writes nothing at all: no
// notice, sometimes not even the prompt line. The transcript is then the only
// settle rule for a turn the transcript will never mention again, so the
// composer sat on "Working…" + Stop forever, surviving a full page reload,
// while tmux already reported @claude_state=done (measured 2026-08-06).
//
// So the cancel path settles the turn itself: session-events knows the
// interrupt landed, and says so on the stream.

// The turn open when the interrupt lands is the turn it settles.
func TestNormalizerInterruptSettlesTheOpenTurn(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"count to 400"}]},"timestamp":"2026-08-06T10:00:00Z"}`))
	turn := out[0].TurnID

	e, ok := n.Interrupt(1786053601000)
	if !ok {
		t.Fatal("an interrupt during an open turn produced no settle event — the composer stays on Stop")
	}
	if e.Kind != KindTurnEnd {
		t.Fatalf("settle event = %v, want %v", e.Kind, KindTurnEnd)
	}
	if e.TurnID != turn {
		t.Fatalf("settle event closes turn %q, want the open turn %q", e.TurnID, turn)
	}
	if e.At != 1786053601000 {
		t.Fatalf("settle event at = %d, want the interrupt's own timestamp", e.At)
	}
}

// A turn that already settled needs nothing: cancelling an idle session must
// not litter the stream.
func TestNormalizerInterruptOnASettledTurnEmitsNothing(t *testing.T) {
	n := NewNormalizer("demo")
	n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"timestamp":"2026-08-06T10:00:00Z"}`))
	n.Line([]byte(`{"type":"assistant","message":{"id":"msg_1","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"hello"}]},"timestamp":"2026-08-06T10:00:01Z"}`))

	if e, ok := n.Interrupt(1786053601000); ok {
		t.Fatalf("settled turn produced a second settle event: %+v", e)
	}
}

// The race the direct settle cannot cover on its own: the transcript is tailed
// on a 200 ms tick, so a prompt written just before the interrupt can be read
// just after it. It opens a turn nobody is working on, and nothing later
// settles it — the same wedge one poll interval later. A prompt older than the
// interrupt is therefore born settled.
func TestNormalizerPromptWrittenBeforeTheInterruptIsBornSettled(t *testing.T) {
	n := NewNormalizer("demo")
	// Nothing open yet: the tail has not seen the prompt line.
	if _, ok := n.Interrupt(mustAt(t, "2026-08-06T10:00:02Z")); ok {
		t.Fatal("nothing was open; the interrupt should have had nothing to settle")
	}

	out := n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"count to 400"}]},"timestamp":"2026-08-06T10:00:01Z"}`))
	if got := kinds(out); len(got) != 2 || got[0] != KindUser || got[1] != KindTurnEnd {
		t.Fatalf("prompt older than the interrupt produced %v, want [user turn_end]", got)
	}
	if out[1].TurnID != out[0].TurnID {
		t.Fatalf("turn_end closes %q, want the prompt's turn %q", out[1].TurnID, out[0].TurnID)
	}
}

// ...and the next real prompt is NOT swallowed by the same watermark.
func TestNormalizerPromptAfterTheInterruptStaysOpen(t *testing.T) {
	n := NewNormalizer("demo")
	n.Interrupt(mustAt(t, "2026-08-06T10:00:02Z"))
	out := n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"PING"}]},"timestamp":"2026-08-06T10:00:03Z"}`))
	if got := kinds(out); len(got) != 1 || got[0] != KindUser {
		t.Fatalf("prompt after the interrupt produced %v, want [user] — it is a live turn", got)
	}
}

func mustAt(t *testing.T, ts string) int64 {
	t.Helper()
	at := parseAt(ts)
	if at == 0 {
		t.Fatalf("bad test timestamp %q", ts)
	}
	return at
}

// ---- what the 2026-08-16 text-view work added to the wire --------------------

func TestNormalizeEmitsThinkingBlocks(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"weighing it up"}]},"uuid":"a1"}`))
	if len(out) != 1 || out[0].Kind != KindThinking || out[0].Body != "weighing it up" {
		t.Fatalf("thinking = %+v", out)
	}
}

func TestNormalizeCarriesTheStructuredToolResult(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_1","content":"out"}]},"toolUseResult":{"stdout":"out","stderr":"boom","interrupted":false}}`))
	if len(out) != 1 || out[0].Kind != KindToolResult {
		t.Fatalf("want one tool_result, got %+v", out)
	}
	if string(out[0].Result) != `{"stdout":"out","stderr":"boom","interrupted":false}` {
		t.Fatalf("result not carried: %s", out[0].Result)
	}
	if out[0].Truncated {
		t.Fatal("a small result must not be marked truncated")
	}
}

func TestNormalizeCapsAnOversizedResult(t *testing.T) {
	big := strings.Repeat("x", MaxInlineResult*2)
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_1","content":"` + big + `"}]},"toolUseResult":{"stdout":"` + big + `"}}`))
	if len(out) != 1 {
		t.Fatalf("want one event, got %d", len(out))
	}
	e := out[0]
	if !e.Truncated {
		t.Fatal("an oversized result must be marked truncated")
	}
	if len(e.Body) > MaxInlineResult+64 {
		t.Fatalf("body not capped: %d bytes", len(e.Body))
	}
	// The structured result is PRUNED rather than dropped (see pruneResult):
	// whatever survives must still be valid JSON and under the cap.
	if len(e.Result) > MaxInlineResult {
		t.Fatalf("pruned result is still oversized: %d bytes", len(e.Result))
	}
	if len(e.Result) > 0 {
		var any map[string]json.RawMessage
		if err := json.Unmarshal(e.Result, &any); err != nil {
			t.Fatalf("pruned result is not valid JSON: %v", err)
		}
	}
}

func TestNormalizeCarriesUsageOnTurnEnd(t *testing.T) {
	n := NewNormalizer("demo")
	n.Line([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"go"}]}}`))
	out := n.Line([]byte(`{"type":"assistant","message":{"role":"assistant","id":"m1","stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":3},"content":[{"type":"text","text":"done"}]}}`))
	var end *Event
	for i := range out {
		if out[i].Kind == KindTurnEnd {
			end = &out[i]
		}
	}
	if end == nil {
		t.Fatalf("no turn_end in %v", kinds(out))
	}
	if string(end.Usage) != `{"input_tokens":7,"output_tokens":3}` {
		t.Fatalf("usage not carried: %s", end.Usage)
	}
}

func TestNormalizeMarksSidechainWork(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"subagent says"}]}}`))
	if len(out) != 1 || !out[0].Sidechain {
		t.Fatalf("sidechain not marked: %+v", out)
	}
}

// Two subagents running at once interleave their records, and the renderer
// can only nest each one under its own call if every event says whose it is.
// A main-thread record names no agent, whatever keys it carries.
func TestNormalizeNamesTheAgentOfSidechainWork(t *testing.T) {
	cases := []struct {
		name string
		line string
		want string
	}{
		{
			"a subagent's text",
			`{"type":"assistant","isSidechain":true,"agentId":"a1b2","message":{"role":"assistant","content":[{"type":"text","text":"sub"}]}}`,
			"a1b2",
		},
		{
			"a subagent's tool call",
			`{"type":"assistant","isSidechain":true,"agentId":"c3d4","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu_s","name":"Read","input":{}}]}}`,
			"c3d4",
		},
		{
			"a sidechain record without the key",
			`{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"old"}]}}`,
			"",
		},
		{
			"the main thread",
			`{"type":"assistant","agentId":"a1b2","message":{"role":"assistant","content":[{"type":"text","text":"main"}]}}`,
			"",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := NewNormalizer("demo").Line([]byte(c.line))
			if len(out) != 1 {
				t.Fatalf("want one event, got %v", kinds(out))
			}
			if out[0].AgentID != c.want {
				t.Fatalf("agentId = %q, want %q", out[0].AgentID, c.want)
			}
		})
	}
}

func TestNormalizeEmitsLifecycleMeta(t *testing.T) {
	cases := []struct {
		name string
		line string
		want Meta
		body string
	}{
		{"mode", `{"type":"mode","mode":"normal"}`, MetaMode, "normal"},
		{"permission mode", `{"type":"permission-mode","permissionMode":"bypassPermissions"}`, MetaPermissionMode, "bypassPermissions"},
		{"queued prompt", `{"type":"queue-operation","operation":"enqueue","content":"and also this"}`, MetaQueued, "and also this"},
		{"hook error", `{"type":"system","subtype":"stop_hook_summary","hookErrors":["auto-learn.py exited 1"]}`, MetaHookError, `["auto-learn.py exited 1"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := NewNormalizer("demo")
			out := n.Line([]byte(tc.line))
			if len(out) != 1 || out[0].Kind != KindMeta || out[0].Meta != tc.want || out[0].Body != tc.body {
				t.Fatalf("got %+v", out)
			}
		})
	}
}

func TestNormalizeDropsQuietSystemRecords(t *testing.T) {
	n := NewNormalizer("demo")
	if out := n.Line([]byte(`{"type":"system","subtype":"stop_hook_summary","hookErrors":[]}`)); len(out) != 0 {
		t.Fatalf("a system record with no hook errors says nothing: %+v", out)
	}
	// A dequeue used to be dropped here, on the reasoning that only an enqueue
	// is news. It is the OPPOSITE of quiet: it is the only thing that tells a
	// client the prompt left the queue, and dropping it is why a session with
	// an empty queue showed three prompts waiting (see queue_test.go).
	if out := n.Line([]byte(`{"type":"queue-operation","operation":"dequeue"}`)); len(out) != 1 ||
		out[0].Meta != MetaDequeued {
		t.Fatalf("a dequeue is how the queue shrinks: %+v", out)
	}
	// An operation nobody has seen before still says nothing.
	if out := n.Line([]byte(`{"type":"queue-operation","operation":"reorder","content":"x"}`)); len(out) != 0 {
		t.Fatalf("an unknown queue operation is not news: %+v", out)
	}
}

// A compaction boundary is a user-role record, so the prompt test claims it and
// it renders as an enormous thing the operator never typed.
func TestNormalizeCompactSummaryIsMetaNotAPrompt(t *testing.T) {
	n := NewNormalizer("demo")
	out := n.Line([]byte(`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":[{"type":"text","text":"This session is being continued from…"}]}}`))
	if len(out) != 1 || out[0].Kind != KindMeta || out[0].Meta != MetaCompact {
		t.Fatalf("compact boundary = %+v", out)
	}
	if n.turnID != "" {
		t.Fatalf("a compaction boundary must not open a turn, got %q", n.turnID)
	}
}

// A tool result is pruned to what a reader needs before it is judged oversized.
// Measured across the six most recent transcripts: 209 edit results carried a
// structuredPatch, 54 of them exceeded MaxInlineResult — and dropping those
// whole took the diff with them, which is the one part worth rendering. The
// bulk is `originalFile` (the entire file before the change), not the patch.
func TestNormalizeKeepsTheDiffWhenTheResultIsOversized(t *testing.T) {
	huge := strings.Repeat("z", MaxInlineResult*2)
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_1","content":"ok"}]},` +
		`"toolUseResult":{"filePath":"/x/a.go","structuredPatch":[{"oldStart":1,"newStart":1,"lines":["-a","+b"]}],` +
		`"originalFile":"` + huge + `","content":"` + huge + `"}}`
	n := NewNormalizer("demo")
	out := n.Line([]byte(line))
	if len(out) != 1 {
		t.Fatalf("want one event, got %d", len(out))
	}
	e := out[0]
	if !e.Truncated {
		t.Fatal("a pruned result must still be marked truncated")
	}
	if len(e.Result) == 0 {
		t.Fatal("the structured result was dropped rather than pruned")
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(e.Result, &got); err != nil {
		t.Fatalf("pruned result is not valid JSON: %v", err)
	}
	if _, ok := got["structuredPatch"]; !ok {
		t.Fatal("the diff did not survive pruning")
	}
	if _, ok := got["filePath"]; !ok {
		t.Fatal("the path did not survive pruning")
	}
	if _, ok := got["originalFile"]; ok {
		t.Fatal("originalFile is the bulk; it must not survive")
	}
	if len(e.Result) > MaxInlineResult {
		t.Fatalf("pruned result is still oversized: %d bytes", len(e.Result))
	}
}

func TestNormalizeKeepsTheHeadOfAnOversizedCommandOutput(t *testing.T) {
	huge := strings.Repeat("q", MaxInlineResult*3)
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_1","content":"x"}]},` +
		`"toolUseResult":{"stdout":"` + huge + `","stderr":"boom","interrupted":false}}`
	n := NewNormalizer("demo")
	e := n.Line([]byte(line))[0]
	if len(e.Result) == 0 {
		t.Fatal("an oversized command result should keep its head, not vanish")
	}
	var got struct {
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	if err := json.Unmarshal(e.Result, &got); err != nil {
		t.Fatalf("pruned result is not valid JSON: %v", err)
	}
	if got.Stderr != "boom" {
		t.Fatalf("stderr lost: %q", got.Stderr)
	}
	if len(got.Stdout) == 0 || len(got.Stdout) > MaxInlineResult {
		t.Fatalf("stdout head is %d bytes", len(got.Stdout))
	}
}

// A patch that is itself enormous has nothing left to prune.
func TestNormalizeDropsAResultThatCannotBePrunedSmallEnough(t *testing.T) {
	lines := make([]string, 4000)
	for i := range lines {
		lines[i] = `"+a line of a very large patch"`
	}
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_1","content":"x"}]},` +
		`"toolUseResult":{"structuredPatch":[{"lines":[` + strings.Join(lines, ",") + `]}]}}`
	n := NewNormalizer("demo")
	e := n.Line([]byte(line))[0]
	if len(e.Result) != 0 {
		t.Fatalf("want the result dropped, got %d bytes", len(e.Result))
	}
	if !e.Truncated {
		t.Fatal("dropping must be reported")
	}
}

// The conversation the plan approval's clear context starts opens with a user
// record the CLI wrote, not the reader: "Implement the following plan: …" and
// the plan, with the plan itself in planContent and origin {kind:
// "auto-continuation"} (CLI 2.1.281, measured 2026-09-24). The Text view draws
// it as a marker and a plan row rather than as a long message the reader never
// typed, so the event carries both, and Body keeps the whole text for a client
// from before the marker. The capture is the real record.
func TestNormalizeMarksTheConversationAPlanStarted(t *testing.T) {
	raw, err := os.ReadFile("testdata/plan-continuation.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	line := strings.SplitN(string(raw), "\n", 2)[0]
	out := NewNormalizer("demo").Line([]byte(line))
	if len(out) != 1 || out[0].Kind != KindUser {
		t.Fatalf("want one user event, got %+v", out)
	}
	e := out[0]
	if e.Origin != OriginAutoContinuation {
		t.Errorf("origin = %q, want %q", e.Origin, OriginAutoContinuation)
	}
	if !strings.HasPrefix(e.Plan, "# Create hello.txt\n\n## Context") || strings.Contains(e.Plan, "Implement the following plan") {
		t.Errorf("plan = %q, want planContent", e.Plan)
	}
	if !strings.HasPrefix(e.Body, "Implement the following plan:") || !strings.Contains(e.Body, "read the full transcript at:") {
		t.Errorf("body = %q, want the whole text", e.Body)
	}
	var wire map[string]any
	if err := json.Unmarshal(e.JSON(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire["origin"] != "auto-continuation" || wire["plan"] != e.Plan {
		t.Errorf("wire = %v", wire)
	}
}

// Only that record. A prompt the reader typed carries origin {kind: "human"}
// on this CLI, and neither field goes on its event.
func TestNormalizeLeavesATypedPromptWithoutAnOrigin(t *testing.T) {
	out := NewNormalizer("demo").Line([]byte(`{"type":"user","message":{"role":"user","content":"say ok"},` +
		`"origin":{"kind":"human"},"timestamp":"2026-09-24T07:20:00Z"}`))
	if len(out) != 1 || out[0].Origin != "" || out[0].Plan != "" {
		t.Fatalf("got %+v", out)
	}
	if b := string(out[0].JSON()); strings.Contains(b, "origin") || strings.Contains(b, "plan") {
		t.Errorf("wire = %s", b)
	}
}

// An origin in a shape the CLI has not used is ignored rather than losing the
// record: a string there must not make the line undecodable.
func TestNormalizeSurvivesAnOriginOfAnotherShape(t *testing.T) {
	out := NewNormalizer("demo").Line([]byte(`{"type":"user","message":{"role":"user","content":"say ok"},` +
		`"origin":"somewhere","timestamp":"2026-09-24T07:20:00Z"}`))
	if len(out) != 1 || out[0].Body != "say ok" || out[0].Origin != "" {
		t.Fatalf("got %+v", out)
	}
}

// A subagent finishing while the main thread is still working writes an
// end_turn of its own. Read as the main thread's, it settled the main turn, and
// the main thread's next record opened another one, so the working row went
// away and came back. A sidechain record never moves a main-thread turn.
func TestNormalizeSidechainNeverMovesTheMainTurn(t *testing.T) {
	n := NewNormalizer("demo")
	var out []Event
	for _, l := range []string{
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"go"}]}}`,
		`{"type":"assistant","message":{"id":"m1","role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_a","name":"Agent","input":{"prompt":"look"}}]}}`,
		`{"type":"user","isSidechain":true,"agentId":"a1","message":{"role":"user","content":[{"type":"text","text":"look"}]}}`,
		`{"type":"assistant","isSidechain":true,"agentId":"a1","message":{"id":"s1","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"seen"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_a","content":"seen"}]}}`,
		`{"type":"assistant","message":{"id":"m2","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`,
	} {
		out = append(out, n.Line([]byte(l))...)
	}
	ends := 0
	for _, e := range out {
		if e.TurnID != "t1" {
			t.Errorf("%s (sidechain=%v) in turn %q, want t1", e.Kind, e.Sidechain, e.TurnID)
		}
		if e.Kind == KindTurnEnd {
			ends++
		}
	}
	if ends != 1 || out[len(out)-1].Kind != KindTurnEnd {
		t.Fatalf("want exactly one turn_end, last; got %v", kinds(out))
	}
}

// Each prompt read from the transcript file carries the source its origin
// records, on the wire as "source"; a prompt with no origin carries none.
func TestNormalizePromptSource_source_text_view_terminal_from_history(t *testing.T) {
	for _, c := range []struct{ id, origin, want string }{
		{"source.text-view", `,"origin":{"kind":"plugin","name":"terminal-lobby","asUser":true}`, SourceTextView},
		{"source.terminal", `,"origin":{"kind":"human"}`, SourceTerminal},
		{"source.terminal", `,"origin":{"kind":"composer"}`, SourceTerminal},
		{"source.none-otherwise", ``, ""},
		{"source.none-otherwise", `,"origin":{"kind":"bridge"}`, ""},
	} {
		t.Run(c.id+c.origin, func(t *testing.T) {
			line := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"fix the light rule"}]}` + c.origin + `,"uuid":"u1","timestamp":"2026-12-27T10:00:00.000Z"}`
			out := NewNormalizer("demo").Line([]byte(line))
			if len(out) != 1 || out[0].Kind != KindUser {
				t.Fatalf("want one user event, got %+v", out)
			}
			if out[0].Source != c.want {
				t.Errorf("source = %q, want %q", out[0].Source, c.want)
			}
			var wire map[string]any
			if err := json.Unmarshal(out[0].JSON(), &wire); err != nil {
				t.Fatal(err)
			}
			if got, ok := wire["source"]; c.want == "" && ok || c.want != "" && got != c.want {
				t.Errorf("wire source = %v (present %v), want %q", got, ok, c.want)
			}
		})
	}
}

// A prompt typed into the pane in September may have been the lobby typing a
// Text view prompt, so the transcript's human mark gives it no source.
func TestNormalizeHumanPromptBeforeTheModHasNoSource_source_none_before_mod(t *testing.T) {
	line := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"fix the light rule"}]},"origin":{"kind":"human"},"uuid":"u1","timestamp":"2026-09-21T10:00:00.000Z"}`
	out := NewNormalizer("demo").Line([]byte(line))
	if len(out) != 1 || out[0].Kind != KindUser {
		t.Fatalf("want one user event, got %+v", out)
	}
	if out[0].Source != "" {
		t.Errorf("source = %q, want none", out[0].Source)
	}
}

// A subagent's prompt, a meta line and a steer are not a prompt the person
// sent, so none carries a source even when its record has an origin.
func TestNormalizeNonPromptsHaveNoSource_source_none_otherwise(t *testing.T) {
	for _, c := range []struct {
		name string
		n    *Normalizer
		line string
	}{
		{"sidechain", NewNormalizer("demo"), `{"type":"user","isSidechain":true,"agentId":"a1","message":{"role":"user","content":[{"type":"text","text":"do it"}]},"origin":{"kind":"human"},"uuid":"u1"}`},
		{"meta", NewNormalizer("demo"), `{"type":"user","isMeta":true,"message":{"role":"user","content":[{"type":"text","text":"skill text"}]},"origin":{"kind":"plugin","name":"terminal-lobby","asUser":true},"uuid":"u2"}`},
		{"steer", NewAgentNormalizer("demo"), `{"isSidechain":true,"agentId":"atm-1","type":"user","message":{"role":"user","content":"<teammate-message teammate_id=\"team-lead\" summary=\"The person watching this session in the lobby says:\">\nThe person watching this session in the lobby says:\n\nrun echo WOKEN.\n</teammate-message>"},"origin":{"kind":"human"},"uuid":"u3"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := c.n.Line([]byte(c.line))
			if len(out) == 0 {
				t.Fatal("want the line rendered, got nothing")
			}
			for _, e := range out {
				if e.Source != "" {
					t.Errorf("%s event %+v carries source %q", e.Kind, e, e.Source)
				}
			}
		})
	}
}
