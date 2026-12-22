package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"terminal-lobby/authuser"
	"terminal-lobby/sessionio"
	"terminal-lobby/spendstore"
	"terminal-lobby/telemetry"
)

func main() {
	// Loopback by default, like the four sibling services: with no config
	// file present, the identity header is all that authenticates a request,
	// so the port must not be on the network until an operator says so
	// (TL-3). TL_BIND below is what widens it.
	addr := flag.String("addr", "127.0.0.1:7685", "listen address")
	mapPath := flag.String("usermap", authuser.DefaultMapPath, "identity→OS-user map")
	homeBase := flag.String("home-base", "/home", "base dir holding per-user homes")
	poll := flag.Duration("poll", 200*time.Millisecond, "transcript tail interval")
	hb := flag.Duration("heartbeat", 20*time.Second, "SSE heartbeat interval")
	heldDir := flag.String("held-dir", defaultHeldDir(), "where prompts held behind a running turn are kept across a restart (held.go); empty keeps them in memory only")
	// The privileged read child (privop.go). It serves ONE user — whoever sudo
	// started it as — over stdin/stdout and never listens on anything, so it is
	// handled before any of the service's own setup.
	privop := flag.Bool("privop", false, "run as the privileged read child for the invoking user")
	flag.Parse()

	if *privop {
		// `-privop browser-bridge <socket>` relays one browser viewer
		// connection as this user (browser.go); bare `-privop` is the read
		// child. Anything else is refused rather than guessed at.
		switch {
		case flag.NArg() == 0:
			if err := runPrivop(); err != nil {
				log.Fatalf("privop: %v", err)
			}
		case flag.NArg() == 2 && flag.Arg(0) == browserBridgeOp:
			if err := runBrowserBridge(flag.Arg(1), os.Stdin, os.Stdout); err != nil {
				log.Fatalf("privop %s: %v", browserBridgeOp, err)
			}
		default:
			log.Fatalf("privop: unknown arguments %q", flag.Args())
		}
		return
	}

	if b := strings.TrimSpace(os.Getenv("TL_BIND")); b != "" {
		if _, port, err := net.SplitHostPort(*addr); err == nil {
			*addr = net.JoinHostPort(b, port)
		}
	}
	// The socket comes first. systemd passes it as fd 3, which stays open
	// across exec until listen takes it over, so a child started before this
	// line (tmux, a privop reader running as another user) would inherit the
	// listening socket.
	ln, inherited, err := listen(*addr)
	if err != nil {
		log.Fatal(err)
	}
	from := "bound here"
	if inherited {
		from = "held by systemd"
		host, _, _ := net.SplitHostPort(*addr)
		allow, err := bindAllows(host)
		if err != nil {
			log.Fatalf("TL_BIND %q: %v", host, err)
		}
		if allow != nil {
			ln = boundListener{Listener: ln, allow: allow}
			from += ", narrowed to " + host
		}
	}

	self, err := user.Current()
	if err != nil {
		log.Fatalf("cannot determine current user: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	injector := sessionio.NewInjector(self.Username)
	// A Caller's session is recorded with tl.caller (callertag.go).
	events.SetCallerRule(newCallerTags(injector).callerOf)
	rg := newRegistry(ctx, *poll, *homeBase, injector, self.Username)
	rg.mods.files = heldFiles{dir: *heldDir}
	// The mod hub clears options in one tmux call; drill-ins nobody reads and
	// connections whose mod went quiet are swept on a ticker.
	rg.mods.unset = injector.UnsetOptions
	rg.mods.plans = injector
	rg.mods.paneSession = func(osUser, pane string) string {
		out, err := injector.Command(osUser, "display-message", "-p", "-t", pane, "#{session_name}").Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	rg.mods.sessionPanes = func(osUser, session string) []string {
		out, err := injector.Command(osUser, "list-panes", "-s", "-t", "="+session, "-F", "#{pane_id}").Output()
		if err != nil {
			return nil
		}
		return strings.Fields(string(out))
	}
	rg.mods.paneProcs = func(osUser, session string) []paneProc {
		out, err := injector.Command(osUser, "list-panes", "-s", "-t", "="+session, "-F", "#{pane_current_command}\t#{pane_start_command}").Output()
		if err != nil {
			return nil
		}
		procs := []paneProc{}
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			cmd, start, _ := strings.Cut(line, "\t")
			procs = append(procs, paneProc{Cmd: cmd, Start: start})
		}
		return procs
	}
	go rg.sweepEvery(ctx, SweepInterval)
	// Claudes started before the mod existed are restarted once they are safe
	// to, so each gets a stream (rollout.go).
	go newRollout(rg.mods, injector, mapUsers(*mapPath)).run(ctx, RolloutInterval)

	// Authed web surface (mounted behind authMiddleware).
	web := http.NewServeMux()
	web.HandleFunc("GET /events/{session}", func(w http.ResponseWriter, r *http.Request) {
		// A session renamed after its mod's last turn is followed: the mod
		// in its pane is asked to say hello under the new name (mod.go).
		ls, ok := rg.mods.follow(r.Context(), osUserFrom(r.Context()), r.PathValue("session"), modFollowWait)
		osUser, session := osUserFrom(r.Context()), r.PathValue("session")
		if !ok {
			// No mod has said hello for this session. A new Claude is still
			// starting, and the stream waits for it rather than answering 404,
			// which left a new session's Text view on "No messages yet." for
			// up to 45 s while the terminal showed the reply (2026-10-03). A
			// Claude from before the mod is restarted onto it once safe
			// (rollout.go). Every case ends the stream the moment the mod says
			// hello, so the reader reconnects onto it.
			why := rg.mods.whyNoStream(injector, osUser, session)
			events.Emit("events.no_stream", osUser, telemetry.Attrs{
				"tl.session": session, "tl.reason": string(why),
			})
			if why == noStreamShell {
				http.Error(w, "session not registered", http.StatusNotFound)
				return
			}
			serveNoStream(w, r, rg, *hb, why, func() noStream {
				return rg.mods.whyNoStream(injector, osUser, session)
			}, StartingWait)
			return
		}
		// The opening cost, recorded where it is actually known. Nothing
		// measured this before: the reverse open exists to shrink it, and a
		// change nobody can see the size of is a change nobody can verify.
		// The session's agent set rides on the same stream (agentwatch.go).
		writeSSE(w, r, ls.fs, ls.agents, *hb, func(bytes, count int) {
			events.Emit("events.stream_opened", osUser, telemetry.Attrs{
				"tl.session": session, "tl.client": "api",
				"tl.bytes": bytes, "tl.count": count,
				// A resume backfills nothing and counts nothing, so without
				// this a reconnect reads as an empty open.
				"tl.resume": parseLastEventID(r) > 0,
			})
		})
		events.Emit("events.stream_closed", osUser, telemetry.Attrs{
			"tl.session": session, "tl.client": "api",
		})
	})
	// One agent's own transcript, opened from the agent panel (drill.go), with
	// the paging and full results the session's transcript has. Under /events/
	// so the ingress already routes it.
	web.HandleFunc("GET /events/{session}/agents/{agent}", rg.handleDrillEvents(*hb))
	web.HandleFunc("GET /events/{session}/agents/{agent}/earlier", rg.handleDrillEarlier())
	web.HandleFunc("GET /events/{session}/agents/{agent}/result/{toolId}", rg.handleDrillResult())
	// A message the person sends the open agent from the composer (steer.go).
	web.HandleFunc("POST /events/{session}/agents/{agent}/message", rg.handleSteer())
	// Typing a prompt into the session: the harness decides what "ready" means,
	// and a suspended session or a pi trust question refuses (turn_routes.go).
	//
	// Each prompt the session takes is recorded with who sent it, which the
	// presence socket below hands every tab on the session (presence.go).
	presence := newPresenceHub(sendersDir(*heldDir))
	presence.ident = tmuxSessionIdent(injector.Command)
	web.Handle("POST /prompt/{session}", presence.recordingSenders(handlePrompt(rg, injector)))
	// Who has the session open, and what each of them is typing: a WebSocket
	// per tab, under /events/ so the ingress already routes it (ADR-0043).
	web.HandleFunc("GET /events/{session}/presence", presence.handle())
	// Up in the Text view: the prompts held behind the running turn, handed
	// back to edit (held.go).
	web.HandleFunc("POST /prompt/{session}/unqueue", handleUnqueue(rg))
	web.HandleFunc("POST /prompt/{session}/cancel-queued", handleCancelQueued(rg))
	// One step further back — what a reader reaching the top of the transcript
	// asks for (see OpenBackfillBytes).
	web.HandleFunc("GET /earlier/{session}", func(w http.ResponseWriter, r *http.Request) {
		fs, ok := rg.source(osUserFrom(r.Context()), r.PathValue("session"))
		if !ok {
			http.Error(w, "session not registered", http.StatusNotFound)
			return
		}
		writeEarlier(w, r, fs)
	})
	// One tool result in full, after MaxInlineResult capped it on the wire.
	web.HandleFunc("GET /result/{session}/{toolId}", func(w http.ResponseWriter, r *http.Request) {
		fs, ok := rg.source(osUserFrom(r.Context()), r.PathValue("session"))
		if !ok {
			http.Error(w, "session not registered", http.StatusNotFound)
			return
		}
		body, result, err := fs.FullResult(r.PathValue("toolId"))
		if err != nil {
			http.Error(w, "no such result", http.StatusNotFound)
			return
		}
		writeJSON(w, struct {
			Body   string          `json:"body"`
			Result json.RawMessage `json:"result,omitempty"`
		}{body, result})
	})
	// One picture out of a transcript, by position: the n-th image block of a
	// tool result (a Read of an image) or of a prompt (a picture pasted into
	// the terminal). Events name these by reference and never carry the bytes.
	// Under /result/ because the ingress already routes that prefix here; the
	// two patterns have five and six segments, so they overlap neither each
	// other nor the route above. See images.go.
	web.HandleFunc("GET /result/{session}/{toolId}/image/{n}", func(w http.ResponseWriter, r *http.Request) {
		serveImageBlock(w, r, rg, false)
	})
	web.HandleFunc("GET /result/{session}/user/{record}/image/{n}", func(w http.ResponseWriter, r *http.Request) {
		serveImageBlock(w, r, rg, true)
	})
	// Finding something in a session that has scrolled past. The view opens on a
	// 20-turn window, so most of a long session is not in the browser and a
	// client-side find would answer "no matches" for the part most worth
	// searching. Hits carry event ids, which the client resolves with /earlier.
	web.HandleFunc("GET /search/{session}", func(w http.ResponseWriter, r *http.Request) {
		fs, ok := rg.source(osUserFrom(r.Context()), r.PathValue("session"))
		if !ok {
			http.Error(w, "session not registered", http.StatusNotFound)
			return
		}
		q := r.URL.Query().Get("q")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		hits := fs.Search(q, limit)
		if hits == nil {
			hits = []sessionio.SearchHit{} // an empty list, never a JSON null
		}
		writeJSON(w, hits)
	})
	// Free text for the "Other" option of an AskUserQuestion. Separate from
	// /prompt on purpose: Prompt clears the line first and forces an Enter,
	// neither of which is right inside a dialog field, and the answer sequence
	// sends its own Enter once it has read the pane back (design 2026-08-18).
	web.HandleFunc("POST /answer-text/{session}", func(w http.ResponseWriter, r *http.Request) {
		osUser, session := osUserFrom(r.Context()), r.PathValue("session")
		var body struct {
			Text string `json:"text"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad body (need text)", http.StatusBadRequest)
			return
		}
		if err := injector.AnswerText(osUser, session, body.Text); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// The same event the keys route emits: from the session's point of view
		// this IS answering, and the text itself is never recorded.
		events.EmitContext(r.Context(), "claude.answered", osUser, telemetry.Attrs{
			"tl.session": session, "tl.count": len(body.Text), "tl.client": "api-text",
		})
		w.WriteHeader(http.StatusNoContent)
	})
	// What the pane currently shows. The text view reads it to mirror a blocking
	// prompt, which the transcript does not report while it is pending (ADR-0010).
	web.HandleFunc("GET /pane/{session}", handlePane(injector))
	// The slash commands this session can run that the CLI does not build in:
	// the user's skills and custom commands, the project's, and those of the
	// plugins they have switched on. The composer offers them beside the
	// built-ins it ships, so an unreachable catalogue costs completion of
	// /help and /clear nothing.
	// The catalogue for a directory rather than a session, for the new-session
	// composer's `/` menu — there is no session to name yet.
	//
	// Under /commands/ ON PURPOSE, not at a bare /commands. The production
	// ingress matches PathPrefix(`/commands/`) with the trailing slash, so a
	// bare path would miss the rule, fall through to ttyd and 404 — which is
	// exactly how /build-id spent its life. A path under the existing prefix
	// needs no ingress change to work.
	//
	// `_new` cannot collide with the {session} pattern below. Go's mux prefers
	// the literal over the wildcard, and a session name is a 12-character base32
	// id (ADR-0019) whose alphabet has no underscore, so nothing can be called
	// this. The leading underscore follows the pool slots' convention for a name
	// no client can mint.
	web.HandleFunc("GET /commands/_new", func(w http.ResponseWriter, r *http.Request) {
		cmds, ok := rg.catalogueForDir(osUserFrom(r.Context()), r.URL.Query().Get("dir"))
		if !ok {
			// Only reachable for a dir outside the caller's home, which is a
			// refusal rather than an empty catalogue.
			http.Error(w, "directory not readable", http.StatusBadRequest)
			return
		}
		writeJSON(w, cmds)
	})
	web.HandleFunc("GET /commands/{session}", func(w http.ResponseWriter, r *http.Request) {
		cmds, ok := rg.catalogue(osUserFrom(r.Context()), r.PathValue("session"))
		if !ok {
			http.Error(w, "session not registered", http.StatusNotFound)
			return
		}
		writeJSON(w, cmds)
	})
	// The answer to a blocking prompt, typed into the pane. sessionio.Injector
	// allowlists the keys; anything outside the answer alphabet is refused there.
	web.HandleFunc("POST /keys/{session}", func(w http.ResponseWriter, r *http.Request) {
		osUser, session := osUserFrom(r.Context()), r.PathValue("session")
		var body struct {
			Keys []string `json:"keys"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad body (need keys)", http.StatusBadRequest)
			return
		}
		if err := injector.Keys(osUser, session, body.Keys); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		events.EmitContext(r.Context(), "claude.answered", osUser, telemetry.Attrs{
			"tl.session": session, "tl.count": len(body.Keys), "tl.client": "api",
		})
		w.WriteHeader(http.StatusNoContent)
	})
	// ONE CHOICE OF A BLOCKING AskUserQuestion, answered next to the parser
	// that reads these screens (handleAnswer, below). The reader taps an
	// option, the server answers the question the pane is drawing, and the
	// reply is a fresh reading of whatever it draws next.
	//
	// It replaces a walk that ran in the browser over /keys and /pane. That
	// one planned every step before typing anything and set each step's
	// expectation to the NEXT question's text; over 10 days of field data
	// four-question answers failed 4 times in 5, and all six failures were the
	// same thing — the prediction missed
	// (docs/plans/2026-09-10-text-mode-answers-dialogs-design.md). A browser
	// cannot see the pane it is racing, and its two sources are 10x apart in
	// freshness: the transcript tails at 200 ms and the pane watcher ticks at
	// PaneWatchInterval.
	//
	// WHAT IT COSTS. The keystrokes, the captures and the check now happen
	// inside one request, so the tapped row waits for all of them. Measured on
	// CLI 2.1.267, a digit reaches the next question in 154 ms and the review
	// screen in 63 ms, and the driver polls at keySettle up to a 600 ms
	// ceiling. The round trips it replaces — one POST plus up to two GETs from
	// a phone — cost more than that and got the wrong answer.
	//
	// A REFUSAL IS A 200, carrying applied:false, a reason, and the current
	// reading. That reading is the point: the card re-renders against what is
	// on screen instead of latching with Send disabled and telling the reader
	// to open the Terminal. Non-200 is kept for the two failures no reading
	// can fix — a session nobody registered, and a pane that cannot be read.
	web.HandleFunc("POST /answer/{session}", handleAnswer(rg))
	// Interrupting the turn with the harness's own key, Escape for pi and Ctrl-C
	// for the rest (turn_routes.go).
	web.HandleFunc("POST /cancel/{session}", handleCancel(rg, injector))

	// Which model the session answers on, and how hard it thinks, applied to a
	// running session through the harness's own commands (turn_routes.go).
	web.HandleFunc("POST /model/{session}", handleModel(injector))

	// The browser a session's agent drives (browser.go, ADR-0035): its state,
	// and a WebSocket relaying the viewer protocol to the host's socket. Attach
	// mode is enforced here, before the host. A shared session names its owner
	// with ?owner=.
	browser := newBrowserRelay(injector, self.Username)
	web.HandleFunc("GET /browser/{session}", browser.handleState())
	web.HandleFunc("GET /browser/{session}/stream", browser.handleStream())
	root := http.NewServeMux()
	root.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	// The lobby's Claude mod (mod.go, ADR-0036). It runs inside each Claude as
	// the session's OS user on THIS box, so the routes are hard-gated to
	// loopback (the ingress does not route /mod/* publicly either). Hello
	// identifies the account that opened the connection by peer credentials;
	// the token it hands back is what authenticates the rest.
	root.HandleFunc("POST /mod/v1/hello", localhostOnly(rg.mods.handleHello()))
	root.HandleFunc("POST /mod/v1/events", localhostOnly(rg.mods.handleEvents()))
	root.HandleFunc("GET /mod/v1/poll", localhostOnly(rg.mods.handlePoll()))
	// The held prompts, for the mod to deliver at a tool boundary (steermain.go).
	root.HandleFunc("POST /mod/v1/take-held", localhostOnly(rg.mods.handleTakeHeld()))
	// agent-api reads and answers a session's dialogs here, through its mod
	// (internal.go, ADR-0037). Gated to this service's own account on loopback.
	internal := internalGate{users: mapUsers(*mapPath), self: peerIsSelf}
	root.HandleFunc("GET /internal/v1/dialog/{user}/{session}", internal.wrap(rg.handleInternalDialog()))
	root.HandleFunc("POST /internal/v1/answer/{user}/{session}", internal.wrap(rg.handleInternalAnswer()))
	// What a Claude Code session has spent, posted by devvm/tl-usage-record from
	// the statusLine slot (usage.go). Same two gates as its neighbour, for the
	// same reason. The readings land in /var/lib/tmux-api/spend/<user>.json,
	// which tmux-api reads to serve the Settings page; both services run as the
	// same OS user. TL_SPEND_DIR is the scratch-build override for the dev
	// harness, the same rationale as tmux-api's TMUX_API_PREFS_DIR: a battery
	// run against a local build must not write the production store. The
	// systemd unit sets no environment.
	spendDir := spendstore.Dir
	if d := strings.TrimSpace(os.Getenv("TL_SPEND_DIR")); d != "" {
		spendDir = d
	}
	//
	// ONE store for both spend routes. Its mutex is what serialises writers to a
	// user's document inside this process, and a Claude reading and a pi reading
	// for the same user can arrive together; two stores would each hold their
	// own lock and the later write would drop the earlier one's change.
	spend := spendstore.New(spendDir)
	// The transcripts each T3 thread's Claude wrote, from the mod's T3 hello
	// (mod.go t3Hello). tmux-api reads the same files to build public links
	// on T3 threads. TL_T3_THREADS_DIR is the scratch-build override, as
	// TL_SPEND_DIR is.
	t3Dir := sessionio.T3ThreadsDir
	if d := strings.TrimSpace(os.Getenv("TL_T3_THREADS_DIR")); d != "" {
		t3Dir = d
	}
	rg.mods.t3 = sessionio.NewT3ThreadStore(t3Dir, rg.homeBase)
	root.HandleFunc("POST /hooks/usage", localhostOnly(peerOwnsClaim(handleUsage(spend))))
	// What a pi conversation has spent, posted by the lobby's pi extension when a
	// turn settles (piusage.go). The same two gates as its neighbour, and the
	// same store: a reading is tool "pi" beside Claude's.
	//
	// Its reply carries the idle-compaction setting (idlecompact.go), read
	// once here from the unit's EnvironmentFile; the mod's hello reply carries
	// the same.
	idleCompact := idleCompactConfigFrom(os.Getenv)
	rg.mods.idleCompact = idleCompact
	root.HandleFunc("POST /hooks/pi-usage", localhostOnly(peerOwnsClaim(handlePiUsage(spend, idleCompact))))
	// Each idle-compaction outcome the pi extension reports, logged as a
	// TLEVENT (idlecompact.go). The same two gates as its neighbour.
	root.HandleFunc("POST /hooks/pi-idle-compact", localhostOnly(peerOwnsClaim(handlePiIdleCompact())))
	// tmux-user-attach, the moment it claims a pre-warm slot (firstprompt.go):
	// the slot's mod is asked to say hello under the session's new name before
	// the first prompt arrives for it. Same two gates as its neighbours.
	root.HandleFunc("POST /hooks/claimed", localhostOnly(peerOwnsClaim(handleClaimed(rg))))
	// TL_BIND narrows the listener; the gate's Configure reports the mode and
	// warns when no proxy secret is set.
	// The telemetry standard (docs/adr/0048-usage-events-reach-the-event-pipeline.md):
	// JSON log lines, Product events and error reports.
	product, stopTelemetry := telemetry.Start("session-events", buildID, events)
	defer stopTelemetry()
	actAsGate.OnPerson = product.LearnPerson
	actAsGate.Configure("session-events", *addr)
	root.Handle("/", authMiddleware(*mapPath, web))

	go timing.Run(ctx.Done())
	srv := &http.Server{Handler: timing.Wrap(telemetry.RequestContext(telemetry.ReportPanics(root)))}
	log.Printf("session-events listening on %s (%s; usermap=%s, homeBase=%s)", ln.Addr(), from, *mapPath, *homeBase)
	if err := serveUntil(ctx, srv, ln, shutdownGrace); err != nil {
		log.Fatal(err)
	}
}

// shutdownGrace is how long a stopping service gives the requests already in
// flight. A held poll and an SSE stream never finish on their own, so every
// restart waits this long whenever a client is attached.
const shutdownGrace = 3 * time.Second

// serveUntil serves on ln until ctx ends, then stops accepting and returns
// once the requests in flight have finished or grace has run out.
//
// Serve returns the moment Shutdown begins, so a main that returned with it
// exited under the requests Shutdown was meant to wait for: an events batch
// cut halfway, which the mod then resends and the server applies twice.
func serveUntil(ctx context.Context, srv *http.Server, ln net.Listener, grace time.Duration) error {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		srv.Shutdown(sh)
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	<-drained
	return nil
}

// sdListenFDsStart is the descriptor systemd passes a socket-activated service
// its first socket on (sd_listen_fds(3)).
const sdListenFDsStart = 3

// systemdSocketCount reads how many sockets systemd passed this process. The
// variables are inherited by every child of the process systemd started, so
// they count only when LISTEN_PID names this one.
func systemdSocketCount(getenv func(string) string, pid int) (int, error) {
	p, fds := getenv("LISTEN_PID"), getenv("LISTEN_FDS")
	if p == "" || fds == "" || p != strconv.Itoa(pid) {
		return 0, nil
	}
	n, err := strconv.Atoi(fds)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("LISTEN_FDS=%q is not a count", fds)
	}
	return n, nil
}

// listen returns the socket to serve on, and whether systemd passed it.
//
// On the box, systemd holds port 7685 (devvm/session-events.socket) and hands
// it over at start. Without that, the port was unbound for the moment between
// one process exiting and the next binding, on every deploy, and port 7685 is
// one any account can bind: whatever took it in that window would receive
// every mod's hello and send commands the mods would run as their own users.
// The socket systemd creates is root's, which is also what lets a mod check
// that it is talking to this service. A dev run, the container and the tests
// pass no socket and bind addr as before.
func listen(addr string) (net.Listener, bool, error) {
	n, err := systemdSocketCount(os.Getenv, os.Getpid())
	// Cleared either way, as sd_listen_fds(1) does: the children (tmux, the
	// privop reader) hold no such descriptor.
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	switch {
	case err != nil:
		return nil, false, err
	case n == 0:
		l, err := net.Listen("tcp", addr)
		return l, false, err
	case n > 1:
		return nil, false, fmt.Errorf("systemd passed %d sockets; session-events.socket declares one", n)
	}
	f := os.NewFile(sdListenFDsStart, "session-events.socket")
	// FileListener serves on a duplicate that is closed on exec, so closing
	// this one keeps the listening socket out of every child.
	defer f.Close()
	l, err := net.FileListener(f)
	if err != nil {
		return nil, false, fmt.Errorf("the socket systemd passed: %w", err)
	}
	return l, true, nil
}

// bindAllows says which local addresses TL_BIND admits a connection on, for a
// socket this process did not bind. nil admits every address.
//
// systemd binds session-events.socket where the unit says, every interface,
// and a unit file cannot read TL_BIND. So the narrowing TL_BIND used to do at
// bind time happens at accept time instead: a box that keeps the services off
// the network still answers nothing from it. A loopback TL_BIND admits both
// loopbacks: `localhost` resolves to ::1 first, and a connection there was
// refused at connect, which a client retries on 127.0.0.1, where one accepted
// and then closed is an error it does not retry.
func bindAllows(host string) (func(net.IP) bool, error) {
	if host == "" {
		return nil, nil
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		found, err := net.LookupIP(host)
		if err != nil {
			return nil, err
		}
		ips = found
	}
	loopback := true
	for _, ip := range ips {
		if ip.IsUnspecified() {
			return nil, nil
		}
		loopback = loopback && ip.IsLoopback()
	}
	if loopback {
		return func(ip net.IP) bool { return ip.IsLoopback() }, nil
	}
	return func(ip net.IP) bool {
		for _, want := range ips {
			if ip.Equal(want) {
				return true
			}
		}
		return false
	}, nil
}

// boundListener closes every connection that arrived on a local address allow
// refuses, before anything reads from it.
type boundListener struct {
	net.Listener
	allow func(net.IP) bool
}

func (l boundListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if a, ok := c.LocalAddr().(*net.TCPAddr); ok && l.allow(a.IP) {
			return c, nil
		}
		c.Close()
	}
}

