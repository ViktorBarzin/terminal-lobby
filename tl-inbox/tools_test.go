package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"terminal-lobby/inboxwire"
)

// fakeClient stands in for agent-api. It records each send with the bytes of
// every file it was handed, read during the call as the real client streams
// them, and keeps the files so a test can check they were closed after.
type fakeClient struct {
	contacts []inboxwire.Contact
	result   inboxwire.Result
	err      error

	contactCalls int
	sends        []inboxwire.SendRequest
	names        []string
	bodies       []string
	files        []File
}

func (f *fakeClient) Contacts(context.Context) ([]inboxwire.Contact, error) {
	f.contactCalls++
	return f.contacts, f.err
}

func (f *fakeClient) Send(_ context.Context, req inboxwire.SendRequest, files []File) (inboxwire.Result, error) {
	f.sends = append(f.sends, req)
	f.files = files
	for _, file := range files {
		b, err := io.ReadAll(io.LimitReader(file.Body, file.Size))
		if err != nil {
			return inboxwire.Result{}, err
		}
		f.names = append(f.names, filepath.Base(file.Path))
		f.bodies = append(f.bodies, string(b))
	}
	return f.result, f.err
}

type gotResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

func (r gotResult) text() string {
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

func call(t *testing.T, srv *Server, tool string, args any) gotResult {
	t.Helper()
	params, err := json.Marshal(map[string]any{"name": tool, "arguments": args})
	if err != nil {
		t.Fatal(err)
	}
	msgs := session(t, srv, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":`+string(params)+`}`)
	if len(msgs) != 1 {
		t.Fatalf("got %d replies, want 1", len(msgs))
	}
	if e, ok := msgs[0]["error"]; ok {
		t.Fatalf("a protocol error, where the agent should get a tool result: %s", e)
	}
	return field[gotResult](t, msgs[0]["result"])
}

func resultOf(t *testing.T, r gotResult) inboxwire.Result {
	t.Helper()
	res := field[inboxwire.Result](t, r.StructuredContent)
	if txt := field[inboxwire.Result](t, json.RawMessage(r.text())); txt != res {
		t.Errorf("the text says %+v and structuredContent says %+v", txt, res)
	}
	return res
}

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// contacts.list: the agent sees every other member, by account and display
// name, and needs no T3 thread to look.
func TestContacts(t *testing.T) {
	t.Run("contacts.list: lists account and display names, from outside a T3 thread too", func(t *testing.T) {
		fc := &fakeClient{contacts: []inboxwire.Contact{{User: "ivanpetrov", Display: "Ivan"}, {User: "emo", Display: "emo"}}}
		r := call(t, &Server{Client: fc}, "contacts", map[string]any{})
		if r.IsError {
			t.Fatalf("contacts failed: %s", r.text())
		}
		got := field[struct {
			Contacts []inboxwire.Contact `json:"contacts"`
		}](t, r.StructuredContent)
		if len(got.Contacts) != 2 || got.Contacts[0] != fc.contacts[0] || got.Contacts[1] != fc.contacts[1] {
			t.Errorf("structuredContent contacts %+v", got.Contacts)
		}
		if txt := field[[]inboxwire.Contact](t, json.RawMessage(r.text())); len(txt) != 2 {
			t.Errorf("text %s, want the JSON list", r.text())
		}
	})
	t.Run("contacts.list: nobody else is an empty list, not null", func(t *testing.T) {
		r := call(t, &Server{Thread: "t", Client: &fakeClient{}}, "contacts", map[string]any{})
		if r.text() != "[]" || !strings.Contains(string(r.StructuredContent), `"contacts":[]`) {
			t.Errorf("text %s structuredContent %s", r.text(), r.StructuredContent)
		}
	})
	t.Run("contacts.list: a caller agent-api refuses reads agent-api's reason, as a refusal", func(t *testing.T) {
		ref := inboxwire.Refuse(inboxwire.ReasonUnknownMember, "The inbox cannot read who has a T3 server on this machine.")
		r := call(t, &Server{Client: &fakeClient{err: ref}}, "contacts", map[string]any{})
		if !r.IsError {
			t.Error("a refusal is not marked isError")
		}
		if res := resultOf(t, r); res != ref.Result() {
			t.Errorf("result %+v, want %+v", res, ref.Result())
		}
		if strings.Contains(r.text(), "failed") {
			t.Errorf("a refusal reads as a failure: %s", r.text())
		}
	})
	t.Run("the socket missing says the service is not running", func(t *testing.T) {
		r := call(t, &Server{Client: &fakeClient{err: errNoService}}, "contacts", map[string]any{})
		if !r.IsError || r.text() != "the inbox service is not running on this machine" {
			t.Errorf("isError %v text %q", r.IsError, r.text())
		}
	})
}

// send.from-t3-thread-only: outside a T3 thread there is nowhere for the
// answer to come back to, so send and reply refuse before dialing agent-api.
func TestSendNeedsAT3Thread(t *testing.T) {
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"send", map[string]any{"to": "ivanpetrov", "text": "hi"}},
		{"reply", map[string]any{"token": "tok", "text": "hi"}},
	} {
		t.Run("send.from-t3-thread-only: "+tc.tool+" without T3CODE_THREAD_ID", func(t *testing.T) {
			fc := &fakeClient{err: errors.New("dialed")}
			r := call(t, &Server{Thread: "", Client: fc}, tc.tool, tc.args)
			res := resultOf(t, r)
			if res.Status != inboxwire.StatusRefused || res.Reason != inboxwire.ReasonNotT3Thread {
				t.Errorf("result %+v, want refused not_t3_thread", res)
			}
			if !r.IsError {
				t.Error("a refusal is not marked isError")
			}
			if len(fc.sends) != 0 || fc.contactCalls != 0 {
				t.Error("agent-api was contacted")
			}
		})
	}
}

