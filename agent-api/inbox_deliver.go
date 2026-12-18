package main

// Delivery: the T3 calls one send makes, in the order the socket contract
// gives (contracts/agent-api-inbox-socket.md, "Order of checks on a send").
// Every call goes to a user's own T3 through t3client; no T3 server is ever
// linked to another (links.not-used).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"terminal-lobby/inboxwire"
	"terminal-lobby/t3client"
)

const (
	// The hop rule reads the sending thread back in pages until a user
	// message decides the hop. T3 0.1.16 fits a t3_thread_read page in about
	// 30 KB (timelineItemsWithinBudget), so each item is cut to
	// inboxHopChars: enough for the inbox header (about 1 KB at most), small enough
	// that a page holds a dozen or more items. inboxHopMaxPages bounds the
	// walk.
	inboxHopLimit    = 100
	inboxHopChars    = 2000
	inboxHopMaxPages = 40
	// T3 0.1.16's attachment caps: an image up to 10 MiB, any file up to
	// 50 MiB. Only these image types may be sent as "image".
	inboxImageMaxBytes = 10 << 20
	// inboxProjectTitle names the ~/code project when the inbox creates it;
	// the Inbox itself is the thread group inboxGroupName
	// (inbox.new-thread-per-conversation).
	inboxProjectTitle = "code"
	inboxGroupName    = "Inbox"
	// supervisedMode is T3's runtimeMode for a Supervised thread.
	supervisedMode    = "approval-required"
	loopCapMessage    = "a person must write in this conversation before agents continue"
	supervisedNoNew   = "a Supervised thread, such as an Inbox thread, cannot start a new conversation; reply with a token you hold, or ask your owner to start the conversation from one of their own threads"
	deadThreadMessage = "that thread was deleted or archived, so a new conversation is needed: start one with send, or from a Supervised thread, such as an Inbox thread, ask your owner to start it"
	leftOpenMessage   = "Your Inbox thread for this conversation is still working or waiting for you, so it was left open; archive it when you are done."
	superviseFilesWhy = "a reply from a Supervised thread runs without your owner's approval, so it attaches only files under ~/code; ask your owner to copy the file there first"
	// sendAuto starts an idle thread and steers or queues a busy one;
	// sendQueue waits for the thread's next turn.
	sendAuto  = "auto"
	sendQueue = "queue"
)

var inboxImageTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// busyStatuses are T3 thread statuses in which a thread is still working.
var busyStatuses = map[string]bool{"preparing": true, "queued": true, "starting": true, "running": true, "waiting": true}

// threadRead is the part of t3_thread_read's answer the inbox uses.
type threadRead struct {
	Thread struct {
		ThreadID               string            `json:"threadId"`
		Status                 string            `json:"status"`
		RuntimeMode            string            `json:"runtimeMode"`
		ActiveRunID            *string           `json:"activeRunId"`
		PendingRequestCount    int               `json:"pendingRequestCount"`
		Archived               bool              `json:"archived"`
		PendingBackgroundTasks []json.RawMessage `json:"pendingBackgroundTasks"`
	} `json:"thread"`
	Items           []threadItem `json:"items"`
	EarlierPosition *int         `json:"earlierPosition"`
}

// threadItem is one item of a t3_thread_read page.
type threadItem struct {
	Position int     `json:"position"`
	Type     string  `json:"type"`
	Text     *string `json:"text"`
	// CreatedBy is user, agent or system; CreationSource is web, mobile,
	// mcp, provider or server. Either may be null. SenderThreadID is set
	// when an agent in another T3 thread sent the message.
	CreatedBy      *string `json:"createdBy"`
	CreationSource *string `json:"creationSource"`
	SenderThreadID *string `json:"senderThreadId"`
}

func (in *Inbox) readThread(ctx context.Context, user string, args map[string]any) (threadRead, error) {
	return decodeThreadRead(in.T3.Call(ctx, user, "t3_thread_read", args))
}

// decodeThreadRead parses a t3_thread_read answer, or passes its error on.
func decodeThreadRead(raw json.RawMessage, err error) (threadRead, error) {
	var tr threadRead
	if err != nil {
		return tr, err
	}
	if err := json.Unmarshal(raw, &tr); err != nil {
		return tr, fmt.Errorf("t3_thread_read: %w", err)
	}
	return tr, nil
}

// noAnswer reports whether err means a call to a T3 got no answer: no
// server, no connection or no answer in time. A sign-in that could not reach
// T3 counts; a credential agent-api could not mint does not. Only the
// recipient's first call turns it into offline (firstCall).
func noAnswer(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, t3client.ErrNoServer)
}

func isToolOrRPC(err error) bool {
	var te *t3client.ToolError
	var re *t3client.RPCError
	return errors.As(err, &te) || errors.As(err, &re)
}

// offline is the refusal for a recipient whose T3 does not answer.
func (in *Inbox) offline(user string) *inboxwire.Refusal {
	return inboxwire.Refuse(inboxwire.ReasonOffline, "%s's T3 server is not running", in.display(user))
}

