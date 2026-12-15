package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakePanes stands in for the injector's pane reads.
type fakePanes struct {
	pane string
	err  error
}

func (f fakePanes) CapturePane(osUser, session string) (string, error) { return f.pane, f.err }
func (f fakePanes) State(osUser, session string) string                { return "done" }
func (f fakePanes) CapturePaneStyled(osUser, session string) (string, error) {
	return f.pane, f.err
}

func servePane(t *testing.T, p paneStateReader, session string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pane/{session}", handlePane(p))
	r := httptest.NewRequest(http.MethodGet, "/pane/"+session, nil)
	r = r.WithContext(context.WithValue(r.Context(), osUserKey, "wizard"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// A fresh Claude on its folder-trust dialog has written no transcript, so
// session-events has not registered it, and the pane read answered 404: the
// Text view could not see the dialog and showed an idle, empty session
// (deployed review round 5, 2026-09-29). The pane is the user's own session in
// their own tmux either way, so it is read whether or not a transcript is.
func TestPaneReadsASessionWithNoTranscriptYet(t *testing.T) {
	w := servePane(t, fakePanes{pane: " ❯ No, exit\n   Yes, I trust this folder\n"}, "fresh1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "trust this folder") {
		t.Fatalf("GET /pane = %d %q, want 200 with the pane", w.Code, w.Body.String())
	}
}

// A session that is not there at all is still a 404.
func TestPaneAnswersNotFoundForASessionThatIsNotThere(t *testing.T) {
	w := servePane(t, fakePanes{err: errors.New("can't find session")}, "gone1")
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET /pane = %d, want 404", w.Code)
	}
}

// styledPanes is fakePanes with a styled capture, for the draft read.
type styledPanes struct {
	fakePanes
	styled string
}

func (s styledPanes) CapturePaneStyled(osUser, session string) (string, error) {
	return s.styled, s.err
}

// Words left unsent on Claude's input line are invisible to the Text view,
// which made emo go back to the Terminal to send them (switch record
// 2026-12-15). Asked for with ?draft=1, the pane read says what the box holds,
// and a dim suggestion in an empty box is not a draft.
func TestPaneReadsTheDraftOnClaudesInputLine(t *testing.T) {
	rule := "\x1b[38;5;244m────────────────\x1b[39m"
	typed := styledPanes{fakePanes{pane: "plain"}, "x\n" + rule + "\n\x1b[39m❯ will this module work?\n" + rule + "\n"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pane/{session}", handlePane(typed))
	for _, c := range []struct {
		url  string
		want string
	}{
		{"/pane/s1?draft=1", `"draft":"will this module work?"`},
		{"/pane/s1", `"pane":"plain"`},
	} {
		r := httptest.NewRequest(http.MethodGet, c.url, nil)
		r = r.WithContext(context.WithValue(r.Context(), osUserKey, "wizard"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("GET %s = %d %q, want %s", c.url, w.Code, w.Body.String(), c.want)
		}
	}
	empty := styledPanes{fakePanes{pane: "plain"}, "x\n" + rule + "\n\x1b[39m❯ \x1b[2mTry \"fix lint\"\x1b[0m\n" + rule + "\n"}
	w := servePaneURL(t, empty, "/pane/s1?draft=1")
	if !strings.Contains(w.Body.String(), `"draft":""`) {
		t.Errorf("a suggestion read as a draft: %q", w.Body.String())
	}
}

func servePaneURL(t *testing.T, p paneStateReader, url string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pane/{session}", handlePane(p))
	r := httptest.NewRequest(http.MethodGet, url, nil)
	r = r.WithContext(context.WithValue(r.Context(), osUserKey, "wizard"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}
