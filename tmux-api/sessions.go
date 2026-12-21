package main

import (
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"terminal-lobby/sessionio"
)

func handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	osUser := resolveOSUser(w, r)
	if osUser == "" {
		return
	}
	// Same reason as /whoami: prevent the browser from caching the list,
	// otherwise the periodic poll never refreshes from the server's
	// (already-invalidated) cache.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	// The network this caller is on, stamped on the poll they already make so
	// "Data used" can attribute a window without a request of its own. Set
	// BEFORE the cache lookup and never stored with it: the body cache is
	// shared across one user's devices, and two devices on different networks
	// must not read each other's answer (netinfo.go).
	setNetworkHeader(w, r)
	// And whether THE BOX is stalling, on the same poll and for the same
	// reason: the sixth connection channel costs no request of its own
	// (machine.go). Set BEFORE the cache lookup for a second reason too — the
	// body is up to a poll old by the time it is served, and a verdict that
	// aged with it would be the one number on screen that lags the box it
	// describes.
	setMachineHeader(w)
	// Keeps this user's T3 threads polled while they are looking (t3.go).
	// Before the cache lookup: a cached answer is still someone asking.
	t3PollerInstance.touch(osUser)

	// ?fresh=1 is a terminal asking whether its session survived a drop. A
	// session that exits on its own invalidates nothing, so the cached body can
	// still list it, and a wrong "still there" makes the terminal reconnect
	// through `tmux new-session -A` and bring the session back. It is asked once
	// per drop, not per poll, so the fork the cache saves is not the concern.
	if r.URL.Query().Get("fresh") != "1" {
		if body, ok := sessionsCacheInstance.get(osUser); ok {
			w.Write(body)
			return
		}
	}
	body := buildSessionsBody(osUser)
	sessionsCacheInstance.put(osUser, body)
	w.Write(body)
}

// userSessions runs `tmux list-sessions` as osUser and returns the parsed,
// liveness-corrected sessions — the shared core behind both GET /sessions
// (buildSessionsBody) and the background push sender (pushsender.go), so the
// tmux read + parse + dead-state backstop live in exactly one place. Returns
// nil when tmux errors (no server / not reachable); a healthy server with no
// sessions returns a non-nil empty slice.
func userSessions(osUser string) []Session {
	sessions, _ := userSessionsAndActivity(osUser)
	return sessions
}

// userSessionsAndActivity is userSessions plus the client-activity reading the
// push sender gates on, which comes out of the same `list-clients` call. The
// two used to be separate forks a few milliseconds apart, once per subscribed
// user per tick, for two halves of one answer.
//
// The activity map is nil when tmux could not be reached or nothing is
// attached; the gate reads that as "no data" and fails open, as before.
func userSessionsAndActivity(osUser string) ([]Session, map[string]int64) {
	out, err := tmuxCmd(osUser, "list-sessions", "-F", tmuxListFmt).Output()
	if err != nil {
		return nil, nil
	}
	sessions := parseSessions(out)
	var activity map[string]int64
	// Who is DRIVING, as opposed to merely attached (Watch mode), and when each
	// session last saw a keystroke. One extra fork per list build, behind the
	// same sessionsTTL cache as the rest; a failure here just leaves every
	// session undriven, which is the safe way round — the lobby then attaches
	// read-write exactly as it did before.
	if raw, cerr := tmuxCmd(osUser, "list-clients", "-F", clientsListFmt).Output(); cerr == nil {
		clients := parseClients(raw)
		markDriven(sessions, clients)
		activity = latestActivity(clients)
		// Driven is what "last driven" is derived from, so the stamp is written
		// here, while the client list is in hand. A read-only client reaches
		// markDriven and is skipped by it, which is exactly why watching a
		// session no longer moves its clock.
		stampDrives(osUser, sessions, time.Now().Unix())
	}
	// After the stamps, and outside the client-list branch: a session that
	// reports its own activity is timed by it whether or not tmux answered
	// list-clients, and this is the list the suspend sweep reads as well.
	useReportedActivity(sessions)
	annotateViewers(osUser, sessions)
	// One /proc snapshot serves two readers: the liveness backstop (drop
	// states whose claude died without a SessionEnd hook) and the tool mark
	// (which command each session runs). A failed scan fails open — states
	// are kept as-is and tools stay empty. The snapshot is machine-global,
	// so it comes from procCacheInstance and is shared by every user looked
	// at in the same request or push tick.
	if tree, err := procCacheInstance.get(); err == nil {
		clearDeadStates(sessions, tree)
		annotateTools(sessions, tree)
		dropStalePiFields(sessions)
	} else {
		log.Printf("proc scan failed (keeping hook states as-is): %v", err)
	}
	markSuspendedClaudes(sessions)
	// A session is created with an opaque id for a name, and nobody types a
	// title any more. Claude Code's own conversation summary arrives in the pane
	// title a few seconds after the first prompt, and this is where it becomes
	// the session's title (autotitle.go). Runs AFTER clearDeadStates and
	// annotateTools, so a claude that died at launch leaves its session
	// untitled rather than taking whatever the dead pane last wrote.
	autoTitleSessions(osUser, sessions, time.Now())
	// …and the title carries the tmux NAME with it (ADR-0022), so `tmux ls` and
	// the status bar read as words. autoTitleSessions renames what it titles;
	// this catches a session titled before the rule existed, and one restored
	// under an id. Both are fixed points, so a poll with nothing to do costs a
	// comparison per session.
	backfillDerivedNames(osUser, sessions)
	return sessions, activity
}