// ownT3 is the refusal when the sender's own T3 does not answer the checks:
// agent-api cannot confirm the sending thread (send.from-t3-thread-only).
// offline names the recipient's T3 alone (send.fail-fast-offline).
func ownT3(why string) *inboxwire.Refusal {
	return inboxwire.Refuse(inboxwire.ReasonNotT3Thread, "your own T3 server %s, so the inbox could not check this thread; nothing was sent, try again", why)
}

// checksExpired is the refusal when the checks on the sender's own T3 used
// up the send's deadline before the recipient's T3 was called, so the
// recipient's first call is not reported offline.
func checksExpired(ctx context.Context) *inboxwire.Refusal {
	if ctx.Err() != nil {
		return ownT3("was too slow to answer")
	}
	return nil
}

// notAnswered is the error of a recipient's first call that got no answer:
// the one cause of offline (send.fail-fast-offline).
type notAnswered struct{ err error }

func (e *notAnswered) Error() string { return e.err.Error() }
func (e *notAnswered) Unwrap() error { return e.err }

// failed turns a delivery error into a refusal and logs it: offline only
// when the recipient's first call got no answer (notAnswered), else
// delivery_failed (send.fail-fast-offline). A later step that gets no
// answer is delivery_failed too: T3 has answered by then.
func (in *Inbox) failed(user, step string, err error) *inboxwire.Refusal {
	in.logf("agent-api: inbox: %s on %s's T3: %v", step, user, err)
	who := in.display(user)
	var na *notAnswered
	var ae *t3client.AuthError
	switch {
	case errors.As(err, &na):
		return in.offline(user)
	case isToolOrRPC(err) || errors.As(err, new(*t3client.HTTPError)):
		return inboxwire.Refuse(inboxwire.ReasonDeliveryFailed, "%s's T3 server answered with an error, so nothing was delivered (%s failed).", who, step)
	case noAnswer(err):
		return inboxwire.Refuse(inboxwire.ReasonDeliveryFailed, "%s's T3 server answered the first call but not a later one in time (%s failed), so nothing was delivered.", who, step)
	case errors.As(err, &ae):
		return inboxwire.Refuse(inboxwire.ReasonDeliveryFailed, "agent-api could not get a credential for %s's T3 server, so nothing was delivered.", who)
	}
	return inboxwire.Refuse(inboxwire.ReasonDeliveryFailed, "agent-api could not deliver to %s's T3 server (%s failed); nothing was delivered.", who, step)
}

// firstCall makes the first call of a send to the recipient's T3 on a
// deadline of its own, inboxFirstCallTimeout, whatever time the checks on
// the sender's own T3 left on ctx, so a slow own T3 never makes a healthy
// recipient look offline. The sender hanging up still ends it. An error
// with no answer comes back as *notAnswered (send.fail-fast-offline).
func (in *Inbox) firstCall(ctx context.Context, user, tool string, args map[string]any) (json.RawMessage, error) {
	d := in.firstCallTimeout
	if d <= 0 {
		d = inboxFirstCallTimeout
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d)
	defer cancel()
	// ctx ends with Canceled when the request does, and with
	// DeadlineExceeded when the checks' deadline passes; only the first
	// ends the call.
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			cancel()
		}
	})
	defer stop()
	raw, err := in.T3.Call(fctx, user, tool, args)
	if err != nil && noAnswer(err) {
		return nil, &notAnswered{err}
	}
	return raw, err
}

// postContext is the delivery step's own deadline. It keeps ctx's values
// and drops its deadline and cancellation: time the checks spent, or the
// sender hanging up, must not cut off a message T3 is taking.
func (in *Inbox) postContext(ctx context.Context) (context.Context, context.CancelFunc) {
	d := in.postTimeout
	if d <= 0 {
		d = inboxPostTimeout
	}
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}

// cleanupContext bounds archiving after a send, whatever time is left.
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), inboxCleanupTimeout)
}

// unknownOutcome is a final send call that failed without an answer from
// T3: it may have taken the message before the connection or the deadline
// went. Nothing is undone and the sender is told not to send it again.
type unknownOutcome struct{ err error }

func (e *unknownOutcome) Error() string { return "outcome unknown: " + e.err.Error() }
func (e *unknownOutcome) Unwrap() error { return e.err }

// t3Refused reports whether err is an answer from T3, or a failure before
// any request reached it, such as a refused connection, so the message was
// certainly not taken.
func t3Refused(err error) bool {
	var he *t3client.HTTPError
	var ae *t3client.AuthError
	var oe *net.OpError
	return isToolOrRPC(err) || errors.As(err, &he) || errors.As(err, &ae) || errors.Is(err, t3client.ErrNoServer) ||
		(errors.As(err, &oe) && oe.Op == "dial") || errors.Is(err, syscall.ECONNREFUSED)
}

// maybeDelivered is the answer to an unknown outcome: status
// maybe_delivered with the thread that may hold the message, and a message
// that tells the sender's agent not to send it again.
func (in *Inbox) maybeDelivered(target inboxwire.Address, step string, err error) inboxwire.Result {
	in.logf("agent-api: inbox: %s on %s's T3 has no answer, outcome unknown: %v", step, target.User, err)
	return inboxwire.Result{
		Status: inboxwire.StatusMaybeDelivered,
		Thread: target.String(),
		Message: fmt.Sprintf("%s's T3 server did not confirm the message, so it may have been delivered. Do not send it again; if it arrived, the answer comes to this thread.",
			in.display(target.User)),
	}
}

