package main

import (
	"strings"

	"terminal-lobby/sessionio"
)

type Session struct {
	// ID is tmux's own session id ($0, $1, …). It survives a rename, which
	// nothing else about a session does, so a client that had this session
	// selected can follow it to its new name rather than holding a name whose
	// attach would create a fresh empty session. omitempty keeps the old wire
	// shape for consumers that predate it.
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Attached int    `json:"attached"`
	// Driven is true when at least one attached client is READ-WRITE.
	// Distinct from Attached, which counts watchers too: the lobby joins a
	// new device as a viewer only when someone is actually driving.
	Driven       bool  `json:"driven"`
	LastActivity int64 `json:"lastActivity"`
	// LastDrive is when this session was last used, and what the session list
	// shows and the suspend sweep times. For a Claude session that has reported
	// its own activity it is ActivityAt: the last prompt a person sent or the
	// last turn that finished. Otherwise it is the newest moment a READ-WRITE
	// client was attached, kept in @last_drive (lastdrive.go), seeded from
	// Created so it is never empty. NOT LastActivity — tmux bumps
	// session_activity on any attach, a read-only one included.
	LastDrive int64 `json:"lastDrive"`
	// ActivityAt is @last_activity (sessionio.OptionLastActivity), stamped by
	// the Claude hook on a person's prompt and on a finished turn; 0 until the
	// session's Claude has done either. Folded into LastDrive before anything
	// reads the list, so it is not on the wire itself.
	ActivityAt int64 `json:"-"`
	// LastPrompt is @last_prompt (sessionio.OptionLastPrompt): when the person
	// last sent the session's Claude a message, which is what the sidebar
	// shows and orders "active" by. Absent for a session nobody has prompted
	// since the option existed, and for a shell; the sidebar falls back to
	// LastDrive then. The suspend sweep never reads it.
	LastPrompt int64 `json:"lastPrompt,omitempty"`
	// AgentOwner and AgentLastTurn are agent-api's @agent_owner and
	// @agent_last_turn: the Caller that opened this conversation over HTTP and
	// the unix second agent-api last ran a turn in it. Only the suspend sweep
	// reads them, and it fills them itself (annotateCallers), so they are
	// empty on every other list and never on the wire.
	AgentOwner    string `json:"-"`
	AgentLastTurn int64  `json:"-"`
	Created       int64  `json:"created"`
	// TmuxCreated is tmux's own #{session_created}, before the claim stamp
	// above replaces it. A share is pinned to this one (Share.SessionCreated),
	// so it is what tells whether a grant belongs to the session. Not on the
	// wire.
	TmuxCreated int64 `json:"-"`
	// State of the Claude conversation inside the session: "running",
	// "awaiting", "done", or "" when no live Claude. omitempty keeps the
	// old wire shape for stateless sessions (external /sessions pollers).
	State string `json:"state,omitempty"`
	// Project the session is assigned to (global project store); "" =
	// ungrouped.
	Project string `json:"project,omitempty"`
	// Owner is the OS user whose server the session runs on. For the caller's
	// own sessions this is the caller; for a foreign session surfaced via a
	// shared project or a direct share it is the real owner. omitempty keeps
	// the old wire shape for external pollers of their own sessions.
	Owner string `json:"owner,omitempty"`
	// Access is how the CALLER may attach a foreign session: "ro" (watch) or
	// "rw" (drive-as-owner). Empty for the caller's own sessions (full control).
	Access string `json:"access,omitempty"`
	// Guests is who else this session is shared with by name (ADR-0043), on
	// the caller's OWN sessions only, so the sidebar can mark a shared row.
	// Never sent on a foreign row: a guest has no business with the owner's
	// other guests. Absent when nobody is invited.
	Guests []SessionGuest `json:"guests,omitempty"`
	// Viewers counts the people reading this session through a public link
	// right now (links_transcript.go). Absent when nobody is.
	Viewers int `json:"viewers,omitempty"`
	// Command/PaneTitle mirror the active pane's #{pane_current_command} /
	// #{pane_title} (Task 2.5): the lobby's live-command chip and the
	// attached-tab title read them. omitempty keeps the old wire shape
	// for consumers that predate the fields.
	Command   string `json:"pane_current_command,omitempty"`
	PaneTitle string `json:"pane_title,omitempty"`
	// Cwd is the active pane's #{pane_current_path}: the directory the Text
	// view's @ completion lists relative paths from. Empty for a dead pane.
	Cwd string `json:"cwd,omitempty"`
	// Browser is "live" or "frozen" while the session's agent has a session
	// browser open (@tl_browser, ADR-0035), and absent otherwise.
	Browser string `json:"browser,omitempty"`
	// Notice is the newest message the session's Claude sent with its
	// PushNotification tool (sessionio.OptionNotice), zero when it has sent
	// none. Only the push sender reads it, so it stays off the wire.
	Notice sessionio.Notice `json:"-"`
	// Reply is the reply that ended the session's last turn
	// (sessionio.OptionReply), zero when there is none. Push sender only, like
	// Notice.
	Reply sessionio.Notice `json:"-"`
	// Title is the DISPLAY TITLE a person chose — arbitrary text, up to 64
	// runes, read from the session's @title option. Distinct from PaneTitle,
	// which whatever is running in the pane sets for itself. Empty means the
	// session has no title and its name is what gets shown, which is where
	// every session that predates the feature sits.
	Title string `json:"title,omitempty"`
	// Summary is the lobby mod's one-line summary of the conversation
	// (sessionio.OptionSummary), which the auto-title rule adopts when the
	// pane title carries none. Server only: what reaches a browser is the
	// Title it becomes.
	Summary string `json:"-"`
	// BornAs is the minted id this session was created with
	// (sessionio.OptionBornAs): stamped at creation by tmux-user-attach, or at
	// the first rename for a session older than that. The lobby keys a
	// session's terminal and card by it, so the rename ADR-0022 makes seconds
	// after creation changes a label and not which terminal is which; and a
	// browser holding the id it minted finds the session by it after the
	// rename. Empty for a session someone named by hand.
	BornAs string `json:"bornAs,omitempty"`
	// Tool is WHICH command the session runs — "claude", "codex", "pi" or
	// "shell" — resolved from the pane's process tree (proc.go), never from
	// Command: the agents launch through non-exec wrapper scripts or login
	// shells, so the pane's foreground pgroup leader is a shell while the agent
	// runs underneath.
	// The lobby renders it as a brand mark beside the state dot. Empty when
	// the /proc scan failed (no mark) — omitempty keeps the old wire shape.
	Tool string `json:"tool,omitempty"`
	// Background is the session's OUTSTANDING WORK, counted by kind. Present
	// only when there is some, so a session that backgrounded nothing serves
	// the object it always did.
	//
	// It is what stops State reading "done" the moment the main turn ends: a
	// background agent or a workflow keeps producing output long after Stop
	// fires, and the session will speak again with nobody prompting it. State
	// stays "running" for as long as this is non-nil, which every consumer of
	// State already handles.
	//
	// A background SHELL is not counted here and does not hold the state
	// (Viktor, 2026-09-20). The hook script stopped recording one, which is
	// where the decision and its reasoning live.
	Background *Background `json:"bg,omitempty"`
	// Origin is WHO made this session, read from @tl_origin. Four states:
	// "user" when the lobby's own create path made it, "test" when a harness
	// stamped it, a Caller's name when agent-api made it for that Caller, and
	// EMPTY when nobody said.
	//
	// Empty is not a synonym for "user", and that is the inversion the whole
	// feature rests on. Before the lobby's create path started stamping, an
	// absent option meant nothing at all — every session on the box had one.
	// After it, absence means the session came from somewhere that is not the
	// lobby: a hand-run `tmux new`, a script that is not in this repo, or
	// something written after this was. Measured on 2026-09-06, three of the
	// four machine-made sessions in the list were exactly that. So empty reads
	// as system, and the predicates in origin.go are the one place that
	// decides it — never a comparison written out at a call site.
	//
	// omitempty keeps the old wire shape for consumers that predate the field,
	// and it means the unstamped state arrives at the frontend as an absent key
	// rather than as "".
	Origin string `json:"origin,omitempty"`
	// Caller is the Caller that made this session (callerOf, origin.go), and
	// empty for every session no Caller made. It is Origin read through the
	// one rule that says which origins are Callers, sent beside the raw value
	// so the sidebar files a session under its Caller's group without a copy
	// of that rule of its own. omitempty for the reason Origin has it.
	Caller string `json:"caller,omitempty"`
	// Cols and Rows are the session's GRID: the size of its tmux window, as
	// #{window_width} and #{window_height} report it for the session's current
	// window. Zero when tmux gave a size this could not read, which reads as
	// "no opinion" — never as a real size.
	//
	// WHO NEEDS THEM. A tile that is WATCHING declines to claim the grid, so
	// nothing it knows about its own box says anything about the session it is
	// showing. Without these two the watcher's terminal is whatever size its
	// rectangle allows, tmux draws the smaller pinned window into a corner of
	// it and fills the rest with its own dots, and the reader gets a border and
	// a field of dots instead of dead space. With them the watching tile
	// renders the session at the size its drivers gave it, centred.
	//
	// The number moves when the drivers move it, so it rides the session poll
	// rather than being read once at attach: a watcher follows a desktop
	// resizing its window within a poll.
	//
	// omitempty keeps the old wire shape for consumers that predate the fields.
	Cols int `json:"cols,omitempty"`
	Rows int `json:"rows,omitempty"`
	// SuspendedAt is the unix second this session was suspended: its claude
	// killed to reclaim the ~800 MB a session tree holds, its tmux session and
	// frozen pane kept, and the conversation one click from coming back
	// (suspend.go). Absent means live, and its PRESENCE is what forces State to
	// "suspended" — the two are one fact, read from @tl_suspended.
	//
	// omitempty keeps the old wire shape for the overwhelming majority of
	// sessions, which are live, and for consumers that predate the field.
	SuspendedAt int64 `json:"suspendedAt,omitempty"`
	// PiModel, PiThinking and PiLevels are what a pi session is on, as the
	// lobby's pi extension stamped them on the pane (sessionio.OptionPiModel):
	// the model as provider/id, the thinking level, and the comma-separated
	// levels that model supports, which is what the in-session picker offers.
	// The session's running/done state is not here; it is State, stamped by the
	// same extension through the same script Claude's hooks use.
	//
	// Values outside the shapes the extension writes are dropped at parse, and
	// all three go once the process tree says the pane runs something other
	// than pi (dropStalePiFields). omitempty keeps every other session's wire
	// shape exactly as it was.
	PiModel    string `json:"piModel,omitempty"`
	PiThinking string `json:"piThinking,omitempty"`
	PiLevels   string `json:"piLevels,omitempty"`
	// PanePID is the session's active-pane process — internal input to
	// the claude-liveness backstop (proc.go), never serialized.
	PanePID int `json:"-"`
	// Backend is "t3" on a row that is a thread in the user's own T3 server
	// rather than a tmux session (t3.go), and absent on every tmux row. A T3
	// row's Name is a lobby alias; T3ThreadID is the thread it stands for,
	// URL opens it in T3's web client on the user's host, and AppURL in the
	// T3 app. All four are omitempty, so a tmux row's wire shape is unchanged.
	Backend    string `json:"backend,omitempty"`
	T3ThreadID string `json:"t3ThreadId,omitempty"`
	URL        string `json:"url,omitempty"`
	AppURL     string `json:"appUrl,omitempty"`
	// T3 is what the T3 mode frames (specs/002-t3-mode): set only on the
	// caller's own T3 rows, which are the only T3 rows a list ever carries,
	// so a shared or foreign row never names a T3 host (mode.owner-only).
	T3 *T3Row `json:"t3,omitempty"`
}

