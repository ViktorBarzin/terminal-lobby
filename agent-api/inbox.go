package main

// The agent inbox (specs/001-agent-inbox, ADR-0052): a stored inbox served
// on a local Unix socket that the homelab CLI talks to
// (contracts/agent-api-inbox-socket.md). The caller is the socket peer's
// uid, never a field of a request (send.sender-from-os). Messages,
// conversations, read state and files live in the inbox database
// (inbox_store.go), and watches stream from an in-process broadcaster
// (inbox_watch.go).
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
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"terminal-lobby/authuser"
	"terminal-lobby/inboxwire"
	"terminal-lobby/telemetry"
)

const (
	// rate.new-conversations: at most inboxRateLimit new conversations per
	// sender in any inboxRateWindow, counted from the database so a restart
	// does not reset it.
	inboxRateLimit  = 30
	inboxRateWindow = time.Hour
	// store.files-30-days: file bytes are dropped this long after their
	// message was stored, by a job that runs every inboxExpireEvery.
	inboxFileLife    = 30 * 24 * time.Hour
	inboxExpireEvery = time.Hour
	// inboxStoreTimeout bounds the store calls of one request, so a database
	// that hangs answers store_unavailable instead of holding the CLI.
	inboxStoreTimeout = 30 * time.Second
	// inboxPingEvery is how often the database is pinged for tl_inbox_up.
	inboxPingEvery = 30 * time.Second
	// inboxRetry is how long after a failed start the inbox tries again.
	inboxRetry = 30 * time.Second
	// inboxMaxReadIDs bounds one read request.
	inboxMaxReadIDs = 1000
	// metricInboxRequests counts every request by route and result.
	metricInboxRequests = "tl_inbox_requests_total"
	// metricInboxUp is 1 while the inbox socket serves and the last database
	// ping succeeded, else 0, so a dead inbox shows up while /v1 keeps
	// serving.
	metricInboxUp = "tl_inbox_up"
)

// Inbox serves the inbox socket.
type Inbox struct {
	Store inboxStore
	// Members lists the OS users on the roster (members.roster). It is read
	// on every request, so joining or leaving the roster applies at once.
	Members func() []string
	// LookupUID names the OS user of a socket peer's uid.
	LookupUID func(uid uint32) (string, error)
	// Display is a user's display name. nil shows the account name.
	Display func(user string) string
	Now     func() time.Time
	Trace   *Trace
	Metrics *telemetry.Metrics
	IDs     *idGen
	Logf    func(string, ...any)

	// heartbeat overrides inboxHeartbeat; tests shorten it.
	heartbeat time.Duration
	hub       inboxHub

	// writeMu is held by every send and reply from before its store call
	// until its watch line is published. agent-api is the database's only
	// writer, so this in-process lock is enough to make ids, commits and
	// watch lines come in one order: a watch that resumes after the highest
	// id it printed cannot skip a lower id that committed later
	// (watch.resume). It also holds a new conversation's count and insert
	// together, so two concurrent sends cannot both take the last slot
	// (rate.new-conversations).
	writeMu sync.Mutex
}

// rosterMembers lists the right-hand sides of the identity map at path:
// "<identity>=<os_user>" lines, # comments ignored (members.roster).
func rosterMembers(path string) func() []string {
	gate := &authuser.Gate{MapPath: path, Config: authuser.Config{MultiUser: "on"}}
	return gate.Targets
}

// Handler is the socket's mux.
func (in *Inbox) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+inboxwire.PathContacts, in.handle("contacts", in.contacts))
	mux.HandleFunc("POST "+inboxwire.PathSend, in.handle("send", in.send))
	mux.HandleFunc("POST "+inboxwire.PathReply, in.handle("reply", in.reply))
	mux.HandleFunc("GET "+inboxwire.PathList, in.handle("list", in.list))
	mux.HandleFunc("POST "+inboxwire.PathRead, in.handle("read", in.read))
	mux.HandleFunc("GET "+inboxwire.PathWatch, in.handle("watch", in.watch))
	mux.HandleFunc("/", in.handle("unknown", func(_ http.ResponseWriter, r *http.Request, _ string, _ map[string]bool, _ *inboxStats) (any, *inboxwire.Refusal) {
		return nil, inboxwire.Refuse(inboxwire.CodeNotFound, "The inbox has no route %s %s.", r.Method, r.URL.Path)
	}))
	return mux
}

