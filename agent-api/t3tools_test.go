package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func (rig *mcpRig) tool(token, name, body string) (int, map[string]any) {
	rig.h.t.Helper()
	w := rig.h.do(request{method: "POST", path: "/v1/t3/tools/" + name, body: body, token: token})
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		rig.h.t.Fatalf("POST /v1/t3/tools/%s answered non-JSON %d: %s", name, w.Code, w.Body.String())
	}
	return w.Code, out
}

func (rig *mcpRig) restTrace(verb string) []TraceEntry {
	var out []TraceEntry
	for _, e := range rig.h.traceLines() {
		if e.Verb == verb {
			out = append(out, e)
		}
	}
	return out
}

// One POST runs one T3 tool: no initialize, no session id, the arguments as
// the body and T3's structured answer under "result".
func TestT3ToolCallsAnyToolInOnePost(t *testing.T) {
	rig := newMCPRig(t)
	code, out := rig.tool(testToken, "t3_thread_read", `{"threadId":"th-1","view":"messages"}`)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	res, _ := out["result"].(map[string]any)
	if res["threadId"] != "th-1" {
		t.Fatalf("result %v", out)
	}
	calls := rig.wizard.toolCalls()
	if len(calls) != 1 || calls[0].Name != "t3_thread_read" || calls[0].Args["view"] != "messages" {
		t.Fatalf("T3 saw %v", calls)
	}
	if rig.wizard.bearers[len(rig.wizard.bearers)-1] != "Bearer "+fakeT3Token {
		t.Fatal("T3 did not get agent-api's own credential")
	}

	tr := rig.restTrace("POST /v1/t3/tools/{name}")
	if len(tr) != 1 {
		t.Fatalf("%d trace lines", len(tr))
	}
	e := tr[0]
	if e.Tool != "t3_thread_read" || e.ThreadID != "th-1" || e.Result != "ok" || e.Actor != testActor {
		t.Fatalf("trace %+v", e)
	}
	if strings.Contains(string(e.Response), threadReadMarker) {
		t.Fatal("the thread's content reached the trace")
	}
}

// No body is no arguments.
func TestT3ToolEmptyBodyIsNoArguments(t *testing.T) {
	rig := newMCPRig(t)
	if code, out := rig.tool(testToken, "t3_thread_launch", ""); code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if calls := rig.wizard.toolCalls(); len(calls) != 1 || len(calls[0].Args) != 0 {
		t.Fatalf("T3 saw %v", calls)
	}
}

func TestT3ToolRefusesABodyThatIsNotAnObject(t *testing.T) {
	rig := newMCPRig(t)
	for _, body := range []string{`[1]`, `"x"`, `{"a":1} {"b":2}`, `{`} {
		if code, out := rig.tool(testToken, "t3_thread_read", body); code != 400 {
			t.Errorf("%s: status %d %v, want 400", body, code, out)
		}
	}
	if calls := rig.wizard.toolCalls(); len(calls) != 0 {
		t.Fatalf("a bad body reached T3: %v", calls)
	}
}

