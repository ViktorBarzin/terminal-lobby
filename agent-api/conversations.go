package main

// The conversation endpoints.
//
// A conversation IS a tmux session. That is not an implementation detail
// leaking through the API — it is the design decision the whole service rests
// on: Terminal Lobby already keeps every Claude conversation alive in tmux,
// resident and addressable, and agent-api is the machine-facing door onto the
// same sessions a person sees in the browser. So the id a caller holds is the
// tmux session name, every verb below is a sessionio call, and a conversation
// Muse opens is one Viktor can attach to from the lobby.

import (
	"errors"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"terminal-lobby/clipstore"
	"terminal-lobby/sessionio"
)

// conversationNameRe is the charset a tmux session name may use, matched to
// tmux-api's own sessionNameRe so a conversation created here is one the lobby
// can address. The value reaches `tmux new-session -s` argv.
var conversationNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// argValueRe bounds the model and effort a caller may ask for. Both reach the
// harness's argv through a shell line, so the charset is what keeps them
// inert; the values themselves are the harness's business and change with
// every Claude release, which is why the model is not enumerated here.
var argValueRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// permissionModes is claude's own set. Enumerated rather than charset-bounded
// because an unrecognised value does not fail at the API — it fails inside
// tmux, where claude exits at startup and the caller is left holding a
// conversation id for a session that died two seconds later.
var permissionModes = map[string]bool{
	"default":           true,
	"acceptEdits":       true,
	"bypassPermissions": true,
	"plan":              true,
}

// Conversation is what the API reports about one session.
type Conversation struct {
	ID string `json:"conversation_id"`
	// Name is the display title a person gave it in the lobby, or the id when
	// nobody has.
	Name string `json:"name"`
	CWD  string `json:"cwd"`
	// State mirrors @claude_state, with one value of this service's own:
	// "no_agent" for a session no Claude has ever run in. sessionio is firm
	// that an unstamped session is a different answer from a finished one,
	// and collapsing the two would report a plain shell as an idle agent.
	State string `json:"state"`
	// CreatedBy is the credential that created this conversation through
	// agent-api, absent for one a person started from the lobby.
	CreatedBy string `json:"created_by,omitempty"`
	// Writable says whether THIS caller may send it messages.
	Writable bool `json:"writable"`
	// QueuedTurns is how many turns in this conversation have not finished,
	// counting the one in flight.
	QueuedTurns int `json:"queued_turns"`
}

// stateSuspendedName is this service's word for a conversation the idle sweep
// has put to sleep: its Claude was killed to give the memory back and its
// transcript is on disk. The owning Caller's next message resumes it before
// the turn runs (turn.go wake), so to that Caller it is still writable.
const stateSuspendedName = "suspended"

// stateName maps @claude_state onto the API's vocabulary.
func stateName(raw string) string {
	switch strings.TrimSpace(raw) {
	case sessionio.StateRunning:
		return "running"
	case sessionio.StateAwaiting:
		return "awaiting"
	case sessionio.StateDone:
		return "done"
	default:
		return "no_agent"
	}
}

// conversationFrom renders one live session for one caller.
func (s *Server) conversationFrom(live LiveSession, actor string) Conversation {
	name := strings.TrimSpace(live.Title)
	if name == "" {
		name = live.Name
	}
	// The mark WINS over @claude_state, for the reason tmux-api's own parser
	// gives it the same precedence: the state on the session describes a
	// Claude that no longer exists, and a caller deciding whether a reply will
	// be quick deserves to know a cold start comes first.
	state := stateName(live.State)
	if live.Suspended {
		state = stateSuspendedName
	}
	return Conversation{
		ID:        live.ID(),
		Name:      name,
		CWD:       live.Dir,
		State:     state,
		CreatedBy: live.Owner,
		// Ownership alone. A suspended conversation is still writable by
		// the Caller that owns it, because a message resumes it first.
		Writable:    live.Owner != "" && live.Owner == actor,
		QueuedTurns: s.Runner.Ahead(live.ID()),
	}
}

