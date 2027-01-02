package main

import (
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strings"
	"time"

	"terminal-lobby/authuser"
	"terminal-lobby/sessionio"
	"terminal-lobby/telemetry"
)

const (
	// Loopback by default: with no config file present, the identity header
	// is all that authenticates a request, so the port must not be on the
	// network until an operator says so (TL-3).
	listenAddr     = "127.0.0.1:7684"
	restoreWrapper = "/usr/local/bin/tmux-restore-user"
	// @claude_state is stamped by the claude-tmux-state hook script
	// (ADR-0001). pane_pid feeds the liveness backstop (proc.go): state
	// survives only while a claude process is alive under the pane —
	// catches a claude killed without firing SessionEnd. pane_current_
	// command + pane_title (Task 2.5, live-command chip) come for free
	// the same way — tmux tracks both natively, zero polling. All four
	// pane_* fields resolve against the session's active pane, matching
	// the one-claude-per-session usage pattern.
	//
	// @title is the DISPLAY TITLE a person chose (session-titles design,
	// 2026-08-16) — arbitrary text, stored on the session exactly as
	// @claude_state is, so it costs no extra call here and a guest attaching
	// a shared session reads the same title its owner set.
	//
	// The separator is TAB, not '|'. TWO fields now carry arbitrary text —
	// pane_title, which applications set freely via OSC 2, and @title — and
	// only one field can be last, which is all '|' ever protected.
	//
	// Tab rather than a unit separator, measured on tmux 3.4: tmux ESCAPES
	// non-printable bytes on output, in the format literal and inside values
	// alike, so a \x1f separator comes back as the four characters \037 — and
	// so does a \x1f inside a value, leaving the two indistinguishable. Tab
	// passes through raw on both sides.
	//
	// What makes tab safe is the same argument that made '|' safe for one
	// field, now good for two: a title cannot contain one, because CleanTitle
	// strips every control character before a title is ever stored, and
	// pane_title stays LAST so an embedded tab is soaked into the trailing
	// field rather than shifting the row. @tl_created goes immediately BEFORE
	// it and not after, so the stamp is never the field a stray tab lands in:
	// measured on tmux 3.4, both OSC 2 and `select-pane -T` strip a tab out of
	// a pane title, but a claimed session silently falling back to
	// session_created is the very bug the stamp exists to fix, so it should not
	// rest on stripping tmux does not document.
	//
	// session_id leads. It is the one field with a guaranteed shape ($N) and
	// it SURVIVES A RENAME, which is what lets a second tab follow a session
	// whose name changed instead of holding a stale name whose iframe would
	// resurrect it as an empty session.
	tmuxListFmt = "#{session_id}" + listSep + "#{session_name}" + listSep +
		"#{session_attached}" + listSep + "#{session_activity}" + listSep +
		"#{session_created}" + listSep + "#{" + lastDriveOption + "}" + listSep +
		"#{@claude_state}" + listSep +
		"#{" + sessionBackgroundOption + "}" + listSep +
		"#{pane_pid}" + listSep + "#{pane_current_command}" + listSep +
		"#{" + sessionTitleOption + "}" + listSep +
		"#{" + sessionBornAsOption + "}" + listSep +
		"#{" + createdStampOption + "}" + listSep +
		"#{" + originOption + "}" + listSep +
		"#{window_width}" + listSep + "#{window_height}" + listSep +
		"#{" + suspendedOption + "}" + listSep +
		"#{" + sessionio.OptionPiModel + "}" + listSep +
		"#{" + sessionio.OptionPiThinking + "}" + listSep +
		"#{" + sessionio.OptionPiLevels + "}" + listSep +
		"#{" + sessionio.OptionLastActivity + "}" + listSep +
		"#{pane_current_path}" + listSep +
		"#{" + sessionio.OptionNotice + "}" + listSep +
		"#{" + sessionio.OptionReply + "}" + listSep +
		"#{" + browserOption + "}" + listSep +
		"#{" + sessionio.OptionSummary + "}" + listSep +
		"#{" + sessionio.OptionLastPrompt + "}" + listSep + "#{pane_title}"

	// listSep separates tmuxListFmt's fields; listFields is how many there are.
	listSep    = "\t"
	listFields = 28

	// bgColumn is where the outstanding-work option sits in tmuxListFmt. It
	// goes immediately after @claude_state and BEFORE pane_title, because
	// pane_title is application-controlled text and has to stay last: SplitN
	// gives the final field whatever separators are left over, which is the
	// only thing protecting the row from a title that contains one.
	bgColumn = 7

	// bornColumn is where the birth name sits in tmuxListFmt: after @title and
	// before pane_title, which stays last for the reason bgColumn gives.
	bornColumn = 11

	// createdColumn is where the claim stamp sits: the last column before
	// pane_title, for the same reason bgColumn gives. Only the row builders in
	// the tests address it by name; parseSessions reads it positionally like
	// every other field.
	createdColumn = 12

	// originColumn is where the origin stamp sits: the last column before
	// pane_title, which pushed pane_title from 13 to 14 and moved nothing
	// ahead of it. Same reason bgColumn gives, and here it is load-bearing
	// rather than tidy — pane_title is text an application writes for itself
	// via OSC 2, and SplitN hands the LAST field every separator left over, so
	// an origin parsed out of the tail would be whatever the pane last said. A
	// session could then talk itself out of the System group by printing a tab
	// and the word `user`. Only the row builders in the tests address this by
	// name; parseSessions reads it positionally like every other field.
	originColumn = 13

	// gridColsColumn and gridRowsColumn are the session's GRID — the size of
	// its tmux window, #{window_width} and #{window_height}, resolved against
	// the session's current window the same way sessionio.PinGrid reads it.
	//
	// They ride this format because a WATCHING tile needs them and has no other
	// way to learn them: it declines to claim the grid, so its own terminal is
	// the only size it knows, and rendering at that size is what leaves tmux
	// drawing its dot-fill around a small window inside a large client. The
	// design's answer is to render the session at whatever size its drivers
	// gave it, centred, and this is where that number arrives. Two more columns
	// on a list the poll already runs, rather than a second tmux call or a
	// second polling loop per watched tile.
	//
	// Before pane_title, which stays last for the reason bgColumn gives. Only
	// the row builders in the tests address these by name; parseSessions reads
	// them positionally like every other field.
	gridColsColumn = 14
	gridRowsColumn = 15

	// suspendedColumn is where @tl_suspended sits: the last column before
	// pane_title, which stays last for the reason bgColumn gives. It is the
	// mark that makes a session read as suspended (suspend.go), so it rides the
	// list the sidebar already polls rather than costing a call of its own.
	// Only the row builders in the tests address it by name; parseSessions
	// reads it positionally like every other field.
	suspendedColumn = 16

	// piModelColumn, piThinkingColumn and piLevelsColumn are the three pane
	// options the lobby's pi extension stamps (sessionio.OptionPiModel and its
	// neighbours): what a pi session is on, and the levels its model offers.
	// They ride this format the way @claude_state does, so the sidebar's model
	// chip costs no call of its own, and they sit before pane_title, which stays
	// last for the reason bgColumn gives. Only the row builders in the tests
	// address them by name; parseSessions reads them positionally like every
	// other field.
	piModelColumn    = 17
	piThinkingColumn = 18
	piLevelsColumn   = 19

	// activityColumn is @last_activity, the Claude hook's stamp of the last
	// prompt or finished turn (sessionio.OptionLastActivity). Last before
	// pane_title for the reason every column before it is.
	activityColumn = 20

	// cwdColumn is the active pane's working directory, #{pane_current_path}:
	// where the Text view's @ completion resolves a relative path. A session
	// outside a project had no directory to offer before, and its @ listed "/",
	// which file-api refuses (deployed review round 1, 2026-09-28). A dead
	// pane reports it empty. Last before pane_title for the reason every
	// column before it is.
	cwdColumn = 21

	// noticeColumn is @claude_notice, the newest message the session's Claude
	// sent with its PushNotification tool (sessionio.OptionNotice). The push
	// sender sends a new one as the notification body. It rides this list
	// because the sender already reads it every tick, so the message costs no
	// tmux call of its own. The value is JSON-escaped text, which carries no
	// raw tab; it sits before pane_title anyway, for the reason every column
	// before it does.
	noticeColumn = 22

	// replyColumn is @claude_reply, the reply that ended the session's last
	// turn (sessionio.OptionReply), which the push sender uses as the body of
	// a "finished" push. Same encoding and same reason to sit here as
	// noticeColumn.
	replyColumn = 23

	// browserColumn is @tl_browser, which a session browser's host stamps
	// live or frozen while the session's agent has a browser open, and unsets
	// when it closes (ADR-0035). It rides this list so the session bar's
	// browser indicator costs no request of its own. Last before pane_title
	// for the reason every column before it is.
	browserColumn = 24

	// summaryColumn is @tl_summary, the one-line summary the lobby's Claude
	// mod writes for a session whose pane title will never carry Claude Code's
	// own (sessionio.OptionSummary). Only the auto-title rule reads it. Last
	// before pane_title for the reason every column before it is.
	summaryColumn = 25

	// lastPromptColumn is @last_prompt, when the person last sent the
	// session's Claude a message (sessionio.OptionLastPrompt), which the
	// sidebar shows as the session's time. Last before pane_title for the
	// reason every column before it is.
	lastPromptColumn = 26

	// browserOption is the host's stamp (tl-browser/host/lib/tmux.mjs).
	// Spelled here as a literal, the way @tl_created is: nothing in Go writes
	// it.
	browserOption = "@tl_browser"

	// sessionTitleOption is where a display title lives, alongside
	// @claude_state. Named in sessionio so this service and anything else
	// reading a session's options agree on the spelling. Options die with
	// the session that holds them, which is right for state and wrong for a
	// title someone chose — the titles store (titles.go) is what carries a
	// title across a restore.
	sessionTitleOption = sessionio.OptionTitle

	// sessionBornAsOption carries the name a session was created with, stamped
	// by the first rename that moves it. It rides this format for the same
	// reason @title does — the option is already on the session, so reading it
	// costs nothing — and sits before pane_title, which has to stay last.
	sessionBornAsOption = sessionio.OptionBornAs

	// sessionBackgroundOption holds the session's outstanding background work
	// as `<kind>:<id>` tokens, written by the same hook script as
	// @claude_state. It rides the list format rather than costing a second
	// tmux call, exactly as @claude_state does.
	sessionBackgroundOption = sessionio.OptionBackground

	// createdStampOption is when a session became somebody's, as opposed to
	// when the tmux session was made. The SHELL writes it and this service only
	// reads it: tmux-user-attach stamps it at the moment a create claims a
	// pre-warmed slot, because that claim is a `rename-session` and a rename
	// leaves #{session_created} reading the slot's own age (measured 4h33m
	// stale on 2026-09-04, and days stale for a standing slot). Spelled as a
	// literal rather than via sessionio for the same reason @last_drive is —
	// nothing in Go sets it, so there is no writer to agree with; the guard
	// that keeps the two spellings together is a test against the script.
	//
	// It sits ahead of pane_title, which keeps pane_title the field that soaks
	// up a stray tab. That cost one index when it landed: pane_title moved from
	// 12 to 13, and every column ahead of it, bgColumn and bornColumn included,
	// stayed where it was. @tl_origin has since taken the slot immediately
	// before pane_title for the same reason, moving pane_title again to 14 and
	// leaving this stamp at 12.
	createdStampOption = "@tl_created"

	// sessionsTTL coalesces repeat GET /sessions polls for the same OS
	// user. Foolery / lobby pollers hit at ~5 s cadence, so the TTL
	// matches that interval — every other poll lands inside the window
	// and skips the `sudo tmux list-sessions` fork. Concurrent
	// pollers (e.g. two browser tabs open by the same identity) also
	// coalesce. Mutations (kill / rename) invalidate per-user, so a
	// user's own action shows up immediately. New sessions created
	// outside the API (via ttyd / shell) can lag by up to one TTL.
	sessionsTTL = 5 * time.Second
)