func (in *Inbox) now() time.Time {
	if in.Now != nil {
		return in.Now().UTC()
	}
	return time.Now().UTC()
}

func (in *Inbox) logf(format string, args ...any) {
	if in.Logf != nil {
		in.Logf(format, args...)
		return
	}
	logf(format, args...)
}

// oneLine is err on one line. journald keeps each line of a multi-line
// message as its own entry, and pgx errors span lines, so without this
// `journalctl -u agent-api | grep inbox` would drop the cause.
func oneLine(err error) string {
	if err == nil {
		return "no error"
	}
	return strings.Join(strings.Fields(err.Error()), " ")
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

// caller names the socket peer and checks it is a member.
func (in *Inbox) caller(r *http.Request) (string, map[string]bool, *inboxwire.Refusal) {
	p, ok := r.Context().Value(peerKey{}).(peer)
	if !ok || p.err != nil {
		in.logf("agent-api: inbox: no peer credentials: %s", oneLine(p.err))
		return "", nil, inboxwire.Refuse(inboxwire.CodeNotMember, "The inbox could not tell which account is calling.")
	}
	name, err := in.LookupUID(p.uid)
	if err != nil || name == "" {
		return "", nil, inboxwire.Refuse(inboxwire.CodeNotMember, "Uid %d is not an account on this machine.", p.uid)
	}
	set := map[string]bool{}
	if in.Members != nil {
		for _, u := range in.Members() {
			set[u] = true
		}
	}
	if !set[name] {
		return name, nil, inboxwire.Refuse(inboxwire.CodeNotMember, "%s is not on this machine's roster, so it cannot use the inbox.", name)
	}
	return name, set, nil
}

// inboxStats is what a trace line says about a request: ids, sizes and
// counts, never the text or file names.
type inboxStats struct {
	To           string `json:"to,omitempty"`
	Conversation int64  `json:"conversation,omitempty"`
	Message      int64  `json:"message,omitempty"`
	Hop          int    `json:"hop,omitempty"`
	Person       bool   `json:"person,omitempty"`
	Tool         string `json:"tool,omitempty"`
	TextBytes    int    `json:"text_bytes,omitempty"`
	Files        int    `json:"files,omitempty"`
	FileBytes    int    `json:"file_bytes,omitempty"`
	IDs          int    `json:"ids,omitempty"`
	// Count is the messages a read or watch returned, or the conversations a
	// list returned.
	Count int `json:"count,omitempty"`
}

// inboxHandler serves one route for a member. It returns the body to send,
// or a refusal; a nil body with no refusal means it wrote the answer itself.
type inboxHandler func(w http.ResponseWriter, r *http.Request, me string, members map[string]bool, st *inboxStats) (any, *inboxwire.Refusal)

// handle wraps h with the caller check, the answer, the metric and the one
// trace line each request gets.
func (in *Inbox) handle(route string, h inboxHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := in.now()
		var st inboxStats
		me, members, ref := in.caller(r)
		var body any
		if ref == nil {
			body, ref = h(w, r, me, members, &st)
		}
		result, status := "ok", http.StatusOK
		var response any
		switch {
		case ref != nil:
			result, status = string(ref.Code), ref.Code.Status()
			writeInboxJSON(w, status, ref)
			// The message may name a file; the trace keeps the code only.
			response = map[string]string{"error": result}
			if ref.Code == inboxwire.CodeStoreUnavailable {
				in.Metrics.SetGauge(metricInboxUp, nil, 0)
			}
		case body != nil:
			writeInboxJSON(w, status, body)
			if sr, ok := body.(inboxwire.SendResult); ok {
				response = sr
			}
		}
		in.record(route, r, me, start, st, result, status, response)
	}
}

// record writes the metric and the trace line of one request.
func (in *Inbox) record(route string, r *http.Request, me string, start time.Time, st inboxStats, result string, status int, response any) {
	in.Metrics.AddCounter(metricInboxRequests, map[string]string{"route": route, "result": result})
	actor := "inbox:unknown"
	if me != "" {
		actor = "inbox:" + me
	}
	// The trace contract says Request is the caller's request verbatim. The
	// inbox deviates on purpose: its contract says a trace line never holds
	// the text or file names, so Request is ids, sizes and counts only.
	reqJSON, _ := json.Marshal(st)
	resJSON, _ := json.Marshal(response)
	traceID := ""
	if in.IDs != nil {
		traceID = in.IDs.New()
	}
	in.Trace.Write(TraceEntry{
		TS:       in.now().Format(time.RFC3339Nano),
		TraceID:  traceID,
		Actor:    actor,
		Verb:     r.Method + " " + r.URL.Path,
		Tool:     st.Tool,
		Result:   result,
		Request:  reqJSON,
		Response: resJSON,
		Status:   status,
		Duration: float64(in.now().Sub(start).Microseconds()) / 1000,
	})
}

func writeInboxJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		logf("agent-api: inbox: write answer: %v", err)
	}
}

// storeRefusal maps a store error to its refusal: not_found,
// not_in_conversation, a decision's own refusal, or store_unavailable.
func (in *Inbox) storeRefusal(err error) *inboxwire.Refusal {
	var ref *inboxwire.Refusal
	switch {
	case errors.As(err, &ref):
		return ref
	case errors.Is(err, errInboxNotFound):
		return inboxwire.Refuse(inboxwire.CodeNotFound, "%s.", upperFirst(err.Error()))
	case errors.Is(err, errInboxNotInConversation):
		return inboxwire.Refuse(inboxwire.CodeNotInConversation, "%s: you are not part of its conversation.", upperFirst(strings.TrimSuffix(err.Error(), ": "+errInboxNotInConversation.Error())))
	}
	in.logf("agent-api: inbox: store: %s", oneLine(err))
	return inboxwire.Refuse(inboxwire.CodeStoreUnavailable, "The inbox database did not answer, so nothing was stored. Try again later.")
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// storeContext bounds one request's store calls.
func storeContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), inboxStoreTimeout)
}

// contacts answers GET /inbox/contacts: every member but the caller, sorted
// (contacts.every-member).
func (in *Inbox) contacts(_ http.ResponseWriter, _ *http.Request, me string, members map[string]bool, st *inboxStats) (any, *inboxwire.Refusal) {
	out := []inboxwire.Contact{}
	for u := range members {
		if u != me {
			out = append(out, inboxwire.Contact{User: u, Display: in.display(u)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].User < out[j].User })
	st.Count = len(out)
	return out, nil
}

// readMultipart parses a send or reply body: part "request" first, decoded
// into req, then one part "file" per attachment (send.file-limits).
func readMultipart(w http.ResponseWriter, r *http.Request, req any) ([]inboxFile, *inboxwire.Refusal) {
	r.Body = http.MaxBytesReader(w, r.Body, inboxwire.MaxBodyBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "The body is not multipart/form-data: %v.", err)
	}
	part, err := mr.NextPart()
	if err != nil {
		return nil, bodyRefusal(err, "The body has no %q part.", inboxwire.RequestPart)
	}
	if part.FormName() != inboxwire.RequestPart {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "The first part must be %q.", inboxwire.RequestPart)
	}
	// Unknown fields are ignored, so a request that names a sender is stored
	// under the socket peer all the same (send.sender-from-os).
	if err := json.NewDecoder(io.LimitReader(part, 8*inboxwire.MaxTextChars)).Decode(req); err != nil {
		return nil, bodyRefusal(err, "The request part is not valid JSON for this route: %v.", err)
	}
	var files []inboxFile
	total := 0
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, bodyRefusal(err, "The body could not be read: %v.", err)
		}
		if part.FormName() != inboxwire.FilePart {
			return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "Unexpected part %q.", part.FormName())
		}
		if len(files) >= inboxwire.MaxFiles {
			return nil, inboxwire.Refuse(inboxwire.CodeTooLarge, "At most %d files go with one message.", inboxwire.MaxFiles)
		}
		name := part.FileName()
		if ref := inboxwire.CheckFileName(name); ref != nil {
			return nil, ref
		}
		data, err := io.ReadAll(io.LimitReader(part, int64(inboxwire.MaxFilesBytes-total)+1))
		if err != nil {
			return nil, bodyRefusal(err, "File %s could not be read: %v.", name, err)
		}
		total += len(data)
		if total > inboxwire.MaxFilesBytes {
			return nil, inboxwire.Refuse(inboxwire.CodeTooLarge, "The files are over the %d MB limit.", inboxwire.MaxFilesBytes>>20)
		}
		if len(data) == 0 {
			return nil, inboxwire.Refuse(inboxwire.CodeTooLarge, "File %s is empty; an empty file cannot be sent.", name)
		}
		files = append(files, inboxFile{Name: name, Mime: detectMIME(name, data), Data: data})
	}
}

