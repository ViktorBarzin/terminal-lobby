package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"terminal-lobby/t3client"
)

// fakeT3 is the t3API seam: what the poller and the T3 routes ask of a
// user's T3, answered from fields a test sets.
type fakeT3 struct {
	mu        sync.Mutex
	has       map[string]bool
	loc       t3client.Location
	threads   []t3client.Thread
	projects  []t3client.Project
	listErr   error
	listDelay time.Duration
	lists     int
	projLists int

	forDir    []string
	project   t3client.Project
	forDirErr error
	launched  []t3client.LaunchRequest
	launch    t3client.Launched
	launchErr error
	renamed   []string // "<threadId>=<title>"
	renameErr error
	archived  []string
	archErr   error

	// locs answers Locate per user; a user not in it gets loc.
	locs map[string]t3client.Location
	// userThreads answers ListThreads per user; a user not in it gets threads.
	userThreads map[string][]t3client.Thread
	// info answers ThreadInfo; a thread not in it is gone, and infoErr, when
	// set, is every answer.
	info      map[string]t3client.ThreadMeta
	infoErr   error
	infoReads []string
	// onList, when set, runs once after ListThreads has its answer and
	// before the poller sees it: something that happens mid-poll.
	onList func()
}

func newFakeT3() *fakeT3 {
	return &fakeT3{
		has: map[string]bool{"wizard": true},
		loc: t3client.Location{User: "wizard", EnvironmentID: "env-1", Host: "t3.example.test"},
	}
}

func (f *fakeT3) HasT3(user string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.has[user]
}

func (f *fakeT3) Locate(_ context.Context, user string) (t3client.Location, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l, ok := f.locs[user]; ok {
		return l, nil
	}
	return f.loc, nil
}

func (f *fakeT3) ListThreads(ctx context.Context, user string) ([]t3client.Thread, error) {
	f.mu.Lock()
	f.lists++
	src := f.threads
	if ts, ok := f.userThreads[user]; ok {
		src = ts
	}
	delay, err, out := f.listDelay, f.listErr, append([]t3client.Thread(nil), src...)
	hook := f.onList
	f.onList = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, fmt.Errorf("t3client: post: %w", ctx.Err())
		}
	}
	return out, err
}

func (f *fakeT3) ListProjects(context.Context, string) ([]t3client.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projLists++
	return append([]t3client.Project(nil), f.projects...), nil
}

func (f *fakeT3) ProjectForDir(_ context.Context, _, dir string) (t3client.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forDir = append(f.forDir, dir)
	return f.project, f.forDirErr
}

func (f *fakeT3) Launch(_ context.Context, _ string, r t3client.LaunchRequest) (t3client.Launched, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launched = append(f.launched, r)
	return f.launch, f.launchErr
}

func (f *fakeT3) Rename(_ context.Context, _, threadID, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renamed = append(f.renamed, threadID+"="+title)
	return f.renameErr
}

func (f *fakeT3) Archive(_ context.Context, _, threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, threadID)
	return f.archErr
}

func (f *fakeT3) ThreadInfo(_ context.Context, _, threadID string) (t3client.ThreadMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.infoReads = append(f.infoReads, threadID)
	if f.infoErr != nil {
		return t3client.ThreadMeta{}, f.infoErr
	}
	if m, ok := f.info[threadID]; ok {
		return m, nil
	}
	return t3client.ThreadMeta{}, t3client.ErrThreadGone
}

func (f *fakeT3) reads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.infoReads...)
}

func (f *fakeT3) set(fn func(f *fakeT3)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeT3) listCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

// clock is a settable now() for the poller.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// logSink collects the poller's log lines.
type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (l *logSink) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logSink) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lines)
}

// testPoller is a poller over f with a fast tick, a settable clock and a T3
// list in a temp dir.
func testPoller(t *testing.T, f *fakeT3) (*t3Poller, *clock, *logSink) {
	t.Helper()
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	logs := &logSink{}
	p := newT3Poller(f)
	p.list = newT3ListStore(t.TempDir())
	p.now = c.now
	p.logf = logs.logf
	p.interval = time.Millisecond
	p.timeout = 50 * time.Millisecond
	return p, c, logs
}

// thread is an open thread a person started, as t3_thread_list lists it.
func thread(id, title, status string) t3client.Thread {
	return t3client.Thread{
		ThreadID: id, ProjectID: "p1", Title: title, Status: status, CreatedBy: "user",
		CreatedAt: "2026-10-30T10:00:00.000Z", UpdatedAt: "2026-10-31T09:30:00.500Z",
	}
}