var sessionsCacheInstance = newSessionsCache(sessionsTTL)

// mapPath is the identity→OS-user map. A var (not const) purely as a test
// seam: handler tests point it at a fixture so the real header→user path runs
// hermetically (see prefs_test.go). setMapPath keeps the gate in step, since
// the gate is what actually reads it.
var mapPath = authuser.DefaultMapPath

func setMapPath(p string) {
	mapPath = p
	actAsGate.MapPath = p
}

// authHeader is the identity header this build resolves by default. The name is
// configuration now (TL_AUTH_HEADER); this constant exists so tests can set the
// header the running gate is actually reading.
const authHeader = authuser.DefaultAuthHeader

// tmuxBinary is a var (not const) for the same reason as mapPath: endpoint
// tests swap it for a stub that records its argv and mimics tmux exit
// codes/stderr, so the full HTTP→tmuxCmd path runs hermetically without a
// live tmux server (see copymode_test.go). Production never reassigns it.
var tmuxBinary = "/usr/bin/tmux"

// sudoBinary and persistForgetWrapper are vars for the same reason as
// tmuxBinary: a test seam. The forget path always needs sudo (its target is
// root, not the caller), so unlike tmuxCmd it has no sudo-less branch to test
// through — main_test.go swaps sudoBinary for a stub that records its argv.
// Production never reassigns either.
var sudoBinary = "/usr/bin/sudo"