// answerBodyLimit bounds one AnswerRequest.
//
// The largest legitimate one is a free-text answer: sessionio.MaxAnswerText
// caps that at 2,000 bytes, and the rest is a header, an option label and at
// most sessionio.MaxKeys key names. 8 KiB clears all of it even when every
// character is a 4-byte rune, and stays well under the 64 KiB a hook payload
// carrying a whole session record gets (hookBodyLimit, peercred.go).
//
// http.MaxBytesReader rather than the io.LimitReader the hook middleware uses:
// a LimitReader TRUNCATES, so an oversized body whose first 8 KiB happen to
// close a JSON object would decode and be acted on as though it had arrived
// whole. This makes the decode fail instead.
const answerBodyLimit = 8 << 10

// answerUnreadable is the reason for a pane that could not be read at all.
//
// Not one of sessionio's Answer* constants, because it is not an outcome of
// the dialog: there was no screen to refuse anything against. The word is the
// browser walk's own (answer.logic.ts), kept because it means exactly the same
// thing there and keeps at least one value of tl.reason comparable across the
// cutover.
const answerUnreadable = "unreadable"

// answerNoSession is the reason for a request against a session this box does
// not have: killed, renamed onto a different transcript, or never registered
// (registry.go source).
//
// Also not one of sessionio's Answer* constants, and for the same reason as
// answerUnreadable — no dialog refused anything, because none was reached. It
// is a word of its own rather than the walk's `refused`, which meant "the
// keys were not taken" and still does (AnswerRefused); folding the two would
// leave neither of them countable.
const answerNoSession = "no-session"