// buildSessionsBody returns the JSON body to write on the wire for GET
// /sessions. Mirrors the historic encoder output: success → marshaled slice +
// trailing newline; tmux error → "[]" without a newline.
func buildSessionsBody(osUser string) []byte {
	own := userSessions(osUser) // nil on tmux error, non-nil (maybe empty) when healthy
	ps, perr := projectStoreInstance.load()
	ss, serr := shareStoreInstance.load()
	if perr != nil {
		log.Printf("project load for %s failed (serving without projects): %v", osUser, perr)
	}
	if serr != nil {
		log.Printf("share load for %s failed (serving without shared sessions): %v", osUser, serr)
	}

	result := make([]Session, 0, len(own))
	for i := range own {
		own[i].Owner = osUser
		if perr == nil {
			own[i].Project = projectNameOf(ps, osUser, own[i].Name)
		}
	}
	if serr == nil {
		annotateGuests(own, osUser, ss)
	}
	result = append(result, own...)

	// Foreign sessions: those owned by others that the caller may see via a
	// shared project or a direct share. Store trouble must not take the list
	// down — foreign sessions just don't appear until the stores recover.
	if perr == nil && serr == nil {
		byOwner := map[string]map[string]Session{}
		for _, r := range foreignRefsFor(osUser, ps, ss) {
			if _, ok := byOwner[r.Owner]; !ok {
				m := map[string]Session{}
				for _, s := range userSessions(r.Owner) {
					m[s.Name] = s
				}
				byOwner[r.Owner] = m
			}
			s, live := byOwner[r.Owner][r.Name]
			if !live {
				continue // only surface foreign sessions that actually exist now
			}
			s.Owner = r.Owner
			s.Access = r.Access
			s.Project = r.Project
			result = append(result, s)
		}
	}

	// The user's T3 threads, from the poller's last good result (t3.go). Never
	// a T3 call here, so a slow T3 cannot hold the list up.
	// annotateViewers above saw only tmux rows; a T3 row's link readers are
	// counted here.
	t3 := t3RowsFor(osUser)
	annotateViewers(osUser, t3)
	result = append(result, t3...)

	// Preserve the historic "tmux down and nothing to show" signal.
	if own == nil && len(result) == 0 {
		return []byte("[]")
	}
	body, err := json.Marshal(result)
	if err != nil {
		return []byte("[]")
	}
	return append(body, '\n')
}

// sessionIDRe is the shape tmux guarantees for #{session_id}. Used as the
// row's validity anchor — see parseSessions.
var sessionIDRe = regexp.MustCompile(`^\$[0-9]+$`)

