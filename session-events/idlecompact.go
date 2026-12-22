package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"terminal-lobby/telemetry"
)

// Idle compaction (specs/003-idle-compaction, ADR-0054). The Claude mod and the
// pi extension compact a large, quiet session shortly before its prompt cache
// expires. Neither reads machine files, so session-events hands them the
// machine-wide setting (the mod's hello reply, the pi-usage reply) and logs
// each outcome they report as a TLEVENT.

const (
	defaultIdleCompactMinTokens = 100000
	defaultPiIdleCompactAfter   = 55 * time.Minute
	// idleCompactReasonRunes caps a failure's error text in the record.
	idleCompactReasonRunes = 200
)

// idleCompactConfig is the machine-wide setting, read once at startup from
// /etc/terminal-lobby.conf and .local.conf through the unit's EnvironmentFile.
// The zero value is off, so a hub built without it never turns a harness on.
type idleCompactConfig struct {
	Enabled   bool
	MinTokens int
	PiAfter   time.Duration
}

// idleCompactConfigFrom reads the three keys session-events uses. A value that
// does not parse keeps its default and says so once, for the reason
// tmux-api's callerIdleAfterFrom does: a typo must not change behaviour
// silently.
func idleCompactConfigFrom(getenv func(string) string) idleCompactConfig {
	cfg := idleCompactConfig{Enabled: true, MinTokens: defaultIdleCompactMinTokens, PiAfter: defaultPiIdleCompactAfter}
	switch strings.ToLower(strings.TrimSpace(getenv("TL_IDLE_COMPACT"))) {
	case "off", "false", "0", "no":
		cfg.Enabled = false
	}
	if raw := strings.TrimSpace(getenv("TL_IDLE_COMPACT_MIN_TOKENS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			log.Printf("idle compaction: TL_IDLE_COMPACT_MIN_TOKENS=%q is not a positive integer; keeping %d", raw, defaultIdleCompactMinTokens)
		} else {
			cfg.MinTokens = n
		}
	}
	if raw := strings.TrimSpace(getenv("TL_PI_IDLE_COMPACT_AFTER")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			log.Printf("idle compaction: TL_PI_IDLE_COMPACT_AFTER=%q is not a positive duration; keeping %s", raw, defaultPiIdleCompactAfter)
		} else {
			cfg.PiAfter = d
		}
	}
	return cfg
}

// modIdleCompact is the "idleCompact" key of the mod's hello reply.
type modIdleCompact struct {
	Enabled   bool `json:"enabled"`
	MinTokens int  `json:"minTokens"`
}

// piIdleCompact is the "idleCompact" key of the pi-usage reply. AfterMs is the
// pi compaction delay, because the extension has no cache expiry to read.
type piIdleCompact struct {
	Enabled   bool  `json:"enabled"`
	MinTokens int   `json:"minTokens"`
	AfterMs   int64 `json:"afterMs"`
}

func (c idleCompactConfig) mod() modIdleCompact {
	return modIdleCompact{Enabled: c.Enabled, MinTokens: c.MinTokens}
}

func (c idleCompactConfig) pi() piIdleCompact {
	return piIdleCompact{Enabled: c.Enabled, MinTokens: c.MinTokens, AfterMs: c.PiAfter.Milliseconds()}
}

// idleCompactEventNames maps an outcome to its TLEVENT. Anything else is not
// an outcome.
var idleCompactEventNames = map[string]string{
	"compacted": "session.idle_compacted",
	"skipped":   "session.idle_compact_skipped",
	"failed":    "session.idle_compact_failed",
}

// idleCompactSkipReasons is the closed vocabulary of a skip. A reason outside
// it is logged as "other", so a query groups on a bounded set.
var idleCompactSkipReasons = map[string]bool{
	"below-threshold": true, "busy": true, "already-compacted": true, "short-ttl": true,
	"cache-cold": true, "vetoed": true,
}

// emitIdleCompact logs one idle-compaction outcome (compact.logs-each-run).
// tokens is the context size before compaction, 0 when unknown. A failure's
// reason is its error text on one line, at most idleCompactReasonRunes runes.
func emitIdleCompact(osUser, session, harness, outcome string, tokens int64, reason string) {
	name, ok := idleCompactEventNames[outcome]
	if !ok {
		log.Printf("idle compaction %s/%s (%s): dropped an unknown outcome %q", osUser, session, harness, outcome)
		return
	}
	if tokens < 0 {
		tokens = 0
	}
	attrs := telemetry.Attrs{"tl.session": session, "tl.harness": harness, "tl.tokens": tokens}
	switch outcome {
	case "skipped":
		if !idleCompactSkipReasons[reason] {
			reason = "other"
		}
		attrs["tl.reason"] = reason
	case "failed":
		attrs["tl.reason"] = oneLineRunes(reason, idleCompactReasonRunes)
	}
	events.Emit(name, osUser, attrs)
}

// oneLineRunes puts s on one line and keeps its first max runes.
func oneLineRunes(s string, max int) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// POST /hooks/pi-idle-compact: one idle-compaction outcome from the lobby's pi
// extension (devvm/pi-extension.js). User is checked against the calling
// account by peerOwnsClaim before this handler sees it.
type piIdleCompactBody struct {
	User        string `json:"user"`
	TmuxSession string `json:"tmux_session"`
	SessionID   string `json:"sessionId"`
	Outcome     string `json:"outcome"`
	Tokens      int64  `json:"tokens"`
	Reason      string `json:"reason"`
}

// handlePiIdleCompact logs a pi outcome and answers 204. Loopback only and
// wrapped in peerOwnsClaim in main, as /hooks/pi-usage is.
func handlePiIdleCompact() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := decodePiIdleCompactBody(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		emitIdleCompact(b.User, b.TmuxSession, "pi", b.Outcome, b.Tokens, b.Reason)
		w.WriteHeader(http.StatusNoContent)
	}
}

// decodePiIdleCompactBody reads and validates the body, with the bounds
// decodePiUsageBody uses.
func decodePiIdleCompactBody(body io.Reader) (piIdleCompactBody, error) {
	raw, err := io.ReadAll(io.LimitReader(body, hookBodyLimit))
	if err != nil {
		return piIdleCompactBody{}, errors.New("cannot read body")
	}
	var b piIdleCompactBody
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&b); err != nil {
		return piIdleCompactBody{}, errors.New("bad body (need user, tmux_session, sessionId, outcome, tokens)")
	}
	if _, err := dec.Token(); err != io.EOF {
		return piIdleCompactBody{}, errors.New("trailing data after the JSON document")
	}
	_, known := idleCompactEventNames[b.Outcome]
	switch {
	case b.User == "":
		return piIdleCompactBody{}, errors.New("bad body (need user)")
	case !tmuxSessionNameRe.MatchString(b.TmuxSession):
		return piIdleCompactBody{}, errors.New("tmux_session is not a session name")
	case !piSessionIDRe.MatchString(b.SessionID):
		return piIdleCompactBody{}, errors.New("sessionId is not a conversation id")
	case !known:
		return piIdleCompactBody{}, errors.New("outcome must be compacted, skipped or failed")
	case b.Tokens < 0:
		return piIdleCompactBody{}, errors.New("tokens cannot be negative")
	}
	return b, nil
}