// handleAnswer serves POST /answer/{session}: one choice in, the next reading
// out. The route's own comment, at its registration in main(), says why it
// exists and what it costs.
//
// Named rather than inline like its neighbours because it is the one web route
// here with a test of its own, and a closure inside main() cannot be handed a
// stand-in driver (answer_test.go).
func handleAnswer(rg *registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		osUser, session := osUserFrom(r.Context()), r.PathValue("session")
		// The body is read BEFORE the session is placed, so that the record of
		// a session this box does not have can still say what was attempted
		// (tl.action). Reading it first costs nothing: it is bounded.
		var req sessionio.AnswerRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, answerBodyLimit)).Decode(&req) != nil {
			// Over the cap and unparseable are one refusal on purpose: a
			// client can do nothing different about them. The cap is in the
			// message because it is the one of the two a caller might be
			// surprised by.
			http.Error(w, "bad body (an AnswerRequest under "+strconv.Itoa(answerBodyLimit)+" bytes)",
				http.StatusBadRequest)
			return
		}
		// A CLAUDE DIALOG IS ANSWERED THROUGH ITS MOD (ADR-0036): the question,
		// the plan approval and the permission prompt all go to the mod as
		// data, which settles the dialog inside Claude. Nothing is typed.
		c := rg.mods.conn(osUser, session)
		if c == nil {
			http.Error(w, "session not registered", http.StatusNotFound)
			// RECORDED, not merely refused: a card still on a reader's screen
			// with nothing behind it, which the client shows nothing for.
			emitAnswer(osUser, session, nil, sessionio.AnswerResponse{Reason: answerNoSession},
				sessionio.AnswerAction(req), "api-answer")
			return
		}
		var held []sessionio.DialogQuestion
		if d := c.dialogNow(); d != nil && d.kind == "ask" {
			for _, q := range d.questions {
				held = append(held, sessionio.DialogQuestion{Question: q.Question, MultiSelect: q.MultiSelect})
			}
		}
		resp := c.answer(r.Context(), req)
		resp.Action = sessionio.AnswerAction(req)
		emitAnswer(osUser, session, held, resp, resp.Action, "api-answer")
		if resp.Applied {
			emitAnswered(r.Context(), osUser, session, req)
		}
		writeJSON(w, resp)
	}
}