// send.text-and-files: the text goes verbatim with the files in order, under
// the thread the agent sends from.
func TestSendAndReplyRequests(t *testing.T) {
	dir := t.TempDir()
	a := writeFile(t, dir, "notes.txt", "alpha")
	b := writeFile(t, dir, "diagram.png", "beta")
	text := "Where does the shop's code live?\n\n  second line, kept as is  "

	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
		want inboxwire.SendRequest
	}{
		{"send.text-and-files: send opens a conversation", "send",
			map[string]any{"to": "ivanpetrov", "text": text, "files": []string{a, b}},
			inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: text, Thread: "thr-1"}},
		{"send.text-and-files: reply answers a token", "reply",
			map[string]any{"token": "tok.abc", "text": text, "files": []string{a, b}},
			inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: "tok.abc", Text: text, Thread: "thr-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered, Thread: "ivanpetrov/t9"}}
			r := call(t, &Server{Thread: "thr-1", Client: fc}, tc.tool, tc.args)
			if r.IsError {
				t.Fatalf("delivered is marked isError: %s", r.text())
			}
			if res := resultOf(t, r); res != fc.result {
				t.Errorf("result %+v, want %+v", res, fc.result)
			}
			if len(fc.sends) != 1 || !reflect.DeepEqual(fc.sends[0], tc.want) {
				t.Fatalf("sent %+v, want %+v", fc.sends, tc.want)
			}
			if strings.Join(fc.names, ",") != "notes.txt,diagram.png" || strings.Join(fc.bodies, ",") != "alpha,beta" {
				t.Errorf("files %v %v", fc.names, fc.bodies)
			}
			for _, f := range fc.files {
				if f.Size != int64(len("alpha")) && f.Size != int64(len("beta")) {
					t.Errorf("%s has size %d", f.Path, f.Size)
				}
				if c, ok := f.Body.(io.Closer); ok {
					if err := c.Close(); !errors.Is(err, os.ErrClosed) {
						t.Errorf("%s was left open after the send", f.Path)
					}
				}
			}
		})
	}

	t.Run("send.text-and-files: no files is a send of text alone", func(t *testing.T) {
		fc := &fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered}}
		call(t, &Server{Thread: "thr-1", Client: fc}, "send", map[string]any{"to": "emo", "text": "hi"})
		if len(fc.sends) != 1 || len(fc.files) != 0 {
			t.Errorf("sends %v files %v", fc.sends, fc.files)
		}
	})
}