// persistForgetWrapper drops one session from the caller's tmux-persist
// manifest (devvm/tmux-persist-forget).
var persistForgetWrapper = "/usr/local/bin/tmux-persist-forget"

var sessionNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

var selfUser = func() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}()

// actAsGate resolves every request: the proxy secret, the identity header, the
// mode, and the act-as switch. A var only as a test seam (actas_test.go points
// it at a fixture admin list); production configures it in main.
var actAsGate = authuser.Default

// actAsTarget is the query parameter carrying the switch. It rides the URL
// rather than a header because two of the surfaces it has to reach are not
// fetch() calls at all — file previews and gallery thumbnails are <img src> —
// and a parameter is the only form all of them can carry.
const actAsTarget = "as"

// resolveRealOSUser → the CALLER's own mapped OS user from the identity
// header, or "" after writing the appropriate 401/403/500 to w. Ignores ?as=
// entirely.
//
// Two callers want this rather than resolveOSUser: the push-subscription
// endpoints, whose writes must never land under an act-as target (see
// handlePushSubscriptions), and resolveOSUser itself, which starts here and
// then applies the switch.
func resolveRealOSUser(w http.ResponseWriter, r *http.Request) string {
	return actAsGate.ResolveRealOSUser(w, r)
}

// No OnActAs hook here on purpose: tmux-api is polled every five seconds, so
// a line per act-as request would be noise rather than a record.
func resolveOSUser(w http.ResponseWriter, r *http.Request) string {
	return actAsGate.ResolveOSUser(w, r)
}

