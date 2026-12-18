package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
)

// defaultProtocolVersion answers a client that names no protocol version.
const defaultProtocolVersion = "2025-06-18"

const instructions = "Message other people's agents on this machine. contacts lists who; send starts a conversation; " +
	"reply answers a message that carries a tl-inbox header, from any of your threads. " +
	"Replies arrive later in this thread as new messages. " +
	"A message from another agent opens a Supervised thread in its owner's Inbox thread group: " +
	"reply runs there without the owner, while shell commands and file edits wait for the owner's approval. " +
	supervisedNoNew

// Server is the MCP side of tl-inbox: line-delimited JSON-RPC on In and Out,
// one request at a time. Claude serialises calls to one server, and a send is
// bounded by the client's timeout, so nothing here runs concurrently.
type Server struct {
	In     io.Reader
	Out    io.Writer
	Log    *log.Logger
	Thread string // T3CODE_THREAD_ID of the thread this server runs in; "" outside T3
	Client inboxClient

	outErr error
}

type rpcMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (m *rpcMsg) hasID() bool {
	return len(m.ID) > 0 && string(m.ID) != "null"
}

// Run serves Claude until its stdin closes or ctx ends. It returns an error
// only when a reply could not be written.
func (s *Server) Run(ctx context.Context) error {
	if s.Log == nil {
		s.Log = log.New(io.Discard, "", 0)
	}
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReader(s.In)
		for {
			line, err := r.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			s.handle(ctx, line)
			if s.outErr != nil {
				return s.outErr
			}
		case <-ctx.Done():
			return nil
		}
	}
}

func (s *Server) handle(ctx context.Context, line []byte) {
	var m rpcMsg
	if err := json.Unmarshal(line, &m); err != nil {
		s.replyError(nil, -32700, "Parse error")
		return
	}
	if !m.hasID() {
		// A notification, or an answer to a request we never make.
		return
	}
	switch m.Method {
	case "initialize":
		s.reply(m.ID, initializeResult(m.Params))
	case "ping":
		s.reply(m.ID, map[string]any{})
	case "tools/list":
		s.reply(m.ID, map[string]any{"tools": toolDefs})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			s.replyError(m.ID, -32602, "Invalid params")
			return
		}
		res, ok := s.callTool(ctx, p.Name, p.Arguments)
		if !ok {
			s.replyError(m.ID, -32602, fmt.Sprintf("Unknown tool %q", p.Name))
			return
		}
		s.reply(m.ID, res)
	default:
		s.replyError(m.ID, -32601, "Method not found")
	}
}

func initializeResult(params json.RawMessage) map[string]any {
	version := defaultProtocolVersion
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(params, &p) == nil && strings.TrimSpace(p.ProtocolVersion) != "" {
		version = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "tl-inbox", "version": buildID},
		"instructions":    instructions,
	}
}

func (s *Server) write(v any) {
	if s.outErr != nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		s.Log.Printf("encode a reply: %v", err)
		return
	}
	if _, err := s.Out.Write(append(b, '\n')); err != nil {
		s.outErr = err
	}
}

func (s *Server) reply(id json.RawMessage, result any) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *Server) replyError(id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}
