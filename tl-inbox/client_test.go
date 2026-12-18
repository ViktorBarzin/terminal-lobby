package main

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"terminal-lobby/inboxwire"
)

// sockDir is a directory short enough for a unix socket path (108 bytes).
func sockDir(t *testing.T) string {
	t.Helper()
	if d := t.TempDir(); len(d) < 90 {
		return d
	}
	d, err := os.MkdirTemp("", "tli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// serve runs h on a real unix socket, as agent-api serves inbox.sock.
func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	sock := filepath.Join(sockDir(t), "inbox.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

type gotPart struct {
	name, filename, contentType, realPath, body string
}

// send.text-and-files, reply.files-under-code-when-supervised: one request
// part of JSON, then one file part per file in order, each carrying the base
// name the recipient sees and, in its X-Tl-Inbox-Real-Path header, the
// file's real path URL-escaped, for agent-api's check of a reply from a
// Supervised thread. The server here parses the body by agent-api's rules
// (agent-api/inbox.go readSendRequest): the request part decodes into
// inboxwire.SendRequest with unknown fields refused, and each real path is
// url.PathUnescape of that header. A field agent-api does not know, such as
// a file_paths list, would refuse every send with a file as bad_request.
func TestSendWritesTheMultipartLayout(t *testing.T) {
	var parts []gotPart
	var method, path string
	var sent inboxwire.SendRequest
	var decodeErr error
	sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, "not multipart", 400)
			return
		}
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if p.FormName() == inboxwire.RequestPart {
				dec := json.NewDecoder(p)
				dec.DisallowUnknownFields()
				decodeErr = dec.Decode(&sent)
				parts = append(parts, gotPart{name: p.FormName(), contentType: p.Header.Get("Content-Type")})
				continue
			}
			real, err := url.PathUnescape(p.Header.Get(realPathHeader))
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			b, _ := io.ReadAll(p)
			parts = append(parts, gotPart{p.FormName(), p.FileName(), p.Header.Get("Content-Type"), real, string(b)})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(inboxwire.Result{Status: inboxwire.StatusDelivered, Thread: "ivanpetrov/t9"})
	})

	req := inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "ivanpetrov", Text: "hi\nthere", Thread: "thr-1"}
	files := []File{
		{Path: "/home/wizard/notes.txt", Real: "/home/wizard/code/notes.txt", Size: 5, Body: strings.NewReader("alpha and more than the size")},
		{Path: "/tmp/x/diagram \"v2\".png", Real: "/tmp/x y/диаграма%20\"v2\".png", Size: 4, Body: strings.NewReader("beta")},
	}
	res, err := NewClient(sock).Send(context.Background(), req, files)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.Status != inboxwire.StatusDelivered || res.Thread != "ivanpetrov/t9" {
		t.Errorf("result %+v", res)
	}
	if method != http.MethodPost || path != inboxwire.PathSend {
		t.Errorf("%s %s, want POST %s", method, path, inboxwire.PathSend)
	}
	if len(parts) != 3 {
		t.Fatalf("got %d parts, want request and two files: %+v", len(parts), parts)
	}
	if p := parts[0]; p.name != inboxwire.RequestPart || p.contentType != "application/json" {
		t.Errorf("first part %+v, want the JSON request", p)
	}
	if decodeErr != nil || !reflect.DeepEqual(sent, req) {
		t.Errorf("request part decoded by agent-api's rules to %+v, %v; want %+v", sent, decodeErr, req)
	}
	for i, want := range []gotPart{
		{inboxwire.FilePart, "notes.txt", "application/octet-stream", "/home/wizard/code/notes.txt", "alpha"}, // exactly the size that was checked
		{inboxwire.FilePart, `diagram "v2".png`, "application/octet-stream", `/tmp/x y/диаграма%20"v2".png`, "beta"},
	} {
		if got := parts[i+1]; got != want {
			t.Errorf("file part %d %+v, want %+v", i, got, want)
		}
	}
}