// tmuxCmd builds an exec.Cmd that runs `tmux <args...>` AS osUser. When
// osUser is the current process owner, sudo is skipped; otherwise we use
// `sudo -n -u <user> tmux ...` (passwordless grant via /etc/sudoers.d/ttyd-users).
// exactSession names one session and nothing else.
//
// tmux resolves an ABSENT session name by unambiguous prefix match and exits 0
// doing it (measured on 3.4: with only `agent-2` alive, `kill-session -t agent`
// kills it). The lobby manufactures that state routinely — a name is freed when
// a session dies, and siblings like `agent-2` are ordinary — so a kill or a
// rename for a session that has already gone would land on a stranger, and the
// notice this then posts would name the session the caller ASKED about rather
// than the one that died. `=` makes tmux fail closed instead.
func exactSession(name string) string { return "=" + name }

// exactPane is the same rule for the verbs whose -t takes a PANE rather than a
// session — set-option among them, which is how @title is stamped. `=name`
// alone is rejected there even for a session that exists (measured on 3.4);
// the trailing colon makes it a window target, and the window's session is the
// one the option lands on.
//
// The prefix-match hazard exactSession describes is sharper here, not milder:
// deriving names from titles makes pairs like `deploy` and `deploy-the-thing`
// ordinary, and stamping a title onto the wrong one of those would be silent.
// sessionio/tmux.go carries the same helper for the same reason.
func exactPane(name string) string { return "=" + name + ":" }

// tmuxCmd runs tmux as osUser: directly when that is this service's own user,
// through `sudo -n -u` otherwise. The rule itself is sessionio.Injector.Command,
// which this service already depends on and already builds an Injector from
// (shares.go); re-deriving it here is how the two copies drifted. The Injector
// is built per call, not once at startup, because tmuxBinary and sudoBinary are
// test seams and a captured copy would ignore a stub.
//
// No -H, matching what this function has always sent. The two calls that do
// pass one (newcommands.go's attach probe, dirs.go's dirlist wrapper) build
// their own argv for a different binary and do not come through here.
func tmuxCmd(osUser string, args ...string) *exec.Cmd {
	return tmuxInjector().Command(osUser, args...)
}

func tmuxInjector() *sessionio.Injector {
	in := sessionio.NewInjector(selfUser)
	in.Binary, in.Sudo = tmuxBinary, sudoBinary
	return in
}

// killTmuxSession is the only way this service destroys a tmux session. It
// detaches the session's terminals and waits for them to leave before the
// kill, because tmux 3.4 segfaults the whole server when a focus event arrives
// from a client whose session was just destroyed. On 2026-11-01 that took all
// 13 of emo's sessions. sessionio.Injector.KillSession has the details. The
// error carries tmux's own message, so callers can still match "can't find
// session".
func killTmuxSession(osUser, name string) error {
	return tmuxInjector().KillSession(osUser, name)
}

