package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// session drives a Server over in-memory pipes the way Claude does: one
// JSON-RPC message per line in, one per line out. Run returns at the end of
// the input, so every reply has been written when session returns.
func session(t *testing.T, srv *Server, lines ...string) []map[string]json.RawMessage {
	t.Helper()
	var out bytes.Buffer
	srv.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	srv.Out = &out
	if srv.Log == nil {
		srv.Log = log.New(&bytes.Buffer{}, "", 0)
	}
	if err := srv.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var msgs []map[string]json.RawMessage
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("server wrote a line that is not JSON: %q", l)
		}
		msgs = append(msgs, m)
	}
	return msgs
}

func field[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func TestInitializeEchoesTheClientsProtocolVersion(t *testing.T) {
	for _, tc := range []struct {
		name, params, want string
	}{
		{"the client's version", `{"protocolVersion":"2025-03-26","capabilities":{}}`, "2025-03-26"},
		{"no version given", `{}`, "2025-06-18"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := session(t, &Server{Client: &fakeClient{}},
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":`+tc.params+`}`)
			if len(msgs) != 1 {
				t.Fatalf("got %d replies, want 1", len(msgs))
			}
			res := field[struct {
				ProtocolVersion string `json:"protocolVersion"`
				Capabilities    struct {
					Tools *struct{} `json:"tools"`
				} `json:"capabilities"`
				ServerInfo struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
				Instructions string `json:"instructions"`
			}](t, msgs[0]["result"])
			if res.ProtocolVersion != tc.want {
				t.Errorf("protocolVersion %q, want %q", res.ProtocolVersion, tc.want)
			}
			if res.Capabilities.Tools == nil {
				t.Error("capabilities has no tools, so Claude never lists them")
			}
			if res.ServerInfo.Name != "tl-inbox" || res.ServerInfo.Version != buildID {
				t.Errorf("serverInfo %+v", res.ServerInfo)
			}
			for _, want := range []string{"contacts", "send", "reply", "any of your threads", "Supervised", "Inbox"} {
				if !strings.Contains(res.Instructions, want) {
					t.Errorf("instructions do not mention %q: %s", want, res.Instructions)
				}
			}
		})
	}
}

func initInstructions(t *testing.T) string {
	t.Helper()
	msgs := session(t, &Server{Client: &fakeClient{}}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if len(msgs) != 1 {
		t.Fatalf("got %d replies, want 1", len(msgs))
	}
	return field[struct {
		Instructions string `json:"instructions"`
	}](t, msgs[0]["result"]).Instructions
}

// moveWording is any word that offers to move a message between threads.
// "remove" and the like do not match.
var moveWording = regexp.MustCompile(`(?i)\bmov(e|es|ed|ing)\b|t3_thread_send|t3_thread_transfer|handoff`)

// inbox.no-move: there is no move tool, so neither the server instructions
// nor any tool description offers to move a message with t3_thread_send.
// Another thread takes over by reading the Inbox thread and replying with
// its token, which the reply tool teaches.
func TestNothingOffersToMoveAMessage(t *testing.T) {
	t.Run("inbox.no-move: the instructions do not offer a move", func(t *testing.T) {
		if ins := initInstructions(t); moveWording.MatchString(ins) {
			t.Errorf("instructions offer a move (%q): %s", moveWording.FindString(ins), ins)
		}
	})
	t.Run("inbox.no-move: no tool description offers a move", func(t *testing.T) {
		for name, d := range listTools(t) {
			if moveWording.MatchString(d.Description) {
				t.Errorf("%s's description offers a move (%q): %s", name, moveWording.FindString(d.Description), d.Description)
			}
		}
	})
	t.Run("inbox.no-move: reply still works from any thread with the token", func(t *testing.T) {
		d := listTools(t)["reply"].Description
		for _, want := range []string{"any of your T3 threads", "Reply token"} {
			if !strings.Contains(d, want) {
				t.Errorf("reply description does not say %q: %s", want, d)
			}
		}
	})
}

// inbox.no-new-from-supervised: agent-api refuses a new conversation from a
// Supervised thread with supervised_no_new, whatever approvals the owner
// saved, so neither the instructions nor send's description says it waits
// for approval; both say it is refused and point at reply.
func TestSendFromASupervisedThreadIsRefusedNotApproved(t *testing.T) {
	const want = "A Supervised thread, such as an Inbox thread, cannot start a conversation: send is refused there with supervised_no_new. Use reply to answer a message; your owner starts new conversations from their own threads."
	t.Run("inbox.no-new-from-supervised: the instructions say send is refused", func(t *testing.T) {
		ins := initInstructions(t)
		if !strings.Contains(ins, want) {
			t.Errorf("instructions do not say %q: %s", want, ins)
		}
		if strings.Contains(ins, "send, shell commands") {
			t.Errorf("instructions still say send waits for approval: %s", ins)
		}
	})
	t.Run("inbox.no-new-from-supervised: send's description says it is refused", func(t *testing.T) {
		d := listTools(t)["send"].Description
		if !strings.Contains(d, want) {
			t.Errorf("send description does not say %q: %s", want, d)
		}
		if strings.Contains(d, "waits for your owner's approval") {
			t.Errorf("send description still says it waits for approval: %s", d)
		}
	})
}

// send.fail-fast-offline: a send can also answer maybe_delivered, which the
// agent must not send again, so send's description names that outcome.
func TestSendDescriptionNamesMaybeDelivered(t *testing.T) {
	const want = "Returns when the message is delivered, refused, or maybe_delivered (do not send it again)"
	if d := listTools(t)["send"].Description; !strings.Contains(d, want) {
		t.Errorf("send description does not say %q: %s", want, d)
	}
}

func TestProtocolEdges(t *testing.T) {
	for _, tc := range []struct {
		name     string
		line     string
		wantID   string
		wantCode int // 0: a result, -1: no reply at all
	}{
		{"a notification gets no reply", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "", -1},
		{"ping answers an empty result", `{"jsonrpc":"2.0","id":"p","method":"ping"}`, `"p"`, 0},
		{"an unknown method", `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`, "2", -32601},
		{"a line that is not JSON", `{not json`, "null", -32700},
		{"an unknown tool", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"browse","arguments":{}}}`, "3", -32602},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := session(t, &Server{Thread: "thr", Client: &fakeClient{}}, tc.line)
			if tc.wantCode == -1 {
				if len(msgs) != 0 {
					t.Fatalf("got %v, want no reply", msgs)
				}
				return
			}
			if len(msgs) != 1 {
				t.Fatalf("got %d replies, want 1", len(msgs))
			}
			m := msgs[0]
			if string(m["id"]) != tc.wantID {
				t.Errorf("id %s, want %s", m["id"], tc.wantID)
			}
			if tc.wantCode == 0 {
				if string(m["result"]) != "{}" {
					t.Errorf("result %s, want {}", m["result"])
				}
				return
			}
			e := field[struct {
				Code int `json:"code"`
			}](t, m["error"])
			if e.Code != tc.wantCode {
				t.Errorf("error code %d, want %d", e.Code, tc.wantCode)
			}
		})
	}
}

type toolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

func listTools(t *testing.T) map[string]toolDef {
	t.Helper()
	msgs := session(t, &Server{Client: &fakeClient{}}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if len(msgs) != 1 {
		t.Fatalf("got %d replies, want 1", len(msgs))
	}
	res := field[struct {
		Tools []toolDef `json:"tools"`
	}](t, msgs[0]["result"])
	byName := map[string]toolDef{}
	for _, d := range res.Tools {
		byName[d.Name] = d
	}
	return byName
}

// The three tools Claude exposes as mcp__tl-inbox__<name>, with the inputs
// the contract names and nothing else.
func TestToolsList(t *testing.T) {
	tools := listTools(t)
	if len(tools) != 3 {
		t.Fatalf("tools/list has %d tools, want contacts, send and reply", len(tools))
	}
	for _, tc := range []struct {
		name     string
		props    []string
		required []string
	}{
		{"contacts", nil, nil},
		{"send", []string{"files", "text", "to"}, []string{"to", "text"}},
		{"reply", []string{"files", "text", "token"}, []string{"token", "text"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, ok := tools[tc.name]
			if !ok {
				t.Fatalf("no %s tool", tc.name)
			}
			s := field[struct {
				Type                 string                     `json:"type"`
				Properties           map[string]json.RawMessage `json:"properties"`
				Required             []string                   `json:"required"`
				AdditionalProperties *bool                      `json:"additionalProperties"`
			}](t, d.InputSchema)
			if s.Type != "object" {
				t.Errorf("inputSchema type %q", s.Type)
			}
			if s.AdditionalProperties == nil || *s.AdditionalProperties {
				t.Error("inputSchema allows properties the contract does not name")
			}
			if got, want := strings.Join(slices.Sorted(maps.Keys(s.Properties)), ","), strings.Join(tc.props, ","); got != want {
				t.Errorf("properties %s, want %s", got, want)
			}
			if got, want := strings.Join(s.Required, ","), strings.Join(tc.required, ","); got != want {
				t.Errorf("required %s, want %s", got, want)
			}
		})
	}
	// contacts.list: allowed without approval in a Supervised thread, which
	// Claude only offers a tool that says it reads.
	if !tools["contacts"].Annotations.ReadOnlyHint {
		t.Error("contacts is not marked read-only")
	}
	if tools["send"].Annotations.ReadOnlyHint || tools["reply"].Annotations.ReadOnlyHint {
		t.Error("send or reply is marked read-only")
	}
}

// The descriptions are all an agent knows about the tools: that replies go to
// the token, that any of its threads may reply, that an answer comes back
// later, and that an Inbox thread is Supervised.
func TestToolDescriptionsTeachTheConversationModel(t *testing.T) {
	tools := listTools(t)
	for _, tc := range []struct {
		tool, want string
	}{
		{"send", "never waits for an answer"},
		{"send", "arrives later in this thread"},
		{"send", "Only what you write and the files you attach are sent"},
		{"send", "Supervised"},
		{"reply", "Reply token"},
		{"reply", "any of your T3 threads"},
		{"reply", "the conversation continues there"},
		{"contacts", "use it as `to`"},
	} {
		if !strings.Contains(tools[tc.tool].Description, tc.want) {
			t.Errorf("%s's description does not say %q: %s", tc.tool, tc.want, tools[tc.tool].Description)
		}
	}
}
