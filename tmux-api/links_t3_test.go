package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"terminal-lobby/sessionio"
	"terminal-lobby/t3client"
)

// t3LinkWorld is a linkWorld whose owner has one T3 thread on their list, a
// temp thread-transcript store, and a tmux that counts every question.
type t3LinkWorld struct {
	*linkWorld
	p        *t3Poller
	store    *sessionio.T3ThreadStore
	root     string // the owner's Claude projects root
	alias    string
	tmuxAsks int
}

const t3LinkThread = "mcp:shared"

func newT3LinkWorld(t *testing.T) *t3LinkWorld {
	t.Helper()
	w := &t3LinkWorld{linkWorld: newLinkWorld(t)}
	swapShareStore(t)
	listLiveSessions = func(owner string) ([]liveSession, error) {
		w.tmuxAsks++
		return w.live[owner], nil
	}
	f := newFakeT3()
	f.has = map[string]bool{w.me: true}
	f.threads = []t3client.Thread{thread(t3LinkThread, "Fix it", "running")}
	w.p = withT3(t, f)
	w.p.poll(w.me)

	home := t.TempDir()
	w.store = sessionio.NewT3ThreadStore(t.TempDir(), home)
	w.root = sessionio.ProjectsRoot(home, w.me)
	old := t3ThreadStoreInstance
	t3ThreadStoreInstance = w.store
	t.Cleanup(func() { t3ThreadStoreInstance = old })
	w.alias = t3client.Alias(t3LinkThread)
	return w
}

// hello records a transcript for the thread, as the mod's T3 hello does.
func (w *t3LinkWorld) hello(n int) string {
	w.t.Helper()
	p := filepath.Join(w.root, "-srv-a", fmt.Sprintf("0000000%d-0000-0000-0000-000000000000.jsonl", n))
	if err := w.store.Note(w.me, t3LinkThread, p); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *t3LinkWorld) link() Link {
	w.t.Helper()
	ls, err := linkStoreInstance.load()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, l := range ls.Links {
		if l.T3Thread == t3LinkThread {
			return l
		}
	}
	w.t.Fatal("no T3 link in the store")
	return Link{}
}