// deliver runs the checks and delivery of one parsed send. members is the
// member set read for this request.
func (in *Inbox) deliver(ctx context.Context, me string, members map[string]bool, req inboxwire.SendRequest, files []inboxFile, st *sendStats) (inboxwire.Result, *inboxwire.Refusal) {
	st.To = req.To

	// 1. The thread is the sender's own (send.from-t3-thread-only). The
	// read also gives its mode (reply.files-under-code-when-supervised).
	sender, err := in.readThread(ctx, me, map[string]any{
		"threadId": req.Thread, "view": "messages", "limit": 1, "maxCharsPerItem": 1,
	})
	if err != nil {
		if isToolOrRPC(err) {
			return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonNotT3Thread, "this session is not a T3 thread of yours")
		}
		in.logf("agent-api: inbox: reading %s's thread: %v", me, err)
		return inboxwire.Result{}, ownT3("did not answer")
	}

	if req.Kind == inboxwire.KindNew {
		return in.deliverNew(ctx, me, members, req, files, st, sender)
	}
	return in.deliverReply(ctx, me, members, req, files, st, sender)
}

func (in *Inbox) deliverNew(ctx context.Context, me string, members map[string]bool, req inboxwire.SendRequest, files []inboxFile, st *sendStats, sender threadRead) (inboxwire.Result, *inboxwire.Refusal) {
	// 2. A member, not the sender, and room in the rate window.
	if !members[req.To] {
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonUnknownMember,
			"%s has no T3 server on this machine; the contacts tool lists who can be messaged.", req.To)
	}
	if req.To == me {
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonSelf, "You cannot message yourself.")
	}
	// A Supervised thread starts no conversation, whatever approvals its
	// owner saved (inbox.no-new-from-supervised). Checked before the rate
	// window and any call to the recipient, so the refusal costs nothing.
	if sender.Thread.RuntimeMode == supervisedMode {
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonSupervisedNoNew, supervisedNoNew)
	}
	release, ref := in.reserveNew(me)
	if ref != nil {
		return inboxwire.Result{}, ref
	}
	// 4. A new conversation starts at hop 1.
	st.Hop = 1
	res, ref := in.launchAndSend(ctx, me, req, files, st)
	if ref != nil {
		release()
	}
	return res, ref
}

func (in *Inbox) launchAndSend(ctx context.Context, me string, req inboxwire.SendRequest, files []inboxFile, st *sendStats) (inboxwire.Result, *inboxwire.Refusal) {
	to := req.To
	// 5 and 6. The first call has the short deadline (send.fail-fast-offline).
	if ref := checksExpired(ctx); ref != nil {
		return inboxwire.Result{}, ref
	}
	project, err := in.ensureInboxProject(ctx, to)
	if err != nil {
		return inboxwire.Result{}, in.failed(to, "finding the ~/code project", err)
	}
	thread, err := in.launch(ctx, to, project, in.display(me)+": "+topic(req.Text))
	if err != nil {
		return inboxwire.Result{}, in.failed(to, "opening the Inbox thread", err)
	}
	st.thread = thread
	in.group(ctx, to, thread)
	tok := inboxwire.Token{Recipient: to, First: thread, FirstInbox: true, ReplyUser: me, ReplyThread: req.Thread, Hop: 1}
	pctx, cancel := in.postContext(ctx)
	err = in.post(pctx, to, thread, in.message(me, req, tok), files, sendAuto)
	cancel()
	var uo *unknownOutcome
	if errors.As(err, &uo) {
		// The thread may hold the message and a running turn: leave it,
		// and keep the rate slot, which a resend would take again.
		return in.maybeDelivered(inboxwire.Address{User: to, Thread: thread}, "delivering the message", err), nil
	}
	if err != nil {
		in.archiveIfEmpty(ctx, to, thread)
		return inboxwire.Result{}, in.failed(to, "delivering the message", err)
	}
	return inboxwire.Result{Status: inboxwire.StatusDelivered, Thread: inboxwire.Address{User: to, Thread: thread}.String()}, nil
}

// group puts a new thread in the recipient's "Inbox" thread group
// (inbox.new-thread-per-conversation). A failure, such as thread groups
// being off on that T3, is logged and leaves the thread ungrouped in the
// ~/code project; the message is still delivered.
func (in *Inbox) group(ctx context.Context, user, thread string) {
	_, err := in.T3.Call(ctx, user, "t3_thread_group", map[string]any{
		"threadId": thread, "action": "group",
		"group": map[string]any{
			"id": inboxGroupID(user), "name": inboxGroupName,
			"icon": map[string]string{"kind": "lucide", "name": "inbox", "color": "sky"},
		},
	})
	if err != nil {
		in.logf("agent-api: inbox: grouping %s/%s under %s, left ungrouped: %v", user, thread, inboxGroupName, err)
	}
}

