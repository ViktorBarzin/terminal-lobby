package main

// GET /inbox/watch (research R3): a streamed application/x-ndjson answer fed
// by an in-process broadcaster. agent-api is the database's only writer, so
// every committed message passes through publish here and no LISTEN/NOTIFY
// is needed.

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"terminal-lobby/inboxwire"
)

// inboxHeartbeat is how often a watch writes a heartbeat line, so a client
// that went away is found by the failed write.
const inboxHeartbeat = 25 * time.Second

// inboxSubBuffer is how many lines a slow watch may fall behind before the
// broadcaster ends it; the client starts again with --after and misses
// nothing (watch.resume).
const inboxSubBuffer = 64

// inboxSub is one open watch: the messages to user, in conversation or in
// every conversation when it is 0.
type inboxSub struct {
	user         string
	conversation int64
	lines        chan inboxwire.WatchLine
	// lagged is closed when the watch fell inboxSubBuffer lines behind.
	lagged chan struct{}
}

// inboxHub fans each stored message out to the watches that match it.
type inboxHub struct {
	mu   sync.Mutex
	subs map[*inboxSub]struct{}
}

func (h *inboxHub) subscribe(user string, conversation int64) *inboxSub {
	s := &inboxSub{user: user, conversation: conversation, lines: make(chan inboxwire.WatchLine, inboxSubBuffer), lagged: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[*inboxSub]struct{}{}
	}
	h.subs[s] = struct{}{}
	return s
}

func (h *inboxHub) unsubscribe(s *inboxSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, s)
}

// publish hands a committed message to every matching watch without
// blocking. A watch whose buffer is full is ended instead.
func (h *inboxHub) publish(recipient string, line inboxwire.WatchLine) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if s.user != recipient || (s.conversation != 0 && s.conversation != line.Conversation) {
			continue
		}
		select {
		case s.lines <- line:
		default:
			close(s.lagged)
			delete(h.subs, s)
		}
	}
}

// watchLine is the notice a watch prints for m (watch.line-is-notice). It
// carries the first line only and never marks m read. Live lines and
// backlog lines carry the same owner fields, computed as of m
// (owner.last-sender); the topic is for an Answer thread's title only.
func (in *Inbox) watchLine(m inboxMessage) inboxwire.WatchLine {
	return inboxwire.WatchLine{
		Type:          inboxwire.WatchMessage,
		ID:            m.ID,
		Conversation:  m.Conversation,
		Sender:        m.Sender,
		SenderDisplay: in.display(m.Sender),
		FirstLine:     inboxwire.FirstLine(m.Body),
		OwnerT3Thread: m.OwnerT3Thread,
		RecipientSent: m.RecipientSent,
		Topic:         m.Topic,
	}
}

// queryID parses an id of at least least from the query, or reports it
// absent.
func queryID(r *http.Request, key string, least int64) (int64, bool, *inboxwire.Refusal) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return 0, false, nil
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < least {
		return 0, false, inboxwire.Refuse(inboxwire.CodeBadRequest, "%s=%q is not a message or conversation id.", key, v)
	}
	return id, true, nil
}

// watch answers GET /inbox/watch (watch.conversation, watch.all,
// watch.resume). It returns a refusal only before the stream starts.
func (in *Inbox) watch(w http.ResponseWriter, r *http.Request, me string, _ map[string]bool, st *inboxStats) (any, *inboxwire.Refusal) {
	conversation, hasConv, ref := queryID(r, "conversation", 1)
	if ref != nil {
		return nil, ref
	}
	all := r.URL.Query().Get("all")
	if all != "" && all != "1" {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "all=%q: use all=1.", all)
	}
	if hasConv == (all == "1") {
		return nil, inboxwire.Refuse(inboxwire.CodeBadRequest, "Watch takes exactly one of conversation=<id> and all=1.")
	}
	// after=0 is every message: what a watch whose start line said 0 (none
	// to the caller yet) resumes from (watch.resume).
	after, hasAfter, ref := queryID(r, "after", 0)
	if ref != nil {
		return nil, ref
	}
	st.Conversation = conversation
	ctx := r.Context()
	if hasConv {
		c, err := in.Store.Conversation(ctx, conversation)
		if err != nil {
			return nil, in.storeRefusal(err)
		}
		if !c.has(me) {
			return nil, inboxwire.Refuse(inboxwire.CodeNotInConversation, "You are not part of conversation %d.", conversation)
		}
	}
	// Subscribe before reading the backlog, so a message stored in between
	// arrives live; seen drops it when the backlog had it too.
	sub := in.hub.subscribe(me, conversation)
	defer in.hub.unsubscribe(sub)
	// watch.resume: with no after the watch starts now, and its start line
	// names the newest message it will not print, so the client has a
	// cursor to start again from even when it prints nothing.
	start := after
	if !hasAfter {
		newest, err := in.Store.Newest(ctx, me, conversation)
		if err != nil {
			return nil, in.storeRefusal(err)
		}
		start = newest
	}
	var backlog []inboxMessage
	for hasAfter {
		page, err := in.Store.Since(ctx, me, conversation, after)
		if err != nil {
			return nil, in.storeRefusal(err)
		}
		backlog = append(backlog, page...)
		if len(page) < inboxSinceLimit {
			break
		}
		after = page[len(page)-1].ID
	}

	// The server's read and write timeouts are for ordinary requests; a
	// watch lasts until the client goes away. A read deadline left in place
	// would cancel the request when it passed.
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Time{}); err != nil {
		in.logf("agent-api: inbox: watch: clear read deadline: %v", err)
	}
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		in.logf("agent-api: inbox: watch: clear write deadline: %v", err)
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	write := func(l inboxwire.WatchLine) bool {
		if err := enc.Encode(l); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// The start line goes out now, so the client knows the watch started
	// and where.
	if !write(inboxwire.WatchLine{Type: inboxwire.WatchStart, After: start}) {
		return nil, nil
	}
	seen := map[int64]bool{}
	for _, m := range backlog {
		seen[m.ID] = true
		if !write(in.watchLine(m)) {
			return nil, nil
		}
		st.Count++
	}
	every := in.heartbeat
	if every <= 0 {
		every = inboxHeartbeat
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, nil
		case <-sub.lagged:
			return nil, nil
		case <-tick.C:
			if !write(inboxwire.WatchLine{Type: inboxwire.WatchHeartbeat}) {
				return nil, nil
			}
		case l := <-sub.lines:
			if seen[l.ID] {
				continue
			}
			seen[l.ID] = true
			if !write(l) {
				return nil, nil
			}
			st.Count++
		}
	}
}