func TestT3Links(t *testing.T) {
	t.Run("share.t3-links: POST /links with a T3 alias answers 409 no-transcript before any hello", func(t *testing.T) {
		w := newT3LinkWorld(t)
		rec := httptest.NewRecorder()
		handleLinks(rec, projectsReq(http.MethodPost, "/links", `{"name":"`+w.alias+`","ttl":"1h"}`, w.me))
		// The status and a header carry the code; the body is the sentence
		// the share dialog shows the person.
		if rec.Code != http.StatusConflict || rec.Header().Get("X-TL-Reason") != "no-transcript" {
			t.Fatalf("got %d reason %q, want 409 no-transcript", rec.Code, rec.Header().Get("X-TL-Reason"))
		}
		if body := strings.TrimSpace(rec.Body.String()); body != t3NoTranscript || strings.Contains(body, "no-transcript") {
			t.Fatalf("body = %q, want the plain sentence %q", body, t3NoTranscript)
		}
		if code, _, _ := w.create(`{"name":"` + t3client.Alias("mcp:unknown") + `","ttl":"1h"}`); code != http.StatusNotFound {
			t.Fatalf("an alias not on the list: %d, want 404", code)
		}
	})

	t.Run("share.t3-links: creates a link with every mapped transcript once one exists, without asking tmux", func(t *testing.T) {
		w := newT3LinkWorld(t)
		p1, p2 := w.hello(1), w.hello(2)
		code, token, view := w.create(`{"name":"` + w.alias + `","ttl":"never"}`)
		if code != http.StatusCreated || !linkTokenRe.MatchString(token) {
			t.Fatalf("create: %d", code)
		}
		if view.Session != w.alias || view.Title != "Fix it" {
			t.Fatalf("view = %+v, want the alias and the thread's title", view)
		}
		if w.tmuxAsks != 0 {
			t.Fatalf("tmux was asked %d times for a T3 link", w.tmuxAsks)
		}
		l := w.link()
		if l.SessionID != "" || !reflect.DeepEqual(l.Transcripts, []string{p1, p2}) || l.Title != "Fix it" {
			t.Fatalf("link = %+v", l)
		}
		// The owner's list shows it under the alias.
		rec := httptest.NewRecorder()
		handleLinks(rec, projectsReq(http.MethodGet, "/links", "", w.me))
		if !strings.Contains(rec.Body.String(), `"session":"`+w.alias+`"`) {
			t.Fatalf("owner list = %s, want the T3 link under its alias", rec.Body)
		}
		// A visitor can redeem it.
		if code, got, c := w.redeem(token); code != http.StatusOK || c == nil || got["title"] != "Fix it" {
			t.Fatalf("redeem: %d %v", code, got)
		}
	})

	t.Run("share.t3-read-only-live: the sweep appends a newly mapped transcript to a live T3 link", func(t *testing.T) {
		w := newT3LinkWorld(t)
		p1 := w.hello(1)
		w.create(`{"name":"` + w.alias + `","ttl":"never"}`)
		p2 := w.hello(2)
		// tmux is down; the T3 link does not need it.
		listLiveSessions = func(string) ([]liveSession, error) { return nil, errors.New("tmux down") }
		sweepLinksOnce()
		l := w.link()
		if !reflect.DeepEqual(l.Transcripts, []string{p1, p2}) || l.EndedAt != 0 {
			t.Fatalf("link = %+v, want both transcripts and still live", l)
		}
	})

	t.Run("share.t3-archived-frozen: a T3 link whose thread left the list is marked ended and keeps its transcripts", func(t *testing.T) {
		w := newT3LinkWorld(t)
		p1 := w.hello(1)
		_, token, _ := w.create(`{"name":"` + w.alias + `","ttl":"never"}`)

		// No list on disk is unknown, not ended.
		listFile := w.p.list.path(w.me)
		saved, err := os.ReadFile(listFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(listFile); err != nil {
			t.Fatal(err)
		}
		sweepLinksOnce()
		if l := w.link(); l.EndedAt != 0 {
			t.Fatal("a link ended while its owner's list could not be read")
		}
		if err := os.WriteFile(listFile, saved, 0o600); err != nil {
			t.Fatal(err)
		}

		w.p.forget(w.me, t3LinkThread)
		w.hello(2)
		sweepLinksOnce()
		l := w.link()
		if l.EndedAt != w.now.Unix() || !reflect.DeepEqual(l.Transcripts, []string{p1}) {
			t.Fatalf("link = %+v, want ended now with the transcripts it had", l)
		}
		if code, got, _ := w.redeem(token); code != http.StatusOK || got["endedAt"] != float64(w.now.Unix()) {
			t.Fatalf("redeem after archive: %d %v", code, got)
		}
	})

	t.Run("share.t3-archived-frozen: a thread that comes back after its link ended shows nothing written after the end", func(t *testing.T) {
		w := newT3LinkWorld(t)
		p1 := w.hello(1)
		files := map[string][]string{p1: {userLine("11111111-1111", "before the archive")}}
		stubTranscripts(t, fakeTranscripts{files: files})
		_, token, view := w.create(`{"name":"` + w.alias + `","ttl":"never"}`)

		// Archived in T3: the thread leaves the list and the sweep ends the link.
		w.p.forget(w.me, t3LinkThread)
		sweepLinksOnce()
		if l := w.link(); l.EndedAt == 0 || !reflect.DeepEqual(l.Frozen, []int{1}) {
			t.Fatalf("link = %+v, want ended with one line kept of %s", l, p1)
		}

		// Unarchived and used again: T3 resumes the same Claude session, so
		// the same file grows, and the thread is back on the list.
		files[p1] = append(files[p1], userLine("22222222-2222", "after the archive"))
		w.p.remember(w.me, t3LinkThread, "env-1")
		sweepLinksOnce()

		_, _, c := w.redeem(token)
		rec := linkGet("/link/transcript?l="+view.ID, c)
		if rec.Code != http.StatusOK {
			t.Fatalf("transcript: %d %s", rec.Code, rec.Body)
		}
		if body := rec.Body.String(); !strings.Contains(body, "before the archive") || strings.Contains(body, "after the archive") {
			t.Fatalf("ended link shows %s, want only what was written before it ended", body)
		}
		if l := w.link(); len(l.Transcripts) != 1 || l.EndedAt == 0 {
			t.Fatalf("link = %+v, want it to stay ended with its one transcript", l)
		}
	})

	t.Run("share.t3-archived-frozen: a link store whose frozen counts do not match its transcripts is refused", func(t *testing.T) {
		l := Link{ID: "0123456789abcdef", TokenHash: strings.Repeat("a", 64), Owner: "wizard", T3Thread: "mcp:a",
			Transcripts: []string{"/h/.claude/projects/p/a.jsonl"}, EndedAt: 1, Frozen: []int{1, 2}}
		if err := validateLinkSet(LinkSet{Version: linksVersion, Links: []Link{l}}); err == nil {
			t.Fatal("a link with two frozen counts for one transcript was accepted")
		}
		l.Frozen = []int{-1}
		if err := validateLinkSet(LinkSet{Version: linksVersion, Links: []Link{l}}); err == nil {
			t.Fatal("a negative frozen count was accepted")
		}
		l.Frozen = []int{3}
		if err := validateLinkSet(LinkSet{Version: linksVersion, Links: []Link{l}}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("share.t3-links: revoking by alias ends the T3 link", func(t *testing.T) {
		w := newT3LinkWorld(t)
		w.hello(1)
		w.create(`{"name":"` + w.alias + `","ttl":"1h"}`)
		w.create(`{"name":"deploy","ttl":"1h"}`)
		rec := httptest.NewRecorder()
		handleLinks(rec, projectsReq(http.MethodDelete, "/links?session="+w.alias, "", w.me))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revoked":1`) {
			t.Fatalf("stop: %d %s", rec.Code, rec.Body)
		}
		ls, _ := linkStoreInstance.load()
		if len(ls.Links) != 1 || ls.Links[0].SessionID != "$3" {
			t.Fatalf("links left = %+v, want only the tmux one", ls.Links)
		}
	})

	t.Run("share.t3-links: a T3 row counts the people reading its link", func(t *testing.T) {
		w := newT3LinkWorld(t)
		w.hello(1)
		_, token, _ := w.create(`{"name":"` + w.alias + `","ttl":"1h"}`)
		w.redeem(token)
		rows := []Session{{Name: w.alias, Backend: backendT3, T3ThreadID: t3LinkThread}, {Name: "other", Backend: backendT3, T3ThreadID: "mcp:other"}}
		annotateViewers(w.me, rows)
		if rows[0].Viewers != 1 || rows[1].Viewers != 0 {
			t.Fatalf("viewers = %d, %d; want 1, 0", rows[0].Viewers, rows[1].Viewers)
		}
	})

	t.Run("share.t3-links: validateLinkSet refuses a link naming both or neither", func(t *testing.T) {
		base := Link{ID: "0123456789abcdef", TokenHash: strings.Repeat("a", 64), Owner: "wizard"}
		cases := []struct {
			name    string
			sid     string
			thread  string
			wantErr bool
		}{
			{"a tmux session", "$3", "", false},
			{"a T3 thread", "", "mcp:a", false},
			{"both", "$3", "mcp:a", true},
			{"neither", "", "", true},
			{"a bad thread id", "", "a/b", true},
		}
		for _, c := range cases {
			l := base
			l.SessionID, l.T3Thread = c.sid, c.thread
			err := validateLinkSet(LinkSet{Version: linksVersion, Links: []Link{l}})
			if (err != nil) != c.wantErr {
				t.Errorf("%s: err = %v, want error %v", c.name, err, c.wantErr)
			}
		}
	})
}
