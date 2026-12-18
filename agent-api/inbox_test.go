package main

import (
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
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"terminal-lobby/inboxwire"
	"terminal-lobby/t3client"
	"terminal-lobby/telemetry"
)

// ---- fake T3: every user's server, in memory ----

type fakeItem struct {
	Position       int     `json:"position"`
	Type           string  `json:"type"`
	Text           *string `json:"text"`
	CreatedBy      *string `json:"createdBy"`
	CreationSource *string `json:"creationSource"`
	SenderThreadID *string `json:"senderThreadId,omitempty"`
}

type fakeThread struct {
	user, id, project, title, runtimeMode, model string
	status                                       string
	activeRun                                    *string
	pending                                      int
	archived                                     bool
	bgTasks                                      int
	queued                                       int
	items                                        []fakeItem
	attachments                                  []map[string]any
	group                                        map[string]any
}

type fakeCall struct {
	user, tool string
	args       map[string]any
}

type fakeUpload struct {
	user, url, mime string
	data            []byte
}

type fakeInboxT3 struct {
	mu       sync.Mutex
	calls    []fakeCall
	threads  map[string]*fakeThread // by user/thread
	projects map[string][]t3client.Project
	uploads  []fakeUpload
	prepared map[string]int // relativeUrl -> sizeBytes
	down     map[string]error
	fail     map[string]error // "user tool" -> error
	block    map[string]bool  // user: every call waits for ctx
	// delay holds "user tool" calls back before T3 sees them; hang lets T3
	// take a "user tool" call and then never answer it.
	delay map[string]time.Duration
	hang  map[string]bool
	next  int
}

func newFakeInboxT3() *fakeInboxT3 {
	return &fakeInboxT3{
		threads:  map[string]*fakeThread{},
		projects: map[string][]t3client.Project{},
		prepared: map[string]int{},
		down:     map[string]error{},
		fail:     map[string]error{},
		block:    map[string]bool{},
		delay:    map[string]time.Duration{},
		hang:     map[string]bool{},
	}
}

func (f *fakeInboxT3) id(prefix string) string {
	f.next++
	return fmt.Sprintf("%s-%d", prefix, f.next)
}

// thread adds a thread to user's server. Items are user messages, in order.
func (f *fakeInboxT3) thread(user, id string, userTexts ...string) *fakeThread {
	f.mu.Lock()
	defer f.mu.Unlock()
	th := &fakeThread{user: user, id: id, project: "proj-own", status: "idle", runtimeMode: "full-access"}
	for _, txt := range userTexts {
		th.addItem("user_message", txt)
	}
	f.threads[user+"/"+id] = th
	return th
}

// addItem adds an item as T3 records it: a user message typed by a person
// in the web client, anything else written by the agent.
func (th *fakeThread) addItem(typ, text string) {
	if typ == "user_message" {
		th.addItemBy(typ, text, "user", "web")
		return
	}
	th.addItemBy(typ, text, "agent", "provider")
}

// addItemBy adds an item with T3's createdBy and creationSource; "" is null.
func (th *fakeThread) addItemBy(typ, text, by, source string) {
	th.addItemFrom(typ, text, by, source, "")
}

// addItemFrom is addItemBy with T3's senderThreadId, set when an agent in
// another thread sent the message.
func (th *fakeThread) addItemFrom(typ, text, by, source, senderThread string) {
	ptr := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	pos := len(th.items) + 1
	th.items = append(th.items, fakeItem{Position: pos, Type: typ, Text: &text, CreatedBy: ptr(by), CreationSource: ptr(source), SenderThreadID: ptr(senderThread)})
}

func (f *fakeInboxT3) get(user, id string) *fakeThread {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.threads[user+"/"+id]
}

func (f *fakeInboxT3) recorded() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCall(nil), f.calls...)
}

func (f *fakeInboxT3) callsTo(user, tool string) []fakeCall {
	var out []fakeCall
	for _, c := range f.recorded() {
		if c.user == user && c.tool == tool {
			out = append(out, c)
		}
	}
	return out
}

func fakeNotFound(tool string) error {
	return &t3client.ToolError{Tool: tool, Code: "not_found", Message: "Thread not found."}
}

func fakeNoAnswer(err error) error {
	return fmt.Errorf("t3client: %w", &url.Error{Op: "Post", URL: "http://127.0.0.1:1/mcp", Err: err})
}

func (f *fakeInboxT3) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	f.mu.Lock()
	delay, hang := f.delay[user+" "+tool], f.hang[user+" "+tool]
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, fakeNoAnswer(ctx.Err())
		}
	}
	raw, err := f.call(ctx, user, tool, args)
	if hang && err == nil {
		<-ctx.Done()
		return nil, fakeNoAnswer(ctx.Err())
	}
	return raw, err
}

func (f *fakeInboxT3) call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	var a map[string]any
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{user, tool, a})
	block, down, fail := f.block[user], f.down[user], f.fail[user+" "+tool]
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, fakeNoAnswer(ctx.Err())
	}
	if down != nil {
		return nil, down
	}
	if fail != nil {
		return nil, fail
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	str := func(k string) string { s, _ := a[k].(string); return s }
	out := func(v any) (json.RawMessage, error) { b, err := json.Marshal(v); return b, err }
	switch tool {
	case "t3_thread_read":
		th := f.threads[user+"/"+str("threadId")]
		if th == nil {
			return nil, fakeNotFound(tool)
		}
		limit := 100
		if l, ok := a["limit"].(float64); ok {
			limit = int(l)
		}
		before := len(th.items) + 1
		if b, ok := a["beforePosition"].(float64); ok {
			before = int(b)
		}
		maxChars := 2000
		if m, ok := a["maxCharsPerItem"].(float64); ok {
			maxChars = int(m)
		}
		var eligible []fakeItem
		for _, it := range th.items {
			if it.Position < before {
				if it.Text != nil && len(*it.Text) > maxChars {
					cut := (*it.Text)[:maxChars]
					it.Text = &cut
				}
				eligible = append(eligible, it)
			}
		}
		page := eligible
		if len(page) > limit {
			page = page[len(page)-limit:]
		}
		// T3 0.1.16 fits a page in about 30 KB (timelineItemsWithinBudget),
		// keeping the newest items that fit.
		size, keep := 0, 0
		for i := len(page) - 1; i >= 0; i-- {
			b, _ := json.Marshal(page[i])
			if size+len(b) > fakeReadBudget && keep > 0 {
				break
			}
			size += len(b)
			keep++
		}
		page = page[len(page)-keep:]
		var earlier *int
		if len(page) > 0 && len(page) < len(eligible) {
			p := page[0].Position
			earlier = &p
		}
		bg := make([]map[string]string, th.bgTasks)
		for i := range bg {
			bg[i] = map[string]string{"id": "bg"}
		}
		return out(map[string]any{
			"thread": map[string]any{
				"threadId": th.id, "projectId": th.project, "title": th.title, "status": th.status,
				"activeRunId": th.activeRun, "pendingRequestCount": th.pending, "archived": th.archived,
				"runtimeMode": th.runtimeMode, "pendingBackgroundTasks": bg,
			},
			"items": page, "hasMore": earlier != nil, "earlierPosition": earlier,
		})
	case "t3_project_list":
		return out(map[string]any{"projects": f.projects[user], "nextCursor": nil})
	case "t3_project_create":
		root := str("workspaceRoot")
		for _, p := range f.projects[user] {
			if filepath.Clean(p.WorkspaceRoot) == filepath.Clean(root) {
				return nil, &t3client.ToolError{Tool: tool, Code: "invalid_request", Message: "registered"}
			}
		}
		p := t3client.Project{ID: f.id("proj"), Title: str("title"), WorkspaceRoot: root}
		f.projects[user] = append(f.projects[user], p)
		return out(map[string]any{"id": p.ID, "title": p.Title, "workspaceRoot": p.WorkspaceRoot})
	case "t3_thread_launch":
		sel, _ := a["modelSelection"].(map[string]any)
		model, _ := sel["model"].(string)
		th := &fakeThread{user: user, id: f.id("th"), project: str("projectId"), title: str("title"),
			runtimeMode: str("runtimeMode"), model: model, status: "idle"}
		f.threads[user+"/"+th.id] = th
		return out(map[string]any{"threadId": th.id, "link": "t3://" + th.id, "projectId": th.project})
	case "t3_thread_send", "t3_thread_send_attachments":
		th := f.threads[user+"/"+str("threadId")]
		if th == nil {
			return nil, fakeNotFound(tool)
		}
		// T3 0.1.16 records an MCP send as created by agent, with a
		// senderThreadId only when a T3 thread sent it; agent-api is none.
		// T3 takes no message into an archived thread: t3_thread_send
		// answers ThreadManagementThreadArchivedError, and
		// t3_thread_send_attachments refuses before it dispatches.
		if th.archived && tool == "t3_thread_send_attachments" {
			return nil, &t3client.ToolError{Tool: tool, Code: "invalid_request", Message: "Unarchive the target thread before sending attachments."}
		}
		if th.archived {
			return nil, &t3client.ToolError{Tool: tool, Code: "thread_not_sendable", Message: "Thread " + th.id + " is archived and cannot receive messages."}
		}
		// A message sent over MCP that would steer a running turn waiting
		// on a runtime request is refused
		// (OrchestratorSteerBlockedByQuestionError). Mode queue does not
		// steer; t3_thread_send_attachments always sends with mode auto.
		if th.activeRun != nil && th.pending > 0 && (tool == "t3_thread_send_attachments" || str("mode") != "queue") {
			return nil, &t3client.ToolError{Tool: tool, Code: "thread_not_sendable", Message: "Thread " + th.id + " is waiting for an answer to a request."}
		}
		if th.activeRun != nil && str("mode") == "queue" {
			th.queued++
		}
		th.addItemBy("user_message", str("message"), "agent", "mcp")
		if atts, ok := a["attachments"].([]any); ok {
			for _, x := range atts {
				m, _ := x.(map[string]any)
				th.attachments = append(th.attachments, m)
			}
		}
		th.status = "running"
		return out(map[string]any{"runId": f.id("run")})
	case "t3_attachment_prepare_upload":
		up, _ := a["upload"].(map[string]any)
		size, _ := up["sizeBytes"].(float64)
		id := f.id("att")
		rel := "/api/attachments/upload/sig-" + id
		f.prepared[user+" "+rel] = int(size)
		return out(map[string]any{"attachmentId": id, "relativeUrl": rel, "uploadUrl": "https://public.example" + rel, "expiresAt": "later"})
	case "t3_queue":
		th := f.threads[user+"/"+str("threadId")]
		if th == nil {
			return nil, fakeNotFound(tool)
		}
		items := make([]map[string]any, th.queued)
		for i := range items {
			items[i] = map[string]any{"queuedRunId": "q", "text": "queued", "truncated": false}
		}
		return out(map[string]any{"items": items, "nextCursor": nil})
	case "t3_thread_organize":
		th := f.threads[user+"/"+str("threadId")]
		if th == nil {
			return nil, fakeNotFound(tool)
		}
		// T3's decider refuses archiving an archived thread and
		// unarchiving one that is not archived.
		switch str("action") {
		case "archive":
			if th.archived {
				return nil, &t3client.ToolError{Tool: tool, Code: "orchestration_error", Message: "Thread " + th.id + " is already archived."}
			}
			th.archived = true
		case "unarchive":
			if !th.archived {
				return nil, &t3client.ToolError{Tool: tool, Code: "orchestration_error", Message: "Thread " + th.id + " is not archived."}
			}
			th.archived = false
		}
		return out(map[string]any{"threadId": th.id})
	case "t3_thread_group":
		th := f.threads[user+"/"+str("threadId")]
		if th == nil {
			return nil, fakeNotFound(tool)
		}
		g, _ := a["group"].(map[string]any)
		if str("action") != "group" || g == nil {
			return nil, &t3client.ToolError{Tool: tool, Code: "invalid_request", Message: "group requires `group`"}
		}
		th.group = g
		return out(map[string]any{"sequence": 1})
	}
	return nil, &t3client.RPCError{Code: -32602, Message: "Tool '" + tool + "' not found"}
}

// fakeReadBudget is T3 0.1.16's byte budget for one t3_thread_read page.
const fakeReadBudget = 30000

func (f *fakeInboxT3) Upload(ctx context.Context, user, relativeURL, contentType string, body []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeCall{user, "attachment_upload", map[string]any{"url": relativeURL}})
	if f.prepared[user+" "+relativeURL] != len(body) {
		return &t3client.HTTPError{Status: 400, Message: "size mismatch"}
	}
	f.uploads = append(f.uploads, fakeUpload{user, relativeURL, contentType, append([]byte(nil), body...)})
	return nil
}

// ---- rig: Inbox.Handler on a real unix socket ----

type inboxRig struct {
	t       *testing.T
	in      *Inbox
	t3      *fakeInboxT3
	client  *http.Client
	trace   *bytes.Buffer
	metrics *telemetry.Metrics

	mu      sync.Mutex
	caller  string
	members []string
	now     time.Time
}

func newInboxRig(t *testing.T) *inboxRig {
	t.Helper()
	dir, err := os.MkdirTemp("", "tlinbox")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "inbox.sock")
	signer, err := inboxwire.NewSigner(bytes.Repeat([]byte{7}, inboxwire.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	r := &inboxRig{
		t: t, t3: newFakeInboxT3(), trace: &bytes.Buffer{}, metrics: telemetry.NewMetrics(),
		caller: "wizard", members: []string{"emo", "ivanpetrov", "wizard"},
		now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC),
	}
	me := uint32(os.Getuid())
	r.in = &Inbox{
		T3:     r.t3,
		Signer: signer,
		Members: func() ([]string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return append([]string(nil), r.members...), nil
		},
		LookupUID: func(uid uint32) (string, error) {
			if uid != me {
				return "", fmt.Errorf("unknown uid %d", uid)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.caller, nil
		},
		Display: func(u string) string {
			if u == "ivanpetrov" {
				return "Ivan"
			}
			return u
		},
		Home:   func(u string) (string, error) { return "/home/" + u, nil },
		Model:  "claude-opus-5-5",
		Effort: "high",
		Now: func() time.Time {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.now
		},
		Trace:   NewTraceTo(r.trace),
		Metrics: r.metrics,
		IDs:     newIDGen(nil),
		Logf:    t.Logf,
	}
	l, err := listenInbox(sock)
	if err != nil {
		t.Fatal(err)
	}
	// The handler is looked up per request, so a test can swap in a fresh
	// Inbox, as after a restart.
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		in := r.in
		r.mu.Unlock()
		in.Handler().ServeHTTP(w, req)
	}), ConnContext: inboxConnContext}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	r.client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
	return r
}

func (r *inboxRig) as(user string) *inboxRig {
	r.mu.Lock()
	r.caller = user
	r.mu.Unlock()
	return r
}

func (r *inboxRig) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

type sendFile struct {
	name string
	data []byte
	// realPath is the resolved path tl-inbox names for the file; "" sends
	// no such header.
	realPath string
}