// parseSessions decodes `tmux list-sessions -F tmuxListFmt` output. Short
// lines are skipped (a tmux hiccup must not 500 the list); SplitN keeps a
// pane_title containing the separator intact in the trailing field instead
// of hiding the whole session.
//
// The row is validated from two directions. session_id leads and must look
// like $N: a separator smuggled into a SESSION name (possible outside the
// API's NAME_RE) shifts every field left, and the id anchor catches that
// before anything else has to. The three numeric columns then parse strictly
// as a second line of defence. Skipping such a row beats serving a garbage
// session the UI can't act on.
//
// Unknown state values are dropped; whether the claude behind a state is
// still alive is decided later by clearDeadStates (proc.go).
func parseSessions(out []byte) []Session {
	sessions := make([]Session, 0)
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, listSep, listFields)
		if len(parts) != listFields {
			continue
		}
		if !sessionIDRe.MatchString(parts[0]) {
			continue
		}
		// Only list what a client could actually address. Every endpoint that
		// takes a session name validates it against sessionNameRe, so a name
		// this rejects can be shown but never attached, renamed, or killed —
		// a card that does nothing. Pre-warmed pool slots are named beyond the
		// 32-char limit precisely so they land here and stay out of the lobby.
		if !sessionNameRe.MatchString(parts[1]) {
			continue
		}
		attached, errA := strconv.Atoi(parts[2])
		activity, errB := strconv.ParseInt(parts[3], 10, 64)
		created, errC := strconv.ParseInt(parts[4], 10, 64)
		tmuxCreated := created
		if errA != nil || errB != nil || errC != nil {
			continue
		}
		// Parsed leniently on purpose: @last_drive renders EMPTY when unset,
		// which is every session predating the option — dropping those rows
		// would empty the sidebar on the deploy that introduced the field.
		lastDrive, _ := strconv.ParseInt(parts[5], 10, 64)
		// @tl_created is parsed leniently for the same reason and wins when it
		// is there: Created means when the session became SOMEBODY'S, not when
		// the tmux session was made. A create that claims a pre-warmed slot
		// does it with `rename-session`, which leaves #{session_created}
		// reading the slot's own age — hours for a fresh slot, days for a
		// standing one — so a claimed session would otherwise sort that far
		// down a newest-first list. tmux-user-attach stamps the option at the
		// moment of the claim; anything it did not stamp (every session that
		// predates the stamp, every cold create, every session renamed by hand)
		// renders empty here and keeps session_created.
		if claimed, err := strconv.ParseInt(parts[12], 10, 64); err == nil && claimed > 0 {
			created = claimed
		}
		state := parts[6]
		if !knownStates[state] {
			state = ""
		}
		// @tl_suspended is parsed leniently for the same reason @last_drive is:
		// an unset option renders EMPTY, which is every live session there is.
		// When it IS set it WINS over whatever the hook last wrote, because the
		// hook's state describes a claude that no longer exists — the process
		// was killed on purpose and the state it left behind is the state the
		// resume will put back (@tl_suspend_state), not the state the session
		// is in now.
		suspendedAt, _ := strconv.ParseInt(parts[suspendedColumn], 10, 64)
		// Lenient too: EMPTY until the session's Claude next sees a prompt or
		// finishes a turn, which is every session on the deploy that adds it.
		activityAt, _ := strconv.ParseInt(parts[activityColumn], 10, 64)
		if suspendedAt > 0 {
			state = stateSuspended
		}
		panePID, _ := strconv.Atoi(parts[8])
		// The grid is parsed LENIENTLY and reported as 0 when tmux says
		// anything this cannot read. A session whose window size is unknown is
		// one a watching tile renders the way it always did — full box, tmux's
		// own fill around the window — and that is a worse picture rather than
		// a broken one. Dropping the row for it would empty the sidebar on any
		// tmux that stops answering these two.
		cols, errCols := strconv.Atoi(parts[gridColsColumn])
		rows, errRows := strconv.Atoi(parts[gridRowsColumn])
		if errCols != nil || errRows != nil || cols <= 0 || rows <= 0 {
			cols, rows = 0, 0
		}
		sessions = append(sessions, Session{
			ID:           parts[0],
			Name:         parts[1],
			Attached:     attached,
			LastActivity: activity,
			LastDrive:    lastDrive,
			Created:      created,
			TmuxCreated:  tmuxCreated,
			State:        state,
			Background:   parseBackground(parts[7]),
			PanePID:      panePID,
			Command:      parts[9],
			Title:        parts[10],
			BornAs:       parts[11],
			// @tl_origin is read raw and leniently, for the same reason
			// @last_drive is: an unset option renders EMPTY, which is what
			// every session alive on the deploy that introduces it reports,
			// and rejecting the row for it would empty the sidebar. The parser
			// does not judge the value either — origin.go is the single place
			// that decides what a stamp means, so a value
			// nothing in this repo writes reaches it intact rather than being
			// quietly normalised to "" here and read as a different kind of
			// unknown.
			Origin:      parts[originColumn],
			Cols:        cols,
			Rows:        rows,
			SuspendedAt: suspendedAt,
			ActivityAt:  activityAt,
			// The pi extension's stamps, each held to the shape the extension
			// writes. An unset option renders EMPTY, which is every session that
			// is not running pi.
			PiModel:    piModelOf(parts[piModelColumn]),
			PiThinking: piThinkingOf(parts[piThinkingColumn]),
			PiLevels:   piLevelsOf(parts[piLevelsColumn]),
			Cwd:        parts[cwdColumn],
			Browser:    browserStateOf(parts[browserColumn]),
			// An unset option, or one this cannot read, is no notice at all.
			Notice: noticeOf(parts[noticeColumn]),
			Reply:  noticeOf(parts[replyColumn]),
			// Last, and addressed as last: SplitN hands the final field every
			// separator the row had left over, which is the whole of what
			// protects the columns above from a pane that prints one.
			Summary: parts[summaryColumn],
			// Lenient for the reason @last_activity is: EMPTY until the
			// person's next prompt or session-events' next rebuild.
			LastPrompt: parseEpoch(parts[lastPromptColumn]),
			PaneTitle:  parts[listFields-1],
		})
		// Read off the two fields it depends on once the record holds both,
		// so the rule stays callerOf's alone (origin.go).
		last := &sessions[len(sessions)-1]
		last.Caller = callerOf(*last)
	}
	return sessions
}

