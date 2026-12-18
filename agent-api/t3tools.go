package main

// /v1/t3/tools: T3's tools as plain REST, for a caller that is not an MCP
// client.
//
// /mcp gives a caller every T3 tool, but only through MCP's handshake:
// initialize, a session id on every message, notifications/initialized, a
// re-initialize on 404. A caller that writes its own HTTP connector (Muse)
// has to build all of that before its first call. Here each call is one
// POST: the tool's name in the path, its arguments as the body, T3's
// structured answer under "result". agent-api keeps the MCP session itself
// (t3client.Call).
//
// The two doors reach the same T3 with the same rules: the credential's OS
// user picks the T3, the caller's pins and the wait cap apply through the
// same rewriteToolArgs, and the trace records the same fields.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"terminal-lobby/t3client"
)

// t3ToolNameRe bounds the name a caller puts in the path. It is T3's own
// naming (t3_thread_read, pull_request_read, schedule_task) and keeps the
// metric's tool label to names of that shape.
var t3ToolNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// t3ListTimeout bounds GET /v1/t3/tools: T3 answers it from memory.
const t3ListTimeout = 30 * time.Second

// t3CallResult is a successful tool call's answer.
type t3CallResult struct {
	// Result is T3's structuredContent, or the tool's text when it sent
	// none.
	Result json.RawMessage `json:"result"`
	// Rewritten names the arguments agent-api changed before T3 saw them:
	// a pinned model or mode, or a wait held to the ceiling.
	Rewritten []string `json:"rewritten,omitempty"`
	// Pinned shows, for each argument a pin replaced, what the caller sent
	// (null when it sent nothing) and what T3 got, so a value the caller
	// asked for and lost is told apart from a default filled in.
	Pinned map[string]pinnedArg `json:"pinned,omitempty"`
	// PendingRequestIDs, on a t3_thread_wait, are the questions the run
	// stopped to ask: the wait ended on them, not on the run's end.
	PendingRequestIDs []string `json:"pendingRequestIds,omitempty"`
	// Note says in words why Pinned or PendingRequestIDs is there.
	Note string `json:"note,omitempty"`
}

type pinnedArg struct {
	Sent any `json:"sent"`
	Used any `json:"used"`
}

// pinnableArgs are the top-level arguments a pin can replace
// (rewriteToolArgs). Nested ones, create_threads' threads[i], are named in
// Rewritten only.
var pinnableArgs = []string{"modelSelection", "runtimeMode", "interactionMode", "target"}

// t3DefaultWait is T3's own wait when the caller names none.
const t3DefaultWait = 30000

// t3WaitStep is one T3 wait inside a wait asked of this door, well under
// the 45 s T3 accepts (v0.1.16: "max 45000"). Between steps the door looks
// for a question, which T3's wait does not return on, so a question ends
// the caller's wait at most this late.
const t3WaitStep = 5000

// t3PeekWait is the T3 wait that reads a thread's state when a question is
// already up.
const t3PeekWait = 100

func (s *Server) t3Ready(c *call) error {
	switch {
	case c.id.OSUser == "":
		return forbidden("this credential names no OS user")
	case s.T3 == nil:
		return &apiError{Status: http.StatusServiceUnavailable, Msg: "the T3 pass-through is not configured on this box"}
	}
	return nil
}

// listT3Tools answers GET /v1/t3/tools with T3's tools/list result.
func (s *Server) listT3Tools(c *call) (any, error) {
	if err := s.t3Ready(c); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), t3ListTimeout)
	defer cancel()
	out, err := s.T3.ListTools(ctx, c.id.OSUser, c.r.URL.Query().Get("cursor"))
	if err != nil {
		return nil, t3CallError(c, err)
	}
	c.result = "ok"
	c.traceResponse = map[string]int{"bytes": len(out)}
	return out, nil
}

