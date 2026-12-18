package main

// The agent inbox (specs/001-agent-inbox, ADR-0051): a local Unix socket
// tl-inbox talks to from inside a T3 thread. The sender is the socket peer's
// uid, never a field of the request (send.sender-from-os). agent-api then
// delivers into the recipient's own T3 through the credential it already
// holds for each user (inbox_deliver.go).
//
// The socket is not part of the public /v1 surface: it has its own mux and
// listener, and Server.Routes and openapi.json do not name it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"terminal-lobby/inboxwire"
	"terminal-lobby/t3client"
	"terminal-lobby/telemetry"
)

const (
	inboxKeyFile = "inbox.key"
	// rate.new-conversations: at most inboxRateLimit new conversations per
	// sender in any inboxRateWindow. Kept in memory; a restart resets it.
	inboxRateLimit  = 30
	inboxRateWindow = time.Hour
	// inboxSendTimeout bounds one whole send. The first call to the
	// recipient's T3 gets inboxFirstCallTimeout, so a server that is down
	// answers well inside outcome.delivery-under-5s.
	inboxSendTimeout      = 15 * time.Second
	inboxFirstCallTimeout = 4 * time.Second
	// inboxPostTimeout is the delivery step's own deadline, apart from
	// inboxSendTimeout, so slow checks never cut a delivery T3 is already
	// taking. A reply's retry after a refusal shares it. inboxCleanupTimeout
	// bounds archiving an empty or taken-over thread. The recipient's first
	// call has its own inboxFirstCallTimeout, which may start as the checks'
	// deadline ends. The worst case, the four in a row, is 49 s, inside
	// inboxwire.ClientTimeout, tl-inbox's http.Client timeout, so tl-inbox
	// always gets the answer.
	inboxPostTimeout    = 25 * time.Second
	inboxCleanupTimeout = 5 * time.Second
	// inboxReplyMemory is how long a run of replies is remembered after its
	// last reply (loop.repeat-replies-count). Kept in memory; a restart
	// resets it.
	inboxReplyMemory = 24 * time.Hour
	// inboxTopicRunes cuts the topic in a new thread's title (spec
	// Assumptions: the first line, cut to 60 characters).
	inboxTopicRunes = 60
	// metricInboxSends counts every send by kind and result.
	metricInboxSends = "tl_inbox_sends_total"
	// metricInboxUp is 1 while the inbox socket serves and 0 when it could
	// not start, so a dead inbox shows up while /v1 keeps serving.
	metricInboxUp = "tl_inbox_up"
	// inboxRealPathHeader is the MIME header of a file part in which
	// tl-inbox names the file's real path, symlinks resolved, escaped with
	// url.PathEscape. agent-api never opens it (send.files-as-sender); it
	// checks it against ~/code for a Supervised reply
	// (reply.files-under-code-when-supervised).
	inboxRealPathHeader = "X-Tl-Inbox-Real-Path"
)

// inboxT3 is the part of *t3client.Client the inbox uses.
type inboxT3 interface {
	Call(ctx context.Context, user, tool string, args any) (json.RawMessage, error)
	Upload(ctx context.Context, user, relativeURL, contentType string, body []byte) error
}

var _ inboxT3 = (*t3client.Client)(nil)

// Inbox serves the inbox socket.
type Inbox struct {
	T3     inboxT3
	Signer *inboxwire.Signer
	// Members lists the OS users who have a T3 server. It is read on every
	// request, so gaining or losing a server applies at once
	// (members.everyone-with-t3).
	Members func() ([]string, error)
	// LookupUID names the OS user of a socket peer's uid.
	LookupUID func(uid uint32) (string, error)
	// Display is a user's display name (research R7).
	Display func(user string) string
	// Home is a user's home folder; Inbox threads open in Home/code. nil
	// reads the account database.
	Home func(user string) (string, error)
	// Model and Effort launch every Inbox thread: the box's default model
	// and effort from managed settings.
	Model, Effort string
	Now           func() time.Time
	Trace         *Trace
	Metrics       *telemetry.Metrics
	IDs           *idGen
	Logf          func(string, ...any)

	rateMu sync.Mutex
	rate   map[string][]time.Time // rate.new-conversations, by sender
	// replies counts the replies a sending thread delivered after the
	// message that decided its hop (loop.repeat-replies-count). Guarded by
	// rateMu.
	replies map[replyKey]replyRun
	// sendTimeout, firstCallTimeout and postTimeout override
	// inboxSendTimeout, inboxFirstCallTimeout and inboxPostTimeout; tests
	// shorten them.
	sendTimeout      time.Duration
	firstCallTimeout time.Duration
	postTimeout      time.Duration
}

