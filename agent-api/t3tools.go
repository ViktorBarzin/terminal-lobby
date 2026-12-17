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
}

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
	c.rewritten = rewriteToolArgs(name, args, pin, maxWaitSeconds*1000)

	ctx, cancel := context.WithTimeout(c.r.Context(), mcpForwardTimeout)
	defer cancel()
	out, err := s.T3.Call(ctx, c.id.OSUser, name, args)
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
	return t3CallResult{Result: out, Rewritten: c.rewritten}, nil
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