func main() {
	// `-privop inbox-bridge` is the child the lobby's inbox routes start as
	// another person (inbox_bridge.go). It serves one connection over
	// stdin/stdout, so it is handled before any of the service's own setup.
	if len(os.Args) > 1 && os.Args[1] == "-privop" {
		os.Exit(runPrivopArgs(os.Args[2:]))
	}

	// One-shot: seed the global project store from existing per-user layouts
	// the first time the service starts after this feature ships. Non-fatal —
	// the service must come up even if migration hits a snag.
	if migrated, err := migrateAllLayouts(layoutStoreInstance, projectStoreInstance, mappedOSUsers()); err != nil {
		log.Printf("project store migration failed (continuing without it): %v", err)
	} else if migrated {
		log.Printf("seeded global project store from per-user layouts")
	}

	// One-shot, in the background: every session that was already running when
	// ids shipped carries a name a person chose, and a name stopped being the
	// thing anyone reads (ADR-0019). This renames them to ids, keeping each old
	// name as the session's @title. In a goroutine because it forks tmux once
	// per user and the listener must not wait on that — nothing serves worse
	// for the migration having not finished yet, and the lobby's five-second
	// poll picks up each new name as it lands.
	// One goroutine, in order: the rename pass makes a pin stale, so the sweep
	// that repairs stale pins has to follow it rather than race it. The origin
	// grandfather goes LAST for the same reason — it lists sessions itself, and
	// listing after the renames means it stamps the names the sessions will
	// keep rather than ones the pass above is about to change underneath it.
	go func() {
		migrateSessionNamesToIDs(mappedOSUsers(), userSessions)
		repairStaleGridPins(mappedOSUsers(), userSessions)
		grandfatherSessionOrigins(mappedOSUsers(), userSessions)
	}()

	// Localhost token the devvm attach path uses to record a shared attach's
	// client tty (for kick-on-revoke). Non-fatal if it can't be set up.
	if err := ensureInternalToken(); err != nil {
		log.Printf("internal token init failed (shared-attach kick recording disabled): %v", err)
	}

	// Each user's T3 threads in the session list, and the routes that
	// start, rename and archive them (t3.go, t3wire.go).
	t3Client := t3ClientAPI{newT3Client(os.Getenv)}
	t3PollerInstance = newT3Poller(t3Client)
	// The inbox hand-off sends into a person's T3 thread with the same client.
	inboxT3 = t3Client
	// New inbox messages go to the T3 thread that owns their conversation,
	// or start an Answer thread (inbox_deliver.go).
	inboxDelivererInstance = newInboxDeliverer(t3Client)
	t3PollerInstance.changed = func(u string) { sessionsCacheInstance.invalidate(u) }
	t3DefaultUsers = parseT3DefaultUsers(os.Getenv("TL_T3_DEFAULT_USERS"))
	// The transcripts of each T3 thread, which session-events records from
	// the mod's T3 hello, for public links on T3 threads (links_t3.go).
	// TL_T3_THREADS_DIR is the scratch-build override, the same variable
	// session-events reads.
	if d := strings.TrimSpace(os.Getenv("TL_T3_THREADS_DIR")); d != "" {
		t3ThreadStoreInstance = sessionio.NewT3ThreadStore(d, "")
	}

	registerRoutes(http.DefaultServeMux)

	// Background Web Push sender (Notifications Part 2): a no-op unless a full
	// VAPID config is in the environment, so a devvm without keys behaves
	// exactly as before.
	maybeStartPushSender()

	// One inbox watch per member, for the bell's count and the inbox push
	// (inbox_watch.go). Started after the sender, which it pushes through.
	// With no inbox socket on the box it only checks for one, without sudo.
	startInboxWatcher()

	// Collects speculative pre-warm slots the lobby never released — a closed
	// tab cannot tell us it is done with one, and each slot is a real Claude.
	// Started unconditionally: with nothing outstanding it costs one
	// `tmux list-sessions` per mapped user per sweep, the same call the sessions
	// poll already makes. Runs for the life of the process, like the sender.
	go runPrewarmReaper(make(chan struct{}))
	go runStaleSlotSweep(make(chan struct{}))

	// Suspends sessions nobody has driven for days, reclaiming the ~800 MB
	// each holds (suspend.go). Started unconditionally and for the life of the
	// process, like the prewarm reaper above: with nothing old enough it is one
	// session list per mapped user every five minutes, which is the call the
	// sessions poll already makes.
	go runSuspendReaper(make(chan struct{}))

	// Whether the BOX is stalling, so a person can tell "the box is slow" from
	// "my connection is slow" (health.go, ADR-0028). Started unconditionally
	// and for the life of the process, like the reaper: five world-readable
	// /proc files every ten seconds, no privilege, no helper, and a few
	// kilobytes for the hour of history the panel draws. Whether anyone ever
	// opens that panel is not worth a switch.
	//
	// It cannot take the service down. Every file it reads is optional by
	// design — an unreadable one becomes empty text, an empty one becomes a
	// reading of "unknown" — so there is no /proc shape that turns a sample
	// into a panic on this goroutine.
	go runHealthSampler(make(chan struct{}))

	// Records each linked session's transcripts, ends expired links, marks
	// links whose session ended, and drops share rows whose session ended
	// (links.go). One list-sessions per owner with a link or a share, every 15 s.
	go runLinkSweep(make(chan struct{}))

	// TMUX_API_ADDR: scratch-build override for the dev harness
	// (dev-harness.py --tmux-api-port documents testing a local build,
	// which can't bind 7684 while the production service holds it).
	// The systemd unit sets no environment — production stays :7684.
	addr := listenAddr
	// TL_BIND is the listen address. The compiled default is loopback, so a
	// process that reaches no configuration at all stays off the network;
	// the shipped conffile says the same. Widening to 0.0.0.0 for a proxy on
	// another host is the operator's explicit act, made in the file where
	// TL_PROXY_SECRET is set alongside it.
	if b := strings.TrimSpace(os.Getenv("TL_BIND")); b != "" {
		if _, port, err := net.SplitHostPort(addr); err == nil {
			addr = net.JoinHostPort(b, port)
		}
	}
	// Restore the event a refused act-as used to emit. The gate does the
	// refusing now, so the emitter is wired in rather than re-implemented per
	// handler; without it an administrator probing targets they are not
	// entitled to leaves a journald line and nothing the dashboards query.
	actAsGate.OnActAsRefused = func(realOSUser, target, reason string) {
		events.Emit("admin.actas.refused", realOSUser, telemetry.Attrs{
			"tl.to": target, "tl.kind": reason,
		})
	}
	// The telemetry standard (docs/adr/0048-usage-events-reach-the-event-pipeline.md):
	// JSON log lines, Product events and error reports.
	product, _ := telemetry.Start("tmux-api", buildID, events)
	actAsGate.OnPerson = product.LearnPerson
	actAsGate.Configure("tmux-api", addr)
	if a := os.Getenv("TMUX_API_ADDR"); a != "" {
		addr = a
	}
	log.Printf("tmux-api listening on %s (self=%s)", addr, selfUser)
	timing.Metrics = metrics
	go timing.Run(nil)
	log.Fatal(http.ListenAndServe(addr, timing.Wrap(telemetry.RequestContext(telemetry.ReportPanics(http.DefaultServeMux)))))
}

