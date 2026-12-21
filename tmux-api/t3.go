package main

// T3 rows in the session list (docs/plans/2026-10-31-t3-hosts-claude-design.md,
// "The list", ADR-0046).
//
// Each lobby user has a `t3 serve` of their own, and the threads in it list
// beside the user's tmux sessions. tmux-api reads them in the background, for
// each user who has asked for the session list in the last two minutes: every
// ten seconds, t3_thread_list over T3's MCP endpoint, bounded at five seconds.
// buildSessionsBody appends the last good result, so a slow or stopped T3
// never holds up the list. A T3 that times out, refuses, or whose sign-in
// fails keeps its last rows, marked stale, until it answers again
// (specs/002-t3-mode, list.kept-while-t3-down).
//
// Which threads are rows is the lobby's own T3 list (t3list.go), not T3's
// open-thread list: T3 settles threads by itself, and a settled thread stays
// on the lobby list until it is closed in the lobby or archived in T3
// (list.stays-until-closed). Each poll reads T3's open threads, joins the
// ones a person started (t3client.Admit; the first poll takes every open
// top-level thread a person or the lobby started, t3client.AdmitAtCutover,
// and the ones the user's layout places), and reads the list's
// other entries one at a time, a few per poll and each at most once a
// minute, to learn their state and whether T3 archived them. An archived
// entry leaves at once; one T3 says it does not have leaves after
// t3GoneAfter such answers in a row. The list saves what each row shows, so
// a restarted tmux-api lists the rows before T3 answers. A user without a T3
// server gets no T3 rows, whatever their list holds.
//
// A row's name is a lobby alias (t3client.Alias), because T3's thread ids do
// not fit the session-name rule. The T3 routes (t3_routes.go) resolve an
// alias against the last poll and the list.
//
// T3 rows are added to the GET /sessions body and nowhere else: the push
// sender reads userSessions, so lobby push never fires for a T3 thread
// (decision 14).

import (
	"context"
	"errors"
	"log"
	"maps"
	"net"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"terminal-lobby/t3client"
)

const (
	t3PollInterval = 10 * time.Second
	t3PollTimeout  = 5 * time.Second
	// t3AskWindow is how long after a user's last session-list request their
	// T3 is still polled.
	t3AskWindow = 2 * time.Minute
	// t3InfoTTL is how long one thread's t3_thread_read answer is reused for
	// a list entry T3's open-thread list leaves out, a settled one most often.
	t3InfoTTL = time.Minute
	// t3InfoPerPoll bounds those reads in one poll, so a long list of settled
	// entries is read over several ticks rather than inside one 5 s bound.
	t3InfoPerPoll = 8
	// t3GoneAfter is how many thread_not_found answers in a row take an
	// entry off the list. One can be T3 catching up after an upgrade, and a
	// settled thread taken off never joins again (list.stays-until-closed).
	t3GoneAfter = 2
	// t3LaunchGrace is how long a thread the lobby launched stays on the list
	// while T3 does not know it yet: T3 may list or read a new thread late.
	t3LaunchGrace = time.Minute
	// t3ProjectsTTL is how long the project list (for each row's workspace
	// root) is reused. A thread in a project the poller has not seen reads it
	// again at once.
	t3ProjectsTTL = 5 * time.Minute
	// backendT3 marks a T3 row on the wire.
	backendT3 = "t3"
)

// t3API is what the lobby asks of users' T3 servers. *t3client.Client
// provides it through t3ClientAPI; tests fake it.
type t3API interface {
	// HasT3 reports whether the user has a T3 server at all.
	HasT3(user string) bool
	Locate(ctx context.Context, user string) (t3client.Location, error)
	ListThreads(ctx context.Context, user string) ([]t3client.Thread, error)
	ThreadInfo(ctx context.Context, user, threadID string) (t3client.ThreadMeta, error)
	ListProjects(ctx context.Context, user string) ([]t3client.Project, error)
	ProjectForDir(ctx context.Context, user, dir string) (t3client.Project, error)
	Launch(ctx context.Context, user string, r t3client.LaunchRequest) (t3client.Launched, error)
	Rename(ctx context.Context, user, threadID, title string) error
	Archive(ctx context.Context, user, threadID string) error
}