// find looks one conversation up among the caller's live sessions.
//
// It matches the id against the name the session was BORN with as well as the
// one it has now, because those differ in the ordinary case: tmux-api renames
// a session from the content of its first turn, seconds after that turn
// starts. The born name is preferred, so a rename cannot make one caller's id
// collide with another session's current name.
//
// The LiveSession it returns carries the CURRENT name, which is what every
// tmux call has to use. Nothing downstream should keep that name: resolve
// again rather than caching it, because the rename can land mid-turn.
func (s *Server) find(osUser, id string) (LiveSession, error) {
	live, err := s.Sessions.List(osUser)
	if err != nil {
		return LiveSession{}, serverError("listing sessions: %v", err)
	}
	for _, l := range live {
		if l.BornAs == id {
			return l, nil
		}
	}
	for _, l := range live {
		if l.BornAs == "" && l.Name == id {
			return l, nil
		}
	}
	return LiveSession{}, notFound("no conversation %q", id)
}

// listConversations serves GET /v1/conversations.
//
// Every session the caller's OS user has, not only the ones agent-api created.
// The design doc accepts that deliberately: Muse can see and read Viktor's own
// conversations, and the containment is that Terminal Lobby scopes the list to
// one OS user, so emo's and ancamilea's are not in it.
func (s *Server) listConversations(c *call) (any, error) {
	live, err := s.Sessions.List(c.id.OSUser)
	if err != nil {
		return nil, serverError("listing sessions: %v", err)
	}
	out := make([]Conversation, 0, len(live))
	for _, l := range live {
		out = append(out, s.conversationFrom(l, c.id.Header))
	}
	// A count rather than the list: this is polled, and a hundred
	// conversations per poll would make the trace file unreadable for the
	// thing it exists to show, which is what a caller ASKED for.
	c.traceResponse = map[string]int{"conversations": len(out)}
	return map[string]any{"conversations": out}, nil
}

// getConversation serves GET /v1/conversations/{id}.
func (s *Server) getConversation(c *call) (any, error) {
	id := c.r.PathValue("id")
	c.conversationID = id
	live, err := s.find(c.id.OSUser, id)
	if err != nil {
		return nil, err
	}
	return s.conversationFrom(live, c.id.Header), nil
}