// inboxGroupID is the recipient's Inbox group id: stable, so every Inbox
// thread joins the same group, and within T3's [a-zA-Z0-9_-]{1,64}.
func inboxGroupID(user string) string {
	sum := sha256.Sum256([]byte(user))
	return "tl-inbox-" + hex.EncodeToString(sum[:8])
}

// archiveIfEmpty takes a new Inbox thread whose delivery failed out of the
// sidebar, on its own short deadline, and only once a read shows it holds
// no message and no run. Failures are logged.
func (in *Inbox) archiveIfEmpty(ctx context.Context, user, thread string) {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	tr, err := in.readThread(cctx, user, map[string]any{"threadId": thread, "view": "messages", "limit": 1, "runLimit": 1})
	if err != nil {
		in.logf("agent-api: inbox: reading the undelivered thread %s/%s, left open: %v", user, thread, err)
		return
	}
	t := tr.Thread
	if len(tr.Items) > 0 || t.ActiveRunID != nil || busyStatuses[t.Status] {
		in.logf("agent-api: inbox: the undelivered thread %s/%s has a message or a run, left open", user, thread)
		return
	}
	if _, err := in.T3.Call(cctx, user, "t3_thread_organize", map[string]any{"threadId": thread, "action": "archive"}); err != nil {
		in.logf("agent-api: inbox: archiving the empty thread %s/%s: %v", user, thread, err)
	}
}

func (in *Inbox) deliverReply(ctx context.Context, me string, members map[string]bool, req inboxwire.SendRequest, files []inboxFile, st *sendStats, sender threadRead) (inboxwire.Result, *inboxwire.Refusal) {
	// 3. The token is valid and was delivered to the caller
	// (reply.from-any-own-thread). A pasted "Reply token: " prefix is
	// dropped.
	raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.Token), "Reply token:"))
	tok, err := in.Signer.Verify(raw)
	if err != nil {
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonBadToken,
			"That reply token is malformed or cut short; copy exactly the text after 'Reply token: ' in the message header.")
	}
	if tok.Recipient != me {
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonBadToken,
			"That reply token was not delivered to you; answer with the token from a message you received.")
	}
	target := tok.ReplyTo()
	st.To = target.User
	if !members[target.User] {
		// They left by losing their T3 server (members.everyone-with-t3).
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonUnknownMember,
			"%s has no T3 server on this machine; the contacts tool lists who can be messaged.", target.User)
	}
	if ref := in.supervisedFiles(me, sender, files); ref != nil {
		return inboxwire.Result{}, ref
	}

	// 4. The hop rule (loop.cap-six, loop.person-resets).
	base, anchor, err := in.hop(ctx, me, req.Thread, tok)
	if err != nil {
		in.logf("agent-api: inbox: reading %s's thread for the hop: %v", me, err)
		return inboxwire.Result{}, ownT3("did not answer")
	}
	hop, release, ref := in.reserveReply(replyKey{sender: me, thread: req.Thread, other: tok.ReplyUser, anchor: anchor}, base)
	st.Hop = hop
	if ref != nil {
		return inboxwire.Result{}, ref
	}
	res, ref := in.deliverReplyTo(ctx, me, req, files, st, tok, target, hop)
	if ref != nil {
		release()
	}
	return res, ref
}

func (in *Inbox) deliverReplyTo(ctx context.Context, me string, req inboxwire.SendRequest, files []inboxFile, st *sendStats, tok inboxwire.Token, target inboxwire.Address, hop int) (inboxwire.Result, *inboxwire.Refusal) {
	// 5 and 6. The target thread is alive; this is the first recipient call.
	if ref := checksExpired(ctx); ref != nil {
		return inboxwire.Result{}, ref
	}
	tr, err := decodeThreadRead(in.firstCall(ctx, target.User, "t3_thread_read", map[string]any{"threadId": target.Thread, "limit": 1, "runLimit": 1}))
	switch {
	case threadGone(err):
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonDeadThread, deadThreadMessage)
	case err != nil:
		return inboxwire.Result{}, in.failed(target.User, "reading the reply thread", err)
	case tr.Thread.Archived && !tok.ReplyInbox:
		return inboxwire.Result{}, inboxwire.Refuse(inboxwire.ReasonDeadThread, deadThreadMessage)
	case tr.Thread.Archived:
		// An Inbox thread a take-over archived while this reply was on its
		// way (inbox.archives-after-takeover): reopen it rather than split
		// the conversation (outcome.answer-from-any-thread).
		if err := in.unarchive(ctx, target.User, target.Thread); err != nil {
			return inboxwire.Result{}, in.failed(target.User, "reopening the archived Inbox thread", err)
		}
	}
	st.thread = target.Thread

	// 7. Deliver. The reply address is the sending thread
	// (reply.follows-last-speaker). The target keeps its mode
	// (reply.keeps-thread-mode): nothing here configures it.
	out := inboxwire.Token{
		Recipient: tok.ReplyUser, First: tok.ReplyThread, FirstInbox: tok.ReplyInbox,
		ReplyUser: me, ReplyThread: req.Thread, ReplyInbox: req.Thread == tok.First && tok.FirstInbox,
		Hop: hop,
	}
	msg := in.message(me, req, out)
	// One delivery deadline covers the send, the read and unarchive after a
	// refusal, and the second send, so a send ends inside tl-inbox's client
	// timeout (inboxwire.ClientTimeout).
	pctx, cancel := in.postContext(ctx)
	defer cancel()
	err = in.post(pctx, target.User, target.Thread, msg, files, sendAuto)
	if t3client.IsToolError(err, "thread_not_sendable") || (len(files) > 0 && t3client.IsToolError(err, "invalid_request")) {
		// T3 refused the message before taking it: the thread was archived
		// after the read above, or its turn waits for an answer and takes
		// no steering. One more send, decided by a fresh read.
		mode, ref := in.retryRefused(pctx, target, tok.ReplyInbox, len(files) > 0, err)
		if ref != nil {
			return inboxwire.Result{}, ref
		}
		err = in.post(pctx, target.User, target.Thread, msg, files, mode)
	}
	var uo *unknownOutcome
	if errors.As(err, &uo) {
		// It may have been delivered: the reply keeps its place in the
		// count, so a resend cannot slip past the cap.
		return in.maybeDelivered(target, "delivering the reply", err), nil
	}
	if err != nil {
		return inboxwire.Result{}, in.failed(target.User, "delivering the reply", err)
	}
	res := inboxwire.Result{Status: inboxwire.StatusDelivered, Thread: target.String()}

	// 8. Another thread took over: archive the idle Inbox thread.
	if req.Thread != tok.First && tok.FirstInbox {
		cctx, cancel := cleanupContext(ctx)
		res.InboxLeftOpen = in.archiveAfterTakeover(cctx, me, tok.First)
		cancel()
		if res.InboxLeftOpen != "" {
			res.Message = leftOpenMessage
		}
	}
	return res, nil
}