func waitForT3(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestT3PollerPollsOnlyWhileSomeoneAsks(t *testing.T) {
	f := newFakeT3()
	f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
	p, c, _ := testPoller(t, f)

	// A user with no T3 server is never polled, and nobody is polled before
	// they ask.
	p.touch("emo")
	time.Sleep(20 * time.Millisecond)
	if n := f.listCount(); n != 0 {
		t.Fatalf("polled %d times with nobody asking for a user with a T3", n)
	}

	p.touch("wizard")
	waitForT3(t, "repeat polls", func() bool { return f.listCount() >= 3 })
	if !p.polling("wizard") {
		t.Fatal("the poll stopped while the user was still asking")
	}

	// Two minutes without a session-list request ends the poll.
	c.advance(t3AskWindow + time.Second)
	waitForT3(t, "the poll to stop", func() bool { return !p.polling("wizard") })
	n := f.listCount()
	time.Sleep(20 * time.Millisecond)
	if got := f.listCount(); got != n {
		t.Fatalf("polled %d more times after the window closed", got-n)
	}
	// The last good result outlives the poll.
	if rows := p.rows("wizard", nil); len(rows) != 1 {
		t.Fatalf("rows after the poll stopped = %d, want 1", len(rows))
	}

	// Asking again starts it again.
	p.touch("wizard")
	waitForT3(t, "the poll to restart", func() bool { return f.listCount() > n })
}

func TestT3PollerTimeoutKeepsTheLastGoodResult(t *testing.T) {
	t.Run("list.kept-while-t3-down: a T3 that keeps timing out keeps its rows, marked stale, past a minute", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "running")}
		p, c, logs := testPoller(t, f)

		p.poll("wizard")
		if rows := p.rows("wizard", nil); len(rows) != 1 || rows[0].T3 == nil || rows[0].T3.Stale {
			t.Fatalf("rows = %+v, want one fresh row", rows)
		}

		// T3 is slow: the 5 s bound (here 50 ms) cuts the call, and the rows
		// stay as they were.
		f.set(func(f *fakeT3) { f.listDelay = time.Second })
		start := time.Now()
		p.poll("wizard")
		if took := time.Since(start); took > 500*time.Millisecond {
			t.Fatalf("a slow T3 held the poll for %v", took)
		}
		p.poll("wizard")
		c.advance(10 * time.Minute)
		p.poll("wizard")
		rows := p.rows("wizard", nil)
		if len(rows) != 1 || rows[0].Title != "A" || rows[0].State != "running" || rows[0].T3 == nil || !rows[0].T3.Stale {
			t.Fatalf("rows ten minutes into timeouts = %+v, want the last good one, stale", rows)
		}
		if _, ok := p.threadFor("wizard", t3client.Alias("mcp:a")); !ok {
			t.Fatal("the alias was forgotten on a timeout")
		}
		if logs.count() != 1 {
			t.Fatalf("logged %d lines over three timeouts, want 1: %q", logs.count(), logs.lines)
		}
	})
}

func TestT3PollerKeepsRowsWhileT3Refuses(t *testing.T) {
	t.Run("list.kept-while-t3-down: a refused poll keeps the rows with t3.stale=true until T3 answers", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "running")}
		p, _, logs := testPoller(t, f)
		var changed []string
		p.changed = func(u string) { changed = append(changed, u) }

		p.poll("wizard")
		if len(changed) != 1 {
			t.Fatalf("changed called %d times for the first rows, want 1", len(changed))
		}
		p.poll("wizard")
		if len(changed) != 1 {
			t.Fatal("an unchanged poll invalidated the session list")
		}

		down := &t3client.AuthError{Err: errors.New("t3-mint: exit status 1")}
		f.set(func(f *fakeT3) { f.listErr = down })
		for i := 0; i < 3; i++ {
			p.poll("wizard")
		}
		rows := p.rows("wizard", nil)
		if len(rows) != 1 || rows[0].Title != "A" || rows[0].State != "running" || rows[0].T3 == nil || !rows[0].T3.Stale {
			t.Fatalf("rows while T3 is down = %+v, want the last known row, stale", rows)
		}
		if rows[0].T3.URL != "https://t3.example.test/env-1/mcp%3Aa" {
			t.Fatalf("a stale row lost its address: %+v", rows[0].T3)
		}
		if _, ok := p.threadFor("wizard", t3client.Alias("mcp:a")); !ok {
			t.Fatal("an alias was dropped while T3 was down")
		}
		if logs.count() != 1 || !strings.Contains(logs.lines[0], "wizard") {
			t.Fatalf("log lines over three failures = %q, want one naming the user", logs.lines)
		}
		if len(changed) != 2 {
			t.Fatalf("changed called %d times, want 2 (rows appeared, rows went stale)", len(changed))
		}

		f.set(func(f *fakeT3) { f.listErr = nil })
		p.poll("wizard")
		p.poll("wizard")
		if rows := p.rows("wizard", nil); len(rows) != 1 || rows[0].T3.Stale {
			t.Fatalf("rows after recovery = %+v, want one fresh row", rows)
		}
		if logs.count() != 2 {
			t.Fatalf("log lines after recovery = %q, want one more", logs.lines)
		}
		if len(changed) != 3 {
			t.Fatalf("changed called %d times, want 3 (fresh again)", len(changed))
		}
	})
}