// bodyRefusal is too_large when the body passed MaxBodyBytes, else
// bad_request with the given message.
func bodyRefusal(err error, format string, args ...any) *inboxwire.Refusal {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return inboxwire.Refuse(inboxwire.CodeTooLarge, "The message is over the %d MB limit.", inboxwire.MaxFilesBytes>>20)
	}
	return inboxwire.Refuse(inboxwire.CodeBadRequest, format, args...)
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

// fillStats records the sizes of a send or reply.
func fillStats(st *inboxStats, text string, person bool, tool inboxwire.Tool, files []inboxFile) {
	st.TextBytes, st.Person, st.Tool, st.Files = len(text), person, string(tool), len(files)
	for _, f := range files {
		st.FileBytes += len(f.Data)
	}
}

// rateCheck refuses a new conversation when sender opened inboxRateLimit in
// the last inboxRateWindow (rate.new-conversations). Hold writeMu across it
// and the insert.
func (in *Inbox) rateCheck(ctx context.Context, sender string, now time.Time) *inboxwire.Refusal {
	n, oldest, err := in.Store.CountStarted(ctx, sender, now.Add(-inboxRateWindow))
	if err != nil {
		return in.storeRefusal(err)
	}
	if n < inboxRateLimit {
		return nil
	}
	wait := int(math.Ceil(oldest.Add(inboxRateWindow).Sub(now).Seconds()))
	if wait < 1 {
		wait = 1
	}
	return &inboxwire.Refusal{
		Code:        inboxwire.CodeRateLimited,
		Message:     fmt.Sprintf("You opened %d new conversations in the last hour; try again in %d seconds, or reply in an existing conversation.", inboxRateLimit, wait),
		RetryAfterS: wait,
	}
}

// stored answers a stored send or reply and announces it to the
// recipient's watches. Call it with writeMu held, so watch lines go out in
// id order.
func (in *Inbox) stored(m inboxMessage, st *inboxStats) inboxwire.SendResult {
	st.Conversation, st.Message, st.Hop, st.To = m.Conversation, m.ID, m.Hop, m.Recipient
	in.hub.publish(m.Recipient, in.watchLine(m))
	return inboxwire.SendResult{Conversation: m.Conversation, Message: m.ID, Hop: m.Hop, Watch: inboxwire.WatchCommand(m.Conversation, m.ID),
		WithDisplay: in.display(m.Recipient)}
}

// send answers POST /inbox/send: a new conversation (send.new-conversation).
func (in *Inbox) send(w http.ResponseWriter, r *http.Request, me string, members map[string]bool, st *inboxStats) (any, *inboxwire.Refusal) {
	var req inboxwire.SendRequest
	files, ref := readMultipart(w, r, &req)
	if ref != nil {
		return nil, ref
	}
	fillStats(st, req.Text, req.Person, req.Tool, files)
	st.To = req.To
	if ref := inboxwire.CheckText(req.Text); ref != nil {
		return nil, ref
	}
	if ref := inboxwire.CheckActor(req.Tool, req.Session); ref != nil {
		return nil, ref
	}
	if ref := inboxwire.CheckT3Thread(req.T3Thread); ref != nil {
		return nil, ref
	}
	if req.To == "" {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "A new message needs a recipient in \"to\".")
	}
	if req.To == me {
		return nil, inboxwire.Refuse(inboxwire.CodeSelf, "You cannot send a message to yourself.")
	}
	if !members[req.To] {
		return nil, inboxwire.Refuse(inboxwire.CodeUnknownMember, "%q is not on this machine's roster. Run homelab inbox contacts for the people you can message.", req.To)
	}
	ctx, cancel := storeContext(r)
	defer cancel()
	in.writeMu.Lock()
	defer in.writeMu.Unlock()
	now := in.now()
	if ref := in.rateCheck(ctx, me, now); ref != nil {
		return nil, ref
	}
	m, err := in.Store.Start(ctx, inboxDraft{
		Sender: me, Recipient: req.To, Body: req.Text, ByPerson: req.Person,
		Tool: req.Tool, Session: req.Session, T3Thread: req.T3Thread, At: now, Files: files,
	}, inboxwire.Topic(req.Text))
	if err != nil {
		return nil, in.storeRefusal(err)
	}
	return in.stored(m, st), nil
}