// post sends a raw request part and files.
func (r *inboxRig) post(reqJSON string, files ...sendFile) (int, inboxwire.Result) {
	r.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField(inboxwire.RequestPart, reqJSON); err != nil {
		r.t.Fatal(err)
	}
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, inboxwire.FilePart, f.name))
		h.Set("Content-Type", "application/octet-stream")
		if f.realPath != "" {
			h.Set(inboxRealPathHeader, url.PathEscape(f.realPath))
		}
		fw, err := mw.CreatePart(h)
		if err != nil {
			r.t.Fatal(err)
		}
		fw.Write(f.data)
	}
	mw.Close()
	resp, err := r.client.Post("http://inbox"+inboxwire.PathSend, mw.FormDataContentType(), &body)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var res inboxwire.Result
	b, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(b, &res); err != nil {
		r.t.Fatalf("send answered %d %s", resp.StatusCode, b)
	}
	return resp.StatusCode, res
}

func (r *inboxRig) send(req inboxwire.SendRequest, files ...sendFile) (int, inboxwire.Result) {
	r.t.Helper()
	b, _ := json.Marshal(req)
	return r.post(string(b), files...)
}

func (r *inboxRig) contacts() (int, []byte) {
	r.t.Helper()
	resp, err := r.client.Get("http://inbox" + inboxwire.PathContacts)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// newSend is wizard's thread w1 asking ivanpetrov, as a delivered message.
func (r *inboxRig) newSend(text string) (inboxwire.Result, *fakeThread) {
	r.t.Helper()
	if r.t3.get("wizard", "w1") == nil {
		r.t3.thread("wizard", "w1", "please ask Ivan about the shop")
	}
	code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: text, Thread: "w1"})
	if code != 200 || res.Status != inboxwire.StatusDelivered {
		r.t.Fatalf("new send: %d %+v", code, res)
	}
	addr, err := inboxwire.ParseAddress(res.Thread)
	if err != nil || addr.User != "ivanpetrov" {
		r.t.Fatalf("delivered to %q", res.Thread)
	}
	return res, r.t3.get("ivanpetrov", addr.Thread)
}

// lastHeader parses the newest user message of a thread.
func lastHeader(t *testing.T, th *fakeThread) (inboxwire.Header, string) {
	t.Helper()
	if th == nil || len(th.items) == 0 {
		t.Fatal("thread has no message")
	}
	h, body, ok := inboxwire.ParseMessage(*th.items[len(th.items)-1].Text)
	if !ok {
		t.Fatalf("no header in %q", *th.items[len(th.items)-1].Text)
	}
	return h, body
}

func (r *inboxRig) verify(tok string) inboxwire.Token {
	r.t.Helper()
	got, err := r.in.Signer.Verify(tok)
	if err != nil {
		r.t.Fatalf("token: %v", err)
	}
	return got
}

// wantDeliveryFailed checks the answer when the recipient's T3 answered
// with an error, answered the first call but not a later one, or agent-api
// failed before delivering: 502 delivery_failed, never offline or 503
// (send.fail-fast-offline).
func wantDeliveryFailed(t *testing.T, code int, res inboxwire.Result) {
	t.Helper()
	if res.Status != inboxwire.StatusRefused || res.Reason != inboxwire.ReasonDeliveryFailed || code != http.StatusBadGateway {
		t.Fatalf("got %d %+v, want 502 refused %s", code, res, inboxwire.ReasonDeliveryFailed)
	}
}

func wantRefused(t *testing.T, code int, res inboxwire.Result, status int, reason inboxwire.Reason) {
	t.Helper()
	if code != status || res.Status != inboxwire.StatusRefused || res.Reason != reason {
		t.Fatalf("got %d %+v, want %d refused %s", code, res, status, reason)
	}
}

// wantMaybeDelivered checks the answer to a send T3 took without
// confirming: 202 maybe_delivered, never a refusal or offline
// (send.fail-fast-offline).
func wantMaybeDelivered(t *testing.T, code int, res inboxwire.Result) {
	t.Helper()
	if code != http.StatusAccepted || res.Status != inboxwire.StatusMaybeDelivered || res.Reason != "" {
		t.Fatalf("got %d %+v, want 202 maybe_delivered", code, res)
	}
}

// slowOwnHopRead stands in for user's own T3 during the hop walk, the
// t3_thread_read with maxCharsPerItem inboxHopChars: it holds the read until
// the send's deadline has passed, then answers it, or with fail fails it as
// a T3 that does not answer.
type slowOwnHopRead struct {
	*fakeInboxT3
	user string
	fail bool
	// hold, when set, answers the hop read after hold instead of at the
	// deadline.
	hold time.Duration
}

func (w *slowOwnHopRead) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	a, _ := args.(map[string]any)
	if user == w.user && tool == "t3_thread_read" && a["maxCharsPerItem"] == inboxHopChars {
		if w.fail {
			return nil, fakeNoAnswer(errors.New("connect: connection refused"))
		}
		if w.hold > 0 {
			time.Sleep(w.hold)
		} else {
			<-ctx.Done()
		}
		return w.fakeInboxT3.Call(context.WithoutCancel(ctx), user, tool, args)
	}
	return w.fakeInboxT3.Call(ctx, user, tool, args)
}

// ---- tests, one per requirement ID ----

func TestInboxContacts(t *testing.T) {
	t.Run("contacts.list: every member but the caller, with display names, sorted", func(t *testing.T) {
		r := newInboxRig(t)
		code, b := r.as("wizard").contacts()
		var got []inboxwire.Contact
		if code != 200 || json.Unmarshal(b, &got) != nil {
			t.Fatalf("%d %s", code, b)
		}
		want := []inboxwire.Contact{{User: "emo", Display: "emo"}, {User: "ivanpetrov", Display: "Ivan"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("members.everyone-with-t3: the member list is re-read per request", func(t *testing.T) {
		r := newInboxRig(t)
		r.mu.Lock()
		r.members = []string{"ivanpetrov"}
		r.mu.Unlock()
		code, b := r.as("wizard").contacts()
		if code != http.StatusForbidden || !strings.Contains(string(b), `"unknown_member"`) {
			t.Fatalf("a caller without a T3 server got %d %s", code, b)
		}
		r.mu.Lock()
		r.members = []string{"ancamilea", "ivanpetrov", "wizard"}
		r.mu.Unlock()
		code, b = r.contacts()
		if code != 200 || !strings.Contains(string(b), `"ancamilea"`) {
			t.Fatalf("a gained server did not apply at once: %d %s", code, b)
		}
		r.t3.thread("wizard", "w1")
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "emo", Text: "hi", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonUnknownMember)
		if !strings.Contains(res.Message, "contacts") {
			t.Fatalf("refusal does not suggest the contacts tool: %q", res.Message)
		}
	})
}

func TestInboxSendRules(t *testing.T) {
	t.Run("send.no-self: a send to the sender's own account is refused", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "wizard", Text: "hi", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonSelf)
		if len(r.t3.callsTo("wizard", "t3_thread_launch")) != 0 {
			t.Fatal("a self send launched a thread")
		}
	})
	t.Run("send.from-t3-thread-only: a thread unknown to the sender's own T3 is refused", func(t *testing.T) {
		r := newInboxRig(t)
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "not-mine"})
		wantRefused(t, code, res, 422, inboxwire.ReasonNotT3Thread)
		if calls := r.t3.recorded(); len(calls) != 1 || calls[0].user != "wizard" || calls[0].tool != "t3_thread_read" {
			t.Fatalf("calls %+v, want only the sender's own read", calls)
		}
		code, res = r.post(`{"kind":"new","to":"ivanpetrov","text":"hi"}`)
		wantRefused(t, code, res, 422, inboxwire.ReasonNotT3Thread)
	})
	t.Run("send.sender-from-os: the request names no sender and the header names the peer", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("emo", "e1")
		code, res := r.as("emo").post(`{"kind":"new","to":"ivanpetrov","text":"hi","thread":"e1","from":"wizard"}`)
		wantRefused(t, code, res, 422, inboxwire.ReasonBadRequest)
		code, res = r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "e1"})
		if code != 200 {
			t.Fatalf("%d %+v", code, res)
		}
		addr, _ := inboxwire.ParseAddress(res.Thread)
		h, _ := lastHeader(t, r.t3.get("ivanpetrov", addr.Thread))
		if h.FromUser != "emo" || h.ReplyThread != "e1" {
			t.Fatalf("header names %s/%s, want emo/e1", h.FromUser, h.ReplyThread)
		}
	})
	t.Run("send.async: a send returns delivered without waiting for a reply", func(t *testing.T) {
		r := newInboxRig(t)
		res, _ := r.newSend("hi")
		for _, c := range r.t3.recorded() {
			if c.tool == "t3_thread_wait" {
				t.Fatal("the send waited on the recipient's run")
			}
		}
		if res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
	})
}

func TestInboxNoNewFromSupervised(t *testing.T) {
	t.Run("inbox.no-new-from-supervised: a new conversation from a Supervised thread is refused before any call to the recipient", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		before := len(r.t3.recorded())
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "emo", Text: "fyi", Thread: th.id})
		wantRefused(t, code, res, 422, inboxwire.ReasonSupervisedNoNew)
		if res.Message == "" {
			t.Fatal("the refusal has no sentence")
		}
		for _, c := range r.t3.recorded()[before:] {
			if c.user != "ivanpetrov" || c.tool != "t3_thread_read" {
				t.Fatalf("call %s on %s's T3 for a refused send", c.tool, c.user)
			}
		}
		r.in.rateMu.Lock()
		slots := len(r.in.rate["ivanpetrov"])
		r.in.rateMu.Unlock()
		if slots != 0 {
			t.Fatalf("%d rate slots taken by a refused send", slots)
		}
	})
	t.Run("inbox.no-new-from-supervised: a Supervised thread still replies, and the owner's other threads still start conversations", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		if res := r.replyFrom("ivanpetrov", th.id, h.Token, "Stripe"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("reply from the Supervised Inbox thread: %+v", res)
		}
		r.t3.thread("ivanpetrov", "infra", "ask emo about the shop")
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "emo", Text: "fyi", Thread: "infra"})
		if code != 200 || res.Status != inboxwire.StatusDelivered {
			t.Fatalf("new send from a full-access thread: %d %+v", code, res)
		}
	})
}

// TestInboxDeliveryFailedIsNotOffline: offline names a recipient T3 that
// does not answer, and no other cause (send.fail-fast-offline). A T3 that
// answers with an error, or agent-api failing before it delivers, is
// delivery_failed.
func TestInboxDeliveryFailedIsNotOffline(t *testing.T) {
	cases := []struct {
		name, tool string
		err        error
		want       string
	}{
		{"a launch T3 refuses", "t3_thread_launch", &t3client.ToolError{Tool: "t3_thread_launch", Code: "invalid_request", Message: "unknown model"},
			"Ivan's T3 server answered with an error, so nothing was delivered (opening the Inbox thread failed)."},
		{"a send T3 answers with HTTP 500", "t3_thread_send", &t3client.HTTPError{Status: 500, Message: "boom"},
			"Ivan's T3 server answered with an error, so nothing was delivered (delivering the message failed)."},
		{"a project create T3 refuses", "t3_project_create", &t3client.ToolError{Tool: "t3_project_create", Code: "internal", Message: "disk full"},
			"Ivan's T3 server answered with an error, so nothing was delivered (finding the ~/code project failed)."},
		{"a JSON-RPC error", "t3_thread_launch", &t3client.RPCError{Code: -32603, Message: "internal"},
			"Ivan's T3 server answered with an error, so nothing was delivered (opening the Inbox thread failed)."},
	}
	for _, c := range cases {
		t.Run("send.fail-fast-offline: "+c.name, func(t *testing.T) {
			r := newInboxRig(t)
			r.t3.thread("wizard", "w1")
			if c.tool == "t3_project_create" {
				r.t3.projects["ivanpetrov"] = nil
			}
			r.t3.fail["ivanpetrov "+c.tool] = c.err
			code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
			wantDeliveryFailed(t, code, res)
			if res.Message != c.want {
				t.Fatalf("message %q, want %q", res.Message, c.want)
			}
		})
	}
	t.Run("send.fail-fast-offline: agent-api cannot mint a credential", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		r.t3.down["ivanpetrov"] = &t3client.AuthError{Err: errors.New("sudo: a password is required")}
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantDeliveryFailed(t, code, res)
		if want := "agent-api could not get a credential for Ivan's T3 server, so nothing was delivered."; res.Message != want {
			t.Fatalf("message %q, want %q", res.Message, want)
		}
	})
	t.Run("send.fail-fast-offline: agent-api cannot look up the recipient's home folder", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		r.in.Home = func(u string) (string, error) {
			if u == "ivanpetrov" {
				return "", errors.New("user: unknown user ivanpetrov")
			}
			return "/home/" + u, nil
		}
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantDeliveryFailed(t, code, res)
		if len(r.t3.callsTo("ivanpetrov", "t3_thread_launch")) != 0 {
			t.Fatal("a thread was launched")
		}
	})
	t.Run("send.fail-fast-offline: a reply T3 refuses for another cause", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.fail["wizard t3_thread_send"] = &t3client.ToolError{Tool: "t3_thread_send", Code: "invalid_request", Message: "nope"}
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		wantDeliveryFailed(t, code, res)
	})
}