// t3ClientAPI adapts *t3client.Client to t3API.
type t3ClientAPI struct{ *t3client.Client }

func (c t3ClientAPI) HasT3(user string) bool {
	_, err := c.Locator().BaseURL(user)
	return err == nil
}

func (c t3ClientAPI) Locate(ctx context.Context, user string) (t3client.Location, error) {
	return c.Locator().Locate(ctx, user)
}

// t3Snapshot is one user's last good poll: the T3 list's threads, in list
// order, with the state T3 last reported for each.
type t3Snapshot struct {
	loc     t3client.Location
	threads []t3client.Thread
	// roots maps a project id to its workspace root.
	roots map[string]string
	// stale is set while T3 does not answer: the rows are the last ones it
	// gave.
	stale bool
}

// t3Info is one t3_thread_read answer, kept for t3InfoTTL.
type t3Info struct {
	thread t3client.Thread
	at     time.Time
}

// t3Health is what the poller last logged about a user's T3, so it logs a
// change once rather than every ten seconds.
type t3Health string

const (
	t3OK   t3Health = "ok"
	t3Slow t3Health = "slow"
	t3Down t3Health = "down"
	// t3ListBroken is T3 answering while the user's T3 list cannot be saved.
	t3ListBroken t3Health = "list"
)

type t3UserState struct {
	asked   time.Time
	running bool
	kick    chan struct{}
	snap    *t3Snapshot
	roots   map[string]string
	rootsAt time.Time
	// info is the last read of each list entry the open-thread list left
	// out, by thread id.
	info map[string]t3Info
	// misses counts each entry's thread_not_found answers in a row.
	misses map[string]int
	// pending holds the threads the lobby launched while the list could not
	// be saved; the next poll that saves it puts them on.
	pending []t3ListEntry
	health  t3Health
	// closes counts the threads closed in the lobby, and closed holds each
	// one's count until a poll that began after it has finished.
	closes uint64
	closed map[string]uint64
}

// t3Poller keeps each asking user's T3 threads. A nil *t3Poller is inert:
// no T3 rows, no aliases.
type t3Poller struct {
	api         t3API
	interval    time.Duration
	timeout     time.Duration
	window      time.Duration
	projectsTTL time.Duration
	// list is the users' T3 lists. Tests point it at a temp dir.
	list *t3ListStore
	now  func() time.Time
	logf func(format string, args ...any)
	// changed is told when a user's rows change, so their cached session
	// list is dropped and the change shows on the next request.
	changed func(user string)
	// creators is told, after each answer of T3's open threads, how many
	// carry a createdBy the lobby does not know (t3client.KnownCreator): a T3
	// release that renames the field would otherwise keep every new
	// person-started thread off the list unseen (adapter.upgrade-free).
	creators func(user string, unknown int)

	mu    sync.Mutex
	users map[string]*t3UserState
}

func newT3Poller(api t3API) *t3Poller {
	return &t3Poller{
		api:         api,
		interval:    t3PollInterval,
		timeout:     t3PollTimeout,
		window:      t3AskWindow,
		projectsTTL: t3ProjectsTTL,
		list:        newT3ListStore(layoutDir),
		now:         time.Now,
		logf:        log.Printf,
		creators: func(user string, unknown int) {
			metrics.SetGauge("tl_t3_unknown_creator_threads", map[string]string{"user": user}, float64(unknown))
		},
		users: map[string]*t3UserState{},
	}
}

// t3PollerInstance is nil until main wires it, so tests that never set it
// see no T3 rows.
var t3PollerInstance *t3Poller