// callT3Tool answers POST /v1/t3/tools/{name}.
func (s *Server) callT3Tool(c *call) (any, error) {
	name := c.r.PathValue("name")
	c.tool = name
	if !t3ToolNameRe.MatchString(name) {
		return nil, badRequest("%q is not a T3 tool name; GET /v1/t3/tools lists them", name)
	}
	args, err := toolArgs(c.body)
	if err != nil {
		return nil, err
	}
	if id, ok := args["threadId"].(string); ok {
		c.threadID = id
	}
	if err := s.t3Ready(c); err != nil {
		return nil, err
	}

	var pin *callerPin
	if p, ok := s.CallerPins[c.id.Header]; ok {
		p = resolveMCPPin(p, s.Models)
		pin = &p
	}
	sent := map[string]any{}
	for _, k := range pinnableArgs {
		sent[k] = args[k]
	}
	c.rewritten = rewriteToolArgs(name, args, pin, maxWaitSeconds*1000)
	var pinned map[string]pinnedArg
	for _, k := range c.rewritten {
		if _, top := sent[k]; top {
			if pinned == nil {
				pinned = map[string]pinnedArg{}
			}
			pinned[k] = pinnedArg{Sent: sent[k], Used: args[k]}
		}
	}

	ctx, cancel := context.WithTimeout(c.r.Context(), mcpForwardTimeout)
	defer cancel()
	if name == "t3_pending_request" && s.resolvePendingRequest(ctx, c.id.OSUser, args) {
		c.rewritten = append(c.rewritten, "requestId")
	}
	var (
		out     json.RawMessage
		pending []string
	)
	if name == "t3_thread_wait" {
		out, pending, err = s.waitT3(ctx, c.id.OSUser, args)
	} else {
		out, err = s.T3.Call(ctx, c.id.OSUser, name, args)
	}
	if err != nil {
		return nil, t3CallError(c, err)
	}
	c.result = "ok"
	if c.threadID == "" {
		var r struct {
			ThreadID string `json:"threadId"`
		}
		if json.Unmarshal(out, &r) == nil {
			c.threadID = r.ThreadID
		}
	}
	// A t3_thread_read page runs to megabytes, and it is the thread's
	// words: the trace keeps the size, as /mcp's does.
	c.traceResponse = map[string]any{"bytes": len(out), "rewritten": c.rewritten}
	res := t3CallResult{Result: out, Rewritten: c.rewritten, Pinned: pinned, PendingRequestIDs: pending}
	if pinned != nil {
		res.Note = pinNote(c.id.Header, *pin)
	}
	if pending != nil {
		res.Note = "The run is waiting on a question, so the wait ended before the run did. " +
			"Read it with t3_pending_request action read, answer it with action respond, then wait again."
	}
	return res, nil
}

// resolvePendingRequest gives t3_pending_request's read and respond the id
// T3 means when the caller's is not one T3 has. A question's id is long and
// percent-escaped twice over, and Muse's client decoded it once on the way
// back (2026-12-18), which T3 answers "not found". So an id that is not in
// the thread's pending list is matched against it: the same id once every
// escape is decoded, or a piece of it at least 8 long (the toolu_ id, the
// trailing UUID), or none at all. Exactly one match replaces the caller's
// id, and the call reports true; otherwise the call goes to T3 unchanged and
// T3 says what is wrong.
func (s *Server) resolvePendingRequest(ctx context.Context, user string, args map[string]any) bool {
	action, _ := args["action"].(string)
	threadID, _ := args["threadId"].(string)
	if (action != "read" && action != "respond") || threadID == "" {
		return false
	}
	given, _ := args["requestId"].(string)
	var match []string
	for _, id := range s.pendingRequests(ctx, user, threadID) {
		switch {
		case id == given:
			return false
		case given == "",
			unescapeAll(id) == unescapeAll(given),
			len(given) >= 8 && strings.Contains(id, given):
			match = append(match, id)
		}
	}
	if len(match) != 1 {
		return false
	}
	args["requestId"] = match[0]
	return true
}

// unescapeAll decodes percent-escapes until nothing changes.
func unescapeAll(v string) string {
	for range 8 {
		d, err := url.PathUnescape(v)
		if err != nil || d == v {
			return v
		}
		v = d
	}
	return v
}

// pinNote says what this box forces on the caller.
func pinNote(caller string, p callerPin) string {
	var parts []string
	if p.Model != "" {
		parts = append(parts, "model "+p.Model)
	}
	if p.Effort != "" {
		parts = append(parts, "effort "+p.Effort)
	}
	if p.PermissionMode != "" {
		parts = append(parts, "permission mode "+p.PermissionMode)
	}
	return fmt.Sprintf("This box pins %s's threads to %s, the box defaults its owner chose. "+
		"Values you send for these are replaced, not refused.", caller, strings.Join(parts, ", "))
}

