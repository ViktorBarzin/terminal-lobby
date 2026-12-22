package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"terminal-lobby/sessionio"
)

// Idle compaction (specs/003-idle-compaction): session-events hands the
// machine-wide setting to the Claude mod and the pi extension, and logs every
// outcome they report as a TLEVENT.

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestIdleCompactConfigFromEnv(t *testing.T) {
	t.Run("compact.off-switch: unset keys give on, 100000 tokens and 55m", func(t *testing.T) {
		got := idleCompactConfigFrom(envOf(nil))
		want := idleCompactConfig{Enabled: true, MinTokens: 100000, PiAfter: 55 * time.Minute}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("compact.off-switch: off, false, 0 and no turn it off in any case and spacing", func(t *testing.T) {
		for _, v := range []string{"off", "OFF", " false ", "0", "No"} {
			if idleCompactConfigFrom(envOf(map[string]string{"TL_IDLE_COMPACT": v})).Enabled {
				t.Errorf("TL_IDLE_COMPACT=%q left idle compaction on", v)
			}
		}
	})
	t.Run("compact.off-switch: every other value leaves it on", func(t *testing.T) {
		for _, v := range []string{"", "on", "true", "1", "yes", "offf", "disabled"} {
			if !idleCompactConfigFrom(envOf(map[string]string{"TL_IDLE_COMPACT": v})).Enabled {
				t.Errorf("TL_IDLE_COMPACT=%q turned idle compaction off", v)
			}
		}
	})
	t.Run("compact.when-idle-and-large: TL_IDLE_COMPACT_MIN_TOKENS takes a positive integer and keeps the default otherwise", func(t *testing.T) {
		for v, want := range map[string]int{
			"50000": 50000, " 250000 ": 250000, "abc": 100000, "-5": 100000, "0": 100000, "1.5": 100000, "1e5": 100000,
		} {
			if got := idleCompactConfigFrom(envOf(map[string]string{"TL_IDLE_COMPACT_MIN_TOKENS": v})).MinTokens; got != want {
				t.Errorf("TL_IDLE_COMPACT_MIN_TOKENS=%q gave %d, want %d", v, got, want)
			}
		}
	})
	t.Run("compact.before-cache-expires: TL_PI_IDLE_COMPACT_AFTER takes a positive duration and keeps 55m otherwise", func(t *testing.T) {
		for v, want := range map[string]time.Duration{
			"30m": 30 * time.Minute, " 1h ": time.Hour, "soon": 55 * time.Minute, "-1m": 55 * time.Minute, "0": 55 * time.Minute, "55": 55 * time.Minute,
		} {
			if got := idleCompactConfigFrom(envOf(map[string]string{"TL_PI_IDLE_COMPACT_AFTER": v})).PiAfter; got != want {
				t.Errorf("TL_PI_IDLE_COMPACT_AFTER=%q gave %s, want %s", v, got, want)
			}
		}
	})
}

func TestEmitIdleCompact(t *testing.T) {
	t.Run("compact.logs-each-run: a compaction is session.idle_compacted with the session, harness and tokens and no reason", func(t *testing.T) {
		sink := captureEvents(t)
		emitIdleCompact("emo", "ha-updates", "claude", "compacted", 152000, "ignored")
		got := sink.only(t, "session.idle_compacted")
		if got["tl.session"] != "ha-updates" || got["tl.harness"] != "claude" || got["tl.tokens"] != float64(152000) {
			t.Fatalf("attrs = %v", got)
		}
		if _, ok := got["tl.reason"]; ok {
			t.Fatalf("a compaction carries a reason: %v", got)
		}
	})
	t.Run("compact.logs-each-run: a skip carries its reason from the closed vocabulary", func(t *testing.T) {
		for _, reason := range []string{"below-threshold", "busy", "already-compacted", "short-ttl", "cache-cold", "vetoed"} {
			sink := captureEvents(t)
			emitIdleCompact("wizard", "k7m2q9x4tpz3", "pi", "skipped", 64000, reason)
			if got := sink.only(t, "session.idle_compact_skipped"); got["tl.reason"] != reason || got["tl.harness"] != "pi" {
				t.Errorf("reason %q logged as %v", reason, got)
			}
		}
	})
	t.Run("compact.logs-each-run: a skip reason outside the vocabulary is logged as other", func(t *testing.T) {
		for _, reason := range []string{"the moon was full", "draft", "menu"} {
			sink := captureEvents(t)
			emitIdleCompact("wizard", "demo", "claude", "skipped", 0, reason)
			if got := sink.only(t, "session.idle_compact_skipped"); got["tl.reason"] != "other" {
				t.Errorf("reason %q: tl.reason = %v, want other", reason, got["tl.reason"])
			}
		}
	})
	t.Run("compact.logs-each-run: a failure's text has no newlines and at most 200 runes", func(t *testing.T) {
		sink := captureEvents(t)
		long := "compact failed:\nrate limited\r\n" + strings.Repeat("é", 400)
		emitIdleCompact("wizard", "demo", "claude", "failed", 180000, long)
		got := sink.only(t, "session.idle_compact_failed")
		reason, _ := got["tl.reason"].(string)
		if strings.ContainsAny(reason, "\r\n") {
			t.Errorf("reason keeps a line break: %q", reason)
		}
		if n := utf8.RuneCountInString(reason); n != 200 {
			t.Errorf("reason is %d runes, want 200", n)
		}
		if !strings.HasPrefix(reason, "compact failed: rate limited") {
			t.Errorf("reason = %q", reason)
		}
		if got["tl.tokens"] != float64(180000) {
			t.Errorf("tl.tokens = %v", got["tl.tokens"])
		}
	})
	t.Run("compact.logs-each-run: an unknown outcome is dropped", func(t *testing.T) {
		sink := captureEvents(t)
		emitIdleCompact("wizard", "demo", "claude", "exploded", 1, "")
		if n := len(sink.snapshot()); n != 0 {
			t.Fatalf("an unknown outcome emitted %d records", n)
		}
	})
	t.Run("compact.logs-each-run: a negative context size is logged as unknown", func(t *testing.T) {
		sink := captureEvents(t)
		emitIdleCompact("wizard", "demo", "pi", "skipped", -3, "busy")
		if got := sink.only(t, "session.idle_compact_skipped"); got["tl.tokens"] != float64(0) {
			t.Fatalf("tl.tokens = %v, want 0", got["tl.tokens"])
		}
	})
}

// The mod hears the setting in its hello reply. A reply without the key means
// off, so the zero config a test hub starts with is off too.
func TestModHelloCarriesIdleCompact(t *testing.T) {
	const sid = "3f2a9c1e-7b4d-4e8a-9f10-2c6d8e4b1a07"
	for _, tc := range []struct {
		name string
		cfg  idleCompactConfig
		want string
	}{
		{"compact.off-switch: on, with the threshold", idleCompactConfig{Enabled: true, MinTokens: 120000, PiAfter: time.Hour}, `{"enabled":true,"minTokens":120000}`},
		{"compact.off-switch: off", idleCompactConfig{Enabled: false, MinTokens: 100000, PiAfter: time.Hour}, `{"enabled":false,"minTokens":100000}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rg, _, _ := t3HelloWorld(t)
			rg.mods.idleCompact = tc.cfg
			w := postHello(t, rg, map[string]any{"sid": sid, "session": "demo", "pane": "%3"})
			if w.Code != http.StatusOK {
				t.Fatalf("code %d (%s)", w.Code, w.Body.String())
			}
			var got struct {
				Token       string          `json:"token"`
				IdleCompact json.RawMessage `json:"idleCompact"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Token == "" || string(got.IdleCompact) != tc.want {
				t.Fatalf("reply %s, want a token and idleCompact %s", w.Body.String(), tc.want)
			}
		})
	}
	t.Run("compact.skips-others: the T3 hello reply does not change", func(t *testing.T) {
		rg, _, _ := t3HelloWorld(t)
		rg.mods.idleCompact = idleCompactConfig{Enabled: true, MinTokens: 100000, PiAfter: time.Hour}
		w := postHello(t, rg, map[string]any{"sid": sid, "t3Thread": "thread:abc"})
		if got := strings.TrimSpace(w.Body.String()); got != `{"t3":true}` {
			t.Fatalf("T3 reply = %s", got)
		}
	})
}

func idleCompactEvent(outcome string, tokens int64, reason string) sessionio.ModEvent {
	return sessionio.ModEvent{Type: sessionio.ModIdleCompactEvent, T: 1790900000000, Outcome: outcome, Tokens: tokens, Reason: reason}
}

func TestModIdleCompactEvent(t *testing.T) {
	t.Run("compact.harnesses: the mod's outcome is logged as claude for its session and never reaches the log", func(t *testing.T) {
		sink := captureEvents(t)
		rg, _ := newTestRegistry(t, "wizard/demo")
		rg.mods.hello("wizard", modHello{SID: "sid1", Session: "demo", Pane: "%3"})
		c := rg.mods.conn("wizard", "demo")
		before := len(c.ls.fs.Replay(0))

		c.apply([]sessionio.ModEvent{idleCompactEvent("skipped", 152000, "below-threshold")})

		got := sink.only(t, "session.idle_compact_skipped")
		want := map[string]any{"tl.session": "demo", "tl.harness": "claude", "tl.tokens": float64(152000), "tl.reason": "below-threshold"}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s = %v, want %v (all: %v)", k, got[k], v, got)
			}
		}
		if after := len(c.ls.fs.Replay(0)); after != before {
			t.Fatalf("the outcome reached the log: %d events, was %d", after, before)
		}
	})
	t.Run("compact.logs-each-run: a resent batch logs its outcome once", func(t *testing.T) {
		sink := captureEvents(t)
		rg, _ := newTestRegistry(t, "wizard/demo")
		rg.mods.hello("wizard", modHello{SID: "sid1", Session: "demo", Pane: "%3"})
		c := rg.mods.conn("wizard", "demo")
		ev := idleCompactEvent("compacted", 152000, "")
		c.apply([]sessionio.ModEvent{ev})
		c.apply([]sessionio.ModEvent{ev})
		later := ev
		later.T += 60_000
		c.apply([]sessionio.ModEvent{later})
		if n := countOf(sink.names(t), "session.idle_compacted"); n != 2 {
			t.Fatalf("%d session.idle_compacted, want 2", n)
		}
	})
	t.Run("compact.logs-each-run: a Claude that does not hold its session still has its outcome logged", func(t *testing.T) {
		sink := captureEvents(t)
		rg, _ := writableRegistry(t, nil)
		now := time.Now()
		rg.mods.now = func() time.Time { return now }
		rg.mods.hello("wizard", modHello{SID: "sid1", Session: "demo", Pane: "%3"})
		second, _ := rg.mods.hello("wizard", modHello{SID: "sid2", Session: "demo", Pane: "%4"})
		rg.mods.byTokenOf(second).apply([]sessionio.ModEvent{idleCompactEvent("failed", 120000, "boom")})
		got := sink.only(t, "session.idle_compact_failed")
		if got["tl.session"] != "demo" || got["tl.reason"] != "boom" {
			t.Fatalf("attrs = %v", got)
		}
	})
}