// nextHop is the hop rule (loop.person-is-terminal, loop.cap-six): 1 for a
// person's message, else one more than the conversation's latest message,
// refused above MaxHops.
func nextHop(person bool, lastHop int) (int, *inboxwire.Refusal) {
	if person {
		return 1, nil
	}
	hop := lastHop + 1
	if hop > inboxwire.MaxHops {
		return hop, inboxwire.Refuse(inboxwire.CodeLoopCap, inboxwire.LoopCapMessage)
	}
	return hop, nil
}

// reply answers POST /inbox/reply (reply.by-message-id,
// reply.only-participants).
func (in *Inbox) reply(w http.ResponseWriter, r *http.Request, me string, members map[string]bool, st *inboxStats) (any, *inboxwire.Refusal) {
	var req inboxwire.ReplyRequest
	files, ref := readMultipart(w, r, &req)
	if ref != nil {
		return nil, ref
	}
	fillStats(st, req.Text, req.Person, req.Tool, files)
	if req.Message < 1 {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "A reply needs the id of the message it answers in \"message\".")
	}
	if ref := inboxwire.CheckText(req.Text); ref != nil {
		return nil, ref
	}
	if ref := inboxwire.CheckActor(req.Tool, req.Session); ref != nil {
		return nil, ref
	}
	if ref := inboxwire.CheckT3Thread(req.T3Thread); ref != nil {
		return nil, ref
	}
	ctx, cancel := storeContext(r)
	defer cancel()
	decide := func(c inboxConversation, lastHop int) (string, int, error) {
		if !c.has(me) {
			return "", 0, inboxwire.Refuse(inboxwire.CodeNotInConversation, "Message %d is in conversation %d, which you are not part of.", req.Message, c.ID)
		}
		other := c.peer(me)
		if !members[other] {
			return "", 0, inboxwire.Refuse(inboxwire.CodeUnknownMember, "%s is no longer on this machine's roster. Run homelab inbox contacts for the people you can message.", other)
		}
		hop, ref := nextHop(req.Person, lastHop)
		if ref != nil {
			return "", 0, ref
		}
		return other, hop, nil
	}
	in.writeMu.Lock()
	defer in.writeMu.Unlock()
	m, err := in.Store.Reply(ctx, req.Message, inboxDraft{
		Sender: me, Body: req.Text, ByPerson: req.Person,
		Tool: req.Tool, Session: req.Session, T3Thread: req.T3Thread, At: in.now(), Files: files,
	}, decide)
	if err != nil {
		return nil, in.storeRefusal(err)
	}
	return in.stored(m, st), nil
}

// list answers GET /inbox/list (list.inbox): at most ?limit= conversations
// (inboxwire.ListDefaultLimit unless it names 1 to inboxwire.ListMaxLimit),
// those with unread messages to the caller first, then newest message first,
// each with its latest messages and counts. ?unread=1 keeps only the
// conversations, and the messages, unread to the caller.
func (in *Inbox) list(_ http.ResponseWriter, r *http.Request, me string, _ map[string]bool, st *inboxStats) (any, *inboxwire.Refusal) {
	q := inboxListQuery{Limit: inboxwire.ListDefaultLimit}
	switch v := r.URL.Query().Get("unread"); v {
	case "":
	case "1":
		q.UnreadOnly = true
	default:
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "unread=%q: use unread=1.", v)
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > inboxwire.ListMaxLimit {
			return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "limit=%q: use a number from 1 to %d.", v, inboxwire.ListMaxLimit)
		}
		q.Limit = n
	}
	ctx, cancel := storeContext(r)
	defer cancel()
	page, err := in.Store.List(ctx, me, q)
	if err != nil {
		return nil, in.storeRefusal(err)
	}
	out := inboxwire.ListResult{Conversations: make([]inboxwire.ListConversation, 0, len(page.Conversations)), More: page.More}
	for _, l := range page.Conversations {
		c := inboxwire.ListConversation{
			ID: l.Conversation.ID, With: l.Conversation.peer(me), Topic: l.Conversation.Topic,
			Unread: l.Unread, Total: l.Total, Messages: make([]inboxwire.ListMessage, 0, len(l.Messages)),
		}
		c.WithDisplay = in.display(c.With)
		for _, m := range l.Messages {
			c.Messages = append(c.Messages, inboxwire.ListMessage{
				ID: m.ID, Sender: m.Sender, CreatedAt: m.CreatedAt.UTC(), ReadAt: utcPtr(m.ReadAt), FirstLine: m.FirstLine,
			})
		}
		out.Conversations = append(out.Conversations, c)
	}
	st.Count = len(out.Conversations)
	return out, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// read answers POST /inbox/read (read.once-per-person,