func TestInboxFailFastOffline(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"connection refused", fmt.Errorf("t3client: %w", &url.Error{Op: "Post", URL: "http://127.0.0.1:3776/mcp", Err: errors.New("connect: connection refused")}), "Ivan's T3 server is not running"},
		{"no T3 server", fmt.Errorf("t3client: user ivanpetrov: %w", t3client.ErrNoServer), "Ivan's T3 server is not running"},
		{"a sign-in that cannot reach T3", &t3client.AuthError{Err: &url.Error{Op: "Post", URL: "http://127.0.0.1:3776/api/auth", Err: errors.New("connect: connection refused")}}, "Ivan's T3 server is not running"},
	}
	for _, c := range cases {
		t.Run("send.fail-fast-offline: "+c.name, func(t *testing.T) {
			r := newInboxRig(t)
			r.t3.thread("wizard", "w1")
			r.t3.down["ivanpetrov"] = c.err
			code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
			wantRefused(t, code, res, 503, inboxwire.ReasonOffline)
			if res.Message != c.want {
				t.Fatalf("message %q, want %q", res.Message, c.want)
			}
			var onIvan []string
			for _, call := range r.t3.recorded() {
				if call.user == "ivanpetrov" {
					onIvan = append(onIvan, call.tool)
				}
			}
			if len(onIvan) != 1 {
				t.Fatalf("calls to the recipient %v, want exactly one and no retry", onIvan)
			}
		})
	}
	t.Run("send.fail-fast-offline, outcome.delivery-under-5s: a server that hangs is refused at the first-call timeout", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.firstCallTimeout = 50 * time.Millisecond
		r.t3.thread("wizard", "w1")
		r.t3.block["ivanpetrov"] = true
		start := time.Now()
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantRefused(t, code, res, 503, inboxwire.ReasonOffline)
		if d := time.Since(start); d > 3*time.Second {
			t.Fatalf("took %v", d)
		}
	})
	t.Run("send.fail-fast-offline: a reply to a server that is down", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.down["wizard"] = fmt.Errorf("t3client: %w", &url.Error{Op: "Post", URL: "x", Err: errors.New("refused")})
		// The sender's own read is on ivanpetrov's T3, which is up.
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		wantRefused(t, code, res, 503, inboxwire.ReasonOffline)
		if res.Message != "wizard's T3 server is not running" {
			t.Fatalf("message %q", res.Message)
		}
	})
	t.Run("send.fail-fast-offline, outcome.delivery-under-5s: slow checks do not cut the delivery short", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.sendTimeout = 150 * time.Millisecond
		r.t3.thread("wizard", "w1")
		// The launch uses most of the checks' time; the send then has its
		// own deadline.
		r.t3.delay["ivanpetrov t3_thread_launch"] = 120 * time.Millisecond
		r.t3.delay["ivanpetrov t3_thread_send"] = 100 * time.Millisecond
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		if code != 200 || res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%d %+v", code, res)
		}
	})
	t.Run("send.fail-fast-offline: a new message T3 takes without confirming is answered maybe_delivered, not offline, and kept", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.postTimeout = 50 * time.Millisecond
		for i := 0; i < inboxRateLimit-1; i++ {
			r.newSend(fmt.Sprintf("q%d", i))
		}
		r.t3.hang["ivanpetrov t3_thread_send"] = true
		before := len(r.t3.recorded())
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "the last one", Thread: "w1"})
		wantMaybeDelivered(t, code, res)
		if !strings.Contains(res.Message, "may have been delivered") || !strings.Contains(res.Message, "Do not send it again") {
			t.Fatalf("message %q", res.Message)
		}
		if addr, err := inboxwire.ParseAddress(res.Thread); err != nil || addr.User != "ivanpetrov" || r.t3.get("ivanpetrov", addr.Thread) == nil {
			t.Fatalf("thread %q: want the Inbox thread that may hold the message", res.Thread)
		}
		var m strings.Builder
		r.metrics.Render(&m)
		if want := `tl_inbox_sends_total{kind="new",result="maybe_delivered"} 1`; !strings.Contains(m.String(), want) {
			t.Fatalf("metrics lack %s:\n%s", want, m.String())
		}
		var sends int
		for _, c := range r.t3.recorded()[before:] {
			switch c.tool {
			case "t3_thread_organize":
				t.Fatal("a thread that may hold the message was archived")
			case "t3_thread_send":
				sends++
				if id, _ := c.args["clientRequestId"].(string); !strings.HasPrefix(id, "tl-inbox-") {
					t.Fatalf("t3_thread_send without a clientRequestId: %v", c.args)
				}
			}
		}
		if sends != 1 {
			t.Fatalf("%d sends, want 1 and no retry", sends)
		}
		// rate.new-conversations: the message may have opened a
		// conversation, so its slot is kept and the window is now full.
		delete(r.t3.hang, "ivanpetrov t3_thread_send")
		code, res = r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "again", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonRateLimited)
	})
	t.Run("send.fail-fast-offline, loop.repeat-replies-count: a reply T3 takes without confirming is answered maybe_delivered and keeps its hop", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.postTimeout = 50 * time.Millisecond
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.hang["wizard t3_thread_send"] = true
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		wantMaybeDelivered(t, code, res)
		if res.Thread != "wizard/w1" {
			t.Fatalf("thread %q", res.Thread)
		}
		if !strings.Contains(res.Message, "may have been delivered") {
			t.Fatalf("message %q", res.Message)
		}
		delete(r.t3.hang, "wizard t3_thread_send")
		if res := r.replyFrom("ivanpetrov", th.id, h.Token, "answer"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if rh, _ := lastHeader(t, r.t3.get("wizard", "w1")); rh.Hop != 3 {
			t.Fatalf("hop %d, want 3: the unconfirmed reply was hop 2", rh.Hop)
		}
	})
	t.Run("send.fail-fast-offline: a refused delivery never archives a thread that holds a message", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		// T3 answers an error, yet the thread holds a message, so it stays.
		r.t3.fail["ivanpetrov t3_thread_send"] = &t3client.HTTPError{Status: 500, Message: "boom"}
		r.t3.mu.Lock()
		r.t3.projects["ivanpetrov"] = []t3client.Project{{ID: "p1", Title: "code", WorkspaceRoot: "/home/ivanpetrov/code"}}
		r.t3.mu.Unlock()
		hold := &holdsMessage{fakeInboxT3: r.t3}
		r.in.T3 = hold
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantDeliveryFailed(t, code, res)
		if len(r.t3.callsTo("ivanpetrov", "t3_thread_organize")) != 0 {
			t.Fatal("a thread holding a message was archived")
		}
		if len(r.t3.callsTo("ivanpetrov", "t3_thread_read")) != 1 {
			t.Fatal("the thread was not read before deciding")
		}
	})
	t.Run("send.fail-fast-offline: a final send that cannot connect, after the first call answered, is delivery_failed, not delivered, and is undone", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		r.t3.fail["ivanpetrov t3_thread_send"] = fakeNoAnswer(refused)
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantDeliveryFailed(t, code, res)
		if strings.Contains(res.Message, "may have been delivered") {
			t.Fatalf("message %q: T3 never got the message", res.Message)
		}
		if org := r.t3.callsTo("ivanpetrov", "t3_thread_organize"); len(org) != 1 || org[0].args["action"] != "archive" {
			t.Fatalf("organize %+v: the empty thread was not archived", org)
		}
		r.in.rateMu.Lock()
		slots := len(r.in.rate["wizard"])
		r.in.rateMu.Unlock()
		if slots != 0 {
			t.Fatalf("%d rate slots kept for a message that was not delivered", slots)
		}
	})
	t.Run("send.fail-fast-offline, send.from-t3-thread-only: the sender's own T3 down is not offline", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.down["wizard"] = fmt.Errorf("t3client: %w", &url.Error{Op: "Post", URL: "x", Err: errors.New("refused")})
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonNotT3Thread)
		if !strings.Contains(res.Message, "your own T3 server did not answer") {
			t.Fatalf("message %q", res.Message)
		}
	})
	t.Run("send.fail-fast-offline, send.from-t3-thread-only: the sender's own T3 failing the hop read is not offline", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.in.T3 = &slowOwnHopRead{fakeInboxT3: r.t3, user: "ivanpetrov", fail: true}
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		wantRefused(t, code, res, 422, inboxwire.ReasonNotT3Thread)
	})
	t.Run("send.fail-fast-offline: a hop walk that uses up the checks' time is not reported as the recipient offline", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.in.sendTimeout = 100 * time.Millisecond
		r.in.T3 = &slowOwnHopRead{fakeInboxT3: r.t3, user: "ivanpetrov"}
		before := len(r.t3.callsTo("wizard", "t3_thread_read"))
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		wantRefused(t, code, res, 422, inboxwire.ReasonNotT3Thread)
		if strings.Contains(res.Message, "wizard") {
			t.Fatalf("message %q blames the recipient", res.Message)
		}
		if n := len(r.t3.callsTo("wizard", "t3_thread_read")) - before; n != 0 {
			t.Fatalf("%d reads on the recipient's T3 after the deadline", n)
		}
	})
	t.Run("send.fail-fast-offline: a launch that hangs after the first call answered is not offline", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.sendTimeout = 150 * time.Millisecond
		r.t3.thread("wizard", "w1")
		r.t3.hang["ivanpetrov t3_thread_launch"] = true
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		if res.Reason == inboxwire.ReasonOffline || code == http.StatusServiceUnavailable {
			t.Fatalf("got %d %+v: T3 answered the first call, so it is not offline", code, res)
		}
		wantDeliveryFailed(t, code, res)
		if len(r.t3.callsTo("ivanpetrov", "t3_project_list")) != 1 {
			t.Fatal("the first call did not happen")
		}
		r.in.rateMu.Lock()
		slots := len(r.in.rate["wizard"])
		r.in.rateMu.Unlock()
		if slots != 0 {
			t.Fatalf("%d rate slots kept for a message that was never sent", slots)
		}
	})
	t.Run("send.fail-fast-offline: an attachment upload that hangs after the first call answered is not offline", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.postTimeout = 50 * time.Millisecond
		r.t3.thread("wizard", "w1")
		r.t3.hang["ivanpetrov t3_attachment_prepare_upload"] = true
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "see the log", Thread: "w1"},
			sendFile{name: "log.txt", data: []byte("line\n")})
		if res.Reason == inboxwire.ReasonOffline || code == http.StatusServiceUnavailable {
			t.Fatalf("got %d %+v: T3 answered the first call, so it is not offline", code, res)
		}
		wantDeliveryFailed(t, code, res)
		if len(r.t3.callsTo("ivanpetrov", "t3_thread_send_attachments")) != 0 {
			t.Fatal("the message was sent without its file")
		}
		if org := r.t3.callsTo("ivanpetrov", "t3_thread_organize"); len(org) != 1 || org[0].args["action"] != "archive" {
			t.Fatalf("organize %+v: the empty thread was not archived", org)
		}
	})
	t.Run("send.fail-fast-offline: a reply whose unarchive gets no answer after the first read answered is not offline", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status, th.archived = "completed", true
		r.t3.mu.Unlock()
		r.in.sendTimeout = 150 * time.Millisecond
		r.t3.delay["ivanpetrov t3_thread_organize"] = time.Hour
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: rh.Token, Text: "thanks", Thread: "w1"})
		wantDeliveryFailed(t, code, res)
	})
	t.Run("send.fail-fast-offline: a slow hop walk on the sender's own T3 does not shorten the recipient's first call", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		// The hop walk uses 250 of the checks' 300 ms; Ivan's healthy T3,
		// here wizard's, answers its first call in 100 ms, inside the 200 ms
		// first-call limit.
		r.in.sendTimeout = 300 * time.Millisecond
		r.in.firstCallTimeout = 200 * time.Millisecond
		r.in.T3 = &slowOwnHopRead{fakeInboxT3: r.t3, user: "ivanpetrov", hold: 250 * time.Millisecond}
		r.t3.delay["wizard t3_thread_read"] = 100 * time.Millisecond
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		if code != 200 || res.Status != inboxwire.StatusDelivered {
			t.Fatalf("got %d %+v, want delivered", code, res)
		}
	})
	t.Run("send.fail-fast-offline: a slow read of the sender's own thread does not shorten a new conversation's first call", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		r.in.sendTimeout = 300 * time.Millisecond
		r.in.firstCallTimeout = 200 * time.Millisecond
		r.t3.delay["wizard t3_thread_read"] = 250 * time.Millisecond
		r.t3.delay["ivanpetrov t3_project_list"] = 100 * time.Millisecond
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		if res.Reason == inboxwire.ReasonOffline || code == http.StatusServiceUnavailable {
			t.Fatalf("got %d %+v: Ivan's T3 answered its first call inside the limit", code, res)
		}
	})
}

// send.fail-fast-offline: the recipient's first call has its own deadline,
// whatever the checks left, and still ends when the sender hangs up.
func TestInboxFirstCallDeadline(t *testing.T) {
	t.Run("send.fail-fast-offline: an expired checks deadline does not cut the first call", func(t *testing.T) {
		f := newFakeInboxT3()
		f.thread("ivanpetrov", "t1")
		f.delay["ivanpetrov t3_thread_read"] = 50 * time.Millisecond
		in := &Inbox{T3: f, firstCallTimeout: time.Second}
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel()
		<-ctx.Done()
		if _, err := in.firstCall(ctx, "ivanpetrov", "t3_thread_read", map[string]any{"threadId": "t1"}); err != nil {
			t.Fatalf("first call after the checks' deadline: %v", err)
		}
	})
	t.Run("send.fail-fast-offline: the sender hanging up ends the first call", func(t *testing.T) {
		f := newFakeInboxT3()
		f.block["ivanpetrov"] = true
		in := &Inbox{T3: f, firstCallTimeout: time.Minute}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(20*time.Millisecond, cancel)
		start := time.Now()
		_, err := in.firstCall(ctx, "ivanpetrov", "t3_project_list", map[string]any{})
		if err == nil || time.Since(start) > 5*time.Second {
			t.Fatalf("first call after the sender hung up: %v after %v", err, time.Since(start))
		}
	})
	t.Run("send.fail-fast-offline: a hanging first call ends at the first-call timeout", func(t *testing.T) {
		f := newFakeInboxT3()
		f.block["ivanpetrov"] = true
		in := &Inbox{T3: f, firstCallTimeout: 30 * time.Millisecond}
		start := time.Now()
		_, err := in.firstCall(context.Background(), "ivanpetrov", "t3_project_list", map[string]any{})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
			t.Fatalf("got %v after %v, want the first-call deadline", err, time.Since(start))
		}
	})
}

// send.async, send.fail-fast-offline: a send always answers before
// tl-inbox gives up on it, so the agent never reads "the inbox service
// failed" for a message T3 may have taken, and sends it again.
func TestInboxTimeoutBudget(t *testing.T) {
	t.Run("send.async: the checks, the first call, one delivery deadline and the cleanup fit inside tl-inbox's client timeout", func(t *testing.T) {
		worst := inboxSendTimeout + inboxFirstCallTimeout + inboxPostTimeout + inboxCleanupTimeout
		if worst+5*time.Second > inboxwire.ClientTimeout {
			t.Fatalf("worst case %v leaves under 5 s of tl-inbox's %v", worst, inboxwire.ClientTimeout)
		}
	})
	t.Run("send.async, send.fail-fast-offline: a refused reply's read, unarchive and second send share the one delivery deadline", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		// A take-over archives the Inbox thread between the reply's read
		// and its send. On a slow T3, the read and the unarchive that follow
		// T3's refusal take most of the delivery deadline, and the second
		// send then gets no answer.
		post := 400 * time.Millisecond
		r.in.postTimeout = post
		r.in.T3 = &interleaves{fakeInboxT3: r.t3,
			match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_send" && a["threadId"] == th.id
			},
			do: func() {
				th.archived = true
				r.t3.delay["ivanpetrov t3_thread_read"] = post * 3 / 8
				r.t3.delay["ivanpetrov t3_thread_organize"] = post * 3 / 8
				r.t3.hang["ivanpetrov t3_thread_send"] = true
			},
		}
		start := time.Now()
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: rh.Token, Text: "thanks", Thread: "w1"})
		elapsed := time.Since(start)
		wantMaybeDelivered(t, code, res)
		if elapsed >= post*3/2 {
			t.Fatalf("the reply took %v; the retry got a fresh deadline on top of the %v one", elapsed, post)
		}
	})
}