// threadGone reports whether T3 answered a thread read with not found, the
// one tool error that means the thread was deleted (reply.dead-thread-fails).
// T3 names it thread_not_found; not_found is the generic code.
func threadGone(err error) bool {
	return t3client.IsToolError(err, "thread_not_found") || t3client.IsToolError(err, "not_found")
}

// message renders the header and the text. The sender is the socket peer
// (send.sender-from-os).
func (in *Inbox) message(me string, req inboxwire.SendRequest, tok inboxwire.Token) string {
	return inboxwire.FormatMessage(inboxwire.Header{
		FromUser: me, FromDisplay: in.display(me), ReplyThread: req.Thread, Hop: tok.Hop, Token: in.Signer.Sign(tok),
	}, req.Text)
}

// supervisedFiles refuses a reply from a Supervised thread that attaches a
// file whose real path, as tl-inbox resolved it, is not under the replier's
// ~/code (reply.files-under-code-when-supervised): such a reply runs
// without the owner's approval. Replies from other threads attach any file
// the replier can read.
func (in *Inbox) supervisedFiles(me string, sender threadRead, files []inboxFile) *inboxwire.Refusal {
	if len(files) == 0 || sender.Thread.RuntimeMode != supervisedMode {
		return nil
	}
	home, err := in.home(me)
	if err != nil {
		in.logf("agent-api: inbox: home folder of %s: %v", me, err)
		return inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "cannot attach %s: agent-api cannot find your home folder, and %s", files[0].name, superviseFilesWhy)
	}
	roots := []string{filepath.Join(home, "code")}
	if real, err := filepath.EvalSymlinks(roots[0]); err != nil {
		in.logf("agent-api: inbox: resolving %s, so only that path counts as ~/code: %v", roots[0], err)
	} else if real != roots[0] {
		roots = append(roots, real)
	}
	for _, f := range files {
		if !underAny(f.realPath, roots) {
			return inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "cannot attach %s: it is not under ~/code, and %s", f.name, superviseFilesWhy)
		}
	}
	return nil
}