// emitAnswered is ADR-0006's record of a blocking prompt being answered, kept
// alive on the surface that now does the answering.
//
// docs/adr/0006-usage-telemetry.md lists claude.answered under session-events
// as "a blocking prompt answered", and POST /keys and POST /answer-text above
// are where it has always come from. Once the card drives this route instead
// of those two, the name goes to roughly zero while answers carry on — a
// series that reads as a feature nobody uses any more, on every panel built
// over it. text.answer_sent does not stand in for it: that one counts what
// the TEXT VIEW attempted, and this one counts prompts answered from any
// surface, the raw-keys hatch and a future client included.
//
// tl.client keeps the ADR's two values rather than inventing a third, because
// what reaches the pane is unchanged: free text goes in through
// Injector.AnswerText exactly as POST /answer-text sends it, and everything
// else is keys. The cutover is still visible where it belongs — tl.client on
// text.answer_sent is `api-answer`, and nothing else emits that.
//
// The free-text case is named by Text being present, which is the only thing
// it is for: the contract (answerapi.go) defines Text as what to type when
// Choice is the free-text row, and the driver reads it nowhere else. Keys
// wins over it because the raw-key hatch never carries text.
//
// tl.count is the answer's SIZE in the same unit each of those routes used —
// characters for text, keys for the hatch. A choice is 1, which is also what
// the walk's own single-select answer was: one digit.
//
// A multi-select toggle never comes here (handleAnswer). Its answer is the
// commit that follows, so one multi-select answer counts once however many
// clicks built it. A commit whose set holds the free-text row carries the
// row's words in Text, so it counts as free text, api-text with the words'
// length, although the words normally went in on an earlier toggle and the
// commit itself only walks and presses Enter. That is deliberate: the commit
// is the one request that names the whole answer, words included, and the
// toggle that typed them is never counted. The live check on 2026-09-23 saw
// it as tl.count 4 for "Kiwi".
//
// The plan approval, since 2026-09-24, counts the same way: an approve option
// is one digit, and words typed into its feedback row are free text, api-text
// with their length, whether they went back for more planning or approved the
// plan with them. Either is one answer. A permission prompt declined with words
// (since 2026-09-27) is free text the same way; a permission row picked by its
// number is one digit, as an approve option is (through this route since
// 2026-09-28, through POST /keys before).
func emitAnswered(ctx context.Context, osUser, session string, req sessionio.AnswerRequest) {
	client, count := "api", 1
	switch {
	case req.Chat != nil:
		client, count = "api-text", len(*req.Chat)
	case req.Plan != nil && req.Plan.Feedback != "":
		client, count = "api-text", len(req.Plan.Feedback)
	case req.Permission != nil && req.Permission.Decline != "":
		client, count = "api-text", len(req.Permission.Decline)
	}
	events.EmitContext(ctx, "claude.answered", osUser, telemetry.Attrs{
		"tl.session": session, "tl.count": count, "tl.client": client,
	})
}