// waitT3 runs t3_thread_wait for the caller's timeoutMs (T3's 30 s when
// none), which may be longer than the 45 s T3 accepts in one call. It waits
// in steps of t3WaitStep and stops at the first answer that has not timed
// out. Before each step it lists the thread's pending questions: T3's wait
// sleeps through a run that stopped to ask one, so a question ends the wait
// and is returned with T3's last answer.
func (s *Server) waitT3(ctx context.Context, user string, args map[string]any) (json.RawMessage, []string, error) {
	budget := int64(t3DefaultWait)
	if n, ok := args["timeoutMs"].(json.Number); ok {
		v, err := n.Int64()
		if err != nil || v <= 0 {
			// T3 says what is wrong with it.
			out, err := s.T3.Call(ctx, user, "t3_thread_wait", args)
			return out, nil, err
		}
		budget = v
	}
	threadID, _ := args["threadId"].(string)
	var out json.RawMessage
	for {
		if pending := s.pendingRequests(ctx, user, threadID); len(pending) > 0 {
			if out == nil {
				args["timeoutMs"] = t3PeekWait
				o, err := s.T3.Call(ctx, user, "t3_thread_wait", args)
				if err != nil {
					return nil, nil, err
				}
				out = o
			}
			return out, pending, nil
		}
		step := min(budget, t3WaitStep)
		args["timeoutMs"] = step
		o, err := s.T3.Call(ctx, user, "t3_thread_wait", args)
		if err != nil {
			return nil, nil, err
		}
		out = o
		budget -= step
		var r struct {
			TimedOut bool `json:"timedOut"`
		}
		if json.Unmarshal(out, &r) != nil || !r.TimedOut || budget <= 0 {
			return out, nil, nil
		}
	}
}

// pendingRequests lists a thread's open questions. A failed list is no
// question: the wait goes on, and T3's wait reports a real fault.
func (s *Server) pendingRequests(ctx context.Context, user, threadID string) []string {
	if threadID == "" {
		return nil
	}
	out, err := s.T3.Call(ctx, user, "t3_pending_request", map[string]any{"threadId": threadID, "action": "list"})
	if err != nil {
		return nil
	}
	var list struct {
		RequestIDs []string `json:"requestIds"`
	}
	if json.Unmarshal(out, &list) != nil {
		return nil
	}
	return list.RequestIDs
}

// toolArgs reads the body as the tool's arguments: one JSON object, or
// nothing for none. Numbers keep their written form.
func toolArgs(body []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var a map[string]any
	if err := dec.Decode(&a); err != nil {
		return nil, badRequest("the body is the tool's arguments, one JSON object: %v", err)
	}
	if dec.More() {
		return nil, badRequest("the body is the tool's arguments, one JSON object: found more than one")
	}
	if a == nil {
		a = map[string]any{}
	}
	return a, nil
}

// t3CallError turns a t3client error into the refusal the caller sees, and
// records how the call ended. T3's own refusals keep T3's words and code;
// agent-api's failures say whose they are.
func t3CallError(c *call, err error) error {
	var (
		te *t3client.ToolError
		re *t3client.RPCError
	)
	switch {
	case errors.As(err, &te):
		c.result = "tool_error"
		msg := te.Message
		if msg == "" {
			msg = te.Code
		}
		return &apiError{Status: http.StatusUnprocessableEntity, Msg: msg, Code: te.Code}
	case errors.As(err, &re):
		c.result = "rpc_error"
		if strings.Contains(strings.ToLower(re.Message), "not found") {
			return &apiError{Status: http.StatusNotFound,
				Msg: fmt.Sprintf("%s (GET /v1/t3/tools lists the tools)", re.Message)}
		}
		return &apiError{Status: http.StatusBadRequest, Msg: re.Message}
	}
	status, result, msg := forwardFailure(c.id.OSUser, err)
	logf("agent-api: %s for %s (%s): %v", c.tool, c.id.Header, c.id.OSUser, err)
	c.result = result
	return &apiError{Status: status, Msg: msg}
}