// underAny reports whether p is a clean absolute path strictly inside one
// of roots.
func underAny(p string, roots []string) bool {
	if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return false
	}
	for _, r := range roots {
		rel, err := filepath.Rel(r, p)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (in *Inbox) home(u string) (string, error) {
	if in.Home != nil {
		return in.Home(u)
	}
	return homeDir(u)
}

// hop is the base hop of a reply (research R4) and the position of the
// message that decided it. It reads the sending thread back, page by page
// up to inboxHopMaxPages, and stops at the newest user message that decides
// it:
//   - a message typed in T3's web or mobile client is a person, even when
//     it holds a pasted header: only a browser session writes those
//     (loop.person-resets);
//   - a message with a valid inbox header is an agent continuing. The base
//     is one more than the larger of the presented token's hop and that
//     header's, when the header belongs to the same conversation (delivered
//     to me by the token's sender), so replaying an older token of the
//     conversation cannot restart the count (loop.cap-six);
//   - another message a person wrote resets the base to 1: see
//     writtenByPerson;
//   - anything else T3 or an agent put in the thread decides nothing and the
//     walk goes on to older messages.
//
// With nothing decisive in reach, an agent is assumed to continue, and the
// anchor is -1. reserveReply adds the replies this thread already sent after
// the anchor (loop.repeat-replies-count).
func (in *Inbox) hop(ctx context.Context, me, thread string, tok inboxwire.Token) (base, anchor int, err error) {
	args := map[string]any{"threadId": thread, "view": "messages", "limit": inboxHopLimit, "maxCharsPerItem": inboxHopChars}
	for range inboxHopMaxPages {
		page, err := in.readThread(ctx, me, args)
		if err != nil {
			return 0, 0, err
		}
		items := page.Items
		sort.SliceStable(items, func(a, b int) bool { return items[a].Position > items[b].Position })
		for _, it := range items {
			if it.Type != "user_message" {
				continue
			}
			if typedInT3Client(it) {
				return 1, it.Position, nil
			}
			header := false
			if it.Text != nil {
				if h, _, ok := inboxwire.ParseMessage(*it.Text); ok {
					header = true
					if nt, err := in.Signer.Verify(h.Token); err == nil {
						if nt.Recipient == me && nt.ReplyUser == tok.ReplyUser {
							return max(tok.Hop, nt.Hop) + 1, it.Position, nil
						}
						return tok.Hop + 1, it.Position, nil
					}
				}
			}
			if writtenByPerson(it, header) {
				return 1, it.Position, nil
			}
		}
		if page.EarlierPosition == nil {
			break
		}
		args = map[string]any{
			"threadId": thread, "view": "messages", "limit": inboxHopLimit,
			"maxCharsPerItem": inboxHopChars, "beforePosition": *page.EarlierPosition,
		}
	}
	return tok.Hop + 1, -1, nil
}

// typedInT3Client reports whether a person typed the message in T3's own
// web or mobile client.
func typedInT3Client(it threadItem) bool {
	return it.CreatedBy != nil && *it.CreatedBy == "user" && it.CreationSource != nil &&
		(*it.CreationSource == "web" || *it.CreationSource == "mobile")
}

// writtenByPerson reports whether a T3 user message without a valid inbox
// header was written by a person (loop.person-resets). T3 0.1.16 records:
//   - web or mobile, created by user: typed in T3's own client;
//   - mcp with no senderThreadId: sent through T3's tools from outside any
//     T3 thread, with the user's own credential. T3 records these as
//     created by agent; they are a person's prompt relayed by the lobby's
//     "new T3 session", Muse through agent-api, or another such client.
//     agent-api's own deliveries look the same, but carry a header, and one
//     whose header does not verify (looksLikeDelivery) is not counted;
//   - mcp with a senderThreadId: an agent in a T3 thread (t3_thread_send);
//   - provider, server, or created by system: written by the agent, T3 or
//     a schedule (subagent prompts, completion wakes, /compact).
func writtenByPerson(it threadItem, looksLikeDelivery bool) bool {
	if it.CreatedBy == nil || it.CreationSource == nil || *it.CreatedBy == "system" {
		return false
	}
	switch *it.CreationSource {
	case "web", "mobile":
		return typedInT3Client(it)
	case "mcp":
		return (it.SenderThreadID == nil || *it.SenderThreadID == "") && !looksLikeDelivery
	}
	return false
}

// retryRefused decides what follows a reply T3 refused before taking it:
// thread_not_sendable, or, for a send with files, invalid_request, which
// is how t3_thread_send_attachments refuses an archived thread. It reads
// the target again and returns the mode of one more send, or the refusal.
//   - Archived: an Inbox thread that a take-over archived after
//     deliverReplyTo read it is unarchived and sent to again
//     (inbox.archives-after-takeover); any other archived thread is a dead
//     thread (reply.dead-thread-fails).
//   - Open and busy: T3 lets no message sent over MCP steer a turn that
//     waits for an answer to a request, such as an approval in a
//     Supervised thread (OrchestratorSteerBlockedByQuestionError). The text
//     is queued for the thread's next turn (deliver.wakes-target).
//     t3_thread_send_attachments has no queue mode, so a reply with files
//     is refused whole and the sender is told why.
//   - Open and idle: the turn ended after the refusal; send again as
//     before.
//
// Anything else is the original failure. ctx is the delivery deadline the
// first send used.
func (in *Inbox) retryRefused(ctx context.Context, target inboxwire.Address, inbox, files bool, sendErr error) (string, *inboxwire.Refusal) {
	tr, err := in.readThread(ctx, target.User, map[string]any{"threadId": target.Thread, "limit": 1, "runLimit": 1})
	switch {
	case err != nil:
		return "", in.failed(target.User, "delivering the reply", sendErr)
	case tr.Thread.Archived && !inbox:
		return "", inboxwire.Refuse(inboxwire.ReasonDeadThread, deadThreadMessage)
	case tr.Thread.Archived:
		if err := in.unarchive(ctx, target.User, target.Thread); err != nil {
			return "", in.failed(target.User, "reopening the archived Inbox thread", err)
		}
		return sendAuto, nil
	case !t3client.IsToolError(sendErr, "thread_not_sendable"):
		return "", in.failed(target.User, "delivering the reply", sendErr)
	case !threadBusy(tr):
		return sendAuto, nil
	case !files:
		return sendQueue, nil
	case tr.Thread.PendingRequestCount > 0:
		in.logf("agent-api: inbox: %s/%s waits for an answer and takes no files: %v", target.User, target.Thread, sendErr)
		who := in.display(target.User)
		return "", inboxwire.Refuse(inboxwire.ReasonBusyNoFiles,
			"%s's thread is waiting for %s to answer a request, and T3 takes no files into it until then. Nothing was sent: send the reply again without the files, which waits for that thread's next turn, or with them once %s has answered.",
			who, who, who)
	}
	return "", in.failed(target.User, "delivering the reply", sendErr)
}

// unarchive reopens an archived thread. T3 refuses to unarchive a thread
// that is not archived, so when the call fails and a read shows the thread
// open, someone else reopened it first, such as a concurrent reply or its
// owner, and that is a success (inbox.archives-after-takeover).
func (in *Inbox) unarchive(ctx context.Context, user, thread string) error {
	_, err := in.T3.Call(ctx, user, "t3_thread_organize", map[string]any{"threadId": thread, "action": "unarchive"})
	if err == nil {
		return nil
	}
	if tr, rerr := in.readThread(ctx, user, map[string]any{"threadId": thread, "limit": 1, "runLimit": 1}); rerr == nil && !tr.Thread.Archived {
		return nil
	}
	return err
}

// threadBusy reports whether a read thread is still working or waiting.
func threadBusy(tr threadRead) bool {
	t := tr.Thread
	return t.ActiveRunID != nil || t.PendingRequestCount > 0 || busyStatuses[t.Status] || len(t.PendingBackgroundTasks) > 0
}

// newestPosition is the position of the newest item on a page, or 0.
func newestPosition(items []threadItem) int {
	n := 0
	for _, it := range items {
		n = max(n, it.Position)
	}
	return n
}

// archiveAfterTakeover archives the caller's Inbox thread first when it is
// idle (inbox.archives-after-takeover), and returns "busy" when it is left
// open. A reply can land between the check and the archive, so it looks
// again after archiving and unarchives a thread that got a newer item or
// started working. A reply sent after the archive is refused by T3 and
// reopens the thread itself (retryRefused), so one of the two sides sees
// the other whatever the order of their calls. A failure is logged and
// never fails the delivered reply.
func (in *Inbox) archiveAfterTakeover(ctx context.Context, me, first string) string {
	tr, err := in.readThread(ctx, me, map[string]any{"threadId": first, "limit": 1, "runLimit": 1})
	if err != nil {
		in.logf("agent-api: inbox: reading %s's Inbox thread %s after a take-over: %v", me, first, err)
		return ""
	}
	if tr.Thread.Archived {
		return ""
	}
	raw, err := in.T3.Call(ctx, me, "t3_queue", map[string]any{"action": "list", "threadId": first, "limit": 1})
	if err != nil {
		in.logf("agent-api: inbox: listing the queue of %s's Inbox thread %s: %v", me, first, err)
		return ""
	}
	var q struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		in.logf("agent-api: inbox: t3_queue answer: %v", err)
		return ""
	}
	if threadBusy(tr) || len(q.Items) > 0 {
		return "busy"
	}
	if _, err := in.T3.Call(ctx, me, "t3_thread_organize", map[string]any{"threadId": first, "action": "archive"}); err != nil {
		in.logf("agent-api: inbox: archiving %s's Inbox thread %s: %v", me, first, err)
		return ""
	}
	after, err := in.readThread(ctx, me, map[string]any{"threadId": first, "limit": 1, "runLimit": 1})
	if err != nil {
		in.logf("agent-api: inbox: reading %s's Inbox thread %s after archiving it: %v", me, first, err)
		return ""
	}
	if !threadBusy(after) && newestPosition(after.Items) <= newestPosition(tr.Items) {
		return ""
	}
	if err := in.unarchive(ctx, me, first); err != nil {
		in.logf("agent-api: inbox: reopening %s's Inbox thread %s, which got a message while it was archived: %v", me, first, err)
		return ""
	}
	return "busy"
}