// registerRoutes attaches every surface this service serves to mux. This is the
// whole route table: a path that is not here is a 404 whatever else is true of
// the handler behind it.
//
// It is a function rather than a run of http.HandleFunc calls inside main
// because nothing could read the list while it lived there. main is not
// callable from a test — it migrates stores, forks goroutines and blocks in
// ListenAndServe — and an unregistered handler is invisible everywhere else:
// Go compiles a package-level func nothing calls, `go vet` passes it, and every
// test in this package reaches handlers directly, as `handleX(rec,
// httptest.NewRequest(...))`, which never asks the mux whether a request could
// arrive there at all.
//
// Measured on this branch, 2026-09-12: /workspaces shipped with a complete
// store, a validated handler and 33 green tests in workspaces_test.go, 12 of
// which drive handleWorkspaces directly — and no line registering it. Every
// GET and PUT the lobby sent answered 404, so the browser half kept its empty
// document and every drag rolled back with "That grouping was not saved."
// mux_routes_test.go now drives this function's own output and fails when a
// declared handler has no line here.
func registerRoutes(mux *http.ServeMux) {
	// /metrics is registered before the rest so it is obvious it is not one of
	// the lobby's API routes. It carries no auth: it exposes counts and timings,
	// never session names or content, and the listener is not public.
	mux.HandleFunc("/metrics", handleMetrics)
	mux.HandleFunc("/sessions", handleSessions)
	// Registered ahead of "/sessions/" so the more specific path wins: Go's mux
	// prefers the longer pattern, but stating the order makes the intent plain.
	mux.HandleFunc("/new-commands", handleNewCommands)
	// Beside /new-commands because it is the same kind of question, asked the
	// same way: what this user's box can start, answered in their own shell
	// (pimodels.go).
	mux.HandleFunc("/pi-models", handlePiModels)
	mux.HandleFunc("/sessions/prewarm", handlePrewarm)
	mux.HandleFunc("/sessions/claim", handleClaim)
	// New in T3 (t3_routes.go). Like /sessions/claim it shadows a tmux
	// session of that name for POST only.
	mux.HandleFunc("/sessions/t3", handleT3Create)
	mux.HandleFunc("/sessions/", handleSessionByName)
	mux.HandleFunc("/whoami", handleWhoami)
	mux.HandleFunc("/restore", handleRestore)
	mux.HandleFunc("/snapshots", handleSnapshots)
	mux.HandleFunc("/snapshots/", handleSnapshotByTS)
	mux.HandleFunc("/layout", handleLayout)
	// Beside /layout because they are the same kind of thing: one whole-document
	// GET/PUT per user, describing where sessions belong. /layout says which
	// project a session sits in, /workspaces says which sessions are on screen
	// together (ADR-0027).
	mux.HandleFunc("/workspaces", handleWorkspaces)
	mux.HandleFunc("/projects", handleProjects)
	mux.HandleFunc("/projects/", handleProjectByID)
	mux.HandleFunc("/shares", handleShares)
	mux.HandleFunc("/shares/", handleShareByPath)
	mux.HandleFunc("/internal/attach", handleInternalAttach)
	mux.HandleFunc("/internal/access", handleInternalAccess)
	// Public links (links.go). /links is the owner's. The five /link/ routes
	// are the only ones in this service that serve a caller with no identity;
	// the ingress sends exactly these paths, and nothing else, from /s/api/:
	// redeem sets a link's view cookie, and the other four read the
	// conversation and its pictures with it (links_transcript.go).
	mux.HandleFunc("/links", handleLinks)
	mux.HandleFunc("/links/", handleLinkByID)
	mux.HandleFunc("/link/redeem", handleLinkRedeem)
	mux.HandleFunc("/link/transcript", handleLinkTranscript)
	mux.HandleFunc("/link/result", handleLinkResult)
	mux.HandleFunc("/link/image", handleLinkImage)
	mux.HandleFunc("/link/picture", handleLinkPicture)
	mux.HandleFunc("/users", handleUsers)
	mux.HandleFunc("/dirs", handleDirs)
	mux.HandleFunc("/prefs", handlePrefs)
	mux.HandleFunc("/netinfo", handleNetinfo)
	mux.HandleFunc("/machine", handleMachine)
	mux.HandleFunc("/agent-spend", handleAgentSpend)
	mux.HandleFunc("/telemetry", handleTelemetry)
	mux.HandleFunc("/push-subscriptions", handlePushSubscriptions)
	mux.HandleFunc("/push/focus", handlePushFocus)
	mux.HandleFunc("/push/vapid-public", handlePushVAPIDPublic)
	mux.HandleFunc("/push/test", handlePushTest)
	// The lobby's inbox bell (inbox_routes.go), reaching agent-api's inbox
	// socket as the signed-in person.
	mux.HandleFunc("/inbox/unread", handleInboxUnread)
	mux.HandleFunc("/inbox/list", handleInboxList)
	mux.HandleFunc("/inbox/read", handleInboxRead)
	mux.HandleFunc("/inbox/reply", handleInboxReply)
	mux.HandleFunc("/inbox/handoff", handleInboxHandoff)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok"))
	})
}