// read.records-reader, read.saves-files).
func (in *Inbox) read(_ http.ResponseWriter, r *http.Request, me string, _ map[string]bool, st *inboxStats) (any, *inboxwire.Refusal) {
	var req inboxwire.ReadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "The body is not a read request: %v.", err)
	}
	st.Tool, st.IDs = string(req.Tool), len(req.IDs)
	if ref := inboxwire.CheckActor(req.Tool, req.Session); ref != nil {
		return nil, ref
	}
	if len(req.IDs) > inboxMaxReadIDs {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "Read at most %d messages at once.", inboxMaxReadIDs)
	}
	for _, id := range req.IDs {
		if id < 1 {
			return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "%d is not a message id.", id)
		}
	}
	ctx, cancel := storeContext(r)
	defer cancel()
	msgs, more, err := in.Store.Read(ctx, me, req.IDs, req.Tool, req.Session, in.now())
	if err != nil {
		return nil, in.storeRefusal(err)
	}
	out := inboxwire.ReadResult{Messages: make([]inboxwire.Message, 0, len(msgs)), More: more}
	for _, m := range msgs {
		msg := inboxwire.Message{
			ID: m.ID, Conversation: m.Conversation, Topic: m.Topic,
			Sender: m.Sender, SenderDisplay: in.display(m.Sender), SenderTool: m.SenderTool, Recipient: m.Recipient,
			Hop: m.Hop, ByPerson: m.ByPerson, CreatedAt: m.CreatedAt.UTC(), Body: m.Body,
			Files: make([]inboxwire.File, 0, len(m.Files)),
		}
		if m.ReadAt != nil {
			msg.Read = &inboxwire.ReadState{At: m.ReadAt.UTC(), Tool: m.ReadByTool, Session: m.ReadBySession, First: m.FirstRead}
		}
		for _, f := range m.Files {
			msg.Files = append(msg.Files, inboxwire.File{Name: f.Name, Size: f.Size, Mime: f.Mime, Data: f.Data, Expired: f.Expired})
		}
		out.Messages = append(out.Messages, msg)
	}
	st.Count = len(out.Messages)
	return out, nil
}

// expireFiles drops the bytes of files older than inboxFileLife
// (store.files-30-days).
func (in *Inbox) expireFiles(ctx context.Context) {
	now := in.now()
	n, err := in.Store.ExpireFiles(ctx, now.Add(-inboxFileLife), now)
	if err != nil {
		in.logf("agent-api: inbox: expire files: %s", oneLine(err))
		return
	}
	if n > 0 {
		in.logf("agent-api: inbox: expired %d files older than 30 days", n)
	}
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

// passwdPath is the account database displayName reads; tests point it at a
// file of their own.
var passwdPath = "/etc/passwd"

// displayName is the first word of the account's full name, else the
// account name (spec Assumptions). It reads passwdPath on every call: Go's
// user.Lookup answers for this process's own account from a copy cached at
// start, so a full name set later would never show. An account passwdPath
// does not hold falls back to user.Lookup, for other account sources.
func displayName(name string) string {
	full, ok := passwdFullName(name)
	if !ok {
		u, err := user.Lookup(name)
		if err != nil {
			return name
		}
		full = u.Name
	}
	full, _, _ = strings.Cut(full, ",")
	if f := strings.Fields(full); len(f) > 0 {
		return f[0]
	}
	return name
}

// passwdFullName is the GECOS field of name's line in passwdPath.
func passwdFullName(name string) (string, bool) {
	b, err := os.ReadFile(passwdPath)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 5 && f[0] == name {
			return f[4], true
		}
	}
	return "", false
}

// newInboxServer is the socket's HTTP server. A watch clears the read and
// write deadlines for itself.
func newInboxServer(in *Inbox) *http.Server {
	return &http.Server{
		Handler:           timing.Wrap(telemetry.ReportPanics(in.Handler())),
		ConnContext:       inboxConnContext,
		ReadHeaderTimeout: 10 * time.Second,
		// A send carries up to 25 MB of files over a local socket.
		ReadTimeout:  2 * time.Minute,
		WriteTimeout: 2 * time.Minute,
	}
}