// POST /hooks/pi-usage answers with the setting the pi extension follows.
func TestPiUsageReplyCarriesIdleCompact(t *testing.T) {
	t.Run("compact.off-switch: the reply is 200 with enabled, minTokens and afterMs", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/hooks/pi-usage", strings.NewReader(piReading))
		r.RemoteAddr = "127.0.0.1:5000"
		cfg := idleCompactConfig{Enabled: true, MinTokens: 110000, PiAfter: 55 * time.Minute}
		localhostOnly(handlePiUsage(&memRecorder{}, cfg))(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("code %d, want 200 (%s)", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		if got, want := strings.TrimSpace(w.Body.String()), `{"idleCompact":{"enabled":true,"minTokens":110000,"afterMs":3300000}}`; got != want {
			t.Fatalf("reply %s, want %s", got, want)
		}
	})
	t.Run("compact.off-switch: off says enabled false", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/hooks/pi-usage", strings.NewReader(piReading))
		r.RemoteAddr = "127.0.0.1:5000"
		localhostOnly(handlePiUsage(&memRecorder{}, idleCompactConfig{MinTokens: 100000, PiAfter: time.Hour}))(w, r)
		if got, want := strings.TrimSpace(w.Body.String()), `{"idleCompact":{"enabled":false,"minTokens":100000,"afterMs":3600000}}`; got != want {
			t.Fatalf("reply %s, want %s", got, want)
		}
	})
	// The idle timer reads the setting with the totals it last posted. Recording
	// them again would move the spend row's last activity to the timer's fire,
	// 55 minutes after the session's real last turn.
	t.Run("compact.off-switch: a settingOnly post answers the setting and records no reading", func(t *testing.T) {
		rec := &memRecorder{}
		body := strings.Replace(piReading, `{"user"`, `{"settingOnly":true,"user"`, 1)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/hooks/pi-usage", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:5000"
		cfg := idleCompactConfig{Enabled: true, MinTokens: 100000, PiAfter: 55 * time.Minute}
		localhostOnly(handlePiUsage(rec, cfg))(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("code %d, want 200 (%s)", w.Code, w.Body.String())
		}
		if got, want := strings.TrimSpace(w.Body.String()), `{"idleCompact":{"enabled":true,"minTokens":100000,"afterMs":3300000}}`; got != want {
			t.Fatalf("reply %s, want %s", got, want)
		}
		if len(rec.got) != 0 {
			t.Fatalf("a settingOnly post recorded %d readings, want 0", len(rec.got))
		}
	})
	t.Run("compact.off-switch: a settingOnly post is validated like any other", func(t *testing.T) {
		rec := &memRecorder{}
		body := strings.Replace(piReading, `{"user":"wizard"`, `{"settingOnly":true,"user":""`, 1)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/hooks/pi-usage", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:5000"
		localhostOnly(handlePiUsage(rec, idleCompactConfig{Enabled: true, MinTokens: 1, PiAfter: time.Hour}))(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("code %d, want 400 (%s)", w.Code, w.Body.String())
		}
	})
}