// /whoami → {authentik, osUser}. Used by the lobby HTML to render the
// current identity and to preflight access before opening a session.
//
// Side effect: invalidates the per-user /sessions cache. /whoami is
// called on every page load — both the outer lobby AND each iframe
// in terminal-mode (the iframe loads the same index.html with
// ?arg=<name>, which re-runs the preflight). So when the user clicks
// "Create & Open" and the iframe loads, the iframe's /whoami clears
// the outer lobby's stale cache for that user, and the lobby's next
// periodic poll shows the new session within one cycle — without
// having to drop the TTL or push a client-side invalidate call.
func handleWhoami(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	id, ok := actAsGate.Authorize(w, r)
	if !ok {
		return
	}
	authUser, real, osUser := id.Header, id.RealOSUser, id.OSUser
	if osUser != real {
		// One of the two audit points. /whoami is called once per page load
		// (the lobby AND each terminal iframe), so this fires when a tab
		// starts acting as someone — the granularity the record wants, unlike
		// the 5 s /sessions poll.
		log.Printf("act-as: %s acting as %s (auth=%q)", real, osUser, authUser)
		events.Emit("admin.actas", real, telemetry.Attrs{
			"tl.to": osUser, "tl.client": "whoami",
		})
	}
	log.Printf("whoami: auth=%q -> os=%q", authUser, osUser)
	sessionsCacheInstance.invalidate(osUser)
	// no-store: the browser MUST hit the server every page load, otherwise
	// the iframe's call gets served from the HTTP cache and the
	// invalidate side-effect above never fires — at which point the outer
	// lobby keeps polling its 5 s tmux-api cache and the freshly-created
	// session doesn't appear until the user manually refreshes.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	// realUser is present ONLY while acting as someone else, so the SPA's
	// "am I switched?" test is simply "is realUser present" — it never has to
	// trust its own URL for that. admin drives whether Settings offers the
	// picker at all; the server refuses regardless, this just avoids showing a
	// control that could only fail.
	// multiUser tells the SPA which features exist on this box. Without it the
	// frontend would have to infer the mode from an empty /users list, and a
	// Share dialog with nobody in it reads as a defect rather than as a mode.
	body := map[string]any{
		"authentik": authUser,
		"osUser":    osUser,
		"admin":     id.Admin,
		"multiUser": id.MultiUser,
		// Whether this user has a T3 server, and where their New starts
		// Claude when their own setting does not say (t3_routes.go).
		"t3":            t3PollerInstance.has(osUser),
		"claudeBackend": claudeBackendFor(osUser),
	}
	if osUser != real {
		body["realUser"] = real
	}
	// The caller's Person id (ADR-0048), so the page can name the person to
	// Rybbit. Always the real caller's, also while acting as someone else.
	if id.Person != "" {
		body["person"] = id.Person
	}
	json.NewEncoder(w).Encode(body)
}