// inboxRun is what runInbox needs.
type inboxRun struct {
	open    func(ctx context.Context) (inboxStore, error)
	path    string
	members func() []string
	trace   *Trace
	metrics *telemetry.Metrics
	ids     *idGen
	retry   time.Duration
	// logf overrides the package's logf; tests capture it.
	logf func(string, ...any)
	// pingEvery and expireEvery override inboxPingEvery and
	// inboxExpireEvery; tests shorten them.
	pingEvery, expireEvery time.Duration
}

// startInbox starts the inbox in the background when TL_INBOX_DATABASE_URL
// is set; without it agent-api serves as before. Every failure is logged and
// costs the inbox alone: /v1 keeps serving.
func startInbox(getenv func(string) string, trace *Trace, metrics *telemetry.Metrics, ids *idGen) {
	// tl_inbox_up is 0 from the start, also when the inbox is off for want of
	// a URL, so TLInboxDown fires for a missing setting too: a series that is
	// never exported cannot equal 0.
	metrics.SetGauge(metricInboxUp, nil, 0)
	url := strings.TrimSpace(getenv("TL_INBOX_DATABASE_URL"))
	if url == "" {
		logf("agent-api: inbox is off: TL_INBOX_DATABASE_URL is not set")
		return
	}
	mapPath := strings.TrimSpace(getenv("TL_USER_MAP"))
	if mapPath == "" {
		mapPath = authuser.DefaultMapPath
	}
	go runInbox(context.Background(), inboxRun{
		open:    func(ctx context.Context) (inboxStore, error) { return openPGInboxStore(ctx, url) },
		path:    inboxSocketPath(getenv),
		members: rosterMembers(mapPath),
		trace:   trace,
		metrics: metrics,
		ids:     ids,
		retry:   inboxRetry,
	})
}

// runInbox serves the inbox until ctx ends, starting it again after each
// failure: a database that did not answer at start, a socket that could not
// be opened, or a server that stopped.
func runInbox(ctx context.Context, cfg inboxRun) {
	for {
		err := serveInbox(ctx, cfg)
		cfg.metrics.SetGauge(metricInboxUp, nil, 0)
		if ctx.Err() != nil {
			return
		}
		say := cfg.logf
		if say == nil {
			say = logf
		}
		say("agent-api: inbox is off, trying again in %s: %s", cfg.retry, oneLine(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(cfg.retry):
		}
	}
}

// serveInbox opens the store and the socket and serves until the server
// stops or ctx ends.
func serveInbox(ctx context.Context, cfg inboxRun) error {
	openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	store, err := cfg.open(openCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer store.Close()
	l, err := listenInbox(cfg.path)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", cfg.path, err)
	}
	in := &Inbox{
		Store:     store,
		Members:   cfg.members,
		LookupUID: lookupUIDName,
		Display:   displayName,
		Trace:     cfg.trace,
		Metrics:   cfg.metrics,
		IDs:       cfg.ids,
	}
	server := newInboxServer(in)
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go in.maintain(runCtx, cfg)
	go func() {
		<-runCtx.Done()
		server.Close()
	}()
	logf("agent-api: inbox listening on %s", cfg.path)
	cfg.metrics.SetGauge(metricInboxUp, nil, 1)
	return server.Serve(l)
}

// maintain pings the database for tl_inbox_up and expires old files, until
// ctx ends.
func (in *Inbox) maintain(ctx context.Context, cfg inboxRun) {
	pingEvery, expireEvery := cfg.pingEvery, cfg.expireEvery
	if pingEvery <= 0 {
		pingEvery = inboxPingEvery
	}
	if expireEvery <= 0 {
		expireEvery = inboxExpireEvery
	}
	in.expireFiles(ctx)
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	expire := time.NewTicker(expireEvery)
	defer expire.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := in.Store.Ping(pctx)
			cancel()
			if ctx.Err() != nil {
				return
			}
			up := 1.0
			if err != nil {
				up = 0
				in.logf("agent-api: inbox: database ping: %s", oneLine(err))
			}
			in.Metrics.SetGauge(metricInboxUp, nil, up)
		case <-expire.C:
			in.expireFiles(ctx)
		}
	}
}