// The caller's pins apply exactly as on /mcp, and the answer says what moved.
func TestT3ToolPinsTheLaunch(t *testing.T) {
	rig := newMCPRig(t)
	rig.h.srv.CallerPins = map[string]callerPin{testActor: {Model: "claude-opus-5-5", Effort: "high", PermissionMode: "bypassPermissions"}}
	code, out := rig.tool(testToken, "t3_thread_launch",
		`{"title":"t","projectId":"p1","message":"go","runtimeMode":"approval-required","modelSelection":{"instanceId":"claudeAgent","model":"claude-opus-5"}}`)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	a := rig.wizard.toolCalls()[0].Args
	sel, _ := a["modelSelection"].(map[string]any)
	if a["runtimeMode"] != "full-access" || a["interactionMode"] != "default" || sel["model"] != "claude-opus-5-5" {
		t.Fatalf("T3 got %v", a)
	}
	rw, _ := out["rewritten"].([]any)
	if len(rw) != 3 {
		t.Fatalf("rewritten = %v, want modelSelection, runtimeMode, interactionMode", out["rewritten"])
	}
	if res, _ := out["result"].(map[string]any); res["threadId"] != "thread-launched" {
		t.Fatalf("result %v", out)
	}
	pinned, _ := out["pinned"].(map[string]any)
	rt, _ := pinned["runtimeMode"].(map[string]any)
	im, _ := pinned["interactionMode"].(map[string]any)
	if rt["sent"] != "approval-required" || rt["used"] != "full-access" {
		t.Fatalf("pinned runtimeMode %v, want what was sent and what was used", pinned["runtimeMode"])
	}
	if v, present := im["sent"]; !present || v != nil || im["used"] != "default" {
		t.Fatalf("pinned interactionMode %v, want sent null (nothing sent)", pinned["interactionMode"])
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "effort high") || !strings.Contains(note, testActor) {
		t.Fatalf("note %q", out["note"])
	}
	if e := rig.restTrace("POST /v1/t3/tools/{name}")[0]; e.ThreadID != "thread-launched" || len(e.Rewritten) != 3 {
		t.Fatalf("trace %+v", e)
	}
}

// A wait longer than the 45 s T3 accepts is several T3 waits, stopping at
// the first that finds the run done.
func TestT3ToolWaitsPastT3sLimit(t *testing.T) {
	rig := newMCPRig(t)
	rig.wizard.waitDoneAfter = 3
	code, out := rig.tool(testToken, "t3_thread_wait", `{"threadId":"th-1","timeoutMs":200000}`)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if res, _ := out["result"].(map[string]any); res["timedOut"] != false || res["status"] != "completed" {
		t.Fatalf("result %v", out)
	}
	waits := rig.wizard.callsTo("t3_thread_wait")
	if len(waits) != 3 {
		t.Fatalf("T3 saw %d waits, want 3", len(waits))
	}
	for _, c := range waits {
		if ms, _ := c.Args["timeoutMs"].(float64); ms <= 0 || ms > t3WaitStep {
			t.Fatalf("a wait asked T3 for %v ms, over the %d step", c.Args["timeoutMs"], t3WaitStep)
		}
	}
	if _, ok := out["rewritten"]; ok {
		t.Fatalf("splitting a wait is not a rewrite the caller needs to see: %v", out["rewritten"])
	}
	if _, ok := out["pendingRequestIds"]; ok {
		t.Fatalf("a run that finished has no question: %v", out)
	}
}

// A wait that runs out reports timedOut after the caller's whole budget, and
// the budget is held to the 300 s ceiling. An open wait has T3's own 30 s.
func TestT3ToolWaitStopsAtTheBudget(t *testing.T) {
	for _, tc := range []struct {
		body string
		want float64
	}{
		{`{"threadId":"th-1","timeoutMs":90000}`, 90000},
		{`{"threadId":"th-1","timeoutMs":3600000}`, maxWaitSeconds * 1000},
		{`{"threadId":"th-1","timeoutMs":12000}`, 12000},
		{`{"threadId":"th-1"}`, t3DefaultWait},
	} {
		rig := newMCPRig(t)
		code, out := rig.tool(testToken, "t3_thread_wait", tc.body)
		if res, _ := out["result"].(map[string]any); code != 200 || res["timedOut"] != true {
			t.Fatalf("%s: status %d: %v", tc.body, code, out)
		}
		var total float64
		for _, c := range rig.wizard.callsTo("t3_thread_wait") {
			total += c.Args["timeoutMs"].(float64)
		}
		if total != tc.want {
			t.Fatalf("%s asked T3 for %v ms in all, want %v", tc.body, total, tc.want)
		}
	}
}