func TestSendAnswers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		want    inboxwire.Result
		wantErr bool
	}{
		{"422 is a refusal", 422, `{"status":"refused","reason":"self","message":"That is you."}`,
			inboxwire.Result{Status: "refused", Reason: inboxwire.ReasonSelf, Message: "That is you."}, false},
		{"503 is offline", 503, `{"status":"refused","reason":"offline","message":"down"}`,
			inboxwire.Result{Status: "refused", Reason: inboxwire.ReasonOffline, Message: "down"}, false},
		{"413 is too large", 413, `{"status":"refused","reason":"too_large","message":"big"}`,
			inboxwire.Result{Status: "refused", Reason: inboxwire.ReasonTooLarge, Message: "big"}, false},
		{"403 passes agent-api's own reason through", 403,
			`{"status":"refused","reason":"unknown_member","message":"The inbox cannot read who has a T3 server on this machine."}`,
			inboxwire.Result{Status: "refused", Reason: inboxwire.ReasonUnknownMember, Message: "The inbox cannot read who has a T3 server on this machine."}, false},
		{"403 with no result in the body means the caller has no T3 server", 403, ``,
			inboxwire.Result{Status: "refused", Reason: inboxwire.ReasonUnknownMember, Message: "you have no T3 server on this machine"}, false},
		{"send.fail-fast-offline: 202 is maybe_delivered, not offline", 202, `{"status":"maybe_delivered","message":"Ivan's T3 server did not confirm the message."}`,
			inboxwire.Result{Status: inboxwire.StatusMaybeDelivered, Message: "Ivan's T3 server did not confirm the message."}, false},
		{"send.fail-fast-offline: 409 is busy_no_files, not offline", 409, `{"status":"refused","reason":"busy_no_files","message":"Ivan's thread waits for approval and takes no files."}`,
			inboxwire.Result{Status: inboxwire.StatusRefused, Reason: inboxwire.ReasonBusyNoFiles, Message: "Ivan's thread waits for approval and takes no files."}, false},
		{"inbox.no-new-from-supervised: 422 supervised_no_new reaches the agent", 422, `{"status":"refused","reason":"supervised_no_new","message":"A Supervised thread cannot start a conversation."}`,
			inboxwire.Result{Status: inboxwire.StatusRefused, Reason: inboxwire.ReasonSupervisedNoNew, Message: "A Supervised thread cannot start a conversation."}, false},
		{"send.fail-fast-offline: 502 delivery_failed reaches the agent as a refusal, not an inbox failure", 502,
			`{"status":"refused","reason":"delivery_failed","message":"Ivan's T3 server answered with an error, so nothing was delivered (opening the Inbox thread failed)."}`,
			inboxwire.Result{Status: inboxwire.StatusRefused, Reason: inboxwire.ReasonDeliveryFailed, Message: "Ivan's T3 server answered with an error, so nothing was delivered (opening the Inbox thread failed)."}, false},
		{"500 is an error", 500, `boom`, inboxwire.Result{}, true},
		{"a body that is not a result is an error", 422, `<html>`, inboxwire.Result{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			res, err := NewClient(sock).Send(context.Background(),
				inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: "t", Text: "x", Thread: "thr"}, nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err %v, wantErr %v", err, tc.wantErr)
			}
			if res != tc.want {
				t.Errorf("result %+v, want %+v", res, tc.want)
			}
		})
	}
}

// A server that answers before it reads the body must not leave Send
// blocked on a pipe nobody drains.
func TestSendReturnsWhenTheServerStopsReading(t *testing.T) {
	sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(413)
		io.WriteString(w, `{"status":"refused","reason":"too_large","message":"big"}`)
	})
	big := strings.Repeat("x", 8<<20)
	res, err := NewClient(sock).Send(context.Background(),
		inboxwire.SendRequest{Kind: inboxwire.KindNew, To: "a", Text: "x", Thread: "thr"},
		[]File{{Path: "/big", Size: int64(len(big)), Body: strings.NewReader(big)}})
	if err == nil && res.Reason != inboxwire.ReasonTooLarge {
		t.Errorf("result %+v", res)
	}
}

// send.fail-fast-offline: once the request has reached agent-api, a lost
// answer does not mean the message was lost. agent-api may have delivered
// it, so the agent gets maybe_delivered and is told not to send again,
// rather than "the inbox service failed", which invites a duplicate that
// also takes a second rate slot or hop.
func TestNoAnswerAfterTheRequestIsMaybeDelivered(t *testing.T) {
	req := inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: "t", Text: "x", Thread: "thr"}
	check := func(t *testing.T, res inboxwire.Result, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("err %v, want a maybe_delivered result", err)
		}
		if res.Status != inboxwire.StatusMaybeDelivered || res.Reason != "" {
			t.Errorf("result %+v, want maybe_delivered", res)
		}
		for _, want := range []string{"may have been delivered", "Do not send it again"} {
			if !strings.Contains(res.Message, want) {
				t.Errorf("message %q does not say %q", res.Message, want)
			}
		}
	}

	t.Run("send.fail-fast-offline: the connection drops after the body was sent", func(t *testing.T) {
		sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		})
		res, err := NewClient(sock).Send(context.Background(), req, nil)
		check(t, res, err)
	})

	t.Run("send.fail-fast-offline: the client gives up waiting for agent-api", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			<-release
		})
		c := NewClient(sock).(*socketClient)
		c.http.Timeout = 200 * time.Millisecond
		res, err := c.Send(context.Background(), req, nil)
		check(t, res, err)
	})

	t.Run("send.files-as-sender: a file that fails to read is an error, since agent-api got a cut body", func(t *testing.T) {
		sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.WriteHeader(422)
			io.WriteString(w, `{"status":"refused","reason":"bad_request","message":"cut"}`)
		})
		res, err := NewClient(sock).Send(context.Background(), req,
			[]File{{Path: "/x/log.txt", Size: 10, Body: iotest.ErrReader(errors.New("disk gone"))}})
		if err == nil && res.Status == inboxwire.StatusMaybeDelivered {
			t.Errorf("result %+v: a body that never left whole cannot have been delivered", res)
		}
	})
}