func TestT3PollerAliasMap(t *testing.T) {
	f := newFakeT3()
	f.threads = []t3client.Thread{thread("mcp:a", "A", "idle"), thread("mcp:b", "B", "idle")}
	p, _, _ := testPoller(t, f)
	p.poll("wizard")

	for _, id := range []string{"mcp:a", "mcp:b"} {
		if got, ok := p.threadFor("wizard", t3client.Alias(id)); !ok || got != id {
			t.Errorf("threadFor(%s) = %q, %v", t3client.Alias(id), got, ok)
		}
	}
	if _, ok := p.threadFor("wizard", t3client.Alias("mcp:zzz")); ok {
		t.Error("an unknown alias resolved")
	}
	if _, ok := p.threadFor("emo", t3client.Alias("mcp:a")); ok {
		t.Error("another user's alias resolved")
	}

	// A thread launched since the last poll resolves before the poll sees it.
	p.remember("wizard", "mcp:new", "env-1")
	if got, ok := p.threadFor("wizard", t3client.Alias("mcp:new")); !ok || got != "mcp:new" {
		t.Fatalf("a just-launched thread = %q, %v", got, ok)
	}

	// Rename and archive apply to the snapshot at once.
	p.retitle("wizard", "mcp:a", "A2")
	p.forget("wizard", "mcp:b")
	rows := p.rows("wizard", nil)
	if len(rows) != 1 || rows[0].Title != "A2" {
		t.Fatalf("rows after rename+archive = %+v", rows)
	}
	if _, ok := p.threadFor("wizard", t3client.Alias("mcp:b")); ok {
		t.Fatal("an archived thread still resolves")
	}
}

func TestT3PollerReadsProjectsOnlyWhenNeeded(t *testing.T) {
	f := newFakeT3()
	f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
	f.projects = []t3client.Project{{ID: "p1", WorkspaceRoot: "/home/wizard/code/lobby"}}
	p, c, _ := testPoller(t, f)
	p.poll("wizard")
	p.poll("wizard")
	if f.projLists != 1 {
		t.Fatalf("project lists = %d over two polls of known projects, want 1", f.projLists)
	}
	f.set(func(f *fakeT3) {
		f.threads = append(f.threads, t3client.Thread{ThreadID: "mcp:b", ProjectID: "p2", CreatedBy: "user"})
		f.projects = append(f.projects, t3client.Project{ID: "p2", WorkspaceRoot: "/srv/x"})
	})
	p.poll("wizard")
	if f.projLists != 2 {
		t.Fatalf("project lists = %d after an unknown project appeared, want 2", f.projLists)
	}
	c.advance(t3ProjectsTTL + time.Second)
	p.poll("wizard")
	if f.projLists != 3 {
		t.Fatalf("project lists = %d after the TTL, want 3", f.projLists)
	}
	rows := p.rows("wizard", nil)
	if rows[1].Cwd != "/srv/x" {
		t.Fatalf("row cwd = %q, want the project's workspace root", rows[1].Cwd)
	}
}

func TestT3RowMapping(t *testing.T) {
	snap := &t3Snapshot{
		loc: t3client.Location{EnvironmentID: "env-1", Host: "t3.example.test"},
		threads: []t3client.Thread{
			thread("mcp:run", "Fix the build", "running"),
			thread("mcp:wait", "Asks a question", "waiting"),
			thread("mcp:idle", "Finished", "idle"),
			{ThreadID: "mcp:noproj", Title: "", Status: "queued", CreatedAt: "garbage"},
		},
		roots: map[string]string{"p1": "/home/wizard/code/lobby"},
	}
	rows := t3Rows("wizard", snap, []Project{{Name: "lobby", Dir: "/home/wizard/code/lobby/"}})
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	r := rows[0]
	want := Session{
		Name: t3client.Alias("mcp:run"), Title: "Fix the build", State: "running", Tool: "claude",
		Owner: "wizard", Origin: originUser, Project: "lobby", Cwd: "/home/wizard/code/lobby",
		Created:      time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC).Unix(),
		LastActivity: time.Date(2026, 10, 31, 9, 30, 0, 0, time.UTC).Unix(),
		LastDrive:    time.Date(2026, 10, 31, 9, 30, 0, 0, time.UTC).Unix(),
		Backend:      "t3", T3ThreadID: "mcp:run",
		URL:    "https://t3.example.test/env-1/mcp%3Arun",
		AppURL: "t3code://threads/env-1/mcp:run",
		T3:     &T3Row{URL: "https://t3.example.test/env-1/mcp%3Arun"},
	}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("row\n got %+v (t3 %+v)\nwant %+v (t3 %+v)", r, r.T3, want, want.T3)
	}
	if !sessionNameRe.MatchString(r.Name) {
		t.Fatalf("alias %q fails the session-name rule", r.Name)
	}
	for i, st := range []string{"running", "awaiting", "done", "running"} {
		if rows[i].State != st {
			t.Errorf("row %d state = %q, want %q", i, rows[i].State, st)
		}
	}
	// No project and an unreadable time: ungrouped, and times of zero rather
	// than a parse failure dropping the row.
	if rows[3].Project != "" || rows[3].Created != 0 || rows[3].Cwd != "" {
		t.Fatalf("row without a project = %+v", rows[3])
	}
}