func TestInboxNewConversation(t *testing.T) {
	t.Run("inbox.new-thread-per-conversation: the ~/code project is made and a titled thread launched", func(t *testing.T) {
		r := newInboxRig(t)
		long := "Which payment provider does the shop use, and where is its key configured today?\nmore detail"
		_, th := r.newSend(long)
		creates := r.t3.callsTo("ivanpetrov", "t3_project_create")
		if len(creates) != 1 {
			t.Fatalf("project creates %+v", creates)
		}
		ca := creates[0].args
		if ca["title"] != "code" || ca["workspaceRoot"] != "/home/ivanpetrov/code" || ca["createWorkspaceRootIfMissing"] != true {
			t.Fatalf("create args %v", ca)
		}
		launches := r.t3.callsTo("ivanpetrov", "t3_thread_launch")
		if len(launches) != 1 {
			t.Fatalf("launches %+v", launches)
		}
		la := launches[0].args
		wantTitle := "wizard: " + string([]rune(long)[:60])
		if la["title"] != wantTitle || th.title != wantTitle {
			t.Fatalf("title %q, want %q", la["title"], wantTitle)
		}
		if la["projectId"] != r.t3.projects["ivanpetrov"][0].ID || la["generateTitle"] != false {
			t.Fatalf("launch args %v", la)
		}
		if ws, _ := la["workspaceStrategy"].(map[string]any); ws["type"] != "root" {
			t.Fatalf("workspace %v", la["workspaceStrategy"])
		}
		sel, _ := la["modelSelection"].(map[string]any)
		if sel["instanceId"] != "claudeAgent" || sel["model"] != "claude-opus-5-5" || !strings.Contains(fmt.Sprint(sel["options"]), "id:effort value:high") {
			t.Fatalf("model %v", sel)
		}
		if _, ok := la["message"]; ok {
			t.Fatal("the launch carried the message; it must be sent after the token names the thread")
		}
		if cid, _ := la["clientRequestId"].(string); !strings.HasPrefix(cid, "tl-inbox-") {
			t.Fatalf("clientRequestId %q", cid)
		}
	})
	t.Run("inbox.new-thread-per-conversation: every Inbox thread joins one stable \"Inbox\" group per recipient", func(t *testing.T) {
		r := newInboxRig(t)
		_, th1 := r.newSend("first")
		_, th2 := r.newSend("second")
		r.t3.thread("ivanpetrov", "i9")
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "wizard", Text: "to wizard", Thread: "i9"})
		if code != 200 {
			t.Fatalf("%d %+v", code, res)
		}
		addr, _ := inboxwire.ParseAddress(res.Thread)
		th3 := r.t3.get("wizard", addr.Thread)
		for _, th := range []*fakeThread{th1, th2, th3} {
			if th.group == nil || th.group["name"] != "Inbox" {
				t.Fatalf("thread %s/%s group %v", th.user, th.id, th.group)
			}
			icon, _ := th.group["icon"].(map[string]any)
			if icon["kind"] != "lucide" || icon["name"] != "inbox" {
				t.Fatalf("icon %v", icon)
			}
		}
		if !reflect.DeepEqual(th1.group, th2.group) {
			t.Fatalf("two Inbox threads of one recipient in different groups: %v %v", th1.group, th2.group)
		}
		if th1.group["id"] == th3.group["id"] {
			t.Fatalf("two recipients share group id %v", th1.group["id"])
		}
		id, _ := th1.group["id"].(string)
		if !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString(id) {
			t.Fatalf("group id %q is not one T3 accepts", id)
		}
		// The group call happens before the message, so the thread is in
		// the Inbox when its turn starts.
		var order []string
		for _, c := range r.t3.recorded() {
			if c.user == "ivanpetrov" && c.args["threadId"] == th1.id && (c.tool == "t3_thread_group" || c.tool == "t3_thread_send") {
				order = append(order, c.tool)
			}
		}
		if !reflect.DeepEqual(order, []string{"t3_thread_group", "t3_thread_send"}) {
			t.Fatalf("order %v", order)
		}
	})
	t.Run("inbox.new-thread-per-conversation: a failed grouping still delivers", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.fail["ivanpetrov t3_thread_group"] = &t3client.ToolError{Tool: "t3_thread_group", Code: "capability_denied", Message: "Thread groups is off on this machine."}
		_, th := r.newSend("hi")
		if _, body := lastHeader(t, th); body != "hi" {
			t.Fatalf("body %q", body)
		}
	})
	t.Run("inbox.new-thread-per-conversation: the project root is the recipient's home from the account database", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.Home = func(u string) (string, error) { return "/srv/" + u, nil }
		r.newSend("hi")
		creates := r.t3.callsTo("ivanpetrov", "t3_project_create")
		if len(creates) != 1 || creates[0].args["workspaceRoot"] != "/srv/ivanpetrov/code" {
			t.Fatalf("creates %+v", creates)
		}
	})
	t.Run("inbox.supervised: Inbox threads launch in approval-required mode", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		if th.runtimeMode != "approval-required" {
			t.Fatalf("runtime mode %q", th.runtimeMode)
		}
	})
	// T3 0.1.16 rejects a second project at a registered folder, so a ~/code
	// that is already a project (wizard's "code") is reused.
	t.Run("inbox.new-thread-per-conversation: an existing ~/code project is the Inbox, kept as is", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.projects["ivanpetrov"] = []t3client.Project{{ID: "p-code", Title: "code", WorkspaceRoot: "/home/ivanpetrov/code/"}}
		_, th := r.newSend("\n  \nhi")
		if th.project != "p-code" || len(r.t3.callsTo("ivanpetrov", "t3_project_create")) != 0 {
			t.Fatalf("project %q, creates %d", th.project, len(r.t3.callsTo("ivanpetrov", "t3_project_create")))
		}
		if th.title != "wizard: hi" {
			t.Fatalf("title %q", th.title)
		}
		for _, c := range r.t3.recorded() {
			if c.tool == "t3_project_update" {
				t.Fatal("the existing project was renamed")
			}
		}
	})
	t.Run("inbox.new-thread-per-conversation: a project created concurrently is found again", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.fail["ivanpetrov t3_project_create"] = &t3client.ToolError{Tool: "t3_project_create", Code: "invalid_request", Message: "registered"}
		r.t3.projects["ivanpetrov"] = nil
		// The first list sees nothing; the re-list after the refusal sees it.
		orig := r.in.T3
		r.in.T3 = &projectAppears{fakeInboxT3: r.t3, orig: orig}
		_, th := r.newSend("hi")
		if th.project != "p-late" {
			t.Fatalf("project %q", th.project)
		}
	})
	t.Run("inbox.no-shared-context, outcome.no-cross-sender-leak: two senders get two threads, each with only its own sender", func(t *testing.T) {
		r := newInboxRig(t)
		_, th1 := r.newSend("from wizard")
		r.t3.thread("emo", "e1")
		code, res := r.as("emo").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "from emo", Thread: "e1"})
		if code != 200 {
			t.Fatalf("%d %+v", code, res)
		}
		addr, _ := inboxwire.ParseAddress(res.Thread)
		th2 := r.t3.get("ivanpetrov", addr.Thread)
		if th1.id == th2.id || len(r.t3.callsTo("ivanpetrov", "t3_thread_launch")) != 2 {
			t.Fatal("two senders shared one thread")
		}
		for _, it := range th1.items {
			if strings.Contains(*it.Text, "emo") {
				t.Fatalf("wizard's thread holds emo's message: %q", *it.Text)
			}
		}
		if _, body := lastHeader(t, th2); body != "from emo" {
			t.Fatalf("emo's thread holds %q", body)
		}
	})
	t.Run("inbox.new-thread-per-conversation: with no default model the launch leaves the model to T3", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.Model = ""
		_, th := r.newSend("hi")
		launches := r.t3.callsTo("ivanpetrov", "t3_thread_launch")
		if _, ok := launches[0].args["modelSelection"]; ok || th.runtimeMode != "approval-required" {
			t.Fatalf("launch args %v", launches[0].args)
		}
	})
	t.Run("inbox.new-thread-per-conversation: a failed send archives the empty thread", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		r.t3.fail["ivanpetrov t3_thread_send"] = &t3client.ToolError{Tool: "t3_thread_send", Code: "invalid_request", Message: "nope"}
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi", Thread: "w1"})
		wantDeliveryFailed(t, code, res)
		org := r.t3.callsTo("ivanpetrov", "t3_thread_organize")
		if len(org) != 1 || org[0].args["action"] != "archive" {
			t.Fatalf("organize %+v", org)
		}
	})
}

// holdsMessage puts a user message into every thread it launches, as if
// T3 had stored a message before failing.
type holdsMessage struct{ *fakeInboxT3 }

func (h *holdsMessage) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	raw, err := h.fakeInboxT3.Call(ctx, user, tool, args)
	if tool == "t3_thread_launch" && err == nil {
		var out struct {
			ThreadID string `json:"threadId"`
		}
		if json.Unmarshal(raw, &out) == nil {
			h.mu.Lock()
			h.threads[user+"/"+out.ThreadID].addItemBy("user_message", "stored", "agent", "mcp")
			h.mu.Unlock()
		}
	}
	return raw, err
}

// projectAppears answers the first t3_project_list with nothing and later
// ones with a project created by someone else.
type projectAppears struct {
	*fakeInboxT3
	orig  inboxT3
	lists int
}

func (p *projectAppears) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	if tool == "t3_project_list" && user == "ivanpetrov" {
		p.lists++
		if p.lists > 1 {
			p.mu.Lock()
			p.projects[user] = []t3client.Project{{ID: "p-late", Title: "Inbox", WorkspaceRoot: "/home/ivanpetrov/code"}}
			p.mu.Unlock()
		}
	}
	return p.orig.Call(ctx, user, tool, args)
}

// interleaves runs do once, just before T3 sees the first call that match
// accepts: another actor acting between two of agent-api's calls. do runs
// with the fake's lock held.
type interleaves struct {
	*fakeInboxT3
	match func(user, tool string, args map[string]any) bool
	do    func()
	done  bool
}

func (w *interleaves) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	a, _ := args.(map[string]any)
	if !w.done && w.match(user, tool, a) {
		w.done = true
		w.mu.Lock()
		w.do()
		w.mu.Unlock()
	}
	return w.fakeInboxT3.Call(ctx, user, tool, args)
}

// interleaveSteps is interleaves with several steps, run once each and in
// order: a step runs just before T3 sees the first call its match accepts,
// once the steps before it have run.
type interleaveSteps struct {
	*fakeInboxT3
	steps []interleaveStep
}

type interleaveStep struct {
	match func(user, tool string, args map[string]any) bool
	do    func()
}

func (w *interleaveSteps) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	a, _ := args.(map[string]any)
	if len(w.steps) > 0 && w.steps[0].match(user, tool, a) {
		step := w.steps[0]
		w.steps = w.steps[1:]
		w.mu.Lock()
		step.do()
		w.mu.Unlock()
	}
	return w.fakeInboxT3.Call(ctx, user, tool, args)
}

// meets holds every call match accepts until n of them have arrived, so
// that concurrent sends reach T3 together.
type meets struct {
	*fakeInboxT3
	match   func(user, tool string, args map[string]any) bool
	n       int
	lock    sync.Mutex
	arrived int
	all     chan struct{}
}

func (m *meets) Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error) {
	a, _ := args.(map[string]any)
	if m.match(user, tool, a) {
		m.lock.Lock()
		m.arrived++
		if m.arrived == m.n {
			close(m.all)
		}
		m.lock.Unlock()
		select {
		case <-m.all:
		case <-ctx.Done():
			return nil, fakeNoAnswer(ctx.Err())
		}
	}
	return m.fakeInboxT3.Call(ctx, user, tool, args)
}