// agentAPIConst reads a `name = N * time.Second` constant from agent-api's
// inbox.go, the module tl-inbox talks to over the socket.
func agentAPIConst(t *testing.T, file *ast.File, name string) time.Duration {
	t.Helper()
	for _, d := range file.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if n.Name != name || i >= len(vs.Values) {
					continue
				}
				b, ok := vs.Values[i].(*ast.BinaryExpr)
				if !ok || b.Op != token.MUL {
					t.Fatalf("%s is not N * time.Second", name)
				}
				lit, ok := b.X.(*ast.BasicLit)
				sel, ok2 := b.Y.(*ast.SelectorExpr)
				if !ok || !ok2 || sel.Sel.Name != "Second" {
					t.Fatalf("%s is not N * time.Second", name)
				}
				v, err := strconv.Atoi(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				return time.Duration(v) * time.Second
			}
		}
	}
	t.Fatalf("agent-api/inbox.go has no constant %s; this test needs the reply path's timeouts", name)
	return 0
}

// send.async, send.fail-fast-offline: tl-inbox must wait longer than
// agent-api's slowest reply, or it reports a failure for a message agent-api
// then delivers. That path is the checks (inboxSendTimeout), the recipient's
// first call on its own deadline (inboxFirstCallTimeout), a refused post with
// its retry (at most two inboxPostTimeout: the retry's read and unarchive,
// then the second post), and the cleanup (inboxCleanupTimeout). Counting two
// post deadlines holds whether or not the retry shares the first one's.
// tl-inbox and agent-api read the client timeout from one constant,
// inboxwire.ClientTimeout.
func TestTheClientOutwaitsAgentAPIsSlowestReply(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "agent-api", "inbox.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	checks := agentAPIConst(t, f, "inboxSendTimeout")
	first := agentAPIConst(t, f, "inboxFirstCallTimeout")
	post := agentAPIConst(t, f, "inboxPostTimeout")
	cleanup := agentAPIConst(t, f, "inboxCleanupTimeout")
	worst := checks + first + 2*post + cleanup
	// The margin covers reading a 25 MB body over the socket and writing
	// the answer.
	const margin = 10 * time.Second
	if inboxwire.ClientTimeout < worst+margin {
		t.Errorf("tl-inbox waits %v; agent-api's slowest reply takes up to %v (checks %v + first call %v + 2 x post %v + cleanup %v), plus %v margin",
			inboxwire.ClientTimeout, worst, checks, first, post, cleanup, margin)
	}
	if got := NewClient("/nonexistent").(*socketClient).http.Timeout; got != inboxwire.ClientTimeout {
		t.Errorf("the client's timeout is %v, want inboxwire.ClientTimeout %v", got, inboxwire.ClientTimeout)
	}
}

func TestContactsOverTheSocket(t *testing.T) {
	sock := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != inboxwire.PathContacts {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `[{"user":"ivanpetrov","display":"Ivan"}]`)
	})
	got, err := NewClient(sock).Contacts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (inboxwire.Contact{User: "ivanpetrov", Display: "Ivan"}) {
		t.Errorf("contacts %+v", got)
	}

	for name, tc := range map[string]struct{ body, want string }{
		"403 passes agent-api's own reason through": {
			`{"status":"refused","reason":"unknown_member","message":"guest has no T3 server on this machine, so it cannot use the inbox."}`,
			"guest has no T3 server on this machine, so it cannot use the inbox."},
		"403 with no result in the body means the caller has no T3 server": {``, "you have no T3 server on this machine"},
	} {
		t.Run(name, func(t *testing.T) {
			forbidden := serve(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(403)
				io.WriteString(w, tc.body)
			})
			_, err := NewClient(forbidden).Contacts(context.Background())
			var ref *inboxwire.Refusal
			if !errors.As(err, &ref) {
				t.Fatalf("403 gave %v, want a refusal", err)
			}
			if ref.Reason != inboxwire.ReasonUnknownMember || ref.Message != tc.want {
				t.Errorf("refusal %+v, want unknown_member %q", ref, tc.want)
			}
		})
	}
}

// The contract's wording when agent-api is not there: no socket file, or a
// file nobody listens on.
func TestNoServiceWhenTheSocketIsMissing(t *testing.T) {
	dir := sockDir(t)
	stale := filepath.Join(dir, "stale.sock")
	ln, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()

	for name, sock := range map[string]string{
		"no socket file":   filepath.Join(dir, "absent.sock"),
		"nobody listening": stale,
	} {
		t.Run(name, func(t *testing.T) {
			c := NewClient(sock)
			if _, err := c.Contacts(context.Background()); !errors.Is(err, errNoService) {
				t.Errorf("Contacts: %v, want errNoService", err)
			}
			if _, err := c.Send(context.Background(), inboxwire.SendRequest{}, nil); !errors.Is(err, errNoService) {
				t.Errorf("Send: %v, want errNoService", err)
			}
		})
	}
}

func TestSocketPath(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := socketPath(env(nil)); got != inboxwire.SocketPath {
		t.Errorf("default %s, want %s", got, inboxwire.SocketPath)
	}
	if got := socketPath(env(map[string]string{"TL_INBOX_SOCKET": "/x/s.sock"})); got != "/x/s.sock" {
		t.Errorf("override %s", got)
	}
}