func TestResultsReachTheAgent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fc      *fakeClient
		isError bool
		text    string
	}{
		{"a refusal is an error the agent reads",
			&fakeClient{result: inboxwire.Result{Status: inboxwire.StatusRefused, Reason: inboxwire.ReasonOffline, Message: "Ivan's T3 is not running."}},
			true, ""},
		{"rate_limited keeps retry_after_s",
			&fakeClient{result: inboxwire.Result{Status: inboxwire.StatusRefused, Reason: inboxwire.ReasonRateLimited, Message: "wait", RetryAfterS: 120}},
			true, ""},
		{"an Inbox thread left open is reported",
			&fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered, Thread: "ivanpetrov/t9", InboxLeftOpen: "busy"}},
			false, ""},
		{"the socket missing says the service is not running",
			&fakeClient{err: errNoService}, true, "the inbox service is not running on this machine"},
		{"any other failure names itself",
			&fakeClient{err: errors.New("agent-api answered 500")}, true, "agent-api answered 500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := call(t, &Server{Thread: "thr", Client: tc.fc}, "send", map[string]any{"to": "ivanpetrov", "text": "hi"})
			if r.IsError != tc.isError {
				t.Errorf("isError %v, want %v (%s)", r.IsError, tc.isError, r.text())
			}
			if tc.text != "" {
				if !strings.Contains(r.text(), tc.text) {
					t.Errorf("text %q, want it to say %q", r.text(), tc.text)
				}
				return
			}
			if res := resultOf(t, r); res != tc.fc.result {
				t.Errorf("result %+v, want %+v", res, tc.fc.result)
			}
		})
	}
}

// send.files-as-sender: tl-inbox opens each file as the sending user, so a
// file that user cannot read refuses the whole send, naming the file, before
// a byte leaves. The 25 MB and 8-file limits (send.file-limits) are checked
// here too.
func TestFilesAreReadAsTheSender(t *testing.T) {
	dir := t.TempDir()
	ok := writeFile(t, dir, "ok.txt", "fine")
	locked := writeFile(t, dir, "locked.txt", "secret")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	big1 := filepath.Join(dir, "big1.bin")
	big2 := filepath.Join(dir, "big2.bin")
	for _, p := range []string{big1, big2} {
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(13 << 20); err != nil { // sparse: 13 MiB of nothing on disk
			t.Fatal(err)
		}
		f.Close()
	}
	empty := writeFile(t, dir, "empty.log", "")
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = ok
	}

	for _, tc := range []struct {
		name   string
		files  []string
		reason inboxwire.Reason
		says   string
		skip   bool
	}{
		{"send.files-as-sender: a relative path", []string{ok, "notes.txt"}, inboxwire.ReasonUnreadableFile, "notes.txt", false},
		{"send.files-as-sender: a missing file", []string{ok, filepath.Join(dir, "gone.txt")}, inboxwire.ReasonUnreadableFile, filepath.Join(dir, "gone.txt"), false},
		{"send.files-as-sender: a directory", []string{dir}, inboxwire.ReasonUnreadableFile, dir, false},
		{"send.files-as-sender: a file the sender cannot read", []string{ok, locked}, inboxwire.ReasonUnreadableFile, locked, os.Geteuid() == 0},
		{"send.file-limits: more than 8 files", nine, inboxwire.ReasonTooLarge, "at most 8 files", false},
		{"send.file-limits: more than 25 MB in total", []string{big1, big2}, inboxwire.ReasonTooLarge, "files total 26.0 MB, the limit is 25 MB", false},
		{"send.file-limits: an empty (0-byte) file", []string{ok, empty}, inboxwire.ReasonBadRequest, empty + " is empty", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skip("root reads any file, so permissions cannot refuse it")
			}
			fc := &fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered}}
			r := call(t, &Server{Thread: "thr", Client: fc}, "send", map[string]any{"to": "ivanpetrov", "text": "hi", "files": tc.files})
			res := resultOf(t, r)
			if res.Status != inboxwire.StatusRefused || res.Reason != tc.reason {
				t.Errorf("result %+v, want refused %s", res, tc.reason)
			}
			if !strings.Contains(res.Message, tc.says) {
				t.Errorf("message %q does not say %q", res.Message, tc.says)
			}
			if !r.IsError {
				t.Error("a refusal is not marked isError")
			}
			if len(fc.sends) != 0 {
				t.Error("the send reached agent-api")
			}
		})
	}
}

// send.files-as-sender: a named pipe is not a file to attach. Opening one for
// reading blocks until a writer appears, which would hang this call and every
// later one in the session, so it is refused without waiting.
func TestAFifoIsRefusedWithoutBlocking(t *testing.T) {
	t.Run("send.files-as-sender: a named pipe is refused as unreadable_file", func(t *testing.T) {
		fifo := filepath.Join(t.TempDir(), "ff")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		// A watchdog frees a blocked open by becoming the writer, so a
		// regression fails here instead of hanging the test binary.
		stop := make(chan struct{})
		blocked := make(chan bool, 1)
		go func() {
			select {
			case <-stop:
				blocked <- false
			case <-time.After(5 * time.Second):
				if w, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
					w.Close()
				}
				blocked <- true
			}
		}()
		fc := &fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered}}
		r := call(t, &Server{Thread: "thr", Client: fc}, "send", map[string]any{"to": "ivanpetrov", "text": "log", "files": []string{fifo}})
		close(stop)
		if <-blocked {
			t.Fatal("send blocked on opening a named pipe")
		}
		res := resultOf(t, r)
		if res.Status != inboxwire.StatusRefused || res.Reason != inboxwire.ReasonUnreadableFile || !strings.Contains(res.Message, fifo) {
			t.Errorf("result %+v, want refused unreadable_file naming %s", res, fifo)
		}
		if len(fc.sends) != 0 {
			t.Error("the send reached agent-api")
		}
	})
}