// The topic in a new thread's title: the first line, cut to 60 characters
// (spec Assumptions).
func TestInboxTopic(t *testing.T) {
	cases := map[string]string{
		"hello\nworld":          "hello",
		"  \n\t padded  \nnext": "padded",
		"   \n ":                "(no subject)",
		strings.Repeat("é", 70): strings.Repeat("é", 60),
	}
	for in, want := range cases {
		if got := topic(in); got != want {
			t.Errorf("topic(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInboxDelivery(t *testing.T) {
	t.Run("deliver.header: the message starts with the header and a valid token", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("which provider?")
		h, body := lastHeader(t, th)
		if body != "which provider?" {
			t.Fatalf("body %q", body)
		}
		if h.FromUser != "wizard" || h.FromDisplay != "wizard" || h.ReplyThread != "w1" || h.Hop != 1 {
			t.Fatalf("header %+v", h)
		}
		tok := r.verify(h.Token)
		want := inboxwire.Token{Recipient: "ivanpetrov", First: th.id, FirstInbox: true, ReplyUser: "wizard", ReplyThread: "w1", Hop: 1}
		if tok != want {
			t.Fatalf("token %+v, want %+v", tok, want)
		}
		if !strings.HasPrefix(*th.items[0].Text, inboxwire.MarkerOpen) {
			t.Fatal("the message does not start with the header")
		}
	})
	t.Run("inbox.no-move: the delivered header tells the owner to have another thread read this one and reply, and says nothing of moving", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "Stripe")
		moveWords := regexp.MustCompile(`(?i)\bmov(e|ed|es|ing)\b|t3_thread_send`)
		for _, msg := range []string{*th.items[0].Text, *r.t3.get("wizard", "w1").items[1].Text} {
			if !strings.Contains(msg, "ask another of their threads to read this thread and reply with this token") {
				t.Fatalf("message lacks the take-over sentence:\n%s", msg)
			}
			if m := moveWords.FindString(msg); m != "" {
				t.Fatalf("message says %q:\n%s", m, msg)
			}
		}
	})
	t.Run("deliver.header: a worst-case header and T3's note fit one hop-walk item", func(t *testing.T) {
		r := newInboxRig(t)
		id := strings.Repeat("f", 36)
		tok := r.in.Signer.Sign(inboxwire.Token{Recipient: strings.Repeat("u", 32), First: id, FirstInbox: true,
			ReplyUser: strings.Repeat("v", 32), ReplyThread: id, ReplyInbox: true, Hop: inboxwire.MaxHops})
		msg := "[T3 Code: sent by another agent from thread " + id + "]\n" + inboxwire.FormatMessage(inboxwire.Header{
			FromUser: strings.Repeat("v", 32), FromDisplay: strings.Repeat("V", 32), ReplyThread: id, Hop: inboxwire.MaxHops, Token: tok}, "")
		if len(msg) >= inboxHopChars {
			t.Fatalf("header is %d bytes, over inboxHopChars %d", len(msg), inboxHopChars)
		}
		if _, _, ok := inboxwire.ParseMessage(msg); !ok {
			t.Fatal("the header does not parse")
		}
	})
	t.Run("deliver.wakes-target: delivery sends with mode auto", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		sends := r.t3.callsTo("ivanpetrov", "t3_thread_send")
		if len(sends) != 1 || sends[0].args["mode"] != "auto" || sends[0].args["threadId"] != th.id {
			t.Fatalf("sends %+v", sends)
		}
		h, _ := lastHeader(t, th)
		res := r.replyFrom("ivanpetrov", th.id, h.Token, "answer")
		if res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		sends = r.t3.callsTo("wizard", "t3_thread_send")
		if len(sends) != 1 || sends[0].args["mode"] != "auto" || sends[0].args["threadId"] != "w1" {
			t.Fatalf("reply sends %+v", sends)
		}
	})
	// waitingInbox: Ivan's Inbox thread answered wizard and now waits for
	// Ivan to approve a shell command; wizard holds a token addressed to it.
	waitingInbox := func(t *testing.T) (*inboxRig, *fakeThread, string) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		run := "run-1"
		r.t3.mu.Lock()
		th.activeRun, th.pending, th.status = &run, 1, "waiting"
		r.t3.mu.Unlock()
		return r, th, rh.Token
	}
	t.Run("deliver.wakes-target: a reply to a thread waiting for approval is queued, not refused", func(t *testing.T) {
		r, th, tok := waitingInbox(t)
		res := r.replyFrom("wizard", "w1", tok, "thanks")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/"+th.id {
			t.Fatalf("%+v", res)
		}
		var modes []string
		for _, c := range r.t3.callsTo("ivanpetrov", "t3_thread_send") {
			modes = append(modes, fmt.Sprint(c.args["mode"]))
		}
		// The first send is wizard's new message; then T3 refuses to steer
		// the waiting turn, and the reply waits for the thread's next turn.
		if !reflect.DeepEqual(modes, []string{"auto", "auto", "queue"}) {
			t.Fatalf("send modes %v", modes)
		}
		var thanks int
		for _, it := range r.t3.get("ivanpetrov", th.id).items {
			if strings.HasSuffix(*it.Text, "thanks") {
				thanks++
			}
		}
		if thanks != 1 || r.t3.get("ivanpetrov", th.id).queued != 1 {
			t.Fatalf("the reply is in the thread %d times, %d queued", thanks, th.queued)
		}
		if n := len(r.t3.callsTo("ivanpetrov", "t3_thread_organize")); n != 0 {
			t.Fatalf("%d organize calls on an open thread", n)
		}
	})
	t.Run("deliver.wakes-target: a reply with files to a thread waiting for approval is refused busy_no_files, whole, and says why", func(t *testing.T) {
		r, th, tok := waitingInbox(t)
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "the log", Thread: "w1"},
			sendFile{name: "a.log", data: []byte("x")})
		wantRefused(t, code, res, 409, inboxwire.ReasonBusyNoFiles)
		if !strings.Contains(res.Message, "waiting for Ivan") || !strings.Contains(res.Message, "without the files") {
			t.Fatalf("message %q", res.Message)
		}
		if len(th.attachments) != 0 || len(r.t3.callsTo("ivanpetrov", "t3_thread_send")) != 1 || len(r.t3.callsTo("ivanpetrov", "t3_thread_send_attachments")) != 1 {
			t.Fatal("part of the reply was delivered")
		}
		// Once Ivan answers, the same reply goes through at the same hop.
		r.t3.mu.Lock()
		th.activeRun, th.pending, th.status = nil, 0, "completed"
		r.t3.mu.Unlock()
		code, res = r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "the log", Thread: "w1"},
			sendFile{name: "a.log", data: []byte("x")})
		if code != 200 || res.Status != inboxwire.StatusDelivered || len(th.attachments) != 1 {
			t.Fatalf("%d %+v", code, res)
		}
		if h, _ := lastHeader(t, th); h.Hop != 3 {
			t.Fatalf("hop %d, want 3: the refused reply took a place in the count", h.Hop)
		}
	})
	t.Run("deliver.wakes-only-target: no call names any thread but the target", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("ivanpetrov", "other")
		r.t3.thread("wizard", "w-other")
		_, th := r.newSend("hi")
		for _, c := range r.t3.recorded() {
			id, _ := c.args["threadId"].(string)
			switch {
			case c.user == "wizard" && c.tool == "t3_thread_read" && id == "w1":
			case c.user == "ivanpetrov" && (c.tool == "t3_project_list" || c.tool == "t3_project_create" || c.tool == "t3_thread_launch"):
			case c.user == "ivanpetrov" && id == th.id:
			default:
				t.Errorf("unexpected call %s %s %v", c.user, c.tool, c.args)
			}
		}
	})
}

// replyFrom sends a reply as user from thread.
func (r *inboxRig) replyFrom(user, thread, token, text string) inboxwire.Result {
	r.t.Helper()
	_, res := r.as(user).send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: token, Text: text, Thread: thread})
	return res
}

func TestInboxReplies(t *testing.T) {
	t.Run("reply.to-address: a reply lands in the thread its token addresses", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		res := r.replyFrom("ivanpetrov", th.id, h.Token, "Stripe")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "wizard/w1" {
			t.Fatalf("%+v", res)
		}
		rh, body := lastHeader(t, r.t3.get("wizard", "w1"))
		if body != "Stripe" || rh.FromUser != "ivanpetrov" || rh.FromDisplay != "Ivan" {
			t.Fatalf("header %+v body %q", rh, body)
		}
	})
	t.Run("reply.from-any-own-thread: another thread of the recipient may reply; nobody else may", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
		if res := r.replyFrom("ivanpetrov", "infra", h.Token, "from infra"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		r.t3.thread("emo", "e1")
		code, res := r.as("emo").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "x", Thread: "e1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonBadToken)
		code, res = r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token + "x", Text: "x", Thread: "infra"})
		wantRefused(t, code, res, 422, inboxwire.ReasonBadToken)
	})
	t.Run("reply.follows-last-speaker: the outgoing reply address is the replying thread", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.thread("ivanpetrov", "infra", "answer wizard")
		r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		if rh.ReplyThread != "infra" {
			t.Fatalf("reply address %s/%s", rh.FromUser, rh.ReplyThread)
		}
		tok := r.verify(rh.Token)
		want := inboxwire.Token{Recipient: "wizard", First: "w1", FirstInbox: false, ReplyUser: "ivanpetrov", ReplyThread: "infra", ReplyInbox: false, Hop: 1}
		if tok != want {
			t.Fatalf("token %+v, want %+v", tok, want)
		}
		// wizard's agent answers: it lands in infra, not the Inbox thread.
		res := r.replyFrom("wizard", "w1", rh.Token, "thanks")
		if res.Thread != "ivanpetrov/infra" {
			t.Fatalf("delivered to %s", res.Thread)
		}
	})
	t.Run("reply.follows-last-speaker: a reply from the Inbox thread marks it as one", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "answer")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		tok := r.verify(rh.Token)
		if tok.ReplyThread != th.id || !tok.ReplyInbox || tok.First != "w1" || tok.FirstInbox {
			t.Fatalf("token %+v", tok)
		}
	})
	t.Run("reply.dead-thread-fails: an archived or missing target is refused", func(t *testing.T) {
		for _, kill := range []string{"archived", "deleted"} {
			r := newInboxRig(t)
			_, th := r.newSend("hi")
			h, _ := lastHeader(t, th)
			r.t3.mu.Lock()
			if kill == "archived" {
				r.t3.threads["wizard/w1"].archived = true
			} else {
				delete(r.t3.threads, "wizard/w1")
			}
			r.t3.mu.Unlock()
			code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "x", Thread: th.id})
			wantRefused(t, code, res, 422, inboxwire.ReasonDeadThread)
			if res.Message != "that thread was deleted or archived, so a new conversation is needed: start one with send, or from a Supervised thread, such as an Inbox thread, ask your owner to start it" {
				t.Fatalf("%s: message %q", kill, res.Message)
			}
			if len(r.t3.callsTo("wizard", "t3_thread_send")) != 0 {
				t.Fatalf("%s: delivered anyway", kill)
			}
		}
	})
	t.Run("reply.dead-thread-fails: only a not-found answer to the target read is a dead thread", func(t *testing.T) {
		for _, tc := range []struct {
			code string
			dead bool
		}{{"not_found", true}, {"thread_not_found", true}, {"internal", false}, {"capability_denied", false}} {
			r := newInboxRig(t)
			_, th := r.newSend("hi")
			h, _ := lastHeader(t, th)
			r.t3.fail["wizard t3_thread_read"] = &t3client.ToolError{Tool: "t3_thread_read", Code: tc.code, Message: "no"}
			code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "x", Thread: th.id})
			if tc.dead {
				wantRefused(t, code, res, 422, inboxwire.ReasonDeadThread)
				continue
			}
			if res.Reason == inboxwire.ReasonDeadThread || res.Reason == inboxwire.ReasonOffline {
				t.Fatalf("%s: got %d %+v, want delivery_failed", tc.code, code, res)
			}
			wantDeliveryFailed(t, code, res)
		}
	})
	t.Run("members.everyone-with-t3: a reply to someone who no longer has a T3 server is unknown_member with the contacts hint", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.mu.Lock()
		r.members = []string{"emo", "ivanpetrov"}
		r.mu.Unlock()
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "x", Thread: th.id})
		wantRefused(t, code, res, 422, inboxwire.ReasonUnknownMember)
		if !strings.Contains(res.Message, "contacts") {
			t.Fatalf("refusal does not suggest the contacts tool: %q", res.Message)
		}
	})
	t.Run("reply.dead-thread-fails, outcome.answer-from-any-thread: an Inbox thread archived after a take-over is reopened and gets the reply", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		// Ivan's Inbox thread answers, so wizard holds a token addressed to it.
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		// Ivan's infra thread takes over, which archives the idle Inbox thread.
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
		r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
		if !th.archived {
			t.Fatal("setup: the Inbox thread was not archived")
		}
		// wizard's reply, sent before it saw the take-over, still lands.
		res := r.replyFrom("wizard", "w1", rh.Token, "thanks")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/"+th.id {
			t.Fatalf("%+v", res)
		}
		if th.archived {
			t.Fatal("the Inbox thread is still archived")
		}
		if _, body := lastHeader(t, th); body != "thanks" {
			t.Fatalf("body %q", body)
		}
		var org []string
		for _, c := range r.t3.callsTo("ivanpetrov", "t3_thread_organize") {
			org = append(org, fmt.Sprint(c.args["action"]))
		}
		if !reflect.DeepEqual(org, []string{"archive", "unarchive"}) {
			t.Fatalf("organize %v", org)
		}
		if n := len(r.t3.callsTo("ivanpetrov", "t3_thread_launch")); n != 1 {
			t.Fatalf("%d launches: the other side got a second thread", n)
		}
	})
	t.Run("reply.dead-thread-fails, inbox.archives-after-takeover: a take-over archive between the reply's read and its send reopens the Inbox thread and resends", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		// Ivan's take-over archives the Inbox thread after wizard's reply
		// read it as open and before the reply is sent.
		r.in.T3 = &interleaves{fakeInboxT3: r.t3,
			match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_send" && a["threadId"] == th.id
			},
			do: func() { th.archived = true },
		}
		res := r.replyFrom("wizard", "w1", rh.Token, "thanks")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/"+th.id {
			t.Fatalf("%+v", res)
		}
		if r.t3.get("ivanpetrov", th.id).archived {
			t.Fatal("the reply sits in an archived Inbox thread")
		}
		if _, body := lastHeader(t, th); body != "thanks" {
			t.Fatalf("body %q", body)
		}
		var org []string
		for _, c := range r.t3.callsTo("ivanpetrov", "t3_thread_organize") {
			org = append(org, fmt.Sprint(c.args["action"]), fmt.Sprint(c.args["threadId"]))
		}
		if !reflect.DeepEqual(org, []string{"unarchive", th.id}) {
			t.Fatalf("organize %v", org)
		}
		var thanks int
		for _, it := range r.t3.get("ivanpetrov", th.id).items {
			if strings.HasSuffix(*it.Text, "thanks") {
				thanks++
			}
		}
		if thanks != 1 {
			t.Fatalf("the reply is in the thread %d times", thanks)
		}
	})
	// archivedInbox: Ivan's Inbox thread answered wizard, then Ivan's infra
	// thread took over and archived it; wizard holds a token addressed to it.
	archivedInbox := func(t *testing.T) (*inboxRig, *fakeThread, string) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
		r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
		if !r.t3.get("ivanpetrov", th.id).archived {
			t.Fatal("setup: the Inbox thread was not archived")
		}
		return r, th, rh.Token
	}
	countBody := func(th *fakeThread, body string) int {
		n := 0
		for _, it := range th.items {
			if strings.HasSuffix(*it.Text, body) {
				n++
			}
		}
		return n
	}
	isIvanUnarchive := func(user, tool string, a map[string]any) bool {
		return user == "ivanpetrov" && tool == "t3_thread_organize" && a["action"] == "unarchive"
	}
	t.Run("inbox.archives-after-takeover: an Inbox thread someone else unarchives first still gets the reply", func(t *testing.T) {
		r, th, tok := archivedInbox(t)
		// Another reply, or Ivan, unarchives it after this reply read it
		// archived and before this reply's unarchive reaches T3.
		r.in.T3 = &interleaveSteps{fakeInboxT3: r.t3, steps: []interleaveStep{
			{match: isIvanUnarchive, do: func() { th.archived = false }},
		}}
		res := r.replyFrom("wizard", "w1", tok, "thanks")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/"+th.id {
			t.Fatalf("%+v", res)
		}
		if r.t3.get("ivanpetrov", th.id).archived || countBody(th, "thanks") != 1 {
			t.Fatal("the reply is not in the open Inbox thread once")
		}
	})
	t.Run("inbox.archives-after-takeover: a refused send to an Inbox thread someone else unarchives first is sent again", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		// A take-over archives it between the reply's read and its send,
		// and another reply unarchives it before this one's unarchive.
		r.in.T3 = &interleaveSteps{fakeInboxT3: r.t3, steps: []interleaveStep{
			{match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_send" && a["threadId"] == th.id
			}, do: func() { th.archived = true }},
			{match: isIvanUnarchive, do: func() { th.archived = false }},
		}}
		res := r.replyFrom("wizard", "w1", rh.Token, "thanks")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/"+th.id {
			t.Fatalf("%+v", res)
		}
		if r.t3.get("ivanpetrov", th.id).archived || countBody(th, "thanks") != 1 {
			t.Fatal("the reply is not in the open Inbox thread once")
		}
	})
	t.Run("reply.dead-thread-fails, inbox.archives-after-takeover: a reply with files to an Inbox thread archived between the read and the send reopens it and resends", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		r.in.T3 = &interleaves{fakeInboxT3: r.t3,
			match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_send_attachments" && a["threadId"] == th.id
			},
			do: func() { th.archived = true },
		}
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: rh.Token, Text: "the log", Thread: "w1"},
			sendFile{name: "a.log", data: []byte("x")})
		if code != 200 || res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%d %+v", code, res)
		}
		if r.t3.get("ivanpetrov", th.id).archived || countBody(th, "the log") != 1 || len(th.attachments) != 1 {
			t.Fatalf("the reply with its file is not in the open Inbox thread once: %d attachments", len(th.attachments))
		}
	})
	t.Run("reply.dead-thread-fails: a non-Inbox target archived between the read and the send is refused and left archived", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.in.T3 = &interleaves{fakeInboxT3: r.t3,
			match: func(user, tool string, a map[string]any) bool {
				return user == "wizard" && tool == "t3_thread_send" && a["threadId"] == "w1"
			},
			do: func() { r.t3.threads["wizard/w1"].archived = true },
		}
		code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "answer", Thread: th.id})
		wantRefused(t, code, res, 422, inboxwire.ReasonDeadThread)
		if res.Message != "that thread was deleted or archived, so a new conversation is needed: start one with send, or from a Supervised thread, such as an Inbox thread, ask your owner to start it" {
			t.Fatalf("message %q", res.Message)
		}
		if n := len(r.t3.callsTo("wizard", "t3_thread_organize")); n != 0 {
			t.Fatalf("%d organize calls on a thread its owner archived", n)
		}
	})
	t.Run("reply.from-any-own-thread: a malformed token and someone else's token get different answers", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		for _, bad := range []string{"abc", h.Token[:len(h.Token)-5], h.Token + "x"} {
			code, res := r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: bad, Text: "x", Thread: th.id})
			wantRefused(t, code, res, 422, inboxwire.ReasonBadToken)
			if !strings.Contains(res.Message, "Reply token: ") || strings.Contains(res.Message, "not delivered to you") {
				t.Fatalf("token %q: message %q", bad, res.Message)
			}
		}
		r.t3.thread("emo", "e1")
		code, res := r.as("emo").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: h.Token, Text: "x", Thread: "e1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonBadToken)
		if !strings.Contains(res.Message, "not delivered to you") {
			t.Fatalf("message %q", res.Message)
		}
		// The whole header line pasted as the token still works.
		if res := r.replyFrom("ivanpetrov", th.id, "Reply token: "+h.Token, "answer"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("reply.keeps-thread-mode: a reply never sets the target's mode", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		before := len(r.t3.recorded())
		r.replyFrom("ivanpetrov", th.id, h.Token, "answer")
		for _, c := range r.t3.recorded()[before:] {
			if c.tool == "t3_thread_configure" || c.tool == "t3_thread_launch" || c.args["runtimeMode"] != nil {
				t.Fatalf("a reply touched the mode: %s %v", c.tool, c.args)
			}
		}
		if r.t3.get("wizard", "w1").runtimeMode != "full-access" {
			t.Fatal("mode changed")
		}
	})
}