// T3Row is a T3 row's frame for the T3 mode.
type T3Row struct {
	// URL is the thread's deep link on the owner's T3 host (mode.deep-link).
	URL string `json:"url,omitempty"`
	// Stale is set while the owner's T3 does not answer, and the row is the
	// last state it gave (list.kept-while-t3-down).
	Stale bool `json:"stale"`
}

// Background counts what a session is waiting on, by kind, so the sidebar can
// tell a handful of subagents from a 30-minute workflow rather than showing one
// undifferentiated number.
//
// There is no commands count. A `commands` key was on the wire until
// 2026-09-20; a consumer that still reads it now finds it absent, which the
// omitempty shape already meant "none of those".
type Background struct {
	Agents    int `json:"agents,omitempty"`
	Workflows int `json:"workflows,omitempty"`
}

// parseBackground reads the hook's `<kind>:<id>` tokens (sessionio.OptionBackground).
// nil means nothing is outstanding, which is the overwhelmingly common case and
// the one the wire shape is optimised for.
//
// `a` and `t` both count as agents. They are separate kinds to the hook because
// it tracks them by different keys — a background subagent by the harness's task
// id, a teammate by its name — but a person reading the sidebar wants one word
// for both, and "2 agents" is that word.
//
// A token whose kind this does not know counts as nothing. The hook validates
// every id before writing it, so an unrecognised shape came from somewhere else,
// and treating it as work would hold the session at "running" with no event able
// to retire it.
//
// `b`, a background shell, is one of those unknown kinds since 2026-09-20. The
// hook no longer writes one, and a session still carrying a `b:` token from
// before the change reads as owing nothing rather than staying at "running"
// until its next Stop rebuilds the set.
func parseBackground(tokens string) *Background {
	var b Background
	for _, tok := range strings.Fields(tokens) {
		kind, id, ok := strings.Cut(tok, ":")
		if !ok || id == "" {
			continue
		}
		switch kind {
		case "a", "t":
			b.Agents++
		case "w":
			b.Workflows++
		}
	}
	if b == (Background{}) {
		return nil
	}
	return &b
}

// Claude state values as stamped into @claude_state by the hook script.
const (
	stateRunning  = "running"
	stateAwaiting = "awaiting"
	stateDone     = "done"
	// stateSuspended is the one state NO hook writes. It is derived from
	// @tl_suspended by parseSessions, because a suspended session has no claude
	// left to stamp anything — which is also why clearDeadStates has to know
	// about it (proc.go): a session with no claude under its pane is exactly
	// what a suspended one looks like.
	stateSuspended = "suspended"
)

var knownStates = map[string]bool{
	stateRunning: true, stateAwaiting: true, stateDone: true, stateSuspended: true,
}

// hookStates is the subset a STAMP may carry: the three the hook script writes,
// and so the three a person correcting a wrong dot may write too
// (session_state.go). Suspended is absent because nothing stamps it — it is
// derived from @tl_suspended, and a stamp of it would be overruled by the very
// next list.
var hookStates = map[string]bool{
	stateRunning: true, stateAwaiting: true, stateDone: true,
}