// context.agent-written: send and reply carry only what the agent writes and
// the files it names. Their schemas declare nothing else, and an argument
// outside the schema, such as a transcript, is refused rather than dropped
// silently or sent.
func TestOnlyWhatTheAgentWritesIsSent(t *testing.T) {
	tools := listTools(t)
	for tool, want := range map[string]string{"send": "files,text,to", "reply": "files,text,token"} {
		t.Run("context.agent-written: "+tool+" declares only "+want, func(t *testing.T) {
			s := field[struct {
				Properties           map[string]json.RawMessage `json:"properties"`
				AdditionalProperties *bool                      `json:"additionalProperties"`
			}](t, tools[tool].InputSchema)
			var got []string
			for k := range s.Properties {
				got = append(got, k)
			}
			slices.Sort(got)
			if strings.Join(got, ",") != want {
				t.Errorf("properties %v, want %s", got, want)
			}
			if s.AdditionalProperties == nil || *s.AdditionalProperties {
				t.Error("the schema accepts properties it does not name")
			}
		})
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"send", map[string]any{"to": "ivanpetrov", "text": "hi", "transcript": "the whole thread"}},
		{"reply", map[string]any{"token": "tok", "text": "hi", "context": "the whole thread"}},
	} {
		t.Run("context.agent-written: "+tc.tool+" refuses an argument outside its schema", func(t *testing.T) {
			fc := &fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered}}
			r := call(t, &Server{Thread: "thr", Client: fc}, tc.tool, tc.args)
			if !r.IsError {
				t.Errorf("an extra argument was accepted: %s", r.text())
			}
			if len(fc.sends) != 0 {
				t.Errorf("sent %+v", fc.sends)
			}
		})
	}
}

// reply.files-under-code-when-supervised: only a reply from a Supervised
// thread is limited to ~/code, and only agent-api knows the sending thread's
// mode. tl-inbox therefore refuses no reply for where its files live: it
// resolves every path, symlinks followed, opens the resolved file, and hands
// agent-api that real path to check. The attachment keeps the name the agent
// gave.
func TestFilesTravelWithTheirRealPaths(t *testing.T) {
	home := t.TempDir()
	code := filepath.Join(home, "code")
	if err := os.MkdirAll(filepath.Join(code, "shop"), 0o700); err != nil {
		t.Fatal(err)
	}
	inside := writeFile(t, filepath.Join(code, "shop"), "notes.txt", "fine")
	shot := writeFile(t, home, "shot.png", "pixels")
	link := filepath.Join(code, "shop", "shot-link.png")
	if err := os.Symlink(shot, link); err != nil {
		t.Fatal(err)
	}
	realOf := func(p string) string {
		t.Helper()
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	for _, tc := range []struct {
		name  string
		tool  string
		files []string
		names string
		real  []string
	}{
		{"reply.files-under-code-when-supervised: a reply attaches a file outside ~/code, for agent-api to judge by the thread's mode",
			"reply", []string{shot}, "shot.png", []string{realOf(shot)}},
		{"reply.files-under-code-when-supervised: a symlink under ~/code travels as the file it leads to",
			"reply", []string{inside, link}, "notes.txt,shot-link.png", []string{realOf(inside), realOf(shot)}},
		{"reply.files-under-code-when-supervised: a .. path travels resolved",
			"reply", []string{filepath.Join(code, "..", "shot.png")}, "shot.png", []string{realOf(shot)}},
		{"reply.files-under-code-when-supervised: send carries real paths too",
			"send", []string{shot}, "shot.png", []string{realOf(shot)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{result: inboxwire.Result{Status: inboxwire.StatusDelivered}}
			args := map[string]any{"text": "here", "files": tc.files}
			if tc.tool == "reply" {
				args["token"] = "tok"
			} else {
				args["to"] = "viktor"
			}
			r := call(t, &Server{Thread: "thr", Client: fc}, tc.tool, args)
			if res := resultOf(t, r); res.Status != inboxwire.StatusDelivered || len(fc.sends) != 1 {
				t.Fatalf("result %+v sends %d, want delivered", res, len(fc.sends))
			}
			if got := strings.Join(fc.names, ","); got != tc.names {
				t.Errorf("attachment names %s, want %s", got, tc.names)
			}
			var real []string
			for _, f := range fc.files {
				real = append(real, f.Real)
			}
			if !slices.Equal(real, tc.real) {
				t.Errorf("real paths %v, want %v", real, tc.real)
			}
		})
	}

	t.Run("reply.files-under-code-when-supervised: agent-api's refusal of a Supervised reply's file reaches the agent", func(t *testing.T) {
		ref := inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "%s is outside ~/code, and a reply from a Supervised thread attaches only files under ~/code.", shot)
		fc := &fakeClient{result: ref.Result()}
		r := call(t, &Server{Thread: "thr", Client: fc}, "reply", map[string]any{"token": "tok", "text": "here", "files": []string{shot}})
		if !r.IsError {
			t.Error("a refusal is not marked isError")
		}
		if res := resultOf(t, r); res != ref.Result() {
			t.Errorf("result %+v, want %+v", res, ref.Result())
		}
	})

	t.Run("reply.files-under-code-when-supervised: the reply tool says the limit holds in a Supervised thread only", func(t *testing.T) {
		d := listTools(t)["reply"].Description
		for _, want := range []string{"Supervised thread", "~/code", "any file you can read"} {
			if !strings.Contains(d, want) {
				t.Errorf("reply description does not say %q: %s", want, d)
			}
		}
	})
}