// createRequest is the POST /v1/conversations body.
type createRequest struct {
	CWD            string `json:"cwd"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	PermissionMode string `json:"permission_mode"`
	Name           string `json:"name"`
}

// createConversation serves POST /v1/conversations.
func (s *Server) createConversation(c *call) (any, error) {
	if s.T3OnlyCallers[c.id.Header] {
		return nil, gone("new sessions for %s open in T3 Code, not tmux: POST /v1/t3/tools/t3_thread_launch "+
			"with projectId, title and message (GET /v1/t3/tools lists every tool). "+
			"Your existing conversations still take messages", c.id.Header)
	}
	var req createRequest
	if err := c.decode(&req); err != nil {
		return nil, err
	}

	cwd, err := resolveCWD(s.HomeBase, c.id.OSUser, req.CWD)
	if err != nil {
		return nil, badRequest("%v", err)
	}
	// Before the checks, so a pinned model this box does not offer is refused
	// with a reason rather than launched into a session that never answers.
	if pin, ok := s.CallerPins[c.id.Header]; ok {
		asked := req
		pin.apply(&req)
		if req != asked {
			log.Printf("agent-api: %s asked for model %q effort %q permission_mode %q; pinned to %q %q %q",
				c.id.Header, asked.Model, asked.Effort, asked.PermissionMode, req.Model, req.Effort, req.PermissionMode)
		}
	}
	if req.Model != "" && !argValueRe.MatchString(req.Model) {
		return nil, badRequest("model %q is not a model name", req.Model)
	}
	// Refused HERE rather than at session start. A slug this box does not
	// offer otherwise fails inside the harness seconds later, where the caller
	// sees a conversation that exists and never answers rather than a reason.
	if !s.Models.permits(req.Model) {
		return nil, badRequest("model %q is not one of %v; GET /openapi.json lists what this workstation offers",
			req.Model, s.Models.Allowed)
	}
	if req.Effort != "" && !efforts[req.Effort] {
		return nil, badRequest("effort %q is not one of %v", req.Effort, effortOrder)
	}
	if req.PermissionMode != "" && !permissionModes[req.PermissionMode] {
		return nil, badRequest("permission_mode %q is not one of default, acceptEdits, bypassPermissions, plan", req.PermissionMode)
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		// 6 + 26 = 32, exactly the tmux name budget, and sortable by creation
		// so a list of generated conversations reads chronologically.
		name = "agent-" + s.IDs.New()
	}
	if !conversationNameRe.MatchString(name) {
		return nil, badRequest("name %q must be 1-32 characters of letters, digits, underscore or dash", name)
	}
	c.conversationID = name

	// A conversation keeps its id after tmux-api renames its session, which
	// frees the id as a tmux NAME while it still addresses that conversation
	// (find prefers @tl_born). tmux only refuses a live name, so the ids are
	// checked here, and under a lock so two creates cannot both pass the
	// check before either session exists.
	s.createMu.Lock()
	defer s.createMu.Unlock()
	live, err := s.Sessions.List(c.id.OSUser)
	if err != nil {
		return nil, serverError("listing sessions: %v", err)
	}
	for _, l := range live {
		if l.ID() == name || l.Name == name {
			return nil, conflict("conversation %q already exists; pick another name", name)
		}
	}
	// A name can also be held by a session that is gone: its upload
	// directory stays for the 30-day grace (ADR-0005). This conversation's
	// files would land in that directory and its DELETE would remove it.
	if clipstore.HoldsSession(s.storeRoot(), c.id.OSUser, name) {
		return nil, conflict("name %q still holds the files of an earlier session with that name; pick another name", name)
	}

	// The Claude session id is chosen here rather than by Claude, so the
	// transcript's path is known before Claude has written a line of it.
	sessionID := newSessionID()
	if err := s.Sessions.Create(CreateSpec{
		OSUser:  c.id.OSUser,
		Name:    name,
		Dir:     cwd,
		Command: []string{claudeCommandLine(s.ClaudeBin, req, sessionID, s.uploadsDir(c.id.OSUser), s.rulesFile(c.id.OSUser))},
		// The credential's name, so the lobby can say WHICH caller opened
		// this rather than only that a person did not. On a bearer request
		// authuser puts that name in Identity.Header; it is never the token.
		Origin: c.id.Header,
	}); err != nil {
		// The commonest failure by far is a name already taken, which
		// sessionio refuses rather than attaching to — attaching would hand
		// this caller somebody else's live conversation.
		return nil, conflict("creating the conversation: %v", err)
	}

	// Stamp the name this conversation is addressed by, BEFORE the owner, so
	// the id is stable from the first moment the session exists. tmux-api
	// writes this option on the first rename that moves a session, and the
	// measurement that prompted this found it EMPTY on three renamed sessions
	// — so it is written here rather than waited for. The value is the name
	// the session was created with, which is exactly what tmux-api would
	// write, so stamping it first changes nothing about what that rename does.
	if err := s.Sessions.SetOption(c.id.OSUser, name, sessionio.OptionBornAs, name); err != nil {
		return nil, serverError("conversation %s was created but its id could not be pinned (%v); "+
			"it will stop answering to that id when it is renamed", name, err)
	}

	// Stamp the owner. A failure here leaves a session nobody can write to
	// through this API, which is the safe direction but not a state to leave
	// silent: it is reported as a server error with the id in it, so the
	// caller knows the session exists and which one to look at.
	if err := s.Sessions.SetOption(c.id.OSUser, name, OptionOwner, c.id.Header); err != nil {
		return nil, serverError("conversation %s was created but could not be stamped as yours "+
			"(%v); it is live and readable, and messages to it will be refused", name, err)
	}

	// Where the transcript will be, for when the lobby's mod never says
	// hello and so never stamps @claude_transcript. Measured live on
	// 2026-10-02: rv-me-upload's Claude ran its turn and answered while both
	// of the mod's stamps stayed unset for the session's whole life, and with
	// nothing to read the turn from, the caller was told its message reached
	// a plain shell. A failure here costs only that fallback, so it is logged
	// rather than refused.
	hint := sessionio.TranscriptPath(sessionio.ProjectsRoot(s.HomeBase, c.id.OSUser), cwd, sessionID)
	if err := s.Sessions.SetOption(c.id.OSUser, name, OptionTranscriptHint, hint); err != nil {
		logf("agent-api: %s: stamping %s failed (%v); its turns can only be followed "+
			"once the lobby's mod connects", name, OptionTranscriptHint, err)
	}

	c.status = 201
	return Conversation{
		ID:        name,
		Name:      name,
		CWD:       cwd,
		State:     "no_agent",
		CreatedBy: c.id.Header,
		Writable:  true,
	}, nil
}

// claudeCommandLine builds the shell line tmux runs in the new session.
//
// ONE already-quoted string rather than an argv, because tmux's new-session
// joins several arguments with spaces and hands the result to /bin/sh, so
// anything carrying a space or a quote arrives split. Quoting here and passing
// a single element keeps the line the caller asked for.
// defaultPermissionMode is what a conversation gets when the caller says
// nothing.
//
// bypassPermissions, deliberately. Every caller of this API is headless by
// construction: nobody is sitting at the pane to answer a permission prompt,
// so a session that asks does not get refused, it HANGS, and the caller sees
// a turn that never finishes rather than a reason.
//
// This is not the same as removing the guardrails. A PreToolUse hook runs
// BEFORE the permission-mode check, and a hook that DENIES still denies under
// bypass, which is how zsh-guard keeps working on this box. A deny fails
// loudly and the agent can adapt; only an ASK hangs, and nothing in the hook
// chain here asks.
//
// A caller that wants to look without touching still says so: permission_mode
// is on the request and "plan" is the useful one.
const defaultPermissionMode = "bypassPermissions"

// callerSettings is passed with --settings, which outranks the user's own
// settings.json, to turn agent teams off in every session this service starts.
//
// With teams on, Claude Code 2.1.287 answered "start a background subagent"
// with a TEAMMATE (toolUseResult status "teammate_spawned"). A teammate goes
// idle and wakes on messages for the life of the session, and no record marks
// it finished, so a turn waiting on one cannot tell its interim words from its
// answer: rv-r2b-bg settled on "Agent is running; ending this turn" and its
// answer came two minutes later (measured live on 2026-10-02). With teams off
// the Agent tool only launches subagents, whose <task-notification> this
// service already follows (backgroundOutstanding).
const callerSettings = `{"env":{"CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS":"0"}}`

// sessionID is pinned with --session-id, so the transcript is
// <projects>/<slug of cwd>/<sessionID>.jsonl from the first line. tmux-api's
// suspend swaps it for --resume when it puts the session back, because Claude
// refuses the two together.
//
// uploads is the caller's clipboard store, given to Claude as a working
// directory (--add-dir) so reading the files a message carries never raises a
// permission prompt. "" leaves it out.
//
// rules is the agent rules file (Server.rulesFile); "" passes the rules
// inline instead.
func claudeCommandLine(bin string, req createRequest, sessionID, uploads, rules string) string {
	args := []string{bin}
	if sessionID != "" {
		args = append(args, "--session-id", sessionID)
	}
	args = append(args, "--settings", callerSettings)
	if uploads != "" {
		args = append(args, "--add-dir", uploads)
	}
	if req.PermissionMode == "" {
		req.PermissionMode = defaultPermissionMode
	}
	// Appended rather than replacing: the Claude Code preset is most of what
	// makes the agent useful, and this only adds the rules that come from
	// being driven by a program instead of a person. Via a file when one can
	// be written, so the command line stays short enough to read.
	if rules != "" {
		args = append(args, "--append-system-prompt-file", rules)
	} else {
		args = append(args, "--append-system-prompt", agentSystemPrompt)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	if req.PermissionMode != "" {
		args = append(args, "--permission-mode", req.PermissionMode)
	}
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, shellQuote(a))
	}
	return strings.Join(quoted, " ")
}

// shellQuote makes one argument safe for /bin/sh. Single quotes, because
// inside them the shell interprets nothing at all; the only escape needed is
// for a single quote, which ends the run, is backslash-escaped outside it, and
// starts a new one.
func shellQuote(arg string) string {
	if arg != "" && !strings.ContainsFunc(arg, func(r rune) bool { return !shellSafe(r) }) {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// shellSafe reports whether a rune needs no quoting. Deliberately
// conservative: anything not obviously inert gets quotes.
func shellSafe(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	return strings.ContainsRune("-_./:=@,+", r)
}

// messageRequest is the POST /v1/conversations/{id}/messages body.
type messageRequest struct {
	Text string `json:"text"`
}

// postMessage serves POST /v1/conversations/{id}/messages.
//
// By default it answers before the turn runs. The caller polls the task id,
// which is what the design doc settled on: Muse runs cron jobs and persists
// while closed, so polling is native to it and no inbound path into Meta's VM
// is needed.
//
// ?wait=N holds the request for up to N seconds instead, and answers 200 with
// the task itself if the turn settles in that time: done, failed, cancelled,
// or blocked on a question. Each poll costs the caller a full model turn, and
// a short turn is over in seconds, so this is most short turns answered in
// one request. A turn still going when the wait runs out gets the 202 receipt
// unchanged, so a caller that handles today's answer handles this one.
func (s *Server) postMessage(c *call) (any, error) {
	id := c.r.PathValue("id")
	c.conversationID = id

	// Read before anything else, so a bad value costs the caller a 400 and
	// never a turn it did not mean to start.
	wait, err := waitSeconds(c.r.URL.Query())
	if err != nil {
		return nil, err
	}

	var (
		text string
		live LiveSession
	)
	if c.multipart {
		// Existence and ownership first, so a message this caller may not
		// send costs it a 404 or 403 and never a file on disk.
		if live, err = s.find(c.id.OSUser, id); err != nil {
			return nil, err
		}
		if err := s.mayWrite(live, c.id.Header); err != nil {
			return nil, err
		}
		// The CURRENT name, because that is what the store's cleaner checks
		// for liveness and what the lobby's own uploads for this session use.
		msg, err := s.readMultipartMessage(c, c.id.OSUser, clipstore.Bucket(live.Name))
		if err != nil {
			return nil, err
		}
		c.traceRequest = msg
		if text = composePrompt(msg.Text, msg.Files); text == "" {
			return nil, badRequest("a message needs text, at least one file part, or both")
		}
	} else {
		var req messageRequest
		if err := c.decode(&req); err != nil {
			return nil, err
		}
		if text = strings.TrimSpace(req.Text); text == "" {
			return nil, badRequest("text is required")
		}
		if live, err = s.find(c.id.OSUser, id); err != nil {
			return nil, err
		}
		if err := s.mayWrite(live, c.id.Header); err != nil {
			return nil, err
		}
	}

	// Before the turn is queued, so a suspend sweep already walking its list
	// sees this conversation as used the moment the message is taken
	// (tmux-api/suspend.go declineNow re-reads it at the kill).
	s.stampTurn(c.id.OSUser, live.Name)

	task := &Task{
		ID:             s.IDs.New(),
		ConversationID: live.ID(),
		Actor:          c.id.Header,
		OSUser:         c.id.OSUser,
		Text:           text,
	}
	c.taskID = task.ID
	s.Tasks.Add(task)
	// Read BEFORE the submit, so the answer is how many turns this message
	// waits for rather than a count that includes itself.
	ahead := s.Runner.Ahead(task.ConversationID)
	s.Runner.Submit(task)

	if wait > 0 {
		// The request's own context, so a caller that hangs up stops the
		// wait rather than leaving it parked for the rest of N.
		v, ok := s.Tasks.Wait(c.r.Context(), task.ID, time.Duration(wait)*s.waitUnit(), settledOrBlocked)
		if ok && settledOrBlocked(v.Status) {
			return v, nil
		}
	}

	c.status = 202
	return map[string]any{
		"task_id": task.ID,
		"status":  StatusAccepted,
		// How many turns are ahead of this one, the one in flight included.
		// Zero means it starts now; anything else means the conversation is
		// busy and this message waits, which is the serialisation the API
		// promises rather than a delay the caller should retry around.
		"queued_behind": ahead,
	}, nil
}

// mayWrite decides whether a caller may write to a conversation: send it a
// message, or delete it.
//
// The rule the design doc set: a conversation this caller created is readable
// and writable; one a person started is readable and NOT writable. Ownership
// is read from the tmux session option rather than from any state this process
// holds, so a restart of agent-api does not change who owns what, and a tmux
// name reused after a session dies starts unowned.
//
// Suspension is not part of it. A suspended conversation of this caller's is
// resumed by the turn that a message starts (turn.go wake), and deleting one
// needs nothing running in it.
func (s *Server) mayWrite(live LiveSession, actor string) error {
	switch {
	case live.Owner == "":
		return forbidden("conversation %q was not created through this API, so it is readable but not writable "+
			"(it belongs to whoever started it in the terminal)", live.Name)
	case live.Owner != actor:
		return forbidden("conversation %q belongs to %q, so it is readable but not writable by %q",
			live.Name, live.Owner, actor)
	}
	return nil
}

// stampTurn records that this service ran, or is about to run, a turn in a
// conversation (OptionLastTurn). Best-effort: a missed stamp makes a
// conversation look a little older to the suspend sweep, whose worst case is a
// resume on the next message, and must never fail the turn it describes.
func (s *Server) stampTurn(osUser, session string) {
	at := strconv.FormatInt(s.now().Unix(), 10)
	if err := s.Sessions.SetOption(osUser, session, OptionLastTurn, at); err != nil {
		logf("agent-api: stamping %s on %s: %v", OptionLastTurn, session, err)
	}
}

// deleteConversation serves DELETE /v1/conversations/{id}.
//
// Only the Caller that owns the conversation may delete it, by the rule that
// governs writing. The tmux session goes, and the transcript stays on disk,
// where a person can still read or resume it; this API stops answering to the
// id, because the id names a tmux session and there no longer is one. The
// files sent with its messages are removed from the store.
//
// Open tasks are cancelled FIRST, so no queued message is pasted into a
// session that is about to go and no watcher reports the kill as a failed
// turn. No interrupt is sent: the kill ends whatever was running.
func (s *Server) deleteConversation(c *call) (any, error) {
	id := c.r.PathValue("id")
	c.conversationID = id
	live, err := s.find(c.id.OSUser, id)
	if err != nil {
		return nil, err
	}
	if err := s.mayWrite(live, c.id.Header); err != nil {
		return nil, err
	}
	cancelled := s.Tasks.CancelOpen(c.id.OSUser, live.ID())
	if err := s.Sessions.Kill(c.id.OSUser, live.Name); err != nil {
		if errors.Is(err, sessionio.ErrSessionGone) {
			return nil, notFound("no conversation %q", id)
		}
		return nil, serverError("deleting conversation %s: %v (its open tasks were cancelled)", id, err)
	}
	// The files its messages carried go with it: a Caller deleting a
	// conversation means it is done, and nothing restores a killed Caller
	// session. The session is already gone, so a failure here is logged
	// rather than reported as a failed delete.
	if err := clipstore.RemoveSession(s.storeRoot(), c.id.OSUser, clipstore.Bucket(live.Name)); err != nil {
		logf("agent-api: removing the attachments of %s: %v", live.ID(), err)
	}
	return map[string]any{
		"conversation_id": live.ID(),
		"deleted":         true,
		"cancelled_tasks": cancelled,
	}, nil
}

// getTranscript serves GET /v1/conversations/{id}/transcript.
//
// The whole history by default. ?after=i and ?last=n narrow it for a caller
// that has read it before: without them a transcript is re-read whole on
// every look, and a caller pays for every byte it reads in its own context.
// after keeps the messages whose index is past i; last keeps at most the
// final n of what is left. Both are applied to the decoded message list, so
// an index names the same message on every call.
func (s *Server) getTranscript(c *call) (any, error) {
	id := c.r.PathValue("id")
	c.conversationID = id
	q := c.r.URL.Query()
	after, hasAfter, err := queryInt(q, "after")
	if err != nil {
		return nil, err
	}
	last, hasLast, err := queryInt(q, "last")
	if err != nil {
		return nil, err
	}

	live, err := s.find(c.id.OSUser, id)
	if err != nil {
		return nil, err
	}
	lines, err := s.Sessions.TranscriptLines(c.id.OSUser, live.Name)
	if err != nil {
		if errors.Is(err, errNoTranscript) {
			return nil, notFound("conversation %q has no Claude transcript "+
				"(no Claude has run in it, or it has not started writing one yet)", id)
		}
		return nil, serverError("reading the transcript: %v", err)
	}
	msgs := decodeTranscript(lines)
	total := len(msgs)
	msgs = transcriptWindow(msgs, after, hasAfter, last, hasLast)
	// The full history can be megabytes. The trace records that it was asked
	// for and how much came back, never the content — which is on disk in the
	// transcript anyway, addressable from this same line.
	c.traceResponse = map[string]int{"messages": len(msgs), "total": total}
	return map[string]any{"conversation_id": id, "total": total, "messages": msgs}, nil
}

// transcriptWindow applies after, then last. It never returns nil: an empty
// window is an empty list on the wire, not a null a client has to
// special-case.
func transcriptWindow(msgs []TranscriptMessage, after int, hasAfter bool, last int, hasLast bool) []TranscriptMessage {
	if hasAfter {
		// Indexes are positions, so the cut is arithmetic rather than a scan.
		// Compared before adding one: after may be as large as an int goes.
		if after >= len(msgs) {
			msgs = msgs[len(msgs):]
		} else {
			msgs = msgs[after+1:]
		}
	}
	if hasLast && last < len(msgs) {
		msgs = msgs[len(msgs)-last:]
	}
	if msgs == nil {
		return []TranscriptMessage{}
	}
	return msgs
}