const piOutcome = `{"user":"wizard","tmux_session":"k7m2q9x4tpz3","sessionId":"0199a2f4-7c1e-7b3a-9d2e-3f4a5b6c7d8e",` +
	`"outcome":"skipped","tokens":64000,"reason":"below-threshold"}`

func postPiIdleCompact(remote, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/hooks/pi-idle-compact", strings.NewReader(body))
	r.RemoteAddr = remote
	localhostOnly(handlePiIdleCompact())(w, r)
	return w
}

func TestPiIdleCompactRoute(t *testing.T) {
	t.Run("compact.harnesses: a pi outcome is logged as pi for its session and answered 204", func(t *testing.T) {
		sink := captureEvents(t)
		if w := postPiIdleCompact("127.0.0.1:5000", piOutcome); w.Code != http.StatusNoContent {
			t.Fatalf("code %d, want 204 (%s)", w.Code, w.Body.String())
		}
		got := sink.only(t, "session.idle_compact_skipped")
		want := map[string]any{"tl.session": "k7m2q9x4tpz3", "tl.harness": "pi", "tl.tokens": float64(64000), "tl.reason": "below-threshold"}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s = %v, want %v (all: %v)", k, got[k], v, got)
			}
		}
	})
	t.Run("compact.logs-each-run: a compaction with no reason is logged", func(t *testing.T) {
		sink := captureEvents(t)
		body := strings.Replace(strings.Replace(piOutcome, `"skipped"`, `"compacted"`, 1), `,"reason":"below-threshold"`, ``, 1)
		if w := postPiIdleCompact("127.0.0.1:5000", body); w.Code != http.StatusNoContent {
			t.Fatalf("code %d (%s)", w.Code, w.Body.String())
		}
		sink.only(t, "session.idle_compacted")
	})
	t.Run("compact.harnesses: the route is loopback only", func(t *testing.T) {
		sink := captureEvents(t)
		if w := postPiIdleCompact("192.168.1.40:5000", piOutcome); w.Code != http.StatusForbidden {
			t.Fatalf("code %d, want 403", w.Code)
		}
		if n := len(sink.snapshot()); n != 0 {
			t.Fatalf("a refused request emitted %d records", n)
		}
	})
	for name, body := range map[string]string{
		"not json":         `{"user":"wizard",`,
		"trailing data":    piOutcome + ` {}`,
		"no user":          strings.Replace(piOutcome, `"user":"wizard",`, ``, 1),
		"odd session id":   strings.Replace(piOutcome, `0199a2f4-7c1e-7b3a-9d2e-3f4a5b6c7d8e`, `../../etc`, 1),
		"bad tmux session": strings.Replace(piOutcome, `k7m2q9x4tpz3`, `a b`, 1),
		"unknown outcome":  strings.Replace(piOutcome, `"skipped"`, `"exploded"`, 1),
		"negative tokens":  strings.Replace(piOutcome, `64000`, `-1`, 1),
	} {
		t.Run("compact.logs-each-run: refuses "+name, func(t *testing.T) {
			sink := captureEvents(t)
			if w := postPiIdleCompact("127.0.0.1:5000", body); w.Code != http.StatusBadRequest {
				t.Fatalf("code %d, want 400 (%s)", w.Code, w.Body.String())
			}
			if n := len(sink.snapshot()); n != 0 {
				t.Fatalf("a refused body emitted %d records", n)
			}
		})
	}
	t.Run("compact.harnesses: main.go registers the route behind localhostOnly and peerOwnsClaim", func(t *testing.T) {
		raw, err := os.ReadFile("main.go")
		if err != nil {
			t.Fatal(err)
		}
		line := ""
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.Contains(l, `"POST /hooks/pi-idle-compact"`) {
				line = l
				break
			}
		}
		for _, want := range []string{"localhostOnly(", "peerOwnsClaim(", "handlePiIdleCompact()"} {
			if !strings.Contains(line, want) {
				t.Errorf("POST /hooks/pi-idle-compact lacks %s: %q", want, line)
			}
		}
		if !strings.Contains(string(raw), "idleCompactConfigFrom(os.Getenv)") {
			t.Error("main does not read the idle-compaction setting from the environment")
		}
	})
}