// ensureInboxProject returns the id of the T3 project at the user's ~/code,
// where Inbox threads open (inbox.new-thread-per-conversation, research
// R4e). An existing project is reused with its title; with none, one titled
// "code" is created. T3 keeps one active owner per workspace root
// (ProjectWorkspaceConflictError), and a project at another folder would
// start Inbox threads outside ~/code, where reading the owner's code would
// wait for approval (inbox.supervised). The Inbox heading is the thread
// group (group). The first list call is the send's first call (firstCall).
func (in *Inbox) ensureInboxProject(ctx context.Context, user string) (string, error) {
	home, err := in.home(user)
	if err != nil {
		return "", err
	}
	root := filepath.Join(home, "code")
	id, err := in.findProject(ctx, user, root, true)
	if err != nil || id != "" {
		return id, err
	}
	raw, err := in.T3.Call(ctx, user, "t3_project_create", map[string]any{
		"title": inboxProjectTitle, "workspaceRoot": root, "createWorkspaceRootIfMissing": true,
	})
	if t3client.IsToolError(err, "invalid_request") {
		// Registered by someone else since the list.
		if id, ferr := in.findProject(ctx, user, root, false); ferr == nil && id != "" {
			return id, nil
		}
	}
	if err != nil {
		return "", err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" {
		return "", fmt.Errorf("t3_project_create returned no id")
	}
	return p.ID, nil
}