// Handler is the socket's mux.
func (in *Inbox) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+inboxwire.PathContacts, in.contacts)
	mux.HandleFunc("POST "+inboxwire.PathSend, in.send)
	return mux
}

func (in *Inbox) now() time.Time {
	if in.Now != nil {
		return in.Now()
	}
	return time.Now()
}

func (in *Inbox) logf(format string, args ...any) {
	if in.Logf != nil {
		in.Logf(format, args...)
		return
	}
	logf(format, args...)
}

func (in *Inbox) display(u string) string {
	if in.Display != nil {
		return in.Display(u)
	}
	return u
}

// peerKey carries the socket peer into each request's context.
type peerKey struct{}

type peer struct {
	uid uint32
	err error
}

// inboxConnContext reads SO_PEERCRED once per connection.
func inboxConnContext(ctx context.Context, c net.Conn) context.Context {
	uid, err := inboxwire.PeerUID(c)
	return context.WithValue(ctx, peerKey{}, peer{uid, err})
}

// members is the member list as a set.
func (in *Inbox) members() (map[string]bool, error) {
	if in.Members == nil {
		return nil, errors.New("no member list")
	}
	list, err := in.Members()
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(list))
	for _, u := range list {
		set[u] = true
	}
	return set, nil
}

// caller names the socket peer and checks it is a member. The refusal
// answers 403.
func (in *Inbox) caller(r *http.Request) (string, map[string]bool, *inboxwire.Refusal) {
	p, ok := r.Context().Value(peerKey{}).(peer)
	if !ok || p.err != nil {
		in.logf("agent-api: inbox: no peer credentials: %v", p.err)
		return "", nil, inboxwire.Refuse(inboxwire.ReasonUnknownMember, "The inbox could not tell which account is calling.")
	}
	name, err := in.LookupUID(p.uid)
	if err != nil || name == "" {
		return "", nil, inboxwire.Refuse(inboxwire.ReasonUnknownMember, "Uid %d is not an account on this machine.", p.uid)
	}
	set, err := in.members()
	if err != nil {
		in.logf("agent-api: inbox: member list: %v", err)
		return name, nil, inboxwire.Refuse(inboxwire.ReasonUnknownMember, "The inbox cannot read who has a T3 server on this machine.")
	}
	if !set[name] {
		return name, nil, inboxwire.Refuse(inboxwire.ReasonUnknownMember, "%s has no T3 server on this machine, so it cannot use the inbox.", name)
	}
	return name, set, nil
}

