package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"testing"

	"terminal-lobby/sessionio"
)

// t3HelloWorld is a registry whose hub keeps T3 threads in a temp store, and
// a caller that peerUser names as the account running the test.
func t3HelloWorld(t *testing.T) (*registry, *sessionio.T3ThreadStore, string) {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Skip("no user database")
	}
	procFixture(t, os.Getuid())
	rg, _ := newTestRegistry(t, me.Username+"/demo")
	store := sessionio.NewT3ThreadStore(t.TempDir(), rg.homeBase)
	rg.mods.t3 = store
	return rg, store, me.Username
}

func postHello(t *testing.T, rg *registry, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	rg.mods.handleHello()(w, hookReq(string(raw)))
	return w
}

func TestAT3HelloRecordsTheThread(t *testing.T) {
	const sid = "3f2a9c1e-7b4d-4e8a-9f10-2c6d8e4b1a07"
	t.Run("share.t3-from-agent-files: a hello with t3Thread and no pane is recorded and answered 200 without a mod connection", func(t *testing.T) {
		rg, store, me := t3HelloWorld(t)
		tr := filepath.Join(sessionio.ProjectsRoot(rg.homeBase, me), "-home-x", sid+".jsonl")
		w := postHello(t, rg, map[string]any{"sid": sid, "t3Thread": "thread:abc", "transcript": tr, "cwd": "/home/x"})
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", w.Code, w.Body)
		}
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["t3"] != true || got["token"] != nil {
			t.Fatalf("answer = %s, want {\"t3\":true} and no token", w.Body)
		}
		paths, err := store.Paths(me, "thread:abc")
		if err != nil || !reflect.DeepEqual(paths, []string{tr}) {
			t.Fatalf("recorded %q, %v", paths, err)
		}
		rg.mods.mu.Lock()
		conns := len(rg.mods.bySID)
		rg.mods.mu.Unlock()
		if conns != 0 {
			t.Fatalf("a T3 hello built %d mod connections", conns)
		}
		// The first hello comes before Claude writes its transcript: answered,
		// and nothing to record yet.
		w = postHello(t, rg, map[string]any{"sid": sid, "t3Thread": "thread:early"})
		if w.Code != http.StatusOK {
			t.Fatalf("a T3 hello with no transcript yet = %d, want 200", w.Code)
		}
		if p, _ := store.Paths(me, "thread:early"); p != nil {
			t.Fatalf("recorded %q with no transcript", p)
		}
	})

	t.Run("share.t3-from-agent-files: a tmux hello carrying t3Thread still stamps the tmux session and records no thread", func(t *testing.T) {
		rg, store, me := t3HelloWorld(t)
		tr := filepath.Join(sessionio.ProjectsRoot(rg.homeBase, me), "-home-x", sid+".jsonl")
		w := postHello(t, rg, map[string]any{"sid": sid, "t3Thread": "thread:abc", "session": "demo", "pane": "%3", "transcript": tr})
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d (%s)", w.Code, w.Body)
		}
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if tok, _ := got["token"].(string); tok == "" {
			t.Fatalf("a tmux hello got no token: %s", w.Body)
		}
		if rg.mods.conn(me, "demo") == nil {
			t.Fatal("a tmux hello built no mod connection")
		}
		if p, _ := store.Paths(me, "thread:abc"); p != nil {
			t.Fatalf("a tmux hello recorded a T3 thread: %q", p)
		}
	})

	t.Run("share.t3-from-agent-files: a T3 hello with a transcript outside the caller's projects root records nothing", func(t *testing.T) {
		rg, store, me := t3HelloWorld(t)
		for _, tr := range []string{
			filepath.Join(rg.homeBase, me, "notes.jsonl"),
			filepath.Join(sessionio.ProjectsRoot(rg.homeBase, "someone-else"), "x", sid+".jsonl"),
			"relative/" + sid + ".jsonl",
		} {
			w := postHello(t, rg, map[string]any{"sid": sid, "t3Thread": "thread:abc", "transcript": tr})
			if w.Code != http.StatusBadRequest {
				t.Errorf("transcript %q: status = %d, want 400", tr, w.Code)
			}
		}
		for _, bad := range []map[string]any{
			{"sid": "nope", "t3Thread": "thread:abc"},
			{"sid": sid, "t3Thread": "a/b"},
		} {
			if w := postHello(t, rg, bad); w.Code != http.StatusBadRequest {
				t.Errorf("hello %v: status = %d, want 400", bad, w.Code)
			}
		}
		if p, _ := store.Paths(me, "thread:abc"); p != nil {
			t.Fatalf("recorded %q", p)
		}
	})
}
