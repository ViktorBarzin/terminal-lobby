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
	if e := rig.restTrace("POST /v1/t3/tools/{name}")[0]; e.ThreadID != "thread-launched" || len(e.Rewritten) != 3 {
		t.Fatalf("trace %+v", e)
	}
}

// A wait is held to the same 300 s ceiling.
func TestT3ToolCapsAWait(t *testing.T) {
	rig := newMCPRig(t)
	if code, out := rig.tool(testToken, "t3_thread_wait", `{"threadId":"th-1","timeoutMs":3600000}`); code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if got := rig.wizard.toolCalls()[0].Args["timeoutMs"]; got != float64(maxWaitSeconds*1000) {
		t.Fatalf("T3 got timeoutMs %v", got)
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