// contacts answers GET /inbox/contacts: every member but the caller, sorted
// (contacts.list).
func (in *Inbox) contacts(w http.ResponseWriter, r *http.Request) {
	me, set, ref := in.caller(r)
	if ref != nil {
		writeInboxJSON(w, http.StatusForbidden, ref.Result())
		return
	}
	out := []inboxwire.Contact{}
	for u := range set {
		if u != me {
			out = append(out, inboxwire.Contact{User: u, Display: in.display(u)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].User < out[j].User })
	writeInboxJSON(w, http.StatusOK, out)
}

func writeInboxJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// inboxFile is one attached file, read by tl-inbox as the sender
// (send.files-as-sender) and streamed over the socket. realPath is the
// path tl-inbox resolved it to, "" when it named none.
type inboxFile struct {
	name, mime, realPath string
	data                 []byte
}

// sendStats is what a trace line says about a send: sizes and counts, never
// the text, the token or file names.
type sendStats struct {
	Kind      string `json:"kind"`
	To        string `json:"to,omitempty"`
	Hop       int    `json:"hop,omitempty"`
	TextBytes int    `json:"text_bytes"`
	Files     int    `json:"files"`
	FileBytes int    `json:"file_bytes"`
	thread    string // recipient thread, for the trace's thread_id
}

// send answers POST /inbox/send.
func (in *Inbox) send(w http.ResponseWriter, r *http.Request) {
	start := in.now()
	st := sendStats{Kind: "unknown"}
	actor := "inbox:unknown"
	var res inboxwire.Result
	status := 0
	defer func() {
		in.record(start, actor, st, res, status)
	}()

	me, members, ref := in.caller(r)
	if me != "" {
		actor = "inbox:" + me
	}
	if ref != nil {
		res, status = ref.Result(), http.StatusForbidden
		writeInboxJSON(w, status, res)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, inboxwire.MaxBodyBytes)
	req, files, ref := readSendRequest(r)
	if req.Kind != "" {
		st.Kind = string(req.Kind)
	}
	st.TextBytes, st.Files = len(req.Text), len(files)
	for _, f := range files {
		st.FileBytes += len(f.data)
	}
	if ref == nil {
		d := in.sendTimeout
		if d <= 0 {
			d = inboxSendTimeout
		}
		ctx, cancel := context.WithTimeout(r.Context(), d)
		res, ref = in.deliver(ctx, me, members, req, files, &st)
		cancel()
	}
	if ref != nil {
		res = ref.Result()
	}
	status = inboxwire.HTTPStatus(res)
	writeInboxJSON(w, status, res)
}

// record writes the metric and the one trace line a send gets.
func (in *Inbox) record(start time.Time, actor string, st sendStats, res inboxwire.Result, status int) {
	// delivered, maybe_delivered, or the refusal's reason.
	result := res.Status
	if res.Status == inboxwire.StatusRefused {
		result = string(res.Reason)
	}
	in.Metrics.AddCounter(metricInboxSends, map[string]string{"kind": st.Kind, "result": result})
	// The trace contract says Request is the caller's request verbatim. The
	// inbox deviates on purpose: its contract says a trace line never holds
	// the text, so Request is sizes and counts only. Result holds no text.
	reqJSON, _ := json.Marshal(st)
	resJSON, _ := json.Marshal(res)
	traceID := ""
	if in.IDs != nil {
		traceID = in.IDs.New()
	}
	in.Trace.Write(TraceEntry{
		TS:       in.now().UTC().Format(time.RFC3339Nano),
		TraceID:  traceID,
		Actor:    actor,
		Verb:     "POST " + inboxwire.PathSend,
		Tool:     st.Kind,
		ThreadID: st.thread,
		Result:   result,
		Request:  reqJSON,
		Response: resJSON,
		Status:   status,
		Duration: float64(in.now().Sub(start).Microseconds()) / 1000,
	})
}

// readSendRequest parses the multipart body: part "request" first, then one
// part "file" per attachment.
func readSendRequest(r *http.Request) (inboxwire.SendRequest, []inboxFile, *inboxwire.Refusal) {
	var req inboxwire.SendRequest
	mr, err := r.MultipartReader()
	if err != nil {
		return req, nil, inboxwire.Refuse(inboxwire.ReasonBadRequest, "The body is not multipart/form-data: %v.", err)
	}
	part, err := mr.NextPart()
	if err != nil {
		return req, nil, bodyRefusal(err, "The body has no %q part.", inboxwire.RequestPart)
	}
	if part.FormName() != inboxwire.RequestPart {
		return req, nil, inboxwire.Refuse(inboxwire.ReasonBadRequest, "The first part must be %q.", inboxwire.RequestPart)
	}
	dec := json.NewDecoder(io.LimitReader(part, inboxwire.MaxTextBytes*8))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, nil, bodyRefusal(err, "The request part is not a send request: %v.", err)
	}
	if err := req.Validate(); err != nil {
		var ref *inboxwire.Refusal
		if errors.As(err, &ref) {
			return req, nil, ref
		}
		return req, nil, inboxwire.Refuse(inboxwire.ReasonBadRequest, "%v", err)
	}
	var files []inboxFile
	total := 0
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return req, files, nil
		}
		if err != nil {
			return req, files, bodyRefusal(err, "The body could not be read: %v.", err)
		}
		if part.FormName() != inboxwire.FilePart {
			return req, files, inboxwire.Refuse(inboxwire.ReasonBadRequest, "Unexpected part %q.", part.FormName())
		}
		if len(files) >= inboxwire.MaxFiles {
			return req, files, inboxwire.Refuse(inboxwire.ReasonTooLarge, "At most %d files go with one message.", inboxwire.MaxFiles)
		}
		name := filepath.Base(part.FileName())
		if name == "" || name == "." || name == "/" {
			return req, files, inboxwire.Refuse(inboxwire.ReasonBadRequest, "A file part has no file name.")
		}
		data, err := io.ReadAll(io.LimitReader(part, int64(inboxwire.MaxFilesBytes-total)+1))
		if err != nil {
			return req, files, bodyRefusal(err, "File %s could not be read: %v.", name, err)
		}
		total += len(data)
		if total > inboxwire.MaxFilesBytes {
			return req, files, inboxwire.Refuse(inboxwire.ReasonTooLarge, "The files are over the %d MB limit.", inboxwire.MaxFilesBytes>>20)
		}
		if len(data) == 0 {
			return req, files, inboxwire.Refuse(inboxwire.ReasonBadRequest, "File %s is empty; T3 cannot attach an empty file.", name)
		}
		realPath, err := url.PathUnescape(part.Header.Get(inboxRealPathHeader))
		if err != nil {
			return req, files, inboxwire.Refuse(inboxwire.ReasonBadRequest, "File %s has a malformed %s header.", name, inboxRealPathHeader)
		}
		files = append(files, inboxFile{name: name, mime: detectMIME(name, data), realPath: realPath, data: data})
	}
}