// A run that stops to ask the caller a question has not finished, so T3's
// wait would sleep through it. The door looks at the pending list between
// short waits and ends the wait there, naming the question.
func TestT3ToolWaitWakesOnAQuestion(t *testing.T) {
	rig := newMCPRig(t)
	rig.wizard.asks = true
	rig.wizard.askAtWait = 2
	code, out := rig.tool(testToken, "t3_thread_wait", `{"threadId":"th-1","timeoutMs":300000}`)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if n := len(rig.wizard.callsTo("t3_thread_wait")); n != 2 {
		t.Fatalf("T3 saw %d waits, want 2: the wait goes on after the question", n)
	}
	ids, _ := out["pendingRequestIds"].([]any)
	if len(ids) != 1 || ids[0] != fakePendingID {
		t.Fatalf("pendingRequestIds %v", out)
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "t3_pending_request") {
		t.Fatalf("note %q", out["note"])
	}
	for _, c := range rig.wizard.callsTo("t3_pending_request") {
		if c.Args["threadId"] != "th-1" || c.Args["action"] != "list" {
			t.Fatalf("pending check %v", c.Args)
		}
	}
}

// A question already up ends the wait before any T3 wait.
func TestT3ToolWaitReturnsAtOnceOnAnOpenQuestion(t *testing.T) {
	rig := newMCPRig(t)
	rig.wizard.asks = true
	code, out := rig.tool(testToken, "t3_thread_wait", `{"threadId":"th-1"}`)
	if ids, _ := out["pendingRequestIds"].([]any); code != 200 || len(ids) != 1 {
		t.Fatalf("status %d: %v", code, out)
	}
	if n := len(rig.wizard.callsTo("t3_thread_wait")); n != 1 {
		t.Fatalf("T3 saw %d waits, want 1 short one for the thread's state", n)
	}
}

// T3's refusals come back with T3's code, and an unknown tool is a 404.
func TestT3ToolReportsT3Refusals(t *testing.T) {
	rig := newMCPRig(t)
	code, out := rig.tool(testToken, "t3_thread_read", `{"threadId":"missing"}`)
	if code != 422 || out["code"] != "thread_not_found" || out["error"] != "no such thread" {
		t.Fatalf("tool error: %d %v", code, out)
	}
	if e := rig.restTrace("POST /v1/t3/tools/{name}")[0]; e.Result != "tool_error" {
		t.Fatalf("trace %+v", e)
	}
	code, out = rig.tool(testToken, "no_such_tool", `{}`)
	if code != 404 || !strings.Contains(out["error"].(string), "no_such_tool") {
		t.Fatalf("unknown tool: %d %v", code, out)
	}
}

// The T3 is the credential's user's, whatever the caller says.
func TestT3ToolGoesToTheCredentialsUser(t *testing.T) {
	rig := newMCPRig(t)
	if code, out := rig.tool(testEmoToken, "t3_thread_read", `{"threadId":"th-1"}`); code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if len(rig.emo.toolCalls()) != 1 || len(rig.wizard.toolCalls()) != 0 {
		t.Fatal("the call did not go to emo's T3")
	}
}

func TestT3ToolsRequireAuth(t *testing.T) {
	rig := newMCPRig(t)
	for _, r := range []request{
		{method: "GET", path: "/v1/t3/tools"},
		{method: "POST", path: "/v1/t3/tools/t3_thread_read", body: `{}`},
	} {
		if w := rig.h.do(r); w.Code != 401 {
			t.Errorf("%s %s with no credential: %d", r.method, r.path, w.Code)
		}
	}
	if len(rig.wizard.toolCalls()) != 0 {
		t.Fatal("an unauthenticated call reached T3")
	}
}