// The mod marks its own idle compaction on the level (idleCompacting).
// tmux-api reads running then done as a finished turn and pushes it, and the
// sidebar would show the session working, so that compaction leaves the state
// stamp alone however long ago the turn ended. Any other compaction, a
// person's /compact or Claude's own, still reads running (L-F10).
func TestIdleCompactionLeavesTheStateStamp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		idle  bool
		quiet time.Duration
		want  string
	}{
		{"compact.silent: the mod's idle compaction stays done", true, 55 * time.Minute, sessionio.StateDone},
		{"compact.silent: the mod's idle compaction 35 min after a late turn end stays done", true, 35 * time.Minute, sessionio.StateDone},
		{"compact.silent: a person's /compact after a long quiet spell still reads running", false, 55 * time.Minute, sessionio.StateRunning},
		{"compact.silent: a /compact soon after a turn still reads running", false, 2 * time.Minute, sessionio.StateRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compacting := sessionio.ModEvent{Type: sessionio.ModLevelEvent, Compacting: true, IdleCompacting: tc.idle}
			ended := sessionio.ModEvent{Type: sessionio.ModLevelEvent}
			rg, opts := writableRegistry(t, nil)
			rg.mods.idleCompact = idleCompactConfig{Enabled: true, MinTokens: 100000, PiAfter: time.Hour}
			now := time.Unix(1790900000, 0)
			rg.mods.now = func() time.Time { return now }
			rg.mods.hello("wizard", modHello{SID: "sid1", Session: "demo", Pane: "%3", Mod: "0.9.0", Instance: "i1"})
			c := rg.mods.conn("wizard", "demo")
			c.apply([]sessionio.ModEvent{idleHistory(), promptRow(),
				{Type: sessionio.ModTurnEndEvent, T: now.UnixMilli(), Answer: "the answer"}, ended})
			state := func() string {
				v, _ := opts.Option("wizard", "demo", sessionio.OptionState)
				return v
			}
			if got := state(); got != sessionio.StateDone {
				t.Fatalf("after the turn state = %q, want done", got)
			}
			now = now.Add(tc.quiet)
			c.apply([]sessionio.ModEvent{compacting})
			if got := state(); got != tc.want {
				t.Fatalf("while compacting state = %q, want %q", got, tc.want)
			}
			// A level mid-compaction (an agent list moved) changes nothing.
			now = now.Add(30 * time.Second)
			c.apply([]sessionio.ModEvent{compacting})
			if got := state(); got != tc.want {
				t.Fatalf("on a second compacting level state = %q, want %q", got, tc.want)
			}
			c.apply([]sessionio.ModEvent{ended})
			if got := state(); got != sessionio.StateDone {
				t.Fatalf("after the compaction state = %q, want done", got)
			}
		})
	}
}
