package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionsCache_HitWithinTTL(t *testing.T) {
	now := time.Date(2026, 5, 26, 2, 0, 0, 0, time.UTC)
	c := newTestCache(2*time.Second, &now)
	c.put("bob", []byte(`[{"name":"main"}]`))

	body, ok := c.get("bob")
	if !ok {
		t.Fatal("expected hit immediately after put")
	}
	if string(body) != `[{"name":"main"}]` {
		t.Fatalf("body mismatch: %q", body)
	}
}

func TestSessionsCache_ExpiresAfterTTL(t *testing.T) {
	now := time.Date(2026, 5, 26, 2, 0, 0, 0, time.UTC)
	c := newTestCache(2*time.Second, &now)
	c.put("bob", []byte("[]"))

	if _, ok := c.get("bob"); !ok {
		t.Fatal("expected hit at t=0")
	}
	now = now.Add(1900 * time.Millisecond)
	if _, ok := c.get("bob"); !ok {
		t.Fatal("expected hit at t=1.9s (still inside 2s TTL)")
	}
	now = now.Add(200 * time.Millisecond) // total 2.1s since put
	if _, ok := c.get("bob"); ok {
		t.Fatal("expected miss at t=2.1s (past 2s TTL)")
	}
}

func TestSessionsCache_InvalidateRemovesEntry(t *testing.T) {
	now := time.Date(2026, 5, 26, 2, 0, 0, 0, time.UTC)
	c := newTestCache(2*time.Second, &now)
	c.put("bob", []byte("[]"))
	c.invalidate("bob")
	if _, ok := c.get("bob"); ok {
		t.Fatal("expected miss after invalidate")
	}
}

func TestSessionsCache_KeyedByUser(t *testing.T) {
	now := time.Date(2026, 5, 26, 2, 0, 0, 0, time.UTC)
	c := newTestCache(2*time.Second, &now)
	c.put("bob", []byte(`["bob"]`))
	c.put("wizard", []byte(`["wizard"]`))

	if body, ok := c.get("bob"); !ok || string(body) != `["bob"]` {
		t.Fatalf("bob entry corrupted: ok=%v body=%q", ok, body)
	}
	if body, ok := c.get("wizard"); !ok || string(body) != `["wizard"]` {
		t.Fatalf("wizard entry corrupted: ok=%v body=%q", ok, body)
	}
}

func TestSessionsCache_PutOverwrites(t *testing.T) {
	now := time.Date(2026, 5, 26, 2, 0, 0, 0, time.UTC)
	c := newTestCache(2*time.Second, &now)
	c.put("bob", []byte(`["v1"]`))
	c.put("bob", []byte(`["v2"]`))
	if body, _ := c.get("bob"); string(body) != `["v2"]` {
		t.Fatalf("expected v2 after overwrite, got %q", body)
	}
}

// newTestCache builds a cache whose clock follows a caller-controlled
// time.Time pointer. Tests advance time by reassigning the pointer's value.
func newTestCache(ttl time.Duration, now *time.Time) *sessionsCache {
	c := newSessionsCache(ttl)
	c.now = func() time.Time { return *now }
	return c
}

// A terminal asking whether its session survived a drop must not read a list
// from before the session ended: a session that exits on its own clears no
// cache, and a stale "still there" sends the terminal back through
// `tmux new-session -A`, which brings the session back as an empty shell.
func TestSessionsFreshSkipsTheCachedBody(t *testing.T) {
	me, _ := twoLocalUsers(t)
	withUserMap(t, "wiz="+me)
	stale := `[{"name":"ended-a-moment-ago"}]`
	sessionsCacheInstance.put(me, []byte(stale))
	t.Cleanup(func() { sessionsCacheInstance.invalidate(me) })

	get := func(target string) string {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set(authHeader, "wiz")
		rec := httptest.NewRecorder()
		handleSessions(rec, r)
		return rec.Body.String()
	}

	if got := get("/sessions"); got != stale {
		t.Fatalf("plain poll = %q, want the cached body", got)
	}
	if got := get("/sessions?fresh=1"); got == stale {
		t.Fatal("fresh=1 served the cached body")
	}
	if got, _ := sessionsCacheInstance.get(me); string(got) == stale {
		t.Fatal("fresh=1 left the stale body in the cache for the next poll")
	}
}