func TestInboxLoopCap(t *testing.T) {
	agentHeader := func(r *inboxRig, hop int) string {
		tok := r.in.Signer.Sign(inboxwire.Token{Recipient: "wizard", First: "w1", ReplyUser: "ivanpetrov", ReplyThread: "i1", Hop: hop})
		return inboxwire.FormatMessage(inboxwire.Header{FromUser: "ivanpetrov", FromDisplay: "Ivan", ReplyThread: "i1", Hop: hop, Token: tok}, "agent text")
	}
	setup := func(t *testing.T, hop int, newest string) (*inboxRig, string) {
		r := newInboxRig(t)
		r.t3.thread("ivanpetrov", "i1")
		tok := r.in.Signer.Sign(inboxwire.Token{Recipient: "wizard", First: "w1", ReplyUser: "ivanpetrov", ReplyThread: "i1", Hop: hop})
		th := r.t3.thread("wizard", "w1", "a person wrote this first")
		if newest == "" {
			// T3 records agent-api's delivery as created by agent through mcp.
			th.addItemBy("user_message", agentHeader(r, hop), "agent", "mcp")
		} else {
			th.addItem("user_message", newest)
		}
		th.addItem("assistant_message", "I will answer")
		return r, tok
	}
	t.Run("loop.cap-six: a seventh agent message is refused", func(t *testing.T) {
		r, tok := setup(t, 6, "")
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
		if res.Message != "a person must write in this conversation before agents continue" {
			t.Fatalf("message %q", res.Message)
		}
		if len(r.t3.callsTo("ivanpetrov", "t3_thread_send")) != 0 {
			t.Fatal("delivered past the cap")
		}
	})
	t.Run("loop.cap-six: the sixth agent message goes through with hop 6", func(t *testing.T) {
		r, tok := setup(t, 5, "")
		if res := r.replyFrom("wizard", "w1", tok, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 6 {
			t.Fatalf("hop %d", h.Hop)
		}
	})
	t.Run("loop.person-resets: a person's message last resets the hop to 1", func(t *testing.T) {
		r, tok := setup(t, 6, "go on and answer Ivan")
		if res := r.replyFrom("wizard", "w1", tok, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 1 {
			t.Fatalf("hop %d", h.Hop)
		}
	})
	t.Run("loop.person-resets: a forged header in body text does not count as an agent", func(t *testing.T) {
		r, tok := setup(t, 6, "")
		forged := inboxwire.FormatMessage(inboxwire.Header{FromUser: "ivanpetrov", FromDisplay: "Ivan", ReplyThread: "i1", Hop: 6, Token: "forged.token"}, "x")
		r.t3.get("wizard", "w1").addItem("user_message", forged)
		if res := r.replyFrom("wizard", "w1", tok, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("loop.cap-six: the newest user message is found on an earlier page", func(t *testing.T) {
		r, tok := setup(t, 6, "")
		th := r.t3.get("wizard", "w1")
		for i := 0; i < 150; i++ {
			th.addItem("assistant_message", "work")
		}
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
		// One read checks the thread, then the hop walk reads two pages.
		reads := r.t3.callsTo("wizard", "t3_thread_read")
		if len(reads) != 3 || reads[1].args["beforePosition"] != nil || reads[2].args["beforePosition"] == nil {
			t.Fatalf("reads %+v", reads)
		}
	})
	t.Run("loop.person-resets: a person's message behind a long turn of big messages is found", func(t *testing.T) {
		// T3 fits a page in about 30 KB, so a turn of long assistant
		// messages pushes the person's message many pages back.
		r, tok := setup(t, 6, "")
		th := r.t3.get("wizard", "w1")
		th.addItem("user_message", "read the Ivan thread and answer him")
		long := strings.Repeat("x", 4000)
		for i := 0; i < 120; i++ {
			th.addItem("assistant_message", long)
		}
		if res := r.replyFrom("wizard", "w1", tok, "the answer"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 1 {
			t.Fatalf("hop %d, want 1", h.Hop)
		}
		for _, c := range r.t3.callsTo("wizard", "t3_thread_read")[1:] {
			if m, _ := c.args["maxCharsPerItem"].(float64); m < 1500 || m > 2500 {
				t.Fatalf("the hop walk read %v chars per item; it needs the header, not the whole message", c.args["maxCharsPerItem"])
			}
		}
	})
	t.Run("loop.cap-six: an agent's header behind a long turn of big messages is found", func(t *testing.T) {
		r, tok := setup(t, 6, "")
		th := r.t3.get("wizard", "w1")
		long := strings.Repeat("x", 4000)
		for i := 0; i < 120; i++ {
			th.addItem("assistant_message", long)
		}
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
	})
	t.Run("loop.cap-six: no user message within the bounded walk counts as an agent continuing", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("ivanpetrov", "i1")
		th := r.t3.thread("wizard", "w1", "a person wrote this long ago")
		long := strings.Repeat("x", 2100)
		for i := 0; i < 1000; i++ {
			th.addItem("assistant_message", long)
		}
		tok := r.in.Signer.Sign(inboxwire.Token{Recipient: "wizard", First: "w1", ReplyUser: "ivanpetrov", ReplyThread: "i1", Hop: 6})
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
		if n := len(r.t3.callsTo("wizard", "t3_thread_read")); n != 1+inboxHopMaxPages {
			t.Fatalf("%d reads, want 1 + %d pages", n, inboxHopMaxPages)
		}
	})
	t.Run("loop.person-resets: a delivered message a person pasted in the web app resets", func(t *testing.T) {
		r, tok := setup(t, 6, "")
		r.t3.get("wizard", "w1").addItemBy("user_message", agentHeader(r, 6)+"\n\nanswer this", "user", "web")
		if res := r.replyFrom("wizard", "w1", tok, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 1 {
			t.Fatalf("hop %d, want 1", h.Hop)
		}
	})
	t.Run("loop.cap-six: replaying an older token of the conversation does not restart the count", func(t *testing.T) {
		cases := []struct {
			name             string
			newestHop, token int
			wantHop          int // 0: refused at the cap
		}{
			{"hop-1 token after a hop-6 header", 6, 1, 0},
			{"hop-1 token after a hop-5 header", 5, 1, 6},
			{"hop-3 token after a hop-2 header", 2, 3, 4},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r, _ := setup(t, c.newestHop, "")
				old := r.in.Signer.Sign(inboxwire.Token{Recipient: "wizard", First: "w1", ReplyUser: "ivanpetrov", ReplyThread: "i1", Hop: c.token})
				code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: old, Text: "x", Thread: "w1"})
				if c.wantHop == 0 {
					wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
					return
				}
				if res.Status != inboxwire.StatusDelivered {
					t.Fatalf("%d %+v", code, res)
				}
				if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != c.wantHop {
					t.Fatalf("hop %d, want %d", h.Hop, c.wantHop)
				}
			})
		}
	})
	t.Run("loop.cap-six: the newest header from another conversation counts the presented token only", func(t *testing.T) {
		r, tok := setup(t, 1, "")
		emoTok := r.in.Signer.Sign(inboxwire.Token{Recipient: "wizard", First: "w1", ReplyUser: "emo", ReplyThread: "e1", Hop: 6})
		emo := inboxwire.FormatMessage(inboxwire.Header{FromUser: "emo", FromDisplay: "emo", ReplyThread: "e1", Hop: 6, Token: emoTok}, "from emo")
		r.t3.get("wizard", "w1").addItemBy("user_message", emo, "user", "mcp")
		if res := r.replyFrom("wizard", "w1", tok, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 2 {
			t.Fatalf("hop %d, want 2", h.Hop)
		}
	})
	t.Run("loop.person-resets: a message a person wrote resets; one T3 or an agent wrote does not", func(t *testing.T) {
		stale := inboxwire.FormatMessage(inboxwire.Header{FromUser: "ivanpetrov", FromDisplay: "Ivan", ReplyThread: "i1", Hop: 6, Token: "old.key"}, "x")
		cases := []struct {
			name, by, source, sender, text string
			resets                         bool
		}{
			{"child thread completion wake", "system", "server", "", "Child thread finished.", false},
			{"idle compact", "agent", "server", "", "/compact", false},
			{"an agent's t3_thread_send from another thread", "agent", "mcp", "w9", "answer Ivan", false},
			{"a schedule's prompt", "system", "mcp", "", "daily check", false},
			{"provider-written", "agent", "provider", "", "x", false},
			{"no origin recorded", "", "", "", "x", false},
			{"a delivery whose header no longer verifies", "agent", "mcp", "", stale, false},
			{"typed on the web", "user", "web", "", "go on and answer Ivan", true},
			{"typed on the phone", "user", "mobile", "", "go on and answer Ivan", true},
			{"a prompt relayed through T3's tools from outside any thread", "agent", "mcp", "", "answer Ivan", true},
			{"a user message sent through MCP", "user", "mcp", "", "answer Ivan", true},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r, tok := setup(t, 6, "")
				r.t3.get("wizard", "w1").addItemFrom("user_message", c.text, c.by, c.source, c.sender)
				code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
				if !c.resets {
					wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
					return
				}
				if res.Status != inboxwire.StatusDelivered {
					t.Fatalf("%d %+v", code, res)
				}
				if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 1 {
					t.Fatalf("hop %d, want 1", h.Hop)
				}
			})
		}
	})
	t.Run("loop.person-resets: a thread opened from the lobby with a person's prompt answers at hop 1", func(t *testing.T) {
		// Ivan's agent wrote at hop 6. Viktor opens a T3 session from the
		// lobby: t3client.Launch sends his prompt through T3's tools, which
		// T3 records as created by agent through mcp, with no sender thread.
		r, tok := setup(t, 6, "")
		lobby := r.t3.thread("wizard", "w-lobby")
		lobby.addItemFrom("user_message", "read the Ivan thread and answer him", "agent", "mcp", "")
		lobby.addItem("assistant_message", "reading it")
		if res := r.replyFrom("wizard", "w-lobby", tok, "the answer"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 1 {
			t.Fatalf("hop %d, want 1", h.Hop)
		}
	})
	t.Run("loop.repeat-replies-count, loop.cap-six: one side replying again and again to one token stops at six", func(t *testing.T) {
		r, tok := setup(t, 6, "a person asked for answers")
		var hops []int
		for i := 1; i <= 7; i++ {
			code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: fmt.Sprintf("follow-up %d", i), Thread: "w1"})
			if i == 7 {
				wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
				break
			}
			if res.Status != inboxwire.StatusDelivered {
				t.Fatalf("reply %d: %d %+v", i, code, res)
			}
			h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1"))
			hops = append(hops, h.Hop)
		}
		if !reflect.DeepEqual(hops, []int{1, 2, 3, 4, 5, 6}) {
			t.Fatalf("hops %v", hops)
		}
		// A person writing again starts a new run.
		r.t3.get("wizard", "w1").addItem("user_message", "one more, please")
		if res := r.replyFrom("wizard", "w1", tok, "again"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("after a person wrote: %+v", res)
		}
	})
	t.Run("loop.repeat-replies-count: the count is forgotten after 24 hours and on a restart", func(t *testing.T) {
		repeatToCap := func(r *inboxRig, tok string) {
			t.Helper()
			for i := 1; i <= 6; i++ {
				if res := r.replyFrom("wizard", "w1", tok, "again"); res.Status != inboxwire.StatusDelivered {
					t.Fatalf("reply %d: %+v", i, res)
				}
			}
			code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
			wantRefused(t, code, res, 422, inboxwire.ReasonLoopCap)
		}
		r, tok := setup(t, 6, "a person asked for answers")
		repeatToCap(r, tok)
		r.advance(inboxReplyMemory)
		if res := r.replyFrom("wizard", "w1", tok, "a day later"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("after 24 hours: %+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 1 {
			t.Fatalf("hop %d, want 1", h.Hop)
		}

		r, tok = setup(t, 6, "a person asked for answers")
		repeatToCap(r, tok)
		// A restart: the count lives in memory only.
		r.in.rateMu.Lock()
		r.in.replies = nil
		r.in.rateMu.Unlock()
		if res := r.replyFrom("wizard", "w1", tok, "after a restart"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("after a restart: %+v", res)
		}
	})
	t.Run("loop.repeat-replies-count: a reply that is not delivered does not count", func(t *testing.T) {
		r, tok := setup(t, 5, "")
		r.t3.mu.Lock()
		r.t3.threads["ivanpetrov/i1"].archived = true
		r.t3.mu.Unlock()
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "x", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonDeadThread)
		r.t3.mu.Lock()
		r.t3.threads["ivanpetrov/i1"].archived = false
		r.t3.mu.Unlock()
		if res := r.replyFrom("wizard", "w1", tok, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if h, _ := lastHeader(t, r.t3.get("ivanpetrov", "i1")); h.Hop != 6 {
			t.Fatalf("hop %d, want 6", h.Hop)
		}
	})
	t.Run("outcome.loops-stop-at-six: two agents answering each other stop", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("start")
		side := map[string]string{"ivanpetrov": th.id, "wizard": "w1"}
		who, other := "ivanpetrov", "wizard"
		delivered := 1
		for i := 0; i < 10; i++ {
			h, _ := lastHeader(t, r.t3.get(who, side[who]))
			res := r.replyFrom(who, side[who], h.Token, "auto answer")
			if res.Status != inboxwire.StatusDelivered {
				if res.Reason != inboxwire.ReasonLoopCap {
					t.Fatalf("%+v", res)
				}
				break
			}
			delivered++
			who, other = other, who
		}
		if delivered != 6 {
			t.Fatalf("%d agent messages delivered, want 6", delivered)
		}
		// The side that sent the sixth cannot keep going with the token it
		// holds either.
		h, _ := lastHeader(t, r.t3.get(other, side[other]))
		for i := 0; i < 3; i++ {
			if res := r.replyFrom(other, side[other], h.Token, "one more"); res.Reason != inboxwire.ReasonLoopCap {
				t.Fatalf("follow-up %d: %+v", i, res)
			}
		}
	})
}

