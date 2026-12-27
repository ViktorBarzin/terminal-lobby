package main

import (
	"net/http"

	"terminal-lobby/sessionio"
)

// paneReader reads what a session's pane is showing. An interface so a route
// is tested without tmux; production passes the Injector.
type paneReader interface {
	CapturePane(osUser, session string) (string, error)
}

// paneStateReader is what GET /pane needs from the injector: the pane, and
// the session's hook state.
type paneStateReader interface {
	paneReader
	State(osUser, session string) string
	CapturePaneStyled(osUser, session string) (string, error)
}

// handlePane answers what the session's pane shows now, and its hook state.
// The Text view reads it to mirror a blocking prompt, which the transcript
// does not report while it is pending (ADR-0010), and the mode and the model
// a fresh session has not written anywhere yet.
//
// A session with no transcript is read too. A fresh Claude on its folder-trust
// dialog has written none, so session-events has not registered it, and a 404
// here left the Text view showing an idle, empty session (deployed review
// round 5, 2026-09-29). The read is of the caller's own tmux session as their
// own OS user, as the terminal view is, so a transcript adds no permission; a
// session that is not there fails the capture and is a 404.
func handlePane(p paneStateReader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		osUser, session := osUserFrom(r.Context()), r.PathValue("session")
		q := r.URL.Query()
		// ?status=1 adds the statusLine rows Claude draws under its input box,
		// which the Text view shows as chips (spec 004, chips.follow-pane). They
		// need the styled capture, so the read makes that one capture and
		// derives the plain pane from it: the poll stays one tmux call.
		wantStatus := q.Get("status") == "1"
		var text, styled string
		var err error
		if wantStatus {
			styled, err = p.CapturePaneStyled(osUser, session)
			text = sessionio.StripEscapes(styled)
		} else {
			text, err = p.CapturePane(osUser, session)
		}
		if err != nil {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		// ?draft=1 adds what is typed on Claude's input line and not yet sent,
		// which the Text view takes into its own box when it comes on screen:
		// words left there from the Terminal were otherwise invisible in Text
		// (switch record 2026-12-15). Opt-in, so the mode walk's repeated reads
		// do not pay for a second capture.
		var draft *string
		if q.Get("draft") == "1" {
			if !wantStatus {
				if styled, err = p.CapturePaneStyled(osUser, session); err != nil {
					styled = ""
				}
			}
			d, _ := sessionio.BoxText(styled)
			draft = &d
		}
		// A pointer so "nothing between the box and the mode line" ([]) and
		// "the foot cannot be read" (absent, the client keeps its last
		// reading) stay apart, and a read without ?status=1 is unchanged.
		var status *[]string
		if wantStatus {
			if rows := sessionio.StatusLineRows(styled); rows != nil {
				status = &rows
			}
		}
		writeJSON(w, struct {
			Pane   string    `json:"pane"`
			State  string    `json:"state"`
			Draft  *string   `json:"draft,omitempty"`
			Status *[]string `json:"status,omitempty"`
		}{text, p.State(osUser, session), draft, status})
	}
}
