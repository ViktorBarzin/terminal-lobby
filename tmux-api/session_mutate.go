package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os/exec"
	"strings"

	"terminal-lobby/clipstore"
	"terminal-lobby/slug"
	"terminal-lobby/t3client"
	"terminal-lobby/telemetry"
)

func handleSessionByName(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/sessions/")
	path = strings.TrimSuffix(path, "/")
	parts := strings.Split(path, "/")
	name := parts[0]
	if !sessionNameRe.MatchString(name) {
		http.Error(w, "invalid session name", http.StatusBadRequest)
		return
	}
	osUser := resolveOSUser(w, r)
	if osUser == "" {
		return
	}
	// A T3 row's alias is not a tmux session: rename and archive go to the
	// user's T3, and every tmux verb is refused (t3_routes.go).
	if t3client.IsAlias(name) {
		handleT3Session(w, r, osUser, name, parts[1:])
		return
	}
	// A guest names the session's owner with ?owner=; from here on every verb
	// runs in the owner's server, as the terminal attach does (ADR-0043).
	osUser, guest, status := guestTarget(r, osUser, name)
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}

	if len(parts) == 1 {
		if r.Method != http.MethodDelete {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		killSession(r.Context(), w, osUser, name, guest)
		return
	}
	if len(parts) == 2 && parts[1] == "rename" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		renameSession(w, r, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "title" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		setSessionTitle(w, r, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "origin" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		setSessionOrigin(w, r, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "state" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		setSessionState(w, r, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "copy-mode" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		copyModeSession(w, r, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "grid" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sizeSessionGrid(w, r, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "resume" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		resumeSession(r.Context(), w, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "restart" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		restartSession(r.Context(), w, osUser, name)
		return
	}
	if len(parts) == 2 && parts[1] == "switch-record" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// The record is the person who pressed the switch: a guest's own
		// account, and an admin's own under ?as=, never the account watched.
		viewer := resolveRealOSUser(w, r)
		if viewer == "" {
			return
		}
		recordSwitch(w, r, osUser, viewer, name)
		return
	}
	if len(parts) == 2 && parts[1] == "capture" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		captureSession(w, osUser, name)
		return
	}
	http.Error(w, "not found", http.StatusNotFound)
}

// killResponse is the body of a successful DELETE /sessions/{name}.
//
// The DELETE used to answer 204 with nothing at all. It answers 200 with this
// because the lobby lets someone undo a kill after the eight-second grace
// window has elapsed and the session is really gone
// (frontend-v2/src/store/undo.kill.ts), and only the server knows which
// snapshot it would come back out of.
//
// Resurrect is exactly POST /restore's body, so the client posts back what it
// was handed instead of translating between two spellings of one fact. It is
// absent when nothing snapshotted the session, which the lobby reports as a
// kill it cannot take back rather than promising an undo that would fail.
//
// A client that reads only the status is unaffected by the change: qa_driver
// just returns the number, and the lobby treats a 204 and a 200 with no record
// alike (lib/lobby-api.ts asRestoreSelection).
type killResponse struct {
	Resurrect *restoreSelection `json:"resurrect,omitempty"`
}

// guest is the account that asked, when it is not the owner's own request
// (guestTarget); the owner is then told who killed it.
func killSession(ctx context.Context, w http.ResponseWriter, osUser, name, guest string) {
	// Ask tmux whether the session is even there, BEFORE anything privileged
	// runs. The snapshot below is a root tmux-persist run that walks every
	// mapped user (snapshots.go resurrectRecordFor), and taking it first meant
	// a request naming a session nobody has still paid for one: `DELETE
	// /sessions/nope` did the whole save and then answered 404, so a loop of
	// them was an unbounded amount of root work for a caller who owns nothing.
	// One extra tmux round trip is the price of not offering that.
	if !hasSession(osUser, name) {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	// Before the kill, never after: a snapshot taken afterwards is of a box this
	// session has already left, which is the same as no snapshot at all. Nil
	// when it could not be taken, which costs the undo and nothing else. See
	// resurrectRecordFor (snapshots.go) for why a kill snapshots in the first
	// place.
	resurrect := resurrectRecordFor(osUser, name)
	// The transcript stamp is a tmux option and dies with the session, so a
	// link to it records the conversation now, while it can still be read
	// (links_transcript.go).
	noteLinkTranscriptsBeforeKill(osUser)
	title := titleStoreInstance.get(osUser, name)
	if err := killTmuxSession(osUser, name); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "can't find session") || strings.Contains(msg, "no server running") {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		log.Printf("kill-session %s as %s failed: %v", name, osUser, err)
		http.Error(w, "kill-session failed", http.StatusInternalServerError)
		return
	}
	// Reaching here is still the only proof anywhere on the box that a session
	// was destroyed on PURPOSE — an OOM, a crashed tmux server or a reboot
	// never leaves one. Until ADR-0029 that fact was also posted to the user's
	// T3 syncer, which archived the mirrored thread; the bridge is gone and
	// nothing subscribes to it now. The two steps below are what the
	// distinction buys today.
	//
	// A UI kill is deliberate — drop the session's project assignment.
	// (Deaths outside the API keep theirs so a restore regroups them.)
	// Remember it first: the picker can restore this session from an older
	// snapshot long after the layout has forgotten where it went, and landing
	// in Ungrouped is where a recovered session is hardest to find again.
	rememberKilledAssignment(osUser, name)
	// The title STAYS, unlike the layout entry and the manifest row. Those two
	// describe a session that is running; a title describes one that existed,
	// and the picker restores a killed session from an older snapshot long
	// after both are gone. Since ADR-0019 a name is a minted id, so the reuse
	// this used to guard against cannot happen, and dropping the title only
	// left the picker showing that id. pruneLocked still bounds the file.
	if err := layoutStoreInstance.removeSession(osUser, name); err != nil {
		log.Printf("layout cleanup after killing %s for %s failed: %v", name, osUser, err)
	}
	// …and drop it from the tmux-persist manifest, for the same reason. POST
	// /restore recreates every manifest row that is not currently live, and the
	// manifest is only rewritten every 5 min by tmux-persist-save.timer — so
	// without this the Restore button resurrects a session the user just chose
	// to kill, relaunching `claude --resume <uuid>` when the row carries one.
	// Only a kill THROUGH this handler forgets: an OOM or a crashed tmux server
	// never reaches here, so the recovery restore exists for still works.
	// Best-effort — tmux is already gone, so a failed forget is a log line, not
	// a 500 the UI would render as "kill failed".
	forget := exec.Command(sudoBinary, "-n", persistForgetWrapper, osUser, name)
	if out, err := forget.CombinedOutput(); err != nil {
		log.Printf("persist-forget after killing %s for %s failed: %v: %s", name, osUser, err, strings.TrimSpace(string(out)))
	}
	sessionsCacheInstance.invalidate(osUser)
	killed := telemetry.Attrs{"tl.session": name, "tl.client": "api"}
	if guest != "" {
		killed["tl.by"] = guest
		log.Printf("guest kill: %s killed %s/%s", guest, osUser, name)
		pushGuestKilled(osUser, guest, name, title)
	}
	events.EmitContext(ctx, "session.killed", osUser, killed)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	// The kill has already happened, so a body that does not reach the client
	// costs the undo and nothing else. There is also nothing left to report it
	// with: the status line has gone out.
	_ = json.NewEncoder(w).Encode(killResponse{Resurrect: resurrect})
}

func renameSession(w http.ResponseWriter, r *http.Request, osUser, oldName string) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	newName := strings.TrimSpace(body.Name)
	if !sessionNameRe.MatchString(newName) {
		http.Error(w, "invalid new name", http.StatusBadRequest)
		return
	}
	// The shape of a T3 row's alias is the T3 routes', so a tmux session
	// cannot take it.
	if t3client.IsAlias(newName) {
		http.Error(w, "that name is reserved for T3 sessions", http.StatusBadRequest)
		return
	}
	if newName == oldName {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// Refused before tmux moves, because afterwards it is too late: the
	// cascade cannot merge two sessions' images, so the session would carry
	// the name while its uploads went into the other session's directory.
	if clipstore.HoldsSession(sessionImageRoot, osUser, newName) {
		http.Error(w, "target name still holds the images of an earlier session", http.StatusConflict)
		return
	}
	if !renameTmuxSession(w, osUser, oldName, newName) {
		return
	}
	carryRenameAcrossStores(osUser, oldName, newName)
	sessionsCacheInstance.invalidate(osUser)
	events.EmitContext(r.Context(), "session.renamed", osUser, telemetry.Attrs{
		"tl.from": oldName, "tl.to": newName, "tl.client": "api",
	})
	w.WriteHeader(http.StatusNoContent)
}

// setSessionTitle is POST /sessions/{name}/title — every retitle there is.
//
// The title is what everyone reads, and since ADR-0022 the tmux NAME follows
// it, so the surfaces the lobby does not draw (`tmux ls`, the status bar, the
// window title) read as words again. name_from_title.go holds that rule and
// the six stores a rename has to carry. PATCH /sessions/{name} used to carry a
// rename alongside the stamp; the rename is derived now, so a caller has
// nothing to supply.
//
// Three callers: the lobby stamping a title onto a session it has just created
// (creation reaches no server, so this is the first the API hears of it),
// editing one from a card, and clearing a title back to nothing. Clearing
// leaves the name where it is: an empty title derives nothing, and inventing a
// name for a running session would be worse than keeping a stale one.
func setSessionTitle(w http.ResponseWriter, r *http.Request, osUser, name string) {
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	title := slug.CleanTitle(body.Title)
	if !stampTitle(w, osUser, name, title) {
		return
	}
	// After the stamp, never before: a rename that landed first would leave a
	// session named for a title it does not carry if the stamp then failed.
	name = renameToDerivedName(r.Context(), osUser, name, title, "api")
	sessionsCacheInstance.invalidate(osUser)
	events.EmitContext(r.Context(), "session.retitled", osUser, telemetry.Attrs{
		"tl.session": name, "tl.client": "api",
	})
	w.WriteHeader(http.StatusNoContent)
}

// setSessionOrigin is POST /sessions/{name}/origin — the rescue
// (docs/plans/2026-09-06-test-session-origin-design.md).
//
// One caller: dropping a card out of the System group, or out of a Caller's
// group (CONTEXT.md: Origin). The drop already writes the layout, and this is
// how it says the same thing on the SERVER, so the session becomes a person's
// for the push sender and the telemetry rules too rather than only in the
// browser that moved it. Without it, a
// rescued session would sit in a project in the sidebar and still be silent.
//
// Only `user` and `test` are accepted. Those are the only two values the lobby
// itself writes (origin.go). A Caller's name is agent-api's to stamp, and the
// absence of the option is a state no caller has a reason to ask for, because
// a session with no origin already reads as system and that is exactly what
// the drag is undoing.
//
// The shape is setSessionTitle's, and so are the reasons behind each part of
// it: the pane target form so a name cannot resolve by prefix onto a sibling,
// tmuxTargetMissing so all four spellings of "it is gone" become a 404 the
// lobby reads as gone instead of broken, and the cache invalidated so the very
// next poll carries the new value rather than a body built before the stamp.
//
// No event is emitted. The catalog has no name for this yet, and an event
// about a session the record was told to start keeping is the one event the
// drop rule would most likely still refuse (telemetry.go).
func setSessionOrigin(w http.ResponseWriter, r *http.Request, osUser, name string) {
	var body struct {
		Origin string `json:"origin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	origin := strings.TrimSpace(body.Origin)
	if origin != originUser && origin != originTest {
		http.Error(w, "invalid origin", http.StatusBadRequest)
		return
	}
	if msg, err := setOriginOption(osUser, name, origin); err != nil {
		if tmuxTargetMissing(msg) {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		log.Printf("set %s on %s as %s failed: %v: %s", originOption, name, osUser, err, msg)
		http.Error(w, "set-option failed", http.StatusInternalServerError)
		return
	}
	sessionsCacheInstance.invalidate(osUser)
	w.WriteHeader(http.StatusNoContent)
}

// stampTitle writes @title onto a live session and mirrors it into the titles
// store, which is what carries it across a restore. An empty title UNSETS the
// option rather than setting it to "", so a session goes back to showing its
// name. Writes the response and returns false when it could not.
//
// The title reaches tmux as one argv element, never a shell word, so no
// escaping question arises for the arbitrary text it carries.
func stampTitle(w http.ResponseWriter, osUser, name, title string) bool {
	args := []string{"set-option", "-t", exactPane(name), sessionTitleOption, title}
	if title == "" {
		// Measured on 3.4: unsetting an option that was never set exits 0
		// silently, so clearing a title needs no "was it set" check.
		args = []string{"set-option", "-u", "-t", exactPane(name), sessionTitleOption}
	}
	if out, err := tmuxCmd(osUser, args...).CombinedOutput(); err != nil {
		msg := string(out)
		if tmuxTargetMissing(msg) {
			http.Error(w, "session not found", http.StatusNotFound)
			return false
		}
		log.Printf("set %s on %s as %s failed: %v: %s", sessionTitleOption, name, osUser, err, msg)
		http.Error(w, "set-option failed", http.StatusInternalServerError)
		return false
	}
	if err := titleStoreInstance.set(osUser, name, title); err != nil {
		// The option landed, so the title is live; only its survival across a
		// restore is at risk. Not worth failing a request the user watched
		// succeed.
		log.Printf("title memory: remembering %s/%s failed: %v", osUser, name, err)
	}
	return true
}

// renameTmuxSession performs the tmux half of a rename and maps its failures
// onto statuses. Writes the response and returns false when it did.
func renameTmuxSession(w http.ResponseWriter, osUser, oldName, newName string) bool {
	out, err := tmuxCmd(osUser, "rename-session", "-t", exactSession(oldName), newName).CombinedOutput()
	if err == nil {
		return true
	}
	msg := string(out)
	if tmuxTargetMissing(msg) {
		http.Error(w, "session not found", http.StatusNotFound)
		return false
	}
	if strings.Contains(msg, "duplicate session") || strings.Contains(msg, "session already exists") {
		http.Error(w, "target name already exists", http.StatusConflict)
		return false
	}
	log.Printf("rename-session %s→%s as %s failed: %v: %s", oldName, newName, osUser, err, msg)
	http.Error(w, "rename-session failed", http.StatusInternalServerError)
	return false
}

// tmuxTargetMissing recognises "the thing you named is not there" across the
// verbs this service runs. The spelling differs by verb and by how the server
// is missing — measured on 3.4: kill/rename say "can't find session",
// set-option says "no such session", a stopped server says "no server
// running", and a socket whose directory is gone says "error connecting to".
// All four mean the same thing to a caller: 404.
func tmuxTargetMissing(msg string) bool {
	for _, s := range []string{
		"can't find session", "no such session",
		"no server running", "error connecting to",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// carryRenameAcrossStores lives in rename_cascade.go — every store that keys
// on a session's name, moved together.