func TestLayoutProjectFor(t *testing.T) {
	projects := []Project{
		{Name: "home", Dir: "/home/wizard"},
		{Name: "code", Dir: "/home/wizard/code"},
		{Name: "lobby", Dir: "/home/wizard/code/lobby"},
		{Name: "nodir"},
	}
	cases := []struct{ root, want string }{
		{"/home/wizard/code/lobby", "lobby"},
		{"/home/wizard/code/lobby/", "lobby"},
		{"/home/wizard/code/infra", "code"},  // the deepest project above it
		{"/home/wizard/notes", "home"},       // likewise
		{"/home/wizard/code/lobby2", "code"}, // a sibling with a shared prefix is not inside
		{"/srv/elsewhere", ""},               // outside every project
		{"", ""},                             // no workspace root known
	}
	for _, c := range cases {
		if got := layoutProjectFor(c.root, projects); got != c.want {
			t.Errorf("layoutProjectFor(%q) = %q, want %q", c.root, got, c.want)
		}
	}
}

func TestT3PollerNilIsInert(t *testing.T) {
	var p *t3Poller
	p.touch("wizard")
	p.kick("wizard")
	if rows := p.rows("wizard", nil); rows != nil {
		t.Fatal("a nil poller produced rows")
	}
	if _, ok := p.threadFor("wizard", "t3_aaaaaaaaaaaa"); ok {
		t.Fatal("a nil poller resolved an alias")
	}
	if p.has("wizard") {
		t.Fatal("a nil poller claims a T3")
	}
}

// settledMeta is t3_thread_read's answer for a thread T3 has settled.
func settledMeta(id, title string) t3client.ThreadMeta {
	th := thread(id, title, "idle")
	th.Settled = true
	return t3client.ThreadMeta{Thread: th}
}

func listedIDs(t *testing.T, p *t3Poller, user string) []string {
	t.Helper()
	d, _, err := p.list.load(user)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, e := range d.Threads {
		ids = append(ids, e.ThreadID)
	}
	return ids
}

func rowNames(rows []Session) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.T3ThreadID)
	}
	return out
}