// noticeOf reads @claude_notice, leaving the zero Notice for anything
// sessionio.ParseNotice does not accept.
func noticeOf(v string) sessionio.Notice {
	n, _ := sessionio.ParseNotice(v)
	return n
}

// browserStateOf holds @tl_browser to the two values the host writes. Anything
// in the pane can set a session option, so anything else reads as no browser.
func browserStateOf(v string) string {
	if v == "live" || v == "frozen" {
		return v
	}
	return ""
}

// piModelOf, piThinkingOf and piLevelsOf hold the pi extension's pane options
// to the shapes it writes. The options are set with `tmux set-option`, which
// anything running in the pane can call, so a value is passed on only when it
// is one the lobby could itself have produced: a model reference the launch
// gate admits (piRefRe, pimodels.go), and levels from pi's seven.
func piModelOf(v string) string {
	v = strings.TrimSpace(v)
	if !piRefRe.MatchString(v) {
		return ""
	}
	return v
}

func piThinkingOf(v string) string {
	v = strings.TrimSpace(v)
	if !piThinkingLevels[v] {
		return ""
	}
	return v
}

func piLevelsOf(v string) string {
	var kept []string
	for _, level := range strings.Split(v, ",") {
		if level = strings.TrimSpace(level); piThinkingLevels[level] {
			kept = append(kept, level)
		}
	}
	return strings.Join(kept, ",")
}

// dropStalePiFields forgets the pi readings of a pane that no longer runs pi.
// The extension unsets them when pi quits, but a pi that was killed in a pane
// whose shell outlived it leaves them behind, and a model chip for a process
// that is gone would offer to switch a model nothing is running. An EMPTY
// Tool means the process scan failed, and that is not evidence either way.
func dropStalePiFields(sessions []Session) {
	for i := range sessions {
		if sessions[i].Tool == "" || sessions[i].Tool == toolPi {
			continue
		}
		sessions[i].PiModel, sessions[i].PiThinking, sessions[i].PiLevels = "", "", ""
	}
}

// parseEpoch reads a unix-second option, 0 for an unset or malformed one.
func parseEpoch(v string) int64 {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