// state returns the user's entry, creating it. Callers hold p.mu.
func (p *t3Poller) state(user string) *t3UserState {
	st, ok := p.users[user]
	if !ok {
		st = &t3UserState{health: t3OK}
		p.users[user] = st
	}
	return st
}

// has reports whether the user has a T3 server.
func (p *t3Poller) has(user string) bool {
	return p != nil && p.api.HasT3(user)
}

// touch records that the user asked for the session list, and starts their
// poll when it is not running. A user without a T3 server is ignored.
func (p *t3Poller) touch(user string) {
	if !p.has(user) {
		return
	}
	p.mu.Lock()
	st := p.state(user)
	st.asked = p.now()
	start := !st.running
	if start {
		st.running = true
		st.kick = make(chan struct{}, 1)
	}
	kick := st.kick
	p.mu.Unlock()
	if start {
		go p.loop(user, kick)
	}
}

// kick asks a running poll to read now rather than at its next tick.
func (p *t3Poller) kick(user string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	st, ok := p.users[user]
	var kick chan struct{}
	if ok && st.running {
		kick = st.kick
	}
	p.mu.Unlock()
	if kick != nil {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
}

// polling reports whether the user's poll is running.
func (p *t3Poller) polling(user string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.users[user]
	return ok && st.running
}

func (p *t3Poller) loop(user string, kick chan struct{}) {
	timer := time.NewTimer(p.interval)
	defer timer.Stop()
	for {
		p.poll(user)
		if !p.stillAsked(user) {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(p.interval)
		select {
		case <-timer.C:
		case <-kick:
		}
		if !p.stillAsked(user) {
			return
		}
	}
}

// stillAsked reports whether the user asked within the window, and marks
// the poll stopped when not, under one lock so a touch racing the stop
// starts a fresh poll.
func (p *t3Poller) stillAsked(user string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.state(user)
	if p.now().Sub(st.asked) > p.window {
		st.running = false
		return false
	}
	return true
}

// poll reads the user's threads once and applies the result. Any failure
// keeps the last snapshot, marked stale (list.kept-while-t3-down).
func (p *t3Poller) poll(user string) {
	p.restore(user)
	p.mu.Lock()
	since := p.state(user).closes
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()

	loc, err := p.api.Locate(ctx, user)
	var open []t3client.Thread
	if err == nil {
		open, err = p.api.ListThreads(ctx, user)
	}
	var res t3Refresh
	if err == nil {
		if p.creators != nil {
			p.creators(user, unknownCreators(open))
		}
		res, err = p.refresh(ctx, user, loc, open, since)
	}
	var listErr *t3ListError
	listBroken := errors.As(err, &listErr)

	p.mu.Lock()
	st := p.state(user)
	prev := st.snap
	health := t3OK
	switch {
	case err == nil:
		// A thread closed in the lobby during this poll stays off, whatever
		// T3's answer from before the close said (list.close-archives).
		late := st.closedAfter(since)
		snap := *res.snap
		snap.threads = slices.DeleteFunc(snap.threads, func(t t3client.Thread) bool { return late[t.ThreadID] })
		for id := range late {
			delete(res.info, id)
			delete(res.misses, id)
		}
		for id, n := range st.closed {
			if n <= since {
				delete(st.closed, id)
			}
		}
		st.snap = &snap
		st.info = res.info
		st.misses = res.misses
		st.pending = slices.DeleteFunc(st.pending, func(e t3ListEntry) bool { return res.joined[e.ThreadID] })
		st.roots, st.rootsAt = res.roots, res.rootsAt
	case listBroken:
		// T3 answered: the rows are not stale, only not up to date.
		health = t3ListBroken
		if prev != nil && prev.stale {
			kept := *prev
			kept.stale = false
			st.snap = &kept
		}
	case isTimeout(err):
		health = t3Slow
	default:
		health = t3Down
	}
	if err != nil && !listBroken && prev != nil && !prev.stale {
		kept := *prev
		kept.stale = true
		st.snap = &kept
	}
	was := st.health
	logChange := health != was
	st.health = health
	changed := !sameSnapshot(prev, st.snap)
	p.mu.Unlock()

	if logChange {
		switch health {
		case t3OK:
			if was == t3ListBroken {
				p.logf("t3: %s's T3 list saves again", user)
			} else {
				p.logf("t3: %s's T3 is answering again", user)
			}
		case t3ListBroken:
			p.logf("t3: %s's T3 list could not be saved (%v); keeping its last rows until it saves", user, listErr.err)
		case t3Slow:
			p.logf("t3: %s's T3 timed out (%v); keeping its last rows until it answers", user, err)
		case t3Down:
			p.logf("t3: %s's T3 did not answer (%v); keeping its last rows until it answers", user, err)
		}
	}
	if changed && p.changed != nil {
		p.changed(user)
	}
}

// t3Refresh is one good poll's result, applied by poll under p.mu.
type t3Refresh struct {
	snap    *t3Snapshot
	info    map[string]t3Info
	misses  map[string]int
	roots   map[string]string
	rootsAt time.Time
	// joined is the pending launches now on the list.
	joined map[string]bool
}

// t3ListError is a poll that T3 answered but whose T3 list could not be read
// or saved: a disk fault, not T3 down.
type t3ListError struct{ err error }

func (e *t3ListError) Error() string { return "T3 list: " + e.err.Error() }
func (e *t3ListError) Unwrap() error { return e.err }

// unknownCreators counts the threads whose createdBy the lobby does not know.
func unknownCreators(ts []t3client.Thread) int {
	n := 0
	for _, t := range ts {
		if !t3client.KnownCreator(t.CreatedBy) {
			n++
		}
	}
	return n
}

// refresh applies one answer of T3's open threads to the user's T3 list and
// builds the snapshot from the list. since is the user's close count when
// the poll began. An error means the list could not be read or written.
func (p *t3Poller) refresh(ctx context.Context, user string, loc t3client.Location, open []t3client.Thread, since uint64) (t3Refresh, error) {
	now := p.now()
	before, _, err := p.list.load(user)
	if err != nil {
		return t3Refresh{}, &t3ListError{err}
	}
	var placed map[string]bool
	if before.CutoverAt.IsZero() {
		placed = placedAliases(user)
	}
	p.mu.Lock()
	pending := slices.Clone(p.state(user).pending)
	p.mu.Unlock()
	joined := map[string]bool{}
	// Cutover and joins (list.cutover-open-only, list.people-threads-only):
	// the first poll stamps cutoverAt and takes every open top-level thread
	// a person or the lobby started (scheduled-task threads stay off), and
	// the ones the user's layout already places. Later polls join the open
	// threads a person started. A thread the lobby launched joined at launch.
	doc, err := p.list.update(user, func(d *t3ListDoc, _ bool) bool {
		changed := false
		cutover := d.CutoverAt.IsZero()
		if cutover {
			d.CutoverAt = now
			changed = true
		}
		if d.Host != loc.Host || d.EnvironmentID != loc.EnvironmentID {
			d.Host, d.EnvironmentID = loc.Host, loc.EnvironmentID
			changed = true
		}
		// Asked under the list's lock, so a close that took the thread off
		// the list before this is seen here.
		closed := p.closedAfter(user, since)
		for _, e := range pending {
			if !closed[e.ThreadID] && d.join(e) {
				changed = true
			}
			joined[e.ThreadID] = true
		}
		for _, t := range open {
			admit := t3client.Admit(t) ||
				cutover && (t3client.AdmitAtCutover(t) || placed[t3client.Alias(t.ThreadID)])
			if !admit || closed[t.ThreadID] {
				continue
			}
			if d.join(t3ListEntry{ThreadID: t.ThreadID, EnvironmentID: loc.EnvironmentID, JoinedAt: now, Via: t3ViaT3}) {
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		return t3Refresh{}, &t3ListError{err}
	}

	p.mu.Lock()
	st := p.state(user)
	prev := st.snap
	info := make(map[string]t3Info, len(st.info))
	for id, i := range st.info {
		info[id] = i
	}
	misses := maps.Clone(st.misses)
	if misses == nil {
		misses = map[string]int{}
	}
	roots, rootsAt := st.roots, st.rootsAt
	p.mu.Unlock()

	meta := make(map[string]t3client.Thread, len(open))
	for _, t := range open {
		meta[t.ThreadID] = t
	}
	gone := p.readMissing(ctx, user, doc, meta, info, misses, now)
	known := func(e t3ListEntry) t3client.Thread { return lastKnown(e, meta, prev) }

	threads := make([]t3client.Thread, 0, len(doc.Threads))
	for _, e := range doc.Threads {
		threads = append(threads, known(e))
	}
	if p.needRoots(threads, roots, rootsAt) {
		// A failed project list costs the rows their grouping, not the rows.
		if ps, perr := p.api.ListProjects(ctx, user); perr == nil {
			roots = make(map[string]string, len(ps))
			for _, pr := range ps {
				roots[pr.ID] = pr.WorkspaceRoot
			}
			rootsAt = p.now()
		}
	}

	// Take off what T3 archived or no longer has, and save what each row
	// shows. The list is read again under its lock, so a close or launch
	// that landed during the poll shows in this snapshot.
	doc, err = p.list.update(user, func(d *t3ListDoc, _ bool) bool {
		changed := false
		for _, id := range gone {
			if d.leave(id) {
				changed = true
			}
		}
		for i := range d.Threads {
			e := &d.Threads[i]
			s := entryState(known(*e), roots, e.Last)
			if e.Last == nil || *e.Last != s {
				e.Last = &s
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		return t3Refresh{}, &t3ListError{err}
	}
	for _, id := range gone {
		delete(info, id)
		delete(misses, id)
		p.dropPlace(user, id)
	}

	threads = threads[:0]
	for _, e := range doc.Threads {
		threads = append(threads, known(e))
	}
	return t3Refresh{
		snap:   &t3Snapshot{loc: loc, threads: threads, roots: roots},
		info:   info,
		misses: misses,
		roots:  roots, rootsAt: rootsAt,
		joined: joined,
	}, nil
}

// entryState is what the list saves of a thread. The workspace root comes
// from the project list, else from the last save for the same project.
func entryState(t t3client.Thread, roots map[string]string, last *t3EntryState) t3EntryState {
	root, ok := roots[t.ProjectID]
	if !ok && last != nil && last.ProjectID == t.ProjectID {
		root = last.Root
	}
	return t3EntryState{
		Title: t.Title, Status: t.Status, ProjectID: t.ProjectID, Root: root,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

// placedAliases is every name the user's layout places, grouped or not.
func placedAliases(user string) map[string]bool {
	l, err := layoutStoreInstance.load(user)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, pr := range l.Projects {
		for _, n := range pr.Sessions {
			out[n] = true
		}
	}
	for _, n := range l.Ungrouped {
		out[n] = true
	}
	return out
}

// closedAfter is the threads closed in the lobby after close number since.
func (p *t3Poller) closedAfter(user string, since uint64) map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state(user).closedAfter(since)
}

// closedAfter is the threads closed after close number since. Callers hold
// p.mu.
func (st *t3UserState) closedAfter(since uint64) map[string]bool {
	out := map[string]bool{}
	for id, n := range st.closed {
		if n > since {
			out[id] = true
		}
	}
	return out
}

// restore gives a user with no snapshot in memory, after a restart most
// often, the rows their T3 list saved, so the rows show before T3 answers.
// They are marked stale only once a poll fails.
func (p *t3Poller) restore(user string) {
	p.mu.Lock()
	st, ok := p.users[user]
	have := ok && st.snap != nil
	p.mu.Unlock()
	if have {
		return
	}
	d, existed, err := p.list.load(user)
	if err != nil || !existed || d.Host == "" || len(d.Threads) == 0 {
		return
	}
	snap := &t3Snapshot{
		loc:     t3client.Location{User: user, Host: d.Host, EnvironmentID: d.EnvironmentID},
		threads: make([]t3client.Thread, 0, len(d.Threads)),
		roots:   map[string]string{},
	}
	for _, e := range d.Threads {
		snap.threads = append(snap.threads, e.thread())
		if e.Last != nil && e.Last.ProjectID != "" && e.Last.Root != "" {
			snap.roots[e.Last.ProjectID] = e.Last.Root
		}
	}
	p.mu.Lock()
	if st := p.state(user); st.snap == nil {
		st.snap = snap
	}
	p.mu.Unlock()
}

// readMissing learns the state of each list entry the open-thread list left
// out, from a read under a minute old or a new one, at most t3InfoPerPoll new
// reads a poll, the entries read longest ago first. What it learns lands in
// meta, info and misses. It returns the entries T3 archived, or answered
// thread_not_found for t3GoneAfter reads in a row (list.close-archives). A
// read that fails leaves the entry as last seen, and so does thread_not_found
// for a thread the lobby launched under t3LaunchGrace ago, which T3 may not
// show yet (list.new-in-group).
func (p *t3Poller) readMissing(ctx context.Context, user string, doc t3ListDoc, meta map[string]t3client.Thread, info map[string]t3Info, misses map[string]int, now time.Time) []string {
	var due []t3ListEntry
	for _, e := range doc.Threads {
		if _, ok := meta[e.ThreadID]; ok {
			delete(misses, e.ThreadID)
			continue
		}
		if i, ok := info[e.ThreadID]; ok && now.Sub(i.at) < t3InfoTTL {
			meta[e.ThreadID] = i.thread
			continue
		}
		due = append(due, e)
	}
	sort.SliceStable(due, func(a, b int) bool { return info[due[a].ThreadID].at.Before(info[due[b].ThreadID].at) })
	var gone []string
	for n, e := range due {
		id := e.ThreadID
		if i, ok := info[id]; ok {
			meta[id] = i.thread
		}
		if n >= t3InfoPerPoll || ctx.Err() != nil {
			continue
		}
		m, err := p.api.ThreadInfo(ctx, user, id)
		switch {
		case err == nil && m.Archived:
			gone = append(gone, id)
		case errors.Is(err, t3client.ErrThreadGone):
			if e.Via == t3ViaLobby && now.Sub(e.JoinedAt) < t3LaunchGrace {
				continue
			}
			// Not cached: the entry is read again on the next poll.
			misses[id]++
			if misses[id] >= t3GoneAfter {
				gone = append(gone, id)
			}
		case err == nil:
			delete(misses, id)
			meta[id] = m.Thread
			info[id] = t3Info{thread: m.Thread, at: now}
		}
	}
	return gone
}

// lastKnown is a thread's state from this poll, else from the last snapshot,
// else as the list saved it.
func lastKnown(e t3ListEntry, meta map[string]t3client.Thread, prev *t3Snapshot) t3client.Thread {
	if t, ok := meta[e.ThreadID]; ok {
		return t
	}
	if prev != nil {
		for _, t := range prev.threads {
			if t.ThreadID == e.ThreadID {
				return t
			}
		}
	}
	return e.thread()
}

// dropPlace removes a thread that left the list from the user's layout: an
// alias never comes back.
func (p *t3Poller) dropPlace(user, threadID string) {
	alias := t3client.Alias(threadID)
	if err := layoutStoreInstance.removeSession(user, alias); err != nil {
		p.logf("t3: dropping %s from %s's layout: %v", alias, user, err)
	}
}

// needRoots reports whether the project list should be read again.
func (p *t3Poller) needRoots(threads []t3client.Thread, roots map[string]string, at time.Time) bool {
	if roots == nil || p.now().Sub(at) > p.projectsTTL {
		return true
	}
	for _, t := range threads {
		if _, ok := roots[t.ProjectID]; !ok && t.ProjectID != "" {
			return true
		}
	}
	return false
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func sameSnapshot(a, b *t3Snapshot) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.loc == b.loc && a.stale == b.stale && reflect.DeepEqual(a.threads, b.threads) && reflect.DeepEqual(a.roots, b.roots)
}

// threadFor resolves a T3 row's alias to its thread id: a thread in the last
// poll, or any thread on the user's T3 list, settled or just launched.
func (p *t3Poller) threadFor(user, alias string) (string, bool) {
	if !t3client.IsAlias(alias) || !p.has(user) {
		return "", false
	}
	if t, ok := p.polled(user, alias); ok {
		return t.ThreadID, true
	}
	d, _, err := p.list.load(user)
	if err != nil {
		return "", false
	}
	p.mu.Lock()
	d.Threads = append(d.Threads, p.state(user).pending...)
	p.mu.Unlock()
	for _, e := range d.Threads {
		if t3client.Alias(e.ThreadID) == alias {
			return e.ThreadID, true
		}
	}
	return "", false
}

// polled is the thread behind alias as the last poll saw it.
func (p *t3Poller) polled(user, alias string) (t3client.Thread, bool) {
	if p == nil {
		return t3client.Thread{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.users[user]
	if !ok || st.snap == nil {
		return t3client.Thread{}, false
	}
	for _, t := range st.snap.threads {
		if t3client.Alias(t.ThreadID) == alias {
			return t, true
		}
	}
	return t3client.Thread{}, false
}

// remember puts a thread the lobby just launched on the user's T3 list
// (list.new-in-group), so its alias resolves before the next poll lists it,
// and it stays whoever T3 says created it. A list that cannot be saved keeps
// the thread pending, and the next poll that saves the list puts it on: to
// T3 a lobby launch is an agent's thread, so no poll would join it.
func (p *t3Poller) remember(user, threadID, environmentID string) {
	e := t3ListEntry{ThreadID: threadID, EnvironmentID: environmentID, JoinedAt: p.now(), Via: t3ViaLobby}
	if _, err := p.list.update(user, func(d *t3ListDoc, _ bool) bool { return d.join(e) }); err != nil {
		p.logf("t3: adding %s to %s's T3 list: %v; it joins once the list saves", threadID, user, err)
		p.mu.Lock()
		st := p.state(user)
		st.pending = append(st.pending, e)
		p.mu.Unlock()
	}
}

// retitle applies a rename to the snapshot, so the list shows it before
// the next poll.
func (p *t3Poller) retitle(user, threadID, title string) {
	p.editThreads(user, func(ts []t3client.Thread) []t3client.Thread {
		out := append([]t3client.Thread(nil), ts...)
		for i := range out {
			if out[i].ThreadID == threadID {
				out[i].Title = title
			}
		}
		return out
	})
}

// forget takes an archived thread off the user's T3 list and out of the
// snapshot.
//
// The close is counted before the list is written, so a poll that read T3's
// open threads before the archive does not join the thread again.
func (p *t3Poller) forget(user, threadID string) {
	p.mu.Lock()
	st := p.state(user)
	st.closes++
	if st.closed == nil {
		st.closed = map[string]uint64{}
	}
	st.closed[threadID] = st.closes
	delete(st.info, threadID)
	delete(st.misses, threadID)
	st.pending = slices.DeleteFunc(st.pending, func(e t3ListEntry) bool { return e.ThreadID == threadID })
	p.mu.Unlock()
	if _, err := p.list.update(user, func(d *t3ListDoc, _ bool) bool { return d.leave(threadID) }); err != nil {
		p.logf("t3: taking %s off %s's T3 list: %v", threadID, user, err)
	}
	p.editThreads(user, func(ts []t3client.Thread) []t3client.Thread {
		out := make([]t3client.Thread, 0, len(ts))
		for _, t := range ts {
			if t.ThreadID != threadID {
				out = append(out, t)
			}
		}
		return out
	})
}

func (p *t3Poller) editThreads(user string, fn func([]t3client.Thread) []t3client.Thread) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.users[user]
	if !ok || st.snap == nil {
		return
	}
	snap := *st.snap
	snap.threads = fn(snap.threads)
	st.snap = &snap
}

// rows is the user's T3 rows from the last good poll, grouped against their
// layout's projects. Nil when there is no poll result, and for a user without
// a T3 server: nothing polls them, so rows kept from a list they left would
// never go stale and could not be closed.
func (p *t3Poller) rows(user string, projects []Project) []Session {
	if !p.has(user) {
		return nil
	}
	p.restore(user)
	p.mu.Lock()
	var snap *t3Snapshot
	if st, ok := p.users[user]; ok {
		snap = st.snap
	}
	p.mu.Unlock()
	if snap == nil {
		return nil
	}
	return t3Rows(user, snap, projects)
}

// t3Rows maps a snapshot onto session rows. Pure.
//
// The row carries what the sidebar reads off a tmux row: a title, a state, the
// Claude mark, created and last-used times for sorting and the relative time,
// and `user` as its origin, since a person's own T3 thread belongs in the
// person's own list rather than in System. Project is the layout project whose
// directory holds the thread's workspace root, so a thread lands beside the
// tmux sessions of the same repository; the layout still wins wherever it
// places the alias itself.
func t3Rows(osUser string, snap *t3Snapshot, projects []Project) []Session {
	out := make([]Session, 0, len(snap.threads))
	for _, t := range snap.threads {
		created := t3Time(t.CreatedAt)
		updated := t3Time(t.UpdatedAt)
		if updated == 0 {
			updated = created
		}
		root := snap.roots[t.ProjectID]
		out = append(out, Session{
			Name:         t3client.Alias(t.ThreadID),
			Title:        t.Title,
			State:        t.LobbyState(),
			Tool:         "claude",
			Owner:        osUser,
			Origin:       originUser,
			Project:      layoutProjectFor(root, projects),
			Cwd:          root,
			Created:      created,
			LastActivity: updated,
			LastDrive:    updated,
			Backend:      backendT3,
			T3ThreadID:   t.ThreadID,
			URL:          snap.loc.WebURL(t.ThreadID),
			AppURL:       snap.loc.AppURL(t.ThreadID),
			T3:           &T3Row{URL: snap.loc.WebURL(t.ThreadID), Stale: snap.stale},
		})
	}
	return out
}

// t3Time reads T3's ISO timestamps as unix seconds, 0 when unreadable.
func t3Time(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// layoutProjectFor is the layout project a workspace root belongs to: the
// one whose directory is the root, else the deepest one whose directory holds
// it. "" when none does.
func layoutProjectFor(root string, projects []Project) string {
	if root == "" {
		return ""
	}
	root = filepath.Clean(root)
	best, bestLen := "", -1
	for _, p := range projects {
		if p.Dir == "" {
			continue
		}
		d := filepath.Clean(p.Dir)
		if d == root {
			return p.Name
		}
		if strings.HasPrefix(root, strings.TrimSuffix(d, "/")+"/") && len(d) > bestLen {
			best, bestLen = p.Name, len(d)
		}
	}
	return best
}

// t3RowsFor is the user's T3 rows for the session list, grouped against
// their layout. A layout that cannot be read leaves the rows ungrouped.
func t3RowsFor(osUser string) []Session {
	if t3PollerInstance == nil {
		return nil
	}
	var projects []Project
	if l, err := layoutStoreInstance.load(osUser); err == nil {
		projects = l.Projects
	}
	return t3PollerInstance.rows(osUser, projects)
}