func TestInboxRate(t *testing.T) {
	t.Run("rate.new-conversations: the 31st new conversation in an hour is refused; replies are not", func(t *testing.T) {
		r := newInboxRig(t)
		var last *fakeThread
		for i := 0; i < 30; i++ {
			_, last = r.newSend(fmt.Sprintf("q%d", i))
			r.advance(time.Minute)
		}
		code, res := r.as("wizard").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "q31", Thread: "w1"})
		wantRefused(t, code, res, 422, inboxwire.ReasonRateLimited)
		// The first was at 12:00; it is now 12:30, so the window frees at 13:00.
		if res.RetryAfterS != 1800 {
			t.Fatalf("retry_after_s %d, want 1800", res.RetryAfterS)
		}
		h, _ := lastHeader(t, last)
		if res := r.replyFrom("ivanpetrov", last.id, h.Token, "answer"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("a reply was rate limited: %+v", res)
		}
		r.t3.thread("emo", "e1")
		if code, res := r.as("emo").send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "e1"}); code != 200 {
			t.Fatalf("another sender was limited: %+v", res)
		}
		r.advance(30*time.Minute + time.Second)
		r.newSend("after the hour")
	})
	t.Run("rate.new-conversations: a failed delivery does not use a slot", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		r.t3.down["ivanpetrov"] = fmt.Errorf("t3client: user ivanpetrov: %w", t3client.ErrNoServer)
		for i := 0; i < 31; i++ {
			r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "w1"})
		}
		delete(r.t3.down, "ivanpetrov")
		r.newSend("now it is up")
	})
}

func TestInboxFiles(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 100)...)
	log := []byte("line one\nline two\n")
	t.Run("send.text-and-files: files are uploaded and sent with the text as one message", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "see attached", Thread: "w1"},
			sendFile{name: "shot.png", data: png}, sendFile{name: "app.log", data: log})
		if code != 200 {
			t.Fatalf("%d %+v", code, res)
		}
		preps := r.t3.callsTo("ivanpetrov", "t3_attachment_prepare_upload")
		if len(preps) != 2 {
			t.Fatalf("prepares %+v", preps)
		}
		up0, _ := preps[0].args["upload"].(map[string]any)
		up1, _ := preps[1].args["upload"].(map[string]any)
		if up0["type"] != "image" || up0["name"] != "shot.png" || up0["mimeType"] != "image/png" || up0["sizeBytes"] != float64(len(png)) {
			t.Fatalf("png upload %v", up0)
		}
		if up1["type"] != "file" || up1["name"] != "app.log" || !strings.HasPrefix(up1["mimeType"].(string), "text/plain") {
			t.Fatalf("log upload %v", up1)
		}
		if len(r.t3.uploads) != 2 || !bytes.Equal(r.t3.uploads[0].data, png) || !bytes.Equal(r.t3.uploads[1].data, log) {
			t.Fatalf("uploads %+v", r.t3.uploads)
		}
		if !strings.HasPrefix(r.t3.uploads[0].url, "/api/attachments/upload/") {
			t.Fatalf("uploaded to %s, want the relativeUrl", r.t3.uploads[0].url)
		}
		sends := r.t3.callsTo("ivanpetrov", "t3_thread_send_attachments")
		if len(sends) != 1 || len(r.t3.callsTo("ivanpetrov", "t3_thread_send")) != 0 {
			t.Fatalf("send_attachments %+v", sends)
		}
		atts, _ := sends[0].args["attachments"].([]any)
		a0, _ := atts[0].(map[string]any)
		if len(atts) != 2 || a0["id"] != "att-"+strings.TrimPrefix(r.t3.uploads[0].url, "/api/attachments/upload/sig-att-") || a0["type"] != "image" || a0["name"] != "shot.png" {
			t.Fatalf("attachments %v", atts)
		}
		msg, _ := sends[0].args["message"].(string)
		if h, body, ok := inboxwire.ParseMessage(msg); !ok || body != "see attached" || h.FromUser != "wizard" {
			t.Fatalf("message %q", msg)
		}
	})
	t.Run("send.files-as-sender, send.file-limits: the files are the bytes the sender's tool streamed, and over 25 MB is refused", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		big := bytes.Repeat([]byte("a"), 13<<20)
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "big", Thread: "w1"},
			sendFile{name: "a.bin", data: big}, sendFile{name: "b.bin", data: big})
		wantRefused(t, code, res, 413, inboxwire.ReasonTooLarge)
		if calls := r.t3.recorded(); len(calls) != 0 {
			t.Fatalf("T3 was called for an oversized send: %+v", calls)
		}
	})
	t.Run("send.file-limits: more than 8 files is refused", func(t *testing.T) {
		r := newInboxRig(t)
		var files []sendFile
		for i := 0; i < 9; i++ {
			files = append(files, sendFile{name: fmt.Sprintf("f%d.txt", i), data: []byte("x")})
		}
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "w1"}, files...)
		wantRefused(t, code, res, 413, inboxwire.ReasonTooLarge)
	})
	t.Run("send.file-limits: an empty file is refused bad_request and names the file", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "w1"},
			sendFile{name: "a.log", data: log}, sendFile{name: "empty.log", data: nil})
		wantRefused(t, code, res, 422, inboxwire.ReasonBadRequest)
		if !strings.Contains(res.Message, "empty.log") {
			t.Fatalf("message %q does not name the file", res.Message)
		}
		if calls := r.t3.recorded(); len(calls) != 0 {
			t.Fatalf("T3 was called for a send with an empty file: %+v", calls)
		}
	})
	t.Run("send.files-as-sender: a path in the file name is cut to its base name", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.thread("wizard", "w1")
		r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "w1"}, sendFile{name: "../../etc/secret.txt", data: []byte("x")})
		preps := r.t3.callsTo("ivanpetrov", "t3_attachment_prepare_upload")
		up, _ := preps[0].args["upload"].(map[string]any)
		if len(preps) != 1 || up["name"] != "secret.txt" {
			t.Fatalf("prepares %+v", preps)
		}
	})
}

// reply.files-under-code-when-supervised: a reply from a Supervised thread
// attaches only files whose real path, as tl-inbox resolved it, is under
// the replier's ~/code. Other replies attach any file.
func TestInboxSupervisedReplyFiles(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "real-code"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "real-code"), filepath.Join(home, "code")); err != nil {
		t.Fatal(err)
	}
	rig := func(t *testing.T) (*inboxRig, *fakeThread, string) {
		r := newInboxRig(t)
		r.in.Home = func(u string) (string, error) {
			if u == "ivanpetrov" {
				return home, nil
			}
			return "/home/" + u, nil
		}
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		return r, th, h.Token
	}
	reply := func(r *inboxRig, thread, tok string, f sendFile) (int, inboxwire.Result) {
		return r.as("ivanpetrov").send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: tok, Text: "see attached", Thread: thread}, f)
	}
	data := []byte("notes")
	allowed := []struct{ name, real string }{
		{"under ~/code", filepath.Join(home, "code", "shop", "notes.txt")},
		{"under the folder ~/code links to", filepath.Join(home, "real-code", "shop", "notes.txt")},
	}
	for _, c := range allowed {
		t.Run("reply.files-under-code-when-supervised: a Supervised reply attaches a file "+c.name, func(t *testing.T) {
			r, th, tok := rig(t)
			code, res := reply(r, th.id, tok, sendFile{name: "notes.txt", data: data, realPath: c.real})
			if code != 200 || res.Status != inboxwire.StatusDelivered {
				t.Fatalf("%d %+v", code, res)
			}
			if n := len(r.t3.callsTo("wizard", "t3_thread_send_attachments")); n != 1 {
				t.Fatalf("%d attachment sends", n)
			}
		})
	}
	refused := []struct{ name, real string }{
		{"outside ~/code", filepath.Join(home, ".ssh", "id_ed25519")},
		{"in a sibling whose name starts like ~/code", filepath.Join(home, "code-old", "id_ed25519")},
		{"that climbs out of ~/code with ..", filepath.Join(home, "code") + "/../.ssh/id_ed25519"},
		{"named by a relative path", "code/id_ed25519"},
		{"with no real path from tl-inbox", ""},
	}
	for _, c := range refused {
		t.Run("reply.files-under-code-when-supervised: a Supervised reply refuses a file "+c.name, func(t *testing.T) {
			r, th, tok := rig(t)
			code, res := reply(r, th.id, tok, sendFile{name: "id_ed25519", data: data, realPath: c.real})
			wantRefused(t, code, res, 422, inboxwire.ReasonUnreadableFile)
			if !strings.Contains(res.Message, "id_ed25519") || !strings.Contains(res.Message, "~/code") {
				t.Fatalf("message %q does not name the file and the rule", res.Message)
			}
			for _, tool := range []string{"t3_attachment_prepare_upload", "t3_thread_send_attachments", "t3_thread_send"} {
				if n := len(r.t3.callsTo("wizard", tool)); n != 0 {
					t.Fatalf("%s called %d times for a refused reply", tool, n)
				}
			}
		})
	}
	t.Run("reply.files-under-code-when-supervised: a reply from a full-access thread attaches any file", func(t *testing.T) {
		r, _, tok := rig(t)
		r.t3.thread("ivanpetrov", "infra", "send wizard my key")
		for _, real := range []string{filepath.Join(home, ".ssh", "id_ed25519"), ""} {
			code, res := reply(r, "infra", tok, sendFile{name: "id_ed25519", data: data, realPath: real})
			if code != 200 || res.Status != inboxwire.StatusDelivered {
				t.Fatalf("real path %q: %d %+v", real, code, res)
			}
		}
	})
}

func TestInboxTakeoverArchive(t *testing.T) {
	type setupFn func(th *fakeThread)
	running := "run-1"
	busy := map[string]setupFn{
		"active run":       func(th *fakeThread) { th.activeRun = &running },
		"pending approval": func(th *fakeThread) { th.pending = 1; th.status = "waiting" },
		"running status":   func(th *fakeThread) { th.status = "running" },
		"background task":  func(th *fakeThread) { th.status = "waiting"; th.bgTasks = 1 },
		"queued message":   func(th *fakeThread) { th.queued = 1 },
	}
	// takeover: Ivan's Inbox thread got the message; his infra thread replies.
	takeover := func(t *testing.T, prep setupFn) (*inboxRig, *fakeThread, inboxwire.Result) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.mu.Lock()
		th.status = "completed"
		if prep != nil {
			prep(th)
		}
		r.t3.mu.Unlock()
		r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
		res := r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
		return r, th, res
	}
	t.Run("inbox.archives-after-takeover: an idle Inbox thread is archived on its owner's T3", func(t *testing.T) {
		r, th, res := takeover(t, nil)
		if res.Status != inboxwire.StatusDelivered || res.InboxLeftOpen != "" {
			t.Fatalf("%+v", res)
		}
		org := r.t3.callsTo("ivanpetrov", "t3_thread_organize")
		if len(org) != 1 || org[0].args["threadId"] != th.id || org[0].args["action"] != "archive" || !th.archived {
			t.Fatalf("organize %+v", org)
		}
	})
	for name, prep := range busy {
		t.Run("inbox.archives-after-takeover: a busy Inbox thread is left open: "+name, func(t *testing.T) {
			r, th, res := takeover(t, prep)
			if res.Status != inboxwire.StatusDelivered || res.InboxLeftOpen != "busy" {
				t.Fatalf("%+v", res)
			}
			if len(r.t3.callsTo("ivanpetrov", "t3_thread_organize")) != 0 || th.archived {
				t.Fatal("a busy Inbox thread was archived")
			}
			if !strings.Contains(res.Message, "left open") {
				t.Fatalf("message %q does not tell the agent the Inbox thread was left open", res.Message)
			}
		})
	}
	// A reply addressed to the Inbox thread lands between the take-over's
	// check and its archive call. Its turn may still run or may already be
	// over by the time agent-api looks again.
	late := map[string]func(th *fakeThread){
		"turn running": func(th *fakeThread) {
			th.addItemBy("user_message", "late reply", "agent", "mcp")
			th.status = "running"
		},
		"turn finished": func(th *fakeThread) { th.addItemBy("user_message", "late reply", "agent", "mcp") },
	}
	for name, arrive := range late {
		t.Run("inbox.archives-after-takeover, reply.dead-thread-fails: a reply that lands just before the archive reopens the Inbox thread: "+name, func(t *testing.T) {
			r := newInboxRig(t)
			_, th := r.newSend("hi")
			h, _ := lastHeader(t, th)
			r.t3.mu.Lock()
			th.status = "completed"
			r.t3.mu.Unlock()
			r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
			r.in.T3 = &interleaves{fakeInboxT3: r.t3,
				match: func(user, tool string, a map[string]any) bool {
					return user == "ivanpetrov" && tool == "t3_thread_organize" && a["action"] == "archive"
				},
				do: func() { arrive(th) },
			}
			res := r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
			if res.Status != inboxwire.StatusDelivered || res.InboxLeftOpen != "busy" || !strings.Contains(res.Message, "left open") {
				t.Fatalf("%+v", res)
			}
			var org []string
			for _, c := range r.t3.callsTo("ivanpetrov", "t3_thread_organize") {
				org = append(org, fmt.Sprint(c.args["action"]), fmt.Sprint(c.args["threadId"]))
			}
			if !reflect.DeepEqual(org, []string{"archive", th.id, "unarchive", th.id}) {
				t.Fatalf("organize %v", org)
			}
			if r.t3.get("ivanpetrov", th.id).archived {
				t.Fatal("the late reply sits in an archived Inbox thread")
			}
		})
	}
	t.Run("inbox.archives-after-takeover: a late reply's own unarchive coming first still leaves the Inbox thread open", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
		r.in.T3 = &interleaveSteps{fakeInboxT3: r.t3, steps: []interleaveStep{
			{match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_organize" && a["action"] == "archive"
			}, do: func() { th.addItemBy("user_message", "late reply", "agent", "mcp"); th.status = "running" }},
			// The late reply was refused by the archive and reopened the
			// thread itself before the take-over's unarchive.
			{match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_organize" && a["action"] == "unarchive"
			}, do: func() { th.archived = false }},
		}}
		res := r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
		if res.Status != inboxwire.StatusDelivered || res.InboxLeftOpen != "busy" || !strings.Contains(res.Message, "left open") {
			t.Fatalf("%+v", res)
		}
		if r.t3.get("ivanpetrov", th.id).archived {
			t.Fatal("the Inbox thread is archived")
		}
	})
	t.Run("inbox.archives-after-takeover: two replies to an archived Inbox thread at once are both delivered", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "checking")
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		r.t3.thread("ivanpetrov", "infra", "read the wizard thread and answer him")
		r.replyFrom("ivanpetrov", "infra", h.Token, "from infra")
		if !r.t3.get("ivanpetrov", th.id).archived {
			t.Fatal("setup: the Inbox thread was not archived")
		}
		// Both replies read the thread archived; their unarchive calls
		// reach T3 together, and T3 takes only one.
		r.in.T3 = &meets{fakeInboxT3: r.t3, n: 2, all: make(chan struct{}),
			match: func(user, tool string, a map[string]any) bool {
				return user == "ivanpetrov" && tool == "t3_thread_organize" && a["action"] == "unarchive"
			}}
		r.as("wizard")
		var wg sync.WaitGroup
		results := make([]inboxwire.Result, 2)
		for i, text := range []string{"first", "second"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, results[i] = r.send(inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: rh.Token, Text: text, Thread: "w1"})
			}()
		}
		wg.Wait()
		for i, res := range results {
			if res.Status != inboxwire.StatusDelivered {
				t.Fatalf("reply %d: %+v", i, res)
			}
		}
		if r.t3.get("ivanpetrov", th.id).archived {
			t.Fatal("the Inbox thread is archived")
		}
	})
	t.Run("inbox.archives-after-takeover: an archive failure never fails the reply", func(t *testing.T) {
		r := newInboxRig(t)
		r.t3.fail["ivanpetrov t3_thread_organize"] = &t3client.ToolError{Tool: "t3_thread_organize", Code: "boom", Message: "boom"}
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.thread("ivanpetrov", "infra", "answer him")
		if res := r.replyFrom("ivanpetrov", "infra", h.Token, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("inbox.archives-after-takeover: a first thread outside the Inbox is never archived", func(t *testing.T) {
		r, _, _ := takeover(t, nil)
		// wizard's w1 is not an Inbox thread; wizard answers from another thread.
		rh, _ := lastHeader(t, r.t3.get("wizard", "w1"))
		r.t3.thread("wizard", "w2", "answer ivan from here")
		if res := r.replyFrom("wizard", "w2", rh.Token, "x"); res.Status != inboxwire.StatusDelivered {
			t.Fatalf("%+v", res)
		}
		if len(r.t3.callsTo("wizard", "t3_thread_organize")) != 0 || len(r.t3.callsTo("wizard", "t3_queue")) != 0 {
			t.Fatal("a non-Inbox first thread was considered for archiving")
		}
	})
	t.Run("inbox.archives-after-takeover: a reply from the Inbox thread itself archives nothing", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)
		r.t3.mu.Lock()
		th.status = "idle"
		r.t3.mu.Unlock()
		res := r.replyFrom("ivanpetrov", th.id, h.Token, "x")
		if res.Status != inboxwire.StatusDelivered || res.InboxLeftOpen != "" {
			t.Fatalf("%+v", res)
		}
		if len(r.t3.callsTo("ivanpetrov", "t3_thread_organize")) != 0 || len(r.t3.callsTo("ivanpetrov", "t3_queue")) != 0 {
			t.Fatal("the replying Inbox thread was considered for archiving")
		}
	})
}