// findProject pages t3_project_list for the project at root. With first,
// the first page is the send's first call (firstCall); later pages use ctx.
func (in *Inbox) findProject(ctx context.Context, user, root string, first bool) (string, error) {
	var cursor *int
	seen := map[int]bool{}
	for page := 0; page < 50; page++ {
		args := map[string]any{"limit": 100}
		if cursor != nil {
			args["cursor"] = *cursor
		}
		var raw json.RawMessage
		var err error
		if cursor == nil && first {
			raw, err = in.firstCall(ctx, user, "t3_project_list", args)
		} else {
			raw, err = in.T3.Call(ctx, user, "t3_project_list", args)
		}
		if err != nil {
			return "", err
		}
		var p struct {
			Projects   []t3client.Project `json:"projects"`
			NextCursor *int               `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return "", fmt.Errorf("t3_project_list: %w", err)
		}
		for _, pr := range p.Projects {
			if filepath.Clean(pr.WorkspaceRoot) == root {
				return pr.ID, nil
			}
		}
		if p.NextCursor == nil || seen[*p.NextCursor] {
			return "", nil
		}
		seen[*p.NextCursor] = true
		cursor = p.NextCursor
	}
	return "", nil
}

// launch opens an idle Supervised thread (inbox.supervised); the message is
// sent after it, once the token can name the thread. With no default model
// in managed settings, T3 picks its own.
func (in *Inbox) launch(ctx context.Context, user, project, title string) (string, error) {
	args := map[string]any{
		"projectId":         project,
		"title":             title,
		"generateTitle":     false,
		"runtimeMode":       supervisedMode,
		"workspaceStrategy": map[string]string{"type": "root"},
		"clientRequestId":   "tl-inbox-" + randomHex(9),
	}
	if in.Model != "" {
		sel := map[string]any{"instanceId": claudeInstance, "model": in.Model}
		if in.Effort != "" {
			sel["options"] = withEffort(nil, in.Effort)
		}
		args["modelSelection"] = sel
	}
	raw, err := in.T3.Call(ctx, user, "t3_thread_launch", args)
	if err != nil {
		return "", err
	}
	var out struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ThreadID == "" {
		return "", fmt.Errorf("t3_thread_launch returned no threadId")
	}
	return out.ThreadID, nil
}

// post delivers the message into the thread: t3_thread_send with mode,
// sendAuto or sendQueue (deliver.wakes-target), or, with files, uploads
// them and sends them with the text as one message, which T3 always sends
// with mode auto.
func (in *Inbox) post(ctx context.Context, user, thread, msg string, files []inboxFile, mode string) error {
	if len(files) == 0 {
		// The clientRequestId makes t3client's resend of the same request,
		// after T3 dropped the MCP session, one message.
		_, err := in.T3.Call(ctx, user, "t3_thread_send", map[string]any{
			"threadId": thread, "message": msg, "mode": mode, "clientRequestId": "tl-inbox-" + randomHex(9),
		})
		return sendOutcome(err)
	}
	atts := make([]map[string]any, 0, len(files))
	for _, f := range files {
		kind := "file"
		if base, _, err := mime.ParseMediaType(f.mime); err == nil && inboxImageTypes[base] && len(f.data) <= inboxImageMaxBytes {
			kind = "image"
		}
		raw, err := in.T3.Call(ctx, user, "t3_attachment_prepare_upload", map[string]any{
			"upload": map[string]any{"type": kind, "name": f.name, "mimeType": f.mime, "sizeBytes": len(f.data)},
		})
		if err != nil {
			return err
		}
		var up struct {
			AttachmentID string `json:"attachmentId"`
			RelativeURL  string `json:"relativeUrl"`
		}
		if err := json.Unmarshal(raw, &up); err != nil || up.AttachmentID == "" || up.RelativeURL == "" {
			return fmt.Errorf("t3_attachment_prepare_upload returned no attachmentId or relativeUrl")
		}
		if err := in.T3.Upload(ctx, user, up.RelativeURL, f.mime, f.data); err != nil {
			return err
		}
		atts = append(atts, map[string]any{"type": kind, "id": up.AttachmentID, "name": f.name, "mimeType": f.mime, "sizeBytes": len(f.data)})
	}
	_, err := in.T3.Call(ctx, user, "t3_thread_send_attachments", map[string]any{"threadId": thread, "message": msg, "attachments": atts})
	return sendOutcome(err)
}

// sendOutcome classifies the final send call's error: T3 refusing it, or a
// failure before it reached T3, is a plain error; anything else, such as
// the deadline or a dropped connection, is an unknownOutcome.
func sendOutcome(err error) error {
	if err == nil || t3Refused(err) {
		return err
	}
	return &unknownOutcome{err}
}

// topic is the first non-blank line of the text, cut to inboxTopicRunes.
func topic(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > inboxTopicRunes {
			line = strings.TrimSpace(string([]rune(line)[:inboxTopicRunes]))
		}
		return line
	}
	return "(no subject)"
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("agent-api: crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b)
}
