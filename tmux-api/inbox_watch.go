package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"terminal-lobby/inboxwire"
)

// inboxWatcher keeps one `GET /inbox/watch?all=1` open per member, through
// the same bridge as the routes, so a new message reaches a person with no
// lobby tab open (lobby.push, research R13). A dropped stream starts again
// with after=<last id seen>, which agent-api answers with every message since,
// so nothing is missed and nothing is told twice.
type inboxWatcher struct {
	members   func() []string
	onMessage func(osUser string, l inboxwire.WatchLine)
	// startAfter, when set, is the message id a member's watch starts
	// after, or -1 to start from now. It is read once per watchUser, so a
	// restart resumes where delivery left off (owner.once).
	startAfter func(osUser string) int64

	backoffMin, backoffMax time.Duration
	// rescan is how often the member list is read again, so a person who
	// joins gets a watch and one who leaves loses theirs.
	rescan time.Duration
	// idle ends a stream that has sent nothing, heartbeat included, for this
	// long. agent-api sends a heartbeat every 25 s.
	idle time.Duration
}

func newInboxWatcher(members func() []string, onMessage func(string, inboxwire.WatchLine)) *inboxWatcher {
	return &inboxWatcher{
		members:    members,
		onMessage:  onMessage,
		backoffMin: time.Second,
		backoffMax: time.Minute,
		rescan:     time.Minute,
		idle:       90 * time.Second,
	}
}

// run reconciles the running watches with the member list until ctx ends.
func (w *inboxWatcher) run(ctx context.Context) {
	running := map[string]context.CancelFunc{}
	defer func() {
		for _, cancel := range running {
			cancel()
		}
	}()
	t := time.NewTicker(w.rescan)
	defer t.Stop()
	for {
		want := map[string]bool{}
		for _, u := range w.members() {
			want[u] = true
			if _, ok := running[u]; !ok {
				uctx, cancel := context.WithCancel(ctx)
				running[u] = cancel
				go w.watchUser(uctx, u)
			}
		}
		for u, cancel := range running {
			if !want[u] {
				cancel()
				delete(running, u)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// watchUser keeps one person's watch open, backing off between attempts. A
// stream that got as far as its start line resets the backoff.
func (w *inboxWatcher) watchUser(ctx context.Context, osUser string) {
	// -1 until a start line names the cursor. A member with no messages yet
	// gets after 0, and a restart then asks for every message after 0, so
	// one stored while the stream was down is not lost.
	after := int64(-1)
	if w.startAfter != nil {
		after = w.startAfter(osUser)
	}
	backoff := w.backoffMin
	for ctx.Err() == nil {
		started, err := w.stream(ctx, osUser, &after)
		if ctx.Err() != nil {
			return
		}
		if started {
			backoff = w.backoffMin
		}
		if err != nil && !started {
			log.Printf("inbox watch for %s: %v (again in %s)", osUser, err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if !started {
			backoff = min(backoff*2, w.backoffMax)
		}
	}
}

// stream runs one watch until it ends. after is the last message id seen,
// or -1 before the first start line, and is advanced as lines arrive.
func (w *inboxWatcher) stream(ctx context.Context, osUser string, after *int64) (started bool, err error) {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := url.Values{"all": {"1"}}
	if *after >= 0 {
		q.Set("after", strconv.FormatInt(*after, 10))
	}
	req, err := http.NewRequestWithContext(sctx, http.MethodGet, "http://inbox"+inboxwire.PathWatch+"?"+q.Encode(), nil)
	if err != nil {
		return false, err
	}
	resp, err := inboxRoundTrip(sctx, osUser, req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("agent-api answered %d", resp.StatusCode)
	}
	quiet := time.AfterFunc(w.idle, cancel)
	defer quiet.Stop()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		quiet.Reset(w.idle)
		var l inboxwire.WatchLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		switch l.Type {
		case inboxwire.WatchStart:
			started = true
			if *after < 0 {
				*after = l.After
			}
		case inboxwire.WatchMessage:
			if l.ID <= *after {
				continue
			}
			*after = l.ID
			w.onMessage(osUser, l)
		}
	}
	return started, sc.Err()
}

// onInboxLine is what each new message to a person does: their bell's count
// is read fresh at the next poll and their devices get a push. Its watch
// starts from now, so a restart pushes nothing twice and nothing late.
func onInboxLine(osUser string, l inboxwire.WatchLine) {
	unreadCache.invalidate(osUser)
	pushInbox(osUser, l)
}

// inboxWatchMembers is whose inbox the watcher follows: the OS users of the
// identity map (members.roster). On a private socket (inboxBridged) it is
// tmux-api's own account alone, when that account is a member, so a dev or
// test tmux-api never opens a real person's watch nor pushes their messages.
func inboxWatchMembers() []string {
	all := mappedOSUsers()
	if inboxBridged() {
		return all
	}
	for _, u := range all {
		if u == selfUser {
			return []string{u}
		}
	}
	return nil
}

// newInboxWatchers is the push watch and, when d is set, a second watch per
// member for delivery to T3 threads (inbox_deliver.go). Only the delivery
// watch resumes after delivery.json's lastMessage (owner.once), so its replay
// of the backlog after a restart never reaches push (auto.no-extra-push).
func newInboxWatchers(members func() []string, push func(string, inboxwire.WatchLine), d *inboxDeliverer) []*inboxWatcher {
	ws := []*inboxWatcher{newInboxWatcher(members, push)}
	if d != nil {
		dw := newInboxWatcher(members, d.enqueue)
		dw.startAfter = d.startAfter
		ws = append(ws, dw)
	}
	return ws
}

// startInboxWatcher starts the watches for the life of the process.
func startInboxWatcher() {
	for _, w := range newInboxWatchers(inboxWatchMembers, onInboxLine, inboxDelivererInstance) {
		go w.run(context.Background())
	}
}
