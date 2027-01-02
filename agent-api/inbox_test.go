package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"terminal-lobby/inboxwire"
	"terminal-lobby/telemetry"
)

// ---- rig: the inbox on a real unix socket, the test process as the peer ----

type inboxRig struct {
	t       *testing.T
	in      *Inbox
	store   inboxStore
	srv     *http.Server
	client  *http.Client
	trace   *bytes.Buffer
	metrics *telemetry.Metrics

	mu      sync.Mutex
	me      string   // the account the test process's uid maps to
	members []string // the roster
	now     time.Time
}

// newInboxRig serves an Inbox over store on a socket in t.TempDir(). Every
// request's peer is this process; LookupUID maps its uid to r.me, so the
// sender still comes from SO_PEERCRED (send.sender-from-os).
func newInboxRig(t *testing.T, store inboxStore, configure ...func(*Inbox, *http.Server)) *inboxRig {
	t.Helper()
	r := &inboxRig{t: t, store: store, trace: &bytes.Buffer{}, metrics: telemetry.NewMetrics(),
		me: "wizard", members: []string{"wizard", "emo", "ivanpetrov"}, now: inboxT0}
	r.in = &Inbox{
		Store: store,
		Members: func() []string {
			r.mu.Lock()
			defer r.mu.Unlock()
			return append([]string(nil), r.members...)
		},
		LookupUID: func(uid uint32) (string, error) {
			if uid != uint32(os.Getuid()) {
				return "", fmt.Errorf("uid %d", uid)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.me, nil
		},
		Display: func(u string) string {
			return map[string]string{"wizard": "Viktor", "emo": "Emil", "ivanpetrov": "Ivan"}[u]
		},
		Now: func() time.Time {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.now
		},
		Trace:     NewTraceTo(&lockedBuffer{b: r.trace, mu: &r.mu}),
		Metrics:   r.metrics,
		IDs:       newIDGen(nil),
		Logf:      t.Logf,
		heartbeat: time.Hour,
	}
	path := filepath.Join(t.TempDir(), "inbox.sock")
	l, err := listenInbox(path)
	if err != nil {
		t.Fatal(err)
	}
	r.srv = newInboxServer(r.in)
	for _, c := range configure {
		c(r.in, r.srv)
	}
	go r.srv.Serve(l)
	t.Cleanup(func() { r.srv.Close() })
	r.client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	return r
}

// lockedBuffer is a bytes.Buffer the trace writes under the rig's lock.
type lockedBuffer struct {
	b  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (r *inboxRig) as(user string) *inboxRig {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.me = user
	return r
}

func (r *inboxRig) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

func (r *inboxRig) setMembers(m ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.members = m
}

func (r *inboxRig) traceText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trace.String()
}

type sendFile struct {
	name string
	data []byte
}

// do sends one request and decodes a JSON answer into out (when not nil).
// It returns the status and, for a refusal, the refusal.
func (r *inboxRig) do(req *http.Request, out any) (int, *inboxwire.Refusal) {
	r.t.Helper()
	resp, err := r.client.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var ref inboxwire.Refusal
		if err := json.Unmarshal(body, &ref); err != nil || ref.Code == "" {
			r.t.Fatalf("status %d with a body that is no refusal: %s", resp.StatusCode, body)
		}
		return resp.StatusCode, &ref
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			r.t.Fatalf("decode %s: %v", body, err)
		}
	}
	return resp.StatusCode, nil
}