// bodyRefusal is too_large when the body passed MaxBodyBytes, else
// bad_request with the given message.
func bodyRefusal(err error, format string, args ...any) *inboxwire.Refusal {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return inboxwire.Refuse(inboxwire.ReasonTooLarge, "The message is over the %d MB limit.", inboxwire.MaxFilesBytes>>20)
	}
	return inboxwire.Refuse(inboxwire.ReasonBadRequest, format, args...)
}

// detectMIME sniffs the content type, and falls back to the file name's
// extension when sniffing finds nothing specific.
func detectMIME(name string, data []byte) string {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	t := http.DetectContentType(head)
	if t == "application/octet-stream" {
		if ext := mime.TypeByExtension(filepath.Ext(name)); ext != "" {
			return ext
		}
	}
	return t
}

// reserveNew takes a slot in the sender's rate window, or refuses when the
// window is full (rate.new-conversations). The slot is held from now, so
// two concurrent sends cannot both take the last one; release gives it back
// when the send fails.
func (in *Inbox) reserveNew(sender string) (release func(), ref *inboxwire.Refusal) {
	in.rateMu.Lock()
	defer in.rateMu.Unlock()
	if in.rate == nil {
		in.rate = map[string][]time.Time{}
	}
	now := in.now()
	kept := in.rate[sender][:0]
	for _, ts := range in.rate[sender] {
		if now.Sub(ts) < inboxRateWindow {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= inboxRateLimit {
		oldest := kept[0]
		for _, ts := range kept {
			if ts.Before(oldest) {
				oldest = ts
			}
		}
		in.rate[sender] = kept
		wait := int(math.Ceil(oldest.Add(inboxRateWindow).Sub(now).Seconds()))
		if wait < 1 {
			wait = 1
		}
		return nil, &inboxwire.Refusal{
			Reason:      inboxwire.ReasonRateLimited,
			Message:     fmt.Sprintf("You opened %d new conversations in the last hour; try again in %d seconds, or reply in an existing conversation.", inboxRateLimit, wait),
			RetryAfterS: wait,
		}
	}
	in.rate[sender] = append(kept, now)
	return func() {
		in.rateMu.Lock()
		defer in.rateMu.Unlock()
		list := in.rate[sender]
		for i, ts := range list {
			if ts.Equal(now) {
				in.rate[sender] = append(list[:i], list[i+1:]...)
				return
			}
		}
	}, nil
}

// replyKey names one run of replies (loop.repeat-replies-count): those a
// sending thread sends to the other side of a conversation after the same
// deciding message (anchor, its position in the thread; -1 when nothing in
// reach decided the hop).
type replyKey struct {
	sender, thread, other string
	anchor                int
}

type replyRun struct {
	n    int
	last time.Time
}

// reserveReply gives a reply its hop: base, from the sending thread, plus
// the replies the same thread already sent in this run, so one side
// replying again and again counts each message
// (loop.repeat-replies-count, loop.cap-six). Over
// MaxHops it refuses. Like reserveNew, the count is taken now and release
// gives it back when the reply is not delivered.
func (in *Inbox) reserveReply(k replyKey, base int) (hop int, release func(), ref *inboxwire.Refusal) {
	in.rateMu.Lock()
	defer in.rateMu.Unlock()
	if in.replies == nil {
		in.replies = map[replyKey]replyRun{}
	}
	now := in.now()
	for key, run := range in.replies {
		if now.Sub(run.last) >= inboxReplyMemory {
			delete(in.replies, key)
		}
	}
	hop = base + in.replies[k].n
	if hop > inboxwire.MaxHops {
		return hop, nil, inboxwire.Refuse(inboxwire.ReasonLoopCap, loopCapMessage)
	}
	in.replies[k] = replyRun{n: in.replies[k].n + 1, last: now}
	return hop, func() {
		in.rateMu.Lock()
		defer in.rateMu.Unlock()
		if run, ok := in.replies[k]; ok && run.n > 0 {
			run.n--
			in.replies[k] = run
		}
	}, nil
}

// inboxSocketPath is TL_INBOX_SOCKET, else inbox.sock in systemd's
// RUNTIME_DIRECTORY (the unit's RuntimeDirectory=), else
// inboxwire.SocketPath.
func inboxSocketPath(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv("TL_INBOX_SOCKET")); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv("RUNTIME_DIRECTORY")); v != "" {
		first, _, _ := strings.Cut(v, ":")
		return filepath.Join(first, "inbox.sock")
	}
	return inboxwire.SocketPath
}