// handleRestore (POST /restore) recreates the caller's saved-but-dead tmux
// sessions by invoking the validated root wrapper tmux-restore-user via the
// passwordless sudo grant in /etc/sudoers.d/ttyd-users. The wrapper
// re-validates the OS user against /etc/ttyd-user-map and runs
// `tmux-persist restore <user>`. Idempotent: already-live sessions are left
// alone, so this only fills in what an OOM/crash killed (the boot-only
// tmux-persist-restore.service never fires without a reboot).
//
// "only what an OOM/crash killed" holds because killSession forgets: restore
// recreates every row of the manifest that is not live, and a deliberate kill
// removes its row on the way out. Drop that and this button silently undoes
// kills for the up-to-5-minutes until tmux-persist-save.timer next rewrites
// the manifest — including other agents' dead sessions, since one press
// restores the caller's whole manifest.
func handleRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	osUser := resolveOSUser(w, r)
	if osUser == "" {
		return
	}

	// An optional body selects specific rows of a specific snapshot (the
	// picker). No body keeps the blanket behaviour the boot path and the
	// plain button rely on, so old clients are unaffected.
	var sel restoreSelection
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &sel); err != nil {
			http.Error(w, "bad request body", http.StatusBadRequest)
			return
		}
	}

	if sel.Snapshot != "" {
		status, msg := restoreFromSelection(osUser, sel)
		if status != http.StatusOK {
			http.Error(w, msg, status)
			return
		}
		sessionsCacheInstance.invalidate(osUser)
		emitRestored(r.Context(), osUser, "picker")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		return
	}

	out, err := exec.Command(sudoBinary, "-n", restoreWrapper, osUser).CombinedOutput()
	if err != nil {
		log.Printf("restore for %s failed: %v: %s", osUser, err, strings.TrimSpace(string(out)))
		http.Error(w, "restore failed", http.StatusInternalServerError)
		return
	}
	log.Printf("restore for %s: %s", osUser, strings.TrimSpace(string(out)))
	sessionsCacheInstance.invalidate(osUser)
	emitRestored(r.Context(), osUser, "api")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// logAndFail logs the operator-facing detail and returns an opaque 500.
func logAndFail(w http.ResponseWriter, format string, args ...any) {
	log.Printf(format, args...)
	// Every unexpected 500 in this service funnels through here, so this is
	// where "what is breaking for people" gets counted. The format STRING is
	// the kind (a fixed literal at each call site); the args are not logged as
	// an attribute — they carry paths and names.
	events.Emit("api.error", "", telemetry.Attrs{"tl.kind": format})
	http.Error(w, "internal error", http.StatusInternalServerError)
}