// emitAnswer records the SHAPE of what happened, never what was on screen.
//
// A dialog quotes whatever the session was working on, so nothing here carries
// a question, an option label or the words typed (ADR-0006). tl.session ties a
// failure back to its transcript, tl.action says what kind of request it was
// (answers, chat, plan-approve, plan-feedback, permission-decline,
// permission-pick), and a held
// call adds how many questions it asked and whether any was multi-select.
//
// The two NAMES are the ones the browser walk emitted before 2026-09-10, so
// tl.client has to be read in every query over them: api-answer is this route,
// and the mode dial records into the same names as api-mode (emitMode).
func emitAnswer(osUser, session string, known []sessionio.DialogQuestion, resp sessionio.AnswerResponse, action, client string) {
	// `event` rather than `name`: frontend-v2/test/docs.truth.test.ts checks
	// every event name a Go service emits against the catalog in
	// telemetry/events.go, which is a gate that drops an uncatalogued name
	// silently. Its parser reads names straight out of a literal Emit call,
	// and out of assignments to a variable spelled `event` for the call sites
	// that choose a name first. Under any other spelling these two names are
	// invisible to that check, and a rename would take them off the journal
	// with nothing failing.
	event := "text.answer_sent"
	if !resp.Applied {
		event = "text.answer_failed"
	}
	attrs := telemetry.Attrs{"tl.session": session, "tl.client": client}
	// A plan answer carries no question shape; a held call's is the call's.
	if len(known) > 0 {
		multi := false
		for _, q := range known {
			multi = multi || q.MultiSelect
		}
		attrs["tl.questions"], attrs["tl.multi"] = len(known), multi
	}
	if action != "" {
		attrs["tl.action"] = action
	}
	if resp.Reason != "" {
		attrs["tl.reason"] = resp.Reason
	}
	events.Emit(event, osUser, attrs)
}