// reply.files-under-code-when-supervised: the real path agent-api checks
// is the path of the file whose bytes are sent. Here another process keeps
// swapping ~/code/x between a real directory and a symlink to a secret
// directory while the agent attaches ~/code/x/id. Whichever file each send
// reads, its real path must name that file, never ~/code/x/id for the
// secret's bytes.
func TestTheRealPathIsTheFileThatWasRead(t *testing.T) {
	home := t.TempDir()
	code := filepath.Join(home, "code")
	secret := filepath.Join(home, "secret")
	codeX := filepath.Join(code, "x")
	codeXReal := filepath.Join(code, "x-real")
	for _, d := range []string{codeXReal, secret} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, codeXReal, "id", "code")
	writeFile(t, secret, "id", "secret")
	if err := os.Symlink(secret, filepath.Join(code, "x-secret")); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(codeXReal, codeX); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	swapped := make(chan struct{})
	go func() {
		defer close(swapped)
		// x and x-secret trade places by rename, atomically, so x is always
		// either the real directory or the symlink.
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			os.Rename(codeX, filepath.Join(code, "x-tmp"))
			os.Rename(filepath.Join(code, "x-secret"), codeX)
			os.Rename(filepath.Join(code, "x-tmp"), filepath.Join(code, "x-secret"))
		}
	}()
	defer func() {
		close(stop)
		<-swapped
	}()

	secretID := filepath.Join(root, "secret", "id")
	underCode := filepath.Join(root, "code") + string(filepath.Separator)
	deadline := time.Now().Add(2 * time.Second)
	for n := 0; n < 2000 && time.Now().Before(deadline); n++ {
		files, ref := openFiles([]string{filepath.Join(codeX, "id")})
		if ref != nil {
			// Mid-swap, ~/code/x may briefly not exist.
			closeFiles(files)
			continue
		}
		b, err := io.ReadAll(files[0].Body)
		closeFiles(files)
		if err != nil {
			t.Fatal(err)
		}
		// The real directory goes by x, x-tmp or x-secret mid-swap; the
		// secret is only ever at secret/id.
		got := files[0].Real
		if (string(b) == "secret") != (got == secretID) || (string(b) == "code" && !strings.HasPrefix(got, underCode)) {
			t.Fatalf("reply.files-under-code-when-supervised: read %q from a file labelled %s", b, got)
		}
	}
}

func TestBadArgumentsAreToolErrors(t *testing.T) {
	fc := &fakeClient{}
	r := call(t, &Server{Thread: "thr", Client: fc}, "send", map[string]any{"to": 5, "text": "hi"})
	if !r.IsError || len(fc.sends) != 0 {
		t.Errorf("isError %v sends %v", r.IsError, fc.sends)
	}
}