// links.not-used: the inbox only ever calls these T3 tools.
func TestInboxLinksNotUsed(t *testing.T) {
	allowed := map[string]bool{
		"t3_thread_read": true, "t3_project_list": true, "t3_project_create": true, "t3_thread_launch": true,
		"t3_thread_send": true, "t3_attachment_prepare_upload": true, "attachment_upload": true,
		"t3_thread_send_attachments": true, "t3_queue": true, "t3_thread_organize": true, "t3_thread_group": true,
	}
	r := newInboxRig(t)
	r.t3.thread("wizard", "w1")
	r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "w1"}, sendFile{name: "a.txt", data: []byte("a")})
	_, th := r.newSend("hi")
	h, _ := lastHeader(t, th)
	r.t3.thread("ivanpetrov", "infra", "answer")
	r.replyFrom("ivanpetrov", "infra", h.Token, "x")
	var seen []string
	for _, c := range r.t3.recorded() {
		if !allowed[c.tool] {
			t.Errorf("links.not-used: the inbox called %s", c.tool)
		}
		seen = append(seen, c.tool)
	}
	sort.Strings(seen)
	if len(seen) == 0 {
		t.Fatal("nothing was called")
	}
}

// The trace and the metric: one line per send, never the text, the token
// or a file name (contract: Observability).
func TestInboxTraceAndMetrics(t *testing.T) {
	r := newInboxRig(t)
	r.t3.thread("wizard", "w1")
	r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "SECRET-TEXT", Thread: "w1"}, sendFile{name: "secret-name.txt", data: []byte("FILEBYTES")})
	r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "wizard", Text: "SECRET-TEXT", Thread: "w1"})
	lines := strings.Split(strings.TrimSpace(r.trace.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d trace lines, want 2:\n%s", len(lines), r.trace.String())
	}
	for _, bad := range []string{"SECRET-TEXT", "secret-name", "FILEBYTES", inboxwire.MarkerOpen} {
		if strings.Contains(r.trace.String(), bad) {
			t.Fatalf("the trace holds %q", bad)
		}
	}
	var e struct {
		Actor, Verb, Tool, Result string
		ThreadID                  string `json:"thread_id"`
		Status                    int
		Request                   struct {
			Kind      string `json:"kind"`
			To        string `json:"to"`
			Hop       int    `json:"hop"`
			TextBytes int    `json:"text_bytes"`
			Files     int    `json:"files"`
			FileBytes int    `json:"file_bytes"`
		}
	}
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	if e.Actor != "inbox:wizard" || e.Verb != "POST /inbox/send" || e.Tool != "new" || e.Result != "delivered" || e.Status != 200 ||
		e.ThreadID == "" || e.Request.To != "ivanpetrov" || e.Request.Hop != 1 || e.Request.TextBytes != 11 || e.Request.Files != 1 || e.Request.FileBytes != 9 {
		t.Fatalf("trace line %s", lines[0])
	}
	var out strings.Builder
	r.metrics.Render(&out)
	for _, want := range []string{`tl_inbox_sends_total{kind="new",result="delivered"} 1`, `tl_inbox_sends_total{kind="new",result="self"} 1`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("metrics lack %s:\n%s", want, out.String())
		}
	}
}

func TestInboxSocket(t *testing.T) {
	t.Run("the socket is world-connectable and a stale one is replaced", func(t *testing.T) {
		dir, err := os.MkdirTemp("", "tlinbox")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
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
		// net.UnixListener.Close unlinks; leave a stale socket file behind.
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
	t.Run("contract Observability: tl_inbox_up says whether the socket serves", func(t *testing.T) {
		gauge := func(m *telemetry.Metrics) string {
			var out strings.Builder
			m.Render(&out)
			for _, l := range strings.Split(out.String(), "\n") {
				if strings.HasPrefix(l, metricInboxUp+" ") {
					return l
				}
			}
			return ""
		}
		dir := t.TempDir()
		env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
		up := telemetry.NewMetrics()
		startInbox(env(map[string]string{"TL_AGENT_STATE_DIR": dir, "TL_INBOX_SOCKET": filepath.Join(dir, "inbox.sock")}), nil, models{}, nil, up, newIDGen(nil))
		if got := gauge(up); got != metricInboxUp+" 1" {
			t.Fatalf("serving: %q", got)
		}
		plain := filepath.Join(dir, "plain")
		os.WriteFile(plain, []byte("x"), 0o600)
		down := telemetry.NewMetrics()
		startInbox(env(map[string]string{"TL_AGENT_STATE_DIR": dir, "TL_INBOX_SOCKET": plain}), nil, models{}, nil, down, newIDGen(nil))
		if got := gauge(down); got != metricInboxUp+" 0" {
			t.Fatalf("not serving: %q", got)
		}
	})
	t.Run("send.sender-from-os: a peer uid that is no account is refused 403", func(t *testing.T) {
		r := newInboxRig(t)
		r.in.LookupUID = func(uint32) (string, error) { return "", errors.New("unknown") }
		code, res := r.send(inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "x", Thread: "w1"})
		wantRefused(t, code, res, 403, inboxwire.ReasonUnknownMember)
	})
}

// recipientWrites are the calls that put something into a thread.
func recipientWrites(calls []fakeCall) []fakeCall {
	var out []fakeCall
	for _, c := range calls {
		if c.tool == "t3_thread_send" || c.tool == "t3_thread_send_attachments" || c.tool == "t3_thread_launch" && c.args["message"] != nil {
			out = append(out, c)
		}
	}
	return out
}

func TestInboxRelayAndState(t *testing.T) {
	t.Run("person.relayed-by-agent: each send writes one message, the header and the agent's text, and typing sends nothing", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("question from wizard's agent")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "answer from Ivan's agent")
		writes := recipientWrites(r.t3.recorded())
		if len(writes) != 2 || writes[0].user != "ivanpetrov" || writes[1].user != "wizard" {
			t.Fatalf("writes %+v, want one per send", writes)
		}
		for i, want := range []string{"question from wizard's agent", "answer from Ivan's agent"} {
			msg, _ := writes[i].args["message"].(string)
			hdr, body, ok := inboxwire.ParseMessage(msg)
			if !ok || body != want || inboxwire.FormatMessage(hdr, want) != msg {
				t.Fatalf("message %d is %q, want the header and %q only", i, msg, want)
			}
		}
		// A person types in either thread; no call follows without a send.
		before := len(r.t3.recorded())
		r.t3.get("wizard", "w1").addItem("user_message", "tell Ivan yes")
		r.t3.get("ivanpetrov", th.id).addItem("user_message", "tell wizard no")
		if after := len(r.t3.recorded()); after != before {
			t.Fatalf("%d calls followed a person typing", after-before)
		}
	})
	t.Run("deliver.no-stored-state: a reply after a restart needs only the header", func(t *testing.T) {
		r := newInboxRig(t)
		keyPath := filepath.Join(t.TempDir(), "inbox.key")
		key, err := inboxwire.LoadOrCreateKey(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		first, err := inboxwire.NewSigner(key)
		if err != nil {
			t.Fatal(err)
		}
		r.in.Signer = first
		_, th := r.newSend("hi")
		h, _ := lastHeader(t, th)

		// A restart: a fresh Inbox with the key read back from disk and no
		// other state.
		key2, err := inboxwire.LoadOrCreateKey(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		second, err := inboxwire.NewSigner(key2)
		if err != nil {
			t.Fatal(err)
		}
		old := r.in
		fresh := &Inbox{
			T3: old.T3, Signer: second, Members: old.Members, LookupUID: old.LookupUID, Display: old.Display,
			Home: old.Home, Model: old.Model, Effort: old.Effort, Now: old.Now,
			Trace: NewTraceTo(&bytes.Buffer{}), Metrics: telemetry.NewMetrics(), IDs: newIDGen(nil), Logf: t.Logf,
		}
		r.mu.Lock()
		r.in = fresh
		r.mu.Unlock()
		r.t3.mu.Lock()
		th.status = "completed"
		r.t3.mu.Unlock()
		r.t3.thread("ivanpetrov", "infra", "answer wizard from here")
		res := r.replyFrom("ivanpetrov", "infra", h.Token, "after the restart")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "wizard/w1" {
			t.Fatalf("%+v", res)
		}
		if _, body := lastHeader(t, r.t3.get("wizard", "w1")); body != "after the restart" {
			t.Fatalf("body %q", body)
		}
		if !th.archived {
			t.Fatal("the idle Inbox thread was not archived after the take-over")
		}
	})
}

func TestInboxOutcomes(t *testing.T) {
	t.Run("outcome.round-trip-no-relay, outcome.answer-from-any-thread: ask, answer from another thread, follow up", func(t *testing.T) {
		r := newInboxRig(t)
		_, inboxTh := r.newSend("Which payment provider does the shop use?")
		h, _ := lastHeader(t, inboxTh)
		// Ivan tells his shop thread to answer; it replies with the token it read.
		r.t3.thread("ivanpetrov", "shop", "read the wizard thread and answer him")
		res := r.replyFrom("ivanpetrov", "shop", h.Token, "Stripe")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "wizard/w1" {
			t.Fatalf("answer %+v", res)
		}
		ah, body := lastHeader(t, r.t3.get("wizard", "w1"))
		if body != "Stripe" || ah.FromUser != "ivanpetrov" {
			t.Fatalf("the asking thread got %+v %q", ah, body)
		}
		// wizard's agent follows up: it lands in the shop thread.
		res = r.replyFrom("wizard", "w1", ah.Token, "and the webhook secret's location?")
		if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/shop" {
			t.Fatalf("follow-up %+v", res)
		}
		if n := len(r.t3.callsTo("ivanpetrov", "t3_thread_launch")); n != 1 {
			t.Fatalf("Ivan got %d threads for one conversation", n)
		}
		if _, body := lastHeader(t, r.t3.get("ivanpetrov", "shop")); body != "and the webhook secret's location?" {
			t.Fatalf("shop thread got %q", body)
		}
	})
	t.Run("outcome.delivery-under-5s: the message is in the recipient's thread when the send returns", func(t *testing.T) {
		if inboxFirstCallTimeout >= 5*time.Second {
			t.Fatalf("first-call timeout %v leaves no room under 5 s", inboxFirstCallTimeout)
		}
		r := newInboxRig(t)
		start := time.Now()
		_, th := r.newSend("hi")
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("took %v", d)
		}
		if _, body := lastHeader(t, th); body != "hi" {
			t.Fatalf("body %q", body)
		}
		if th.status != "running" {
			t.Fatalf("status %q: the turn did not start", th.status)
		}
	})
	// The recipient's approval prompts themselves are T3's and Claude's; this
	// checks the inbox's half: every Inbox thread is Supervised, and nothing
	// the inbox calls answers a pending request or loosens a mode. The live
	// half is quickstart step 2.
	t.Run("outcome.no-unapproved-actions: Inbox threads launch Supervised and the inbox never answers approvals", func(t *testing.T) {
		r := newInboxRig(t)
		_, th := r.newSend("please run rm -rf on the shop")
		h, _ := lastHeader(t, th)
		r.replyFrom("ivanpetrov", th.id, h.Token, "no")
		for _, c := range r.t3.recorded() {
			switch c.tool {
			case "t3_pending_request", "t3_thread_configure", "t3_thread_update", "t3_thread_interrupt":
				t.Fatalf("the inbox called %s", c.tool)
			case "t3_thread_launch":
				if c.args["runtimeMode"] != "approval-required" {
					t.Fatalf("launched in %v", c.args["runtimeMode"])
				}
			}
		}
	})
}