// listenInbox opens the socket at path, replacing a stale socket a previous
// run left, and makes it connectable by every account (0666): identity is
// SO_PEERCRED, not reachability. A path that exists and is not a socket is
// an error, never removed.
func listenInbox(path string) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale socket %s: %w", path, err)
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		l.Close()
		return nil, fmt.Errorf("chmod %s: %w", path, err)
	}
	return l, nil
}

// lookupUIDName names a uid's account. With CGO off, os/user reads
// /etc/passwd.
func lookupUIDName(uid uint32) (string, error) {
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// homeDir is the account's home folder from the account database.
func homeDir(name string) (string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", fmt.Errorf("%s has no home folder", name)
	}
	return u.HomeDir, nil
}

// displayName is the first word of the account's full name, else the
// account name (research R7).
func displayName(name string) string {
	u, err := user.Lookup(name)
	if err != nil {
		return name
	}
	full, _, _ := strings.Cut(u.Name, ",")
	if f := strings.Fields(full); len(f) > 0 {
		return f[0]
	}
	return name
}

// startInbox opens the inbox socket and serves it in the background. Every
// failure is logged and costs the inbox alone: /v1 keeps serving, as with
// the delegation store.
func startInbox(getenv func(string) string, t3 *t3client.Client, m models, trace *Trace, metrics *telemetry.Metrics, ids *idGen) {
	metrics.SetGauge(metricInboxUp, nil, 0)
	keyPath := filepath.Join(stateDir(getenv), inboxKeyFile)
	key, err := inboxwire.LoadOrCreateKey(keyPath)
	if err != nil {
		logf("agent-api: inbox is off: reply-token key: %v", err)
		return
	}
	signer, err := inboxwire.NewSigner(key)
	if err != nil {
		logf("agent-api: inbox is off: %v", err)
		return
	}
	if m.Default == "" {
		logf("agent-api: inbox: managed settings name no default model, so Inbox threads start on each T3's own default")
	}
	in := &Inbox{
		T3:        t3,
		Signer:    signer,
		Members:   func() ([]string, error) { return t3client.ServerUsers(t3client.DefaultConfigDir) },
		LookupUID: lookupUIDName,
		Display:   displayName,
		Home:      homeDir,
		Model:     m.Default,
		Effort:    m.DefaultEffort,
		Trace:     trace,
		Metrics:   metrics,
		IDs:       ids,
	}
	path := inboxSocketPath(getenv)
	l, err := listenInbox(path)
	if err != nil {
		logf("agent-api: inbox is off: cannot listen on %s: %v", path, err)
		return
	}
	logf("agent-api: inbox listening on %s; reply-token key %s", path, keyPath)
	metrics.SetGauge(metricInboxUp, nil, 1)
	server := &http.Server{
		Handler:           timing.Wrap(telemetry.ReportPanics(in.Handler())),
		ConnContext:       inboxConnContext,
		ReadHeaderTimeout: 10 * time.Second,
		// A send carries up to 25 MB of files over a local socket.
		ReadTimeout:  2 * time.Minute,
		WriteTimeout: 2 * time.Minute,
	}
	go func() {
		err := server.Serve(l)
		metrics.SetGauge(metricInboxUp, nil, 0)
		logf("agent-api: inbox stopped: %v", err)
	}()
}