func TestT3ListMembership(t *testing.T) {
	agent := thread("mcp:agent", "Delegated", "running")
	agent.CreatedBy = "agent"
	agent.ParentThreadID = "mcp:a"

	t.Run("list.cutover-open-only: the first poll lists only unsettled user threads", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle"), agent, thread("mcp:b", "B", "running")}
		// T3 also has a settled thread a person started. The open-thread list
		// leaves it out, and nothing asks for it.
		f.info = map[string]t3client.ThreadMeta{"mcp:old": settledMeta("mcp:old", "Old")}
		p, c, _ := testPoller(t, f)

		if _, existed, _ := p.list.load("wizard"); existed {
			t.Fatal("a list exists before the first poll")
		}
		p.poll("wizard")
		d, existed, err := p.list.load("wizard")
		if err != nil || !existed {
			t.Fatalf("the first poll wrote no list: %v", err)
		}
		if !d.CutoverAt.Equal(c.now()) {
			t.Errorf("cutoverAt = %v, want the first poll's time %v", d.CutoverAt, c.now())
		}
		// UTC, as the time reads back from the document. Each entry saves
		// what its row shows.
		saved := func(title, status string) *t3EntryState {
			return &t3EntryState{Title: title, Status: status, ProjectID: "p1",
				CreatedAt: "2026-10-30T10:00:00.000Z", UpdatedAt: "2026-10-31T09:30:00.500Z"}
		}
		want := []t3ListEntry{
			{ThreadID: "mcp:a", EnvironmentID: "env-1", JoinedAt: c.now().UTC(), Via: t3ViaT3, Last: saved("A", "idle")},
			{ThreadID: "mcp:b", EnvironmentID: "env-1", JoinedAt: c.now().UTC(), Via: t3ViaT3, Last: saved("B", "running")},
		}
		if d.Host != "t3.example.test" || d.EnvironmentID != "env-1" {
			t.Errorf("list address = %q %q, want where T3 answered", d.Host, d.EnvironmentID)
		}
		if !reflect.DeepEqual(d.Threads, want) {
			t.Fatalf("list = %+v, want %+v", d.Threads, want)
		}
		if got := rowNames(p.rows("wizard", nil)); !reflect.DeepEqual(got, []string{"mcp:a", "mcp:b"}) {
			t.Fatalf("rows = %q", got)
		}
		if r := f.reads(); len(r) != 0 {
			t.Fatalf("read %q one by one; the first poll needs only the open-thread list", r)
		}

		// cutoverAt is set once.
		c.advance(time.Hour)
		p.poll("wizard")
		if d2, _, _ := p.list.load("wizard"); !d2.CutoverAt.Equal(d.CutoverAt) {
			t.Fatalf("cutoverAt moved from %v to %v", d.CutoverAt, d2.CutoverAt)
		}
	})

	t.Run("list.cutover-open-only: the cutover keeps an imported thread and an earlier lobby launch the layout places", func(t *testing.T) {
		withLayoutStore(t)
		// Before this release the lobby launched threads T3 records as an
		// agent's, and the user placed one in a group. T3 records a session
		// it imported as "system".
		earlier := thread("mcp:earlier", "Earlier", "idle")
		earlier.CreatedBy = "agent"
		imported := thread("import:claudeAgent:0214", "Imported", "idle")
		imported.CreatedBy = "system"
		if err := layoutStoreInstance.save("wizard", Layout{Version: 1, Projects: []Project{
			{Name: "infra", Sessions: []string{t3client.Alias("mcp:earlier")}},
		}, Ungrouped: []string{}}); err != nil {
			t.Fatal(err)
		}
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle"), earlier, agent, imported}
		p, _, _ := testPoller(t, f)
		p.poll("wizard")
		want := []string{"mcp:a", "mcp:earlier", "import:claudeAgent:0214"}
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, want) {
			t.Fatalf("list = %q, want %q", got, want)
		}
		l, _ := layoutStoreInstance.load("wizard")
		if !reflect.DeepEqual(l.Projects[0].Sessions, []string{t3client.Alias("mcp:earlier")}) {
			t.Fatalf("layout = %+v, want the earlier launch kept in infra", l.Projects)
		}

		// After the cutover only a person's threads join: a later import or
		// a placed agent thread does not.
		later := thread("import:claudeAgent:0999", "Later import", "idle")
		later.CreatedBy = "system"
		f.set(func(f *fakeT3) { f.threads = append(f.threads, later) })
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, want) {
			t.Fatalf("list after the cutover = %q, want %q", got, want)
		}
	})

	t.Run("list.kept-while-t3-down: after a restart the list's rows show from disk, marked stale once T3 refuses", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "running"), thread("mcp:b", "B", "idle")}
		f.projects = []t3client.Project{{ID: "p1", WorkspaceRoot: "/home/wizard/code/lobby"}}
		p, _, _ := testPoller(t, f)
		p.poll("wizard")
		projects := []Project{{Name: "lobby", Dir: "/home/wizard/code/lobby"}}
		before := p.rows("wizard", projects)

		// tmux-api restarts: a new poller over the same list, T3 down.
		f.set(func(f *fakeT3) { f.listErr = &t3client.AuthError{Err: errors.New("connection refused")} })
		p2, _, _ := testPoller(t, f)
		p2.list = p.list
		rows := p2.rows("wizard", projects)
		if !reflect.DeepEqual(rows, before) {
			t.Fatalf("rows before any poll = %+v\nwant the last ones %+v", rows, before)
		}
		if _, ok := p2.threadFor("wizard", t3client.Alias("mcp:b")); !ok {
			t.Fatal("an alias on the list does not resolve after the restart")
		}
		p2.poll("wizard")
		rows = p2.rows("wizard", projects)
		if got := rowNames(rows); !reflect.DeepEqual(got, []string{"mcp:a", "mcp:b"}) {
			t.Fatalf("rows while T3 is down = %q", got)
		}
		if r := rows[0]; r.Title != "A" || r.State != "running" || r.Project != "lobby" || r.T3 == nil || !r.T3.Stale ||
			r.T3.URL != "https://t3.example.test/env-1/mcp%3Aa" {
			t.Fatalf("row while T3 is down = %+v (t3 %+v), want the last known one, stale", r, r.T3)
		}
	})

	t.Run("list.people-threads-only: an agent thread never joins", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
		p, _, _ := testPoller(t, f)
		p.poll("wizard")

		sub := thread("mcp:sub", "Sub", "running")
		sub.RelationshipToParent = "subagent"
		f.set(func(f *fakeT3) {
			f.threads = append(f.threads, agent, sub, thread("mcp:later", "Later", "running"))
		})
		p.poll("wizard")
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, []string{"mcp:a", "mcp:later"}) {
			t.Fatalf("list = %q, want the person's threads only", got)
		}
		if got := rowNames(p.rows("wizard", nil)); !reflect.DeepEqual(got, []string{"mcp:a", "mcp:later"}) {
			t.Fatalf("rows = %q", got)
		}
		if _, ok := p.threadFor("wizard", t3client.Alias("mcp:agent")); ok {
			t.Fatal("an agent's thread resolves as a row")
		}
	})

	t.Run("list.stays-until-closed: a thread T3 settles keeps its row, group and position", func(t *testing.T) {
		withLayoutStore(t)
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle"), thread("mcp:b", "B", "running")}
		p, c, _ := testPoller(t, f)
		p.poll("wizard")
		layout := Layout{Version: 1, Projects: []Project{
			{Name: "work", Sessions: []string{t3client.Alias("mcp:b"), t3client.Alias("mcp:a")}},
		}, Ungrouped: []string{}}
		if err := layoutStoreInstance.save("wizard", layout); err != nil {
			t.Fatal(err)
		}

		// T3 settles a: it leaves the open-thread list, and a read says it
		// is settled, not archived.
		f.set(func(f *fakeT3) {
			f.threads = []t3client.Thread{thread("mcp:b", "B", "running")}
			f.info = map[string]t3client.ThreadMeta{"mcp:a": settledMeta("mcp:a", "A settled")}
		})
		p.poll("wizard")
		rows := p.rows("wizard", nil)
		if got := rowNames(rows); !reflect.DeepEqual(got, []string{"mcp:a", "mcp:b"}) {
			t.Fatalf("rows = %q, want a kept in its place", got)
		}
		if rows[0].Title != "A settled" || rows[0].State != "done" {
			t.Fatalf("settled row = %+v, want the read's title and state", rows[0])
		}
		if got, _ := layoutStoreInstance.load("wizard"); !reflect.DeepEqual(got.Projects, layout.Projects) {
			t.Fatalf("layout = %+v, want it untouched", got.Projects)
		}
		if got := f.reads(); !reflect.DeepEqual(got, []string{"mcp:a"}) {
			t.Fatalf("reads = %q, want one read of the settled thread", got)
		}

		// The read is reused for a minute rather than repeated each tick.
		p.poll("wizard")
		p.poll("wizard")
		if got := f.reads(); len(got) != 1 {
			t.Fatalf("reads within a minute = %q, want 1", got)
		}
		c.advance(t3InfoTTL + time.Second)
		p.poll("wizard")
		if got := f.reads(); len(got) != 2 {
			t.Fatalf("reads after a minute = %q, want 2", got)
		}
		if got := rowNames(p.rows("wizard", nil)); !reflect.DeepEqual(got, []string{"mcp:a", "mcp:b"}) {
			t.Fatalf("rows = %q", got)
		}
		// A read that fails keeps the row as it was last seen.
		f.set(func(f *fakeT3) { f.infoErr = errors.New("internal") })
		c.advance(t3InfoTTL + time.Second)
		p.poll("wizard")
		if rows := p.rows("wizard", nil); len(rows) != 2 || rows[0].Title != "A settled" {
			t.Fatalf("rows after a failed read = %+v", rows)
		}
	})

	t.Run("list.close-archives (via T3): a thread archived in T3 leaves the list on the next poll", func(t *testing.T) {
		withLayoutStore(t)
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle"), thread("mcp:b", "B", "idle"), thread("mcp:c", "C", "idle")}
		p, _, _ := testPoller(t, f)
		p.poll("wizard")
		if err := layoutStoreInstance.save("wizard", Layout{Version: 1, Projects: []Project{
			{Name: "work", Sessions: []string{t3client.Alias("mcp:a"), t3client.Alias("mcp:b"), t3client.Alias("mcp:c")}},
		}, Ungrouped: []string{}}); err != nil {
			t.Fatal(err)
		}
		archived := settledMeta("mcp:a", "A")
		archived.Archived = true
		f.set(func(f *fakeT3) {
			// a is archived, b deleted (T3 no longer knows it), c still open.
			f.threads = []t3client.Thread{thread("mcp:c", "C", "idle")}
			f.info = map[string]t3client.ThreadMeta{"mcp:a": archived}
		})
		p.poll("wizard")
		// a leaves on the read that says archived; b, which T3 says it does
		// not have, waits for a second such answer.
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, []string{"mcp:b", "mcp:c"}) {
			t.Fatalf("list after one poll = %q, want a gone and b kept for a second read", got)
		}
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, []string{"mcp:c"}) {
			t.Fatalf("list = %q, want only the open thread", got)
		}
		if got := rowNames(p.rows("wizard", nil)); !reflect.DeepEqual(got, []string{"mcp:c"}) {
			t.Fatalf("rows = %q", got)
		}
		l, _ := layoutStoreInstance.load("wizard")
		if !reflect.DeepEqual(l.Projects[0].Sessions, []string{t3client.Alias("mcp:c")}) {
			t.Fatalf("layout = %q, want the gone threads' places dropped", l.Projects[0].Sessions)
		}
		for _, id := range []string{"mcp:a", "mcp:b"} {
			if _, ok := p.threadFor("wizard", t3client.Alias(id)); ok {
				t.Errorf("%s still resolves", id)
			}
		}
		// A settled, archived thread never rejoins.
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, []string{"mcp:c"}) {
			t.Fatalf("list after another poll = %q", got)
		}
	})

	t.Run("list.stays-until-closed: one thread_not_found keeps the entry and its place; only a second in a row drops it", func(t *testing.T) {
		withLayoutStore(t)
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
		p, c, _ := testPoller(t, f)
		p.poll("wizard")
		layout := Layout{Version: 1, Projects: []Project{{Name: "work", Sessions: []string{t3client.Alias("mcp:a")}}}, Ungrouped: []string{}}
		if err := layoutStoreInstance.save("wizard", layout); err != nil {
			t.Fatal(err)
		}
		// T3 settles a, and while its state catches up after an upgrade it
		// answers thread_not_found once.
		f.set(func(f *fakeT3) { f.threads, f.info = nil, nil })
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, []string{"mcp:a"}) {
			t.Fatalf("list after one thread_not_found = %q, want a kept", got)
		}
		if got, _ := layoutStoreInstance.load("wizard"); !reflect.DeepEqual(got.Projects, layout.Projects) {
			t.Fatalf("layout = %+v, want a's place kept", got.Projects)
		}
		// T3 recovers: the read says settled, and a stays for good.
		f.set(func(f *fakeT3) { f.info = map[string]t3client.ThreadMeta{"mcp:a": settledMeta("mcp:a", "A")} })
		p.poll("wizard")
		f.set(func(f *fakeT3) { f.info = nil })
		c.advance(t3InfoTTL + time.Second)
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); !reflect.DeepEqual(got, []string{"mcp:a"}) {
			t.Fatalf("list = %q, want a kept: the two not-found answers were not in a row", got)
		}
		p.poll("wizard")
		if got := listedIDs(t, p, "wizard"); len(got) != 0 {
			t.Fatalf("list = %q, want a gone after two not-found answers in a row", got)
		}
		if got, _ := layoutStoreInstance.load("wizard"); len(got.Projects[0].Sessions) != 0 {
			t.Fatalf("layout = %+v, want a's place dropped", got.Projects)
		}
	})

	t.Run("list.kept-while-t3-down: a user whose T3 server is gone gets no rows from the list it left, and no alias resolves", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
		p, _, _ := testPoller(t, f)
		p.poll("wizard")
		if len(p.rows("wizard", nil)) != 1 {
			t.Fatal("no row to start with")
		}
		// The user is parked: no T3 host any more, so nothing polls them.
		f.set(func(f *fakeT3) { f.has = map[string]bool{} })
		if rows := p.rows("wizard", nil); rows != nil {
			t.Fatalf("rows = %+v, want none without a T3 server", rows)
		}
		if _, ok := p.threadFor("wizard", t3client.Alias("mcp:a")); ok {
			t.Fatal("an alias resolves for a user without a T3 server")
		}
		// After a restart too, from the list on disk.
		p2, _, _ := testPoller(t, f)
		p2.list = p.list
		if rows := p2.rows("wizard", nil); rows != nil {
			t.Fatalf("rows after a restart = %+v, want none without a T3 server", rows)
		}
		if _, ok := p2.threadFor("wizard", t3client.Alias("mcp:a")); ok {
			t.Fatal("an alias resolves from disk for a user without a T3 server")
		}
	})

	t.Run("list.kept-while-t3-down: a T3 list that cannot be saved is not T3 down, and a launch in that time joins once it can", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
		p, _, logs := testPoller(t, f)
		p.poll("wizard")

		// The list's directory cannot be written (a full or broken disk):
		// every read and save fails while T3 answers.
		blocker := filepath.Join(t.TempDir(), "disk")
		if err := os.WriteFile(blocker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(blocker, "layout")
		p.list = newT3ListStore(dir)
		p.poll("wizard")
		rows := p.rows("wizard", nil)
		if len(rows) != 1 || rows[0].T3 == nil || rows[0].T3.Stale {
			t.Fatalf("rows = %+v, want the row kept and not stale: T3 answered", rows)
		}
		if logs.count() != 1 || strings.Contains(logs.lines[0], "did not answer") || !strings.Contains(logs.lines[0], "T3 list") {
			t.Fatalf("log = %q, want one line blaming the T3 list, not T3", logs.lines)
		}

		// A launch in that time is an agent's thread to T3, so only the
		// launch can put it on the list.
		launched := thread("mcp:new", "New", "running")
		launched.CreatedBy = "agent"
		f.set(func(f *fakeT3) { f.threads = append(f.threads, launched) })
		p.remember("wizard", "mcp:new", "env-1")
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		p.poll("wizard")
		d, _, err := p.list.load("wizard")
		if err != nil {
			t.Fatal(err)
		}
		if i := d.index("mcp:new"); i < 0 || d.Threads[i].Via != t3ViaLobby {
			t.Fatalf("list = %+v, want the launch on it via the lobby", d.Threads)
		}
		last := logs.lines[logs.count()-1]
		if !strings.Contains(last, "saves again") || strings.Contains(strings.Join(logs.lines, "\n"), "did not answer") {
			t.Fatalf("log = %q, want the last line saying the list saves again, and none blaming T3", logs.lines)
		}
	})

	t.Run("adapter.upgrade-free: open threads whose createdBy the lobby does not know are counted", func(t *testing.T) {
		f := newFakeT3()
		human := thread("mcp:h", "H", "idle")
		human.CreatedBy = "human"
		blank := thread("mcp:b", "B", "idle")
		blank.CreatedBy = ""
		imported := thread("mcp:i", "I", "idle")
		imported.CreatedBy = "system"
		agentT := thread("mcp:g", "G", "idle")
		agentT.CreatedBy = "agent"
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle"), human, blank, imported, agentT}
		p, _, _ := testPoller(t, f)
		got := map[string]int{}
		p.creators = func(user string, unknown int) { got[user] = unknown }
		p.poll("wizard")
		if got["wizard"] != 2 {
			t.Fatalf("unknown creators = %v, want 2 (human and blank)", got)
		}
		f.set(func(f *fakeT3) { f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")} })
		p.poll("wizard")
		if got["wizard"] != 0 {
			t.Fatalf("unknown creators = %v, want 0 once every thread is known", got)
		}
	})

	t.Run("list.t3-grouped: a settled entry keeps its layout project", func(t *testing.T) {
		f := newFakeT3()
		f.threads = []t3client.Thread{thread("mcp:a", "A", "idle")}
		f.projects = []t3client.Project{{ID: "p1", WorkspaceRoot: "/home/wizard/code/lobby"}}
		p, _, _ := testPoller(t, f)
		p.poll("wizard")
		f.set(func(f *fakeT3) {
			f.threads = nil
			f.info = map[string]t3client.ThreadMeta{"mcp:a": settledMeta("mcp:a", "A")}
		})
		p.poll("wizard")
		rows := p.rows("wizard", []Project{{Name: "lobby", Dir: "/home/wizard/code/lobby"}})
		if len(rows) != 1 || rows[0].Project != "lobby" || rows[0].Cwd != "/home/wizard/code/lobby" {
			t.Fatalf("settled row = %+v, want it grouped under lobby", rows)
		}
	})

	t.Run("list.stays-until-closed: settled entries are read a few at a time", func(t *testing.T) {
		f := newFakeT3()
		var open []t3client.Thread
		info := map[string]t3client.ThreadMeta{}
		for i := 0; i < 2*t3InfoPerPoll; i++ {
			id := fmt.Sprintf("mcp:t%02d", i)
			open = append(open, thread(id, id, "idle"))
			info[id] = settledMeta(id, id)
		}
		f.threads = open
		p, _, _ := testPoller(t, f)
		p.poll("wizard")
		f.set(func(f *fakeT3) { f.threads, f.info = nil, info })
		p.poll("wizard")
		if n := len(f.reads()); n != t3InfoPerPoll {
			t.Fatalf("one poll read %d threads, want at most %d", n, t3InfoPerPoll)
		}
		if rows := p.rows("wizard", nil); len(rows) != 2*t3InfoPerPoll {
			t.Fatalf("rows = %d, want every entry kept while it waits for its read", len(rows))
		}
		p.poll("wizard")
		if n := len(f.reads()); n != 2*t3InfoPerPoll {
			t.Fatalf("two polls read %d threads, want %d: the unread ones go next", n, 2*t3InfoPerPoll)
		}
	})
}

func TestT3RowAddress(t *testing.T) {
	t.Run("mode.deep-link / mode.owner-only: a T3 row carries t3.url = https://<host>/<env>/<thread> and no foreign row carries t3", func(t *testing.T) {
		me, other := twoLocalUsers(t)
		withUserMap(t, "authself="+me+"\n")
		withLayoutStore(t)
		oldP, oldS := projectStoreInstance, shareStoreInstance
		projectStoreInstance = newProjectStore(t.TempDir() + "/projects.json")
		shareStoreInstance = newShareStore(t.TempDir() + "/shares.json")
		t.Cleanup(func() { projectStoreInstance, shareStoreInstance = oldP, oldS })
		oldCache := sessionsCacheInstance
		sessionsCacheInstance = newSessionsCache(sessionsTTL)
		t.Cleanup(func() { sessionsCacheInstance = oldCache })
		withTmuxStub(t, "exit 1")

		f := newFakeT3()
		f.has = map[string]bool{me: true, other: true}
		f.locs = map[string]t3client.Location{
			me:    {User: me, EnvironmentID: "env-me", Host: "t3-me.example.test"},
			other: {User: other, EnvironmentID: "env-other", Host: "t3-other.example.test"},
		}
		f.userThreads = map[string][]t3client.Thread{
			me:    {thread("mcp:mine", "Mine", "idle")},
			other: {thread("mcp:theirs", "Theirs", "idle")},
		}
		p := withT3(t, f)
		p.poll(me)
		p.poll(other)

		w := httptest.NewRecorder()
		handleSessions(w, sessionReq(http.MethodGet, "/sessions", "", "authself"))
		var raw []map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
			t.Fatalf("body %q: %v", w.Body, err)
		}
		if len(raw) != 1 {
			t.Fatalf("rows = %s, want only the caller's own thread", w.Body)
		}
		var t3 T3Row
		if err := json.Unmarshal(raw[0]["t3"], &t3); err != nil {
			t.Fatalf("row %s has no t3 object: %v", w.Body, err)
		}
		if t3.URL != "https://t3-me.example.test/env-me/mcp%3Amine" || t3.Stale {
			t.Fatalf("t3 = %+v, want the deep link on the caller's own host", t3)
		}
		if strings.Contains(w.Body.String(), "t3-other") {
			t.Fatalf("another user's T3 host is in the caller's list: %s", w.Body)
		}
		// A tmux row's wire shape has no t3 key.
		b, _ := json.Marshal(Session{Name: "work"})
		if strings.Contains(string(b), `"t3"`) {
			t.Fatalf("a tmux row carries t3: %s", b)
		}
	})
}