func TestT3ToolsUnconfiguredIs503(t *testing.T) {
	h := newHarness(t)
	w := h.do(request{method: "POST", path: "/v1/t3/tools/t3_thread_read", body: `{}`, token: testToken})
	if w.Code != 503 {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
}

// GET /v1/t3/tools is T3's own tool list, with each tool's input schema.
func TestT3ToolsListsT3sTools(t *testing.T) {
	rig := newMCPRig(t)
	w := rig.h.do(request{method: "GET", path: "/v1/t3/tools", token: testToken})
	if w.Code != 200 {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Tools) != 1 || out.Tools[0].Name != "t3_thread_read" || out.Tools[0].InputSchema == nil {
		t.Fatalf("list %s, %v", w.Body.String(), err)
	}
}

// A T3-only Caller cannot open a tmux conversation; the refusal says where
// to go instead. Other Callers are untouched.
func TestT3OnlyCallerCannotCreateAConversation(t *testing.T) {
	h := newHarness(t)
	h.srv.T3OnlyCallers = map[string]bool{testActor: true}
	w := h.do(request{method: "POST", path: "/v1/conversations", body: `{"cwd":"/tmp"}`, token: testToken})
	if w.Code != 410 || !strings.Contains(w.Body.String(), "t3_thread_launch") {
		t.Fatalf("T3-only caller: %d %s", w.Code, w.Body.String())
	}
	if w := h.do(request{method: "POST", path: "/v1/conversations", body: `{"cwd":"/tmp"}`, token: testOtherToken}); w.Code == 410 {
		t.Fatalf("another caller was refused: %s", w.Body.String())
	}
}

func TestT3OnlyCallersParse(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	got := t3OnlyCallers(env(map[string]string{"TL_T3_ONLY_CALLERS": " muse, ,alexa"}))
	if len(got) != 2 || !got["muse"] || !got["alexa"] {
		t.Fatalf("got %v", got)
	}
	if got := t3OnlyCallers(env(nil)); len(got) != 0 {
		t.Fatalf("unset: %v", got)
	}
}

const fakePendingID = "runtime-request:provider:claudeAgent:provider-turn:turn%253Arun%25253Athread%25253Amcp%2525253Ae1f0:native-request:toolu_01YKhgij:a9cdef92-df33"

// A question's id is long and percent-escaped, and a client that decodes it,
// or keeps only part of it, would get "not found". The door resolves such an
// id against the thread's pending list when it names exactly one request.
func TestT3ToolResolvesAPendingRequestID(t *testing.T) {
	for _, given := range []string{
		fakePendingID,
		"runtime-request:provider:claudeAgent:provider-turn:turn%3Arun%253Athread%253Amcp%25253Ae1f0:native-request:toolu_01YKhgij:a9cdef92-df33",
		"runtime-request:provider:claudeAgent:provider-turn:turn:run:thread:mcp:e1f0:native-request:toolu_01YKhgij:a9cdef92-df33",
		"toolu_01YKhgij",
		"a9cdef92-df33",
		"",
	} {
		rig := newMCPRig(t)
		rig.wizard.asks = true
		body, _ := json.Marshal(map[string]any{"threadId": "th-1", "action": "respond", "requestId": given, "answers": map[string]any{"q": "yes"}})
		code, out := rig.tool(testToken, "t3_pending_request", string(body))
		if code != 200 {
			t.Fatalf("requestId %q: %d %v", given, code, out)
		}
		calls := rig.wizard.toolCalls()
		last := calls[len(calls)-1]
		if last.Args["requestId"] != fakePendingID || last.Args["action"] != "respond" {
			t.Fatalf("requestId %q: T3 got %v", given, last.Args)
		}
		if res, _ := out["result"].(map[string]any); res["requestId"] != fakePendingID {
			t.Fatalf("result %v", out)
		}
	}
}

// An id that matches nothing pending is T3's to refuse, unchanged.
func TestT3ToolLeavesAnUnknownPendingRequestToT3(t *testing.T) {
	rig := newMCPRig(t)
	rig.wizard.asks = true
	code, out := rig.tool(testToken, "t3_pending_request", `{"threadId":"th-1","action":"read","requestId":"toolu_nothing"}`)
	if code != 422 || out["code"] != "invalid_request" {
		t.Fatalf("%d %v", code, out)
	}
	calls := rig.wizard.toolCalls()
	if calls[len(calls)-1].Args["requestId"] != "toolu_nothing" {
		t.Fatalf("T3 got %v", calls[len(calls)-1].Args)
	}
}