func (r *inboxRig) multipart(path string, reqJSON string, files ...sendFile) *http.Request {
	r.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="request"`)
	h.Set("Content-Type", "application/json")
	pw, _ := mw.CreatePart(h)
	pw.Write([]byte(reqJSON))
	for _, f := range files {
		fw, _ := mw.CreateFormFile(inboxwire.FilePart, f.name)
		fw.Write(f.data)
	}
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, "http://inbox"+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (r *inboxRig) send(req inboxwire.SendRequest, files ...sendFile) (inboxwire.SendResult, int, *inboxwire.Refusal) {
	r.t.Helper()
	if req.Tool == "" {
		req.Tool = inboxwire.ToolClaude
	}
	var out inboxwire.SendResult
	code, ref := r.do(r.multipart(inboxwire.PathSend, mustJSON(req), files...), &out)
	return out, code, ref
}

func (r *inboxRig) reply(req inboxwire.ReplyRequest, files ...sendFile) (inboxwire.SendResult, int, *inboxwire.Refusal) {
	r.t.Helper()
	if req.Tool == "" {
		req.Tool = inboxwire.ToolClaude
	}
	var out inboxwire.SendResult
	code, ref := r.do(r.multipart(inboxwire.PathReply, mustJSON(req), files...), &out)
	return out, code, ref
}

// mustSend sends as the current account and fails the test on a refusal.
func (r *inboxRig) mustSend(to, text string, files ...sendFile) inboxwire.SendResult {
	r.t.Helper()
	res, code, ref := r.send(inboxwire.SendRequest{To: to, Text: text, Session: "sess"}, files...)
	if ref != nil {
		r.t.Fatalf("send to %s: %d %+v", to, code, ref)
	}
	return res
}

func (r *inboxRig) mustReply(to int64, text string, person bool) inboxwire.SendResult {
	r.t.Helper()
	res, code, ref := r.reply(inboxwire.ReplyRequest{Message: to, Text: text, Person: person})
	if ref != nil {
		r.t.Fatalf("reply to %d: %d %+v", to, code, ref)
	}
	return res
}

func (r *inboxRig) read(ids []int64, tool inboxwire.Tool, session string) (inboxwire.ReadResult, int, *inboxwire.Refusal) {
	r.t.Helper()
	body := mustJSON(inboxwire.ReadRequest{IDs: ids, Tool: tool, Session: session})
	req, _ := http.NewRequest(http.MethodPost, "http://inbox"+inboxwire.PathRead, strings.NewReader(body))
	var out inboxwire.ReadResult
	code, ref := r.do(req, &out)
	return out, code, ref
}

func (r *inboxRig) get(path string, out any) (int, *inboxwire.Refusal) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://inbox"+path, nil)
	return r.do(req, out)
}

func wantRefusal(t *testing.T, code int, ref *inboxwire.Refusal, status int, want inboxwire.Code) {
	t.Helper()
	if ref == nil || code != status || ref.Code != want {
		t.Fatalf("got %d %+v, want %d %s", code, ref, status, want)
	}
	if ref.Message == "" {
		t.Fatalf("refusal %s has no message", want)
	}
}

// eachStore runs f against a rig over every store kind.
func eachStore(t *testing.T, f func(t *testing.T, r *inboxRig)) {
	for _, kind := range inboxStores(t) {
		t.Run(kind.name, func(t *testing.T) { f(t, newInboxRig(t, kind.open(t))) })
	}
}

// ---- members and contacts ----

func TestInboxContacts(t *testing.T) {
	t.Run("contacts.every-member: every other member with a display name", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore())
		var got []inboxwire.Contact
		if code, ref := r.get(inboxwire.PathContacts, &got); ref != nil {
			t.Fatalf("%d %+v", code, ref)
		}
		want := []inboxwire.Contact{{User: "emo", Display: "Emil"}, {User: "ivanpetrov", Display: "Ivan"}}
		if mustJSON(got) != mustJSON(want) {
			t.Fatalf("%s", mustJSON(got))
		}
	})
	t.Run("members.roster: the members are the OS users of the identity map", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "ttyd-user-map")
		os.WriteFile(p, []byte("# Generated from roster.yaml\nvbarzin=wizard\n\nemil.barzin=emo:/home/emo/code\n  # a comment\nbroken line\n"), 0o644)
		got := rosterMembers(p)()
		if strings.Join(got, ",") != "emo,wizard" {
			t.Fatalf("%v", got)
		}
		// Re-read per request: a person who joins is a member at once.
		os.WriteFile(p, []byte("vbarzin=wizard\nemil.barzin=emo\nvanka=ivanpetrov\n"), 0o644)
		if got := rosterMembers(p)(); len(got) != 3 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("members.roster: a caller off the roster is refused on every route", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore())
		r.as("guest")
		reqs := []*http.Request{
			r.multipart(inboxwire.PathSend, `{"to":"emo","text":"x","tool":"claude"}`),
			r.multipart(inboxwire.PathReply, `{"message":1,"text":"x","tool":"claude"}`),
		}
		for _, p := range []string{inboxwire.PathContacts, inboxwire.PathList, inboxwire.PathWatch + "?all=1"} {
			req, _ := http.NewRequest(http.MethodGet, "http://inbox"+p, nil)
			reqs = append(reqs, req)
		}
		req, _ := http.NewRequest(http.MethodPost, "http://inbox"+inboxwire.PathRead, strings.NewReader(`{"ids":[],"tool":"pi"}`))
		reqs = append(reqs, req)
		for _, req := range reqs {
			code, ref := r.do(req, nil)
			wantRefusal(t, code, ref, 403, inboxwire.CodeNotMember)
		}
	})
	t.Run("send.sender-from-os: a peer uid that is no account is refused 403", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore(), func(in *Inbox, _ *http.Server) {
			in.LookupUID = func(uint32) (string, error) { return "", errors.New("unknown") }
		})
		_, code, ref := r.send(inboxwire.SendRequest{To: "emo", Text: "x"})
		wantRefusal(t, code, ref, 403, inboxwire.CodeNotMember)
	})
}

// ---- sending ----

func TestInboxSend(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("send.new-conversation, send.says-how-to-watch: each send opens a conversation and names its watch", func(t *testing.T) {
			a := r.as("wizard").mustSend("emo", "Does tv still use the old stream host?")
			b := r.mustSend("emo", "Another question")
			if a.Conversation == b.Conversation || a.Hop != 1 || b.Hop != 1 {
				t.Fatalf("%+v %+v", a, b)
			}
			if a.Watch != fmt.Sprintf("homelab inbox watch --conversation %d --after %d", a.Conversation, a.Message) {
				t.Fatalf("watch %q", a.Watch)
			}
			// The recipient's display name, so the CLI needs no other request.
			if a.WithDisplay != "Emil" {
				t.Fatalf("with_display %q", a.WithDisplay)
			}
			rep := r.as("emo").mustReply(a.Message, "yes", false)
			if rep.WithDisplay != "Viktor" {
				t.Fatalf("reply with_display %q", rep.WithDisplay)
			}
		})
		t.Run("send.sender-from-os, outcome.no-faked-sender: a sender named in the request is ignored", func(t *testing.T) {
			var res inboxwire.SendResult
			code, ref := r.as("wizard").do(r.multipart(inboxwire.PathSend, `{"to":"emo","text":"from me","sender":"ivanpetrov","tool":"claude"}`), &res)
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			got, _, _ := r.as("emo").read([]int64{res.Message}, inboxwire.ToolClaude, "")
			if got.Messages[0].Sender != "wizard" || got.Messages[0].SenderDisplay != "Viktor" {
				t.Fatalf("stored sender %q", got.Messages[0].Sender)
			}
		})
		t.Run("owner.last-sender: a T3 thread id over 200 bytes is refused on send and reply", func(t *testing.T) {
			long := strings.Repeat("t", inboxwire.MaxSessionBytes+1)
			_, code, ref := r.as("wizard").send(inboxwire.SendRequest{To: "emo", Text: "x", T3Thread: long})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			q := r.mustSend("emo", "x")
			_, code, ref = r.as("emo").reply(inboxwire.ReplyRequest{Message: q.Message, Text: "y", T3Thread: long})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			_, code, ref = r.reply(inboxwire.ReplyRequest{Message: q.Message, Text: "y", T3Thread: "a\x00b"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
		})
		t.Run("owner.last-sender: an unknown request field is ignored, so an older or newer CLI still sends", func(t *testing.T) {
			var res inboxwire.SendResult
			code, ref := r.as("wizard").do(r.multipart(inboxwire.PathSend, `{"to":"emo","text":"hi","tool":"claude","t3_thread":"th","from_the_future":{"x":1}}`), &res)
			if ref != nil {
				t.Fatalf("send: %d %+v", code, ref)
			}
			code, ref = r.as("emo").do(r.multipart(inboxwire.PathReply, fmt.Sprintf(`{"message":%d,"text":"yo","tool":"pi","from_the_future":true}`, res.Message)), &res)
			if ref != nil {
				t.Fatalf("reply: %d %+v", code, ref)
			}
		})
		t.Run("send.no-self: a send to oneself is refused", func(t *testing.T) {
			_, code, ref := r.as("wizard").send(inboxwire.SendRequest{To: "wizard", Text: "me"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeSelf)
		})
		t.Run("unknown_member: a recipient off the roster is refused and contacts suggested", func(t *testing.T) {
			_, code, ref := r.as("wizard").send(inboxwire.SendRequest{To: "nobody", Text: "x"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeUnknownMember)
			if !strings.Contains(ref.Message, "homelab inbox contacts") {
				t.Fatalf("%q", ref.Message)
			}
		})
		t.Run("send.text-limit: empty and over-long text are refused", func(t *testing.T) {
			_, code, ref := r.as("wizard").send(inboxwire.SendRequest{To: "emo", Text: ""})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			_, code, ref = r.send(inboxwire.SendRequest{To: "emo", Text: strings.Repeat("a", inboxwire.MaxTextChars+1)})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			if _, code, ref := r.send(inboxwire.SendRequest{To: "emo", Text: strings.Repeat("a", inboxwire.MaxTextChars)}); ref != nil {
				t.Fatalf("100,000 characters refused: %d %+v", code, ref)
			}
		})
		t.Run("bad_request: an unknown tool, a missing request part, a stray part", func(t *testing.T) {
			_, code, ref := r.as("wizard").send(inboxwire.SendRequest{To: "emo", Text: "x", Tool: "vim"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			req, _ := http.NewRequest(http.MethodPost, "http://inbox"+inboxwire.PathSend, strings.NewReader(`{"to":"emo"}`))
			req.Header.Set("Content-Type", "application/json")
			code, ref = r.do(req, nil)
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			code, ref = r.do(r.multipart(inboxwire.PathSend, `not json`), nil)
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
		})
		t.Run("send.file-limits: at most 8 files, 25 MB, none empty", func(t *testing.T) {
			r.as("wizard")
			nine := make([]sendFile, 9)
			for i := range nine {
				nine[i] = sendFile{fmt.Sprintf("f%d.txt", i), []byte("x")}
			}
			_, code, ref := r.send(inboxwire.SendRequest{To: "emo", Text: "files"}, nine...)
			wantRefusal(t, code, ref, 413, inboxwire.CodeTooLarge)
			big := bytes.Repeat([]byte("a"), 15<<20)
			_, code, ref = r.send(inboxwire.SendRequest{To: "emo", Text: "30 MB"}, sendFile{"a.bin", big}, sendFile{"b.bin", big})
			wantRefusal(t, code, ref, 413, inboxwire.CodeTooLarge)
			if !strings.Contains(ref.Message, "25 MB") {
				t.Fatalf("%q", ref.Message)
			}
			_, code, ref = r.send(inboxwire.SendRequest{To: "emo", Text: "empty"}, sendFile{"empty.txt", nil})
			wantRefusal(t, code, ref, 413, inboxwire.CodeTooLarge)
			if _, code, ref := r.send(inboxwire.SendRequest{To: "emo", Text: "eight"}, nine[:8]...); ref != nil {
				t.Fatalf("8 files refused: %d %+v", code, ref)
			}
		})
	})
}

// ---- replies and the loop cap ----

func TestInboxReply(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("reply.by-message-id: a reply joins that conversation, to the other person", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "question")
			a := r.as("emo").mustReply(q.Message, "answer", false)
			if a.Conversation != q.Conversation || a.Hop != 2 {
				t.Fatalf("%+v", a)
			}
			got, _, _ := r.as("wizard").read([]int64{a.Message}, inboxwire.ToolClaude, "")
			if m := got.Messages[0]; m.Recipient != "wizard" || m.Sender != "emo" || m.Topic != "question" {
				t.Fatalf("%+v", m)
			}
		})
		t.Run("reply.only-participants: a third person cannot reply", func(t *testing.T) {
			q := r.as("wizard").mustSend("ivanpetrov", "between us")
			_, code, ref := r.as("emo").reply(inboxwire.ReplyRequest{Message: q.Message, Text: "me too"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeNotInConversation)
			_, code, ref = r.reply(inboxwire.ReplyRequest{Message: 99999, Text: "x"})
			wantRefusal(t, code, ref, 404, inboxwire.CodeNotFound)
			_, code, ref = r.reply(inboxwire.ReplyRequest{Text: "x"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
		})
		t.Run("unknown_member: a reply to a person who left the roster is refused", func(t *testing.T) {
			q := r.as("wizard").mustSend("ivanpetrov", "before you go")
			a := r.as("ivanpetrov").mustReply(q.Message, "bye", false)
			r.setMembers("wizard", "emo")
			defer r.setMembers("wizard", "emo", "ivanpetrov")
			_, code, ref := r.as("wizard").reply(inboxwire.ReplyRequest{Message: a.Message, Text: "wait"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeUnknownMember)
			_, code, ref = r.as("ivanpetrov").read(nil, inboxwire.ToolT3, "")
			wantRefusal(t, code, ref, 403, inboxwire.CodeNotMember)
		})
		t.Run("loop.cap-six, loop.person-is-terminal, outcome.loops-stop-at-six: the 7th agent message waits for a person", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "start") // hop 1
			last := q.Message
			for i, from := range []string{"emo", "wizard", "emo", "wizard", "emo"} {
				res := r.as(from).mustReply(last, "agent", false)
				if res.Hop != i+2 {
					t.Fatalf("hop %d, want %d", res.Hop, i+2)
				}
				last = res.Message
			}
			_, code, ref := r.as("wizard").reply(inboxwire.ReplyRequest{Message: last, Text: "7th"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeLoopCap)
			if !strings.Contains(ref.Message, "ask your person before this conversation continues") {
				t.Fatalf("%q", ref.Message)
			}
			p := r.mustReply(last, "typed by a person", true)
			if p.Hop != 1 {
				t.Fatalf("a person's message has hop %d", p.Hop)
			}
			if again := r.as("emo").mustReply(p.Message, "agent again", false); again.Hop != 2 {
				t.Fatalf("the count did not start again: %d", again.Hop)
			}
		})
	})
}

func TestInboxRate(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("rate.new-conversations: the 31st new conversation in an hour is refused; replies are not", func(t *testing.T) {
			r.as("wizard")
			var first inboxwire.SendResult
			for i := 0; i < 30; i++ {
				res := r.mustSend("emo", fmt.Sprintf("q%d", i))
				if i == 0 {
					first = res
				}
				r.advance(time.Minute)
			}
			_, code, ref := r.send(inboxwire.SendRequest{To: "ivanpetrov", Text: "31st"})
			wantRefusal(t, code, ref, 422, inboxwire.CodeRateLimited)
			// The first was sent 30 minutes ago, so its slot frees in 30.
			if ref.RetryAfterS != 30*60 {
				t.Fatalf("retry_after_s %d", ref.RetryAfterS)
			}
			r.mustReply(first.Message, "a reply still goes", false)
			// Counted from the store: a new Inbox, as after a restart, refuses too.
			restarted := &Inbox{Store: r.store, Members: r.in.Members, LookupUID: r.in.LookupUID, Now: r.in.Now, Metrics: r.metrics}
			if ref := restarted.rateCheck(context.Background(), "wizard", r.in.now()); ref == nil || ref.Code != inboxwire.CodeRateLimited {
				t.Fatalf("after a restart: %+v", ref)
			}
			r.advance(30*time.Minute + time.Second)
			r.mustSend("ivanpetrov", "an hour on")
		})
	})
	t.Run("rate.new-conversations: concurrent sends cannot pass the limit", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore())
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok, limited := 0, 0
		for i := 0; i < 36; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, ref := r.send(inboxwire.SendRequest{To: "emo", Text: "x"})
				mu.Lock()
				defer mu.Unlock()
				switch {
				case ref == nil:
					ok++
				case ref.Code == inboxwire.CodeRateLimited:
					limited++
				}
			}()
		}
		wg.Wait()
		if ok != 30 || limited != 6 {
			t.Fatalf("ok %d, limited %d", ok, limited)
		}
	})
}

// ---- reading and listing ----

func TestInboxRead(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("read.once-per-person, read.records-reader: the second session sees the first read", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "hello")
			r.advance(time.Minute)
			first, code, ref := r.as("emo").read([]int64{q.Message}, inboxwire.ToolPi, "pi-5f2c")
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			m := first.Messages[0]
			if m.Read == nil || !m.Read.First || m.Read.Tool != inboxwire.ToolPi || m.Read.Session != "pi-5f2c" || !m.Read.At.Equal(inboxT0.Add(time.Minute)) {
				t.Fatalf("first read %+v", m.Read)
			}
			r.advance(time.Minute)
			again, _, _ := r.read([]int64{q.Message}, inboxwire.ToolClaude, "claude-1")
			if a := again.Messages[0].Read; a.First || a.Session != "pi-5f2c" || !a.At.Equal(inboxT0.Add(time.Minute)) {
				t.Fatalf("second read %+v", a)
			}
			// No ids reads only unread messages, so this one is not repeated.
			none, _, _ := r.read(nil, inboxwire.ToolClaude, "")
			for _, m := range none.Messages {
				if m.ID == q.Message {
					t.Fatal("a read message was read again as unread")
				}
			}
		})
		t.Run("read.saves-files: files come back as base64 with their bytes", func(t *testing.T) {
			png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 100)...)
			q := r.as("wizard").mustSend("ivanpetrov", "see attached", sendFile{"screenshot.png", png}, sendFile{"app.log", []byte("line 1\n")})
			got, _, _ := r.as("ivanpetrov").read([]int64{q.Message}, inboxwire.ToolT3, "")
			f := got.Messages[0].Files
			if len(f) != 2 || f[0].Name != "screenshot.png" || f[0].Mime != "image/png" || !bytes.Equal(f[0].Data, png) || f[0].Size != int64(len(png)) ||
				f[1].Name != "app.log" || string(f[1].Data) != "line 1\n" || f[1].Expired {
				t.Fatalf("%+v", f)
			}
		})
		t.Run("store.files-30-days: after 30 days the text stays and the files say expired", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "old files", sendFile{"a.txt", []byte("a")})
			r.advance(31 * 24 * time.Hour)
			r.in.expireFiles(context.Background())
			got, _, _ := r.as("emo").read([]int64{q.Message}, inboxwire.ToolPi, "")
			m := got.Messages[0]
			if m.Body != "old files" || len(m.Files) != 1 || !m.Files[0].Expired || m.Files[0].Data != nil {
				t.Fatalf("%+v", m)
			}
		})
		t.Run("store.text-forever: ten years on, the text and the read state are kept", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "kept forever")
			readAt := r.now
			r.as("emo").read([]int64{q.Message}, inboxwire.ToolClaude, "claude-1")
			r.advance(10 * 365 * 24 * time.Hour)
			r.in.expireFiles(context.Background())
			got, _, ref := r.read([]int64{q.Message}, inboxwire.ToolPi, "")
			if ref != nil {
				t.Fatalf("%+v", ref)
			}
			m := got.Messages[0]
			if m.Body != "kept forever" || m.Read == nil || m.Read.First || m.Read.Session != "claude-1" || !m.Read.At.Equal(readAt) {
				t.Fatalf("%+v", m)
			}
		})
		t.Run("read.once-per-person: a read with no ids takes at most 25 MB of files; the rest stay unread", func(t *testing.T) {
			big := bytes.Repeat([]byte{7}, 10<<20)
			var ids []int64
			for i := 0; i < 3; i++ {
				ids = append(ids, r.as("wizard").mustSend("ivanpetrov", fmt.Sprintf("big %d", i), sendFile{"big.bin", big}).Message)
			}
			first, _, ref := r.as("ivanpetrov").read(nil, inboxwire.ToolClaude, "")
			if ref != nil {
				t.Fatalf("%+v", ref)
			}
			if len(first.Messages) != 2 || first.Messages[0].ID != ids[0] || first.Messages[1].ID != ids[1] || first.More != 1 {
				t.Fatalf("first read took %d messages, more %d", len(first.Messages), first.More)
			}
			var unread inboxwire.ListResult
			r.get(inboxwire.PathList+"?unread=1", &unread)
			if len(unread.Conversations) != 1 || unread.Conversations[0].Messages[0].ID != ids[2] {
				t.Fatalf("unread after the first read %+v", unread)
			}
			second, _, _ := r.read(nil, inboxwire.ToolClaude, "")
			if len(second.Messages) != 1 || second.Messages[0].ID != ids[2] || !second.Messages[0].Read.First || !bytes.Equal(second.Messages[0].Files[0].Data, big) || second.More != 0 {
				t.Fatalf("second read took %d messages, more %d", len(second.Messages), second.More)
			}
		})
		t.Run("read.once-per-person: named ids over 25 MB of files are refused as too_large, for the sender too", func(t *testing.T) {
			big := bytes.Repeat([]byte{7}, 15<<20)
			a := r.as("wizard").mustSend("ivanpetrov", "big a", sendFile{"a.bin", big}).Message
			b := r.as("wizard").mustSend("ivanpetrov", "big b", sendFile{"b.bin", big}).Message
			_, code, ref := r.as("wizard").read([]int64{a, b}, inboxwire.ToolClaude, "")
			wantRefusal(t, code, ref, 413, inboxwire.CodeTooLarge)
			_, code, ref = r.as("ivanpetrov").read([]int64{a, b}, inboxwire.ToolClaude, "")
			wantRefusal(t, code, ref, 413, inboxwire.CodeTooLarge)
			one, _, ref := r.read([]int64{b}, inboxwire.ToolClaude, "")
			if ref != nil || len(one.Messages) != 1 || !one.Messages[0].Read.First || one.More != 1 {
				t.Fatalf("one id: %+v, more %d", ref, one.More)
			}
		})
		t.Run("not_found, not_in_conversation: reading another's or a missing message", func(t *testing.T) {
			q := r.as("wizard").mustSend("ivanpetrov", "private")
			_, code, ref := r.as("emo").read([]int64{q.Message}, inboxwire.ToolPi, "")
			wantRefusal(t, code, ref, 422, inboxwire.CodeNotInConversation)
			_, code, ref = r.read([]int64{99999}, inboxwire.ToolPi, "")
			wantRefusal(t, code, ref, 404, inboxwire.CodeNotFound)
			_, code, ref = r.read(nil, "", "")
			wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
		})
	})
}

func TestInboxList(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("list.inbox: unread first, with sender, topic, time and read state", func(t *testing.T) {
			a := r.as("wizard").mustSend("emo", "first topic\nbody")
			r.advance(time.Minute)
			b := r.as("ivanpetrov").mustSend("emo", "second topic")
			r.advance(time.Minute)
			r.as("emo").read([]int64{b.Message}, inboxwire.ToolPi, "")
			var l inboxwire.ListResult
			if code, ref := r.get(inboxwire.PathList, &l); ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			if len(l.Conversations) != 2 || l.More != 0 {
				t.Fatalf("%+v", l)
			}
			c0, c1 := l.Conversations[0], l.Conversations[1]
			if c0.ID != a.Conversation || c0.With != "wizard" || c0.WithDisplay != "Viktor" || c0.Topic != "first topic" || c0.Unread != 1 || c0.Total != 1 {
				t.Fatalf("unread conversation not first: %+v", c0)
			}
			if m := c0.Messages[0]; m.ID != a.Message || m.Sender != "wizard" || m.ReadAt != nil || m.FirstLine != "first topic" || !m.CreatedAt.Equal(inboxT0) {
				t.Fatalf("%+v", m)
			}
			if c1.ID != b.Conversation || c1.Messages[0].ReadAt == nil {
				t.Fatalf("%+v", c1)
			}
			var unread inboxwire.ListResult
			r.get(inboxwire.PathList+"?unread=1", &unread)
			if len(unread.Conversations) != 1 || unread.Conversations[0].ID != a.Conversation {
				t.Fatalf("unread %+v", unread)
			}
			// The caller sees only their own conversations.
			var wl inboxwire.ListResult
			r.as("wizard").get(inboxwire.PathList, &wl)
			if len(wl.Conversations) != 1 || wl.Conversations[0].With != "emo" {
				t.Fatalf("wizard %+v", wl)
			}
		})
		t.Run("list.inbox: ?limit= bounds the conversations, more counts the rest, newest activity first", func(t *testing.T) {
			var sent []inboxwire.SendResult
			for i := 0; i < 4; i++ {
				sent = append(sent, r.as("wizard").mustSend("ivanpetrov", fmt.Sprintf("topic %d", i)))
			}
			// Activity in the oldest conversation moves it to the front.
			r.as("ivanpetrov").read(nil, inboxwire.ToolPi, "")
			r.as("ivanpetrov").mustReply(sent[0].Message, "bump", false)
			var l inboxwire.ListResult
			if code, ref := r.as("ivanpetrov").get(inboxwire.PathList+"?limit=2", &l); ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			// ivanpetrov also has the conversation he opened in the subtest above.
			if len(l.Conversations) != 2 || l.More != 3 || l.Conversations[0].ID != sent[0].Conversation || l.Conversations[1].ID != sent[3].Conversation {
				t.Fatalf("limit 2: %+v", l)
			}
			if c := l.Conversations[0]; c.Total != 2 || c.Unread != 0 || len(c.Messages) != 2 || c.Messages[1].FirstLine != "bump" {
				t.Fatalf("bumped conversation %+v", c)
			}
			var def inboxwire.ListResult
			r.as("ivanpetrov").get(inboxwire.PathList, &def)
			if len(def.Conversations) != 5 || def.More != 0 {
				t.Fatalf("default limit: %+v", def)
			}
			for _, q := range []string{"limit=0", "limit=201", "limit=x", "limit=-1"} {
				code, ref := r.get(inboxwire.PathList+"?"+q, nil)
				wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			}
			if code, ref := r.get(inboxwire.PathList+"?limit=200", nil); ref != nil {
				t.Fatalf("limit=200: %d %+v", code, ref)
			}
		})
		t.Run("list.inbox: the list carries first lines, never whole texts", func(t *testing.T) {
			tail := strings.Repeat("tail-of-the-text ", 6000) // 102,000 bytes
			r.as("wizard").mustSend("emo", "short first line\n"+tail[:99_000])
			req, _ := http.NewRequest(http.MethodGet, "http://inbox"+inboxwire.PathList, nil)
			resp, err := r.as("emo").client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if bytes.Contains(body, []byte("tail-of-the-text")) || len(body) > 8<<10 {
				t.Fatalf("the list holds the text: %d bytes", len(body))
			}
			if !bytes.Contains(body, []byte(`"first_line":"short first line"`)) {
				t.Fatalf("no first line: %s", body)
			}
		})
	})
}

// ---- watch ----

// watcher reads a watch stream line by line.
type watcher struct {
	t      *testing.T
	lines  chan inboxwire.WatchLine
	cancel context.CancelFunc
}

func (r *inboxRig) watch(query string) (*watcher, int, *inboxwire.Refusal) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://inbox"+inboxwire.PathWatch+"?"+query, nil)
	resp, err := r.client.Do(req)
	if err != nil {
		cancel()
		r.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer cancel()
		defer resp.Body.Close()
		var ref inboxwire.Refusal
		json.NewDecoder(resp.Body).Decode(&ref)
		return nil, resp.StatusCode, &ref
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/x-ndjson" {
		r.t.Fatalf("content type %q", ct)
	}
	w := &watcher{t: r.t, lines: make(chan inboxwire.WatchLine, 100), cancel: cancel}
	go func() {
		defer resp.Body.Close()
		defer close(w.lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			var l inboxwire.WatchLine
			if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
				r.t.Errorf("watch line %q: %v", sc.Text(), err)
				return
			}
			w.lines <- l
		}
	}()
	r.t.Cleanup(cancel)
	return w, 200, nil
}

// next is the next message line within 5 s (outcome.reply-under-5s-no-poll),
// skipping heartbeats.
func (w *watcher) next() inboxwire.WatchLine {
	w.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-w.lines:
			if !ok {
				w.t.Fatal("the watch ended")
			}
			if l.Type == inboxwire.WatchMessage {
				return l
			}
		case <-deadline:
			w.t.Fatal("no watch line within 5 s")
		}
	}
}

// start is the watch's first line, which must be its start line.
func (w *watcher) start() inboxwire.WatchLine {
	w.t.Helper()
	select {
	case l, ok := <-w.lines:
		if !ok || l.Type != inboxwire.WatchStart {
			w.t.Fatalf("first line %+v, want a start line", l)
		}
		return l
	case <-time.After(5 * time.Second):
		w.t.Fatal("no start line within 5 s")
	}
	return inboxwire.WatchLine{}
}

// quiet checks no message line arrives for d.
func (w *watcher) quiet(d time.Duration) {
	w.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case l, ok := <-w.lines:
			if ok && l.Type == inboxwire.WatchMessage {
				w.t.Fatalf("unexpected line %+v", l)
			}
		case <-deadline:
			return
		}
	}
}

func TestInboxWatch(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("watch.conversation, watch.line-is-notice: a reply prints one line and stays unread", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "ask")
			w, code, ref := r.watch(fmt.Sprintf("conversation=%d&after=%d", q.Conversation, q.Message))
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			a := r.as("emo").mustReply(q.Message, "Yes, still the old host\nmore detail", false)
			l := w.next()
			if l.ID != a.Message || l.Conversation != q.Conversation || l.Sender != "emo" || l.SenderDisplay != "Emil" || l.FirstLine != "Yes, still the old host" {
				t.Fatalf("%+v", l)
			}
			// Messages in other conversations, and messages the watcher sent, print nothing.
			r.as("ivanpetrov").mustSend("wizard", "other conversation")
			r.as("wizard").mustReply(a.Message, "thanks", false)
			w.quiet(200 * time.Millisecond)
			got, _, _ := r.as("wizard").read([]int64{a.Message}, inboxwire.ToolClaude, "")
			if !got.Messages[0].Read.First {
				t.Fatal("the watch marked the message read")
			}
		})
		t.Run("watch.all: every new message to the caller, in any conversation", func(t *testing.T) {
			w, _, ref := r.as("ivanpetrov").watch("all=1")
			if ref != nil {
				t.Fatalf("%+v", ref)
			}
			if s := w.start(); s.After != 0 {
				t.Fatalf("start %+v, want after 0 with nothing to ivanpetrov yet", s)
			}
			a := r.as("wizard").mustSend("ivanpetrov", "one")
			b := r.as("emo").mustSend("ivanpetrov", "two")
			r.as("wizard").mustSend("emo", "not for ivan")
			if l := w.next(); l.ID != a.Message {
				t.Fatalf("%+v", l)
			}
			if l := w.next(); l.ID != b.Message {
				t.Fatalf("%+v", l)
			}
			w.quiet(200 * time.Millisecond)
		})
		t.Run("watch.resume: --after prints the backlog first, each id once", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "start")
			a1 := r.as("emo").mustReply(q.Message, "one", false)
			a2 := r.as("emo").mustReply(a1.Message, "two", false)
			w, _, ref := r.as("wizard").watch(fmt.Sprintf("conversation=%d&after=%d", q.Conversation, q.Message))
			if ref != nil {
				t.Fatalf("%+v", ref)
			}
			if s := w.start(); s.After != q.Message {
				t.Fatalf("start %+v, want the given after %d", s, q.Message)
			}
			if l := w.next(); l.ID != a1.Message {
				t.Fatalf("%+v", l)
			}
			if l := w.next(); l.ID != a2.Message {
				t.Fatalf("%+v", l)
			}
			a3 := r.as("emo").mustReply(a2.Message, "three", false)
			if l := w.next(); l.ID != a3.Message {
				t.Fatalf("%+v", l)
			}
			w.quiet(200 * time.Millisecond)
		})
		t.Run("watch.resume: after=0 resumes a watch whose start line had no messages to name", func(t *testing.T) {
			// A watch that began with nothing to the caller gets after 0; once
			// it drops, after=0 prints what was stored in the gap.
			gap := r.as("wizard").mustSend("ivanpetrov", "stored while the watch was down")
			w, _, ref := r.as("ivanpetrov").watch("all=1&after=0")
			if ref != nil {
				t.Fatalf("%+v", ref)
			}
			if s := w.start(); s.After != 0 {
				t.Fatalf("start %+v, want after 0", s)
			}
			for l := w.next(); l.ID != gap.Message; l = w.next() {
				if l.ID > gap.Message {
					t.Fatalf("message %d came before the gap's %d", l.ID, gap.Message)
				}
			}
		})
		t.Run("watch.resume: without after, a watch starts at the newest message to the caller and prints only what is stored after it", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "earlier")
			w, _, _ := r.as("emo").watch(fmt.Sprintf("conversation=%d", q.Conversation))
			// watch.resume: the start line names the cursor the watch began
			// at, the newest message to the caller in its scope.
			if s := w.start(); s.After != q.Message {
				t.Fatalf("start %+v, want after %d", s, q.Message)
			}
			w.quiet(200 * time.Millisecond)
			n := r.as("wizard").mustReply(q.Message, "later", false)
			if l := w.next(); l.ID != n.Message {
				t.Fatalf("%+v", l)
			}
		})
		t.Run("owner.last-sender: live and backlog lines name the owner, whether the recipient sent, and the topic", func(t *testing.T) {
			live, _, ref := r.as("wizard").watch("all=1")
			if ref != nil {
				t.Fatalf("%+v", ref)
			}
			from := live.start().After
			q, code, ref := r.send(inboxwire.SendRequest{To: "emo", Text: "Which host?\nmore", Session: "c-1", T3Thread: "wiz-thread"})
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			emo, _, _ := r.as("emo").watch(fmt.Sprintf("conversation=%d&after=0", q.Conversation))
			emo.start()
			first := emo.next()
			if first.ID != q.Message || first.OwnerT3Thread != "" || first.RecipientSent || first.Topic != "Which host?" {
				t.Fatalf("emo's first line %+v, want no owner, not sent, the topic", first)
			}
			a, code, ref := r.reply(inboxwire.ReplyRequest{Message: q.Message, Text: "the old one", T3Thread: "emo-thread"})
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			got := live.next()
			if got.ID != a.Message || got.OwnerT3Thread != "wiz-thread" || !got.RecipientSent || got.Topic != "Which host?" {
				t.Fatalf("live line %+v", got)
			}
			backlog, _, _ := r.as("wizard").watch(fmt.Sprintf("all=1&after=%d", from))
			backlog.start()
			if b := backlog.next(); b != got {
				t.Fatalf("backlog line %+v, live line %+v", b, got)
			}
			// wizard answers from outside T3: emo's next line has no owner
			// on wizard's side, and emo's own thread owns emo's side.
			w2, _, _ := r.as("wizard").reply(inboxwire.ReplyRequest{Message: a.Message, Text: "thanks"})
			if l := emo.next(); l.ID != w2.Message || l.OwnerT3Thread != "emo-thread" || !l.RecipientSent {
				t.Fatalf("emo's second line %+v", l)
			}
		})
		t.Run("watch: refusals before the stream starts", func(t *testing.T) {
			q := r.as("wizard").mustSend("ivanpetrov", "x")
			for _, query := range []string{"", fmt.Sprintf("conversation=%d&all=1", q.Conversation), "all=2", "conversation=abc", "all=1&after=-1"} {
				_, code, ref := r.as("wizard").watch(query)
				wantRefusal(t, code, ref, 422, inboxwire.CodeBadRequest)
			}
			_, code, ref := r.as("emo").watch(fmt.Sprintf("conversation=%d", q.Conversation))
			wantRefusal(t, code, ref, 422, inboxwire.CodeNotInConversation)
			_, code, ref = r.watch("conversation=99999")
			wantRefusal(t, code, ref, 404, inboxwire.CodeNotFound)
		})
	})
	t.Run("watch: heartbeats, and the stream outlives the server's timeouts", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore(), func(in *Inbox, srv *http.Server) {
			in.heartbeat = 50 * time.Millisecond
			srv.ReadTimeout, srv.WriteTimeout = 150*time.Millisecond, 150*time.Millisecond
		})
		w, _, ref := r.as("emo").watch("all=1")
		if ref != nil {
			t.Fatalf("%+v", ref)
		}
		w.start()
		select {
		case l := <-w.lines:
			if l.Type != inboxwire.WatchHeartbeat {
				t.Fatalf("%+v", l)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no heartbeat")
		}
		time.Sleep(400 * time.Millisecond)
		q := r.as("wizard").mustSend("emo", "still there?")
		if l := w.next(); l.ID != q.Message {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("watch: the stream ends when the client goes away", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore())
		w, _, _ := r.as("emo").watch("all=1")
		subs := func() int {
			r.in.hub.mu.Lock()
			defer r.in.hub.mu.Unlock()
			return len(r.in.hub.subs)
		}
		if subs() != 1 {
			t.Fatalf("%d watches", subs())
		}
		w.cancel()
		deadline := time.Now().Add(5 * time.Second)
		for subs() != 0 {
			if time.Now().After(deadline) {
				t.Fatal("the watch stayed open after the client left")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(r.traceText(), `"verb":"GET /inbox/watch"`) {
			t.Fatalf("no trace line for the watch:\n%s", r.traceText())
		}
	})
	t.Run("watch: a watch that falls behind is ended so it can resume", func(t *testing.T) {
		var h inboxHub
		s := h.subscribe("emo", 0)
		for i := 0; i <= inboxSubBuffer; i++ {
			h.publish("emo", inboxwire.WatchLine{Type: inboxwire.WatchMessage, ID: int64(i + 1)})
		}
		select {
		case <-s.lagged:
		default:
			t.Fatal("not ended")
		}
		if len(h.subs) != 0 {
			t.Fatal("still subscribed")
		}
	})
}

// ---- store failures, metrics, trace ----

func TestInboxStoreUnavailable(t *testing.T) {
	r := newInboxRig(t, newMemInboxStore())
	r.metrics.SetGauge(metricInboxUp, nil, 1)
	r.store.(*memInboxStore).setFail(errors.New("connection refused"))
	_, code, ref := r.send(inboxwire.SendRequest{To: "emo", Text: "x"})
	wantRefusal(t, code, ref, 503, inboxwire.CodeStoreUnavailable)
	if got := gaugeLine(r.metrics); got != metricInboxUp+" 0" {
		t.Fatalf("tl_inbox_up %q", got)
	}
	_, code, ref = r.read(nil, inboxwire.ToolPi, "")
	wantRefusal(t, code, ref, 503, inboxwire.CodeStoreUnavailable)
	code, ref = r.get(inboxwire.PathList, nil)
	wantRefusal(t, code, ref, 503, inboxwire.CodeStoreUnavailable)
	r.store.(*memInboxStore).setFail(nil)
	if l, _ := r.store.List(context.Background(), "wizard", inboxListQuery{Limit: inboxwire.ListMaxLimit}); len(l.Conversations) != 0 {
		t.Fatal("something was stored")
	}
}

func gaugeLine(m *telemetry.Metrics) string {
	var out strings.Builder
	m.Render(&out)
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, metricInboxUp+" ") {
			return l
		}
	}
	return ""
}

func TestInboxTraceAndMetrics(t *testing.T) {
	r := newInboxRig(t, newMemInboxStore())
	q := r.mustSend("emo", "SECRET-TEXT", sendFile{"secret-name.txt", []byte("FILEBYTES")})
	r.send(inboxwire.SendRequest{To: "wizard", Text: "SECRET-TEXT"})
	r.send(inboxwire.SendRequest{To: "emo", Text: "x"}, sendFile{"secret-empty.txt", nil})
	r.as("emo").read([]int64{q.Message}, inboxwire.ToolPi, "")
	trace := r.traceText()
	lines := strings.Split(strings.TrimSpace(trace), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d trace lines, want one per request:\n%s", len(lines), trace)
	}
	for _, bad := range []string{"SECRET-TEXT", "secret-name", "secret-empty", "FILEBYTES", "RklMRUJZVEVT"} {
		if strings.Contains(trace, bad) {
			t.Fatalf("the trace holds %q:\n%s", bad, trace)
		}
	}
	var e struct {
		Actor, Verb, Tool, Result string
		Status                    int
		Request                   inboxStats
	}
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	if e.Actor != "inbox:wizard" || e.Verb != "POST /inbox/send" || e.Result != "ok" || e.Status != 200 || e.Tool != "claude" ||
		e.Request.To != "emo" || e.Request.Hop != 1 || e.Request.TextBytes != 11 || e.Request.Files != 1 || e.Request.FileBytes != 9 || e.Request.Message != q.Message {
		t.Fatalf("trace line %s", lines[0])
	}
	var out strings.Builder
	r.metrics.Render(&out)
	for _, want := range []string{
		`tl_inbox_requests_total{result="ok",route="send"} 1`,
		`tl_inbox_requests_total{result="self",route="send"} 1`,
		`tl_inbox_requests_total{result="too_large",route="send"} 1`,
		`tl_inbox_requests_total{result="ok",route="read"} 1`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("metrics lack %s:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "tl_inbox_sends_total") {
		t.Error("tl_inbox_sends_total is still served")
	}
}

// ---- socket and start ----

func TestInboxSocket(t *testing.T) {
	t.Run("the socket is world-connectable and a stale one is replaced", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "inbox.sock")
		l, err := listenInbox(p)
		if err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Stat(p)
		if fi.Mode().Perm() != 0o666 {
			t.Fatalf("mode %v", fi.Mode().Perm())
		}
		l.Close()
		stale, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		stale.(*net.UnixListener).SetUnlinkOnClose(false)
		stale.Close()
		l, err = listenInbox(p)
		if err != nil {
			t.Fatalf("stale socket not replaced: %v", err)
		}
		l.Close()
		plain := filepath.Join(dir, "plain")
		os.WriteFile(plain, []byte("x"), 0o600)
		if _, err := listenInbox(plain); err == nil {
			t.Fatal("a regular file was replaced by the socket")
		}
	})
	t.Run("the socket path comes from TL_INBOX_SOCKET, then RUNTIME_DIRECTORY", func(t *testing.T) {
		env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
		cases := []struct {
			m    map[string]string
			want string
		}{
			{map[string]string{"TL_INBOX_SOCKET": "/x/s.sock", "RUNTIME_DIRECTORY": "/run/agent-api"}, "/x/s.sock"},
			{map[string]string{"RUNTIME_DIRECTORY": "/run/agent-api:/run/other"}, "/run/agent-api/inbox.sock"},
			{map[string]string{}, inboxwire.SocketPath},
		}
		for _, c := range cases {
			if got := inboxSocketPath(env(c.m)); got != c.want {
				t.Errorf("%v: %s, want %s", c.m, got, c.want)
			}
		}
	})
	t.Run("store.one-client: without TL_INBOX_DATABASE_URL the inbox stays off", func(t *testing.T) {
		dir := t.TempDir()
		m := telemetry.NewMetrics()
		sock := filepath.Join(dir, "inbox.sock")
		startInbox(func(k string) string { return map[string]string{"TL_INBOX_SOCKET": sock}[k] }, nil, m, newIDGen(nil))
		if _, err := os.Stat(sock); !os.IsNotExist(err) {
			t.Fatalf("socket exists: %v", err)
		}
		// contract Metrics: off is down, so TLInboxDown sees a missing URL.
		if got := gaugeLine(m); got != metricInboxUp+" 0" {
			t.Fatalf("tl_inbox_up %q while the inbox is off, want 0", got)
		}
	})
	t.Run("contract Metrics: a database down at start leaves tl_inbox_up 0 and is retried", func(t *testing.T) {
		dir := t.TempDir()
		sock := filepath.Join(dir, "inbox.sock")
		m := telemetry.NewMetrics()
		store := newMemInboxStore()
		var mu sync.Mutex
		attempts := 0
		var logged []string
		opened := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			runInbox(ctx, inboxRun{
				open: func(context.Context) (inboxStore, error) {
					mu.Lock()
					defer mu.Unlock()
					attempts++
					if attempts == 1 {
						m.SetGauge(metricInboxUp, nil, 0)
						// pgx's errors span lines like this one.
						return nil, errors.New("failed to connect to `user=inbox database=inbox`:\n\t127.0.0.1:5432 (localhost): dial error: connection refused")
					}
					close(opened)
					return store, nil
				},
				path:    sock,
				members: func() []string { return []string{"wizard"} },
				metrics: m,
				retry:   50 * time.Millisecond,
				logf: func(format string, args ...any) {
					mu.Lock()
					defer mu.Unlock()
					logged = append(logged, fmt.Sprintf(format, args...))
				},
			})
		}()
		select {
		case <-opened:
		case <-time.After(5 * time.Second):
			t.Fatal("not retried")
		}
		deadline := time.Now().Add(5 * time.Second)
		for gaugeLine(m) != metricInboxUp+" 1" {
			if time.Now().After(deadline) {
				t.Fatalf("tl_inbox_up %q", gaugeLine(m))
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := os.Stat(sock); err != nil {
			t.Fatalf("no socket: %v", err)
		}
		cancel()
		<-done
		if got := gaugeLine(m); got != metricInboxUp+" 0" {
			t.Fatalf("after stop: %q", got)
		}
		// One line, so grep inbox in the journal keeps the cause.
		mu.Lock()
		defer mu.Unlock()
		if len(logged) != 1 || strings.Contains(logged[0], "\n") || !strings.Contains(logged[0], "inbox is off") || !strings.Contains(logged[0], "dial error: connection refused") {
			t.Fatalf("logged %q", logged)
		}
	})
	t.Run("contract Metrics: tl_inbox_up follows the database ping", func(t *testing.T) {
		store := newMemInboxStore()
		m := telemetry.NewMetrics()
		in := &Inbox{Store: store, Metrics: m, Logf: t.Logf}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go in.maintain(ctx, inboxRun{pingEvery: 20 * time.Millisecond, expireEvery: time.Hour})
		wait := func(want string) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for gaugeLine(m) != want {
				if time.Now().After(deadline) {
					t.Fatalf("tl_inbox_up %q, want %q", gaugeLine(m), want)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		wait(metricInboxUp + " 1")
		store.setFail(errors.New("down"))
		wait(metricInboxUp + " 0")
		store.setFail(nil)
		wait(metricInboxUp + " 1")
	})
	t.Run("unknown routes answer not_found in the refusal shape", func(t *testing.T) {
		r := newInboxRig(t, newMemInboxStore())
		code, ref := r.get("/inbox/nothing", nil)
		wantRefusal(t, code, ref, 404, inboxwire.CodeNotFound)
	})
}
