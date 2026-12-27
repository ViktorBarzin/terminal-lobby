package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// countingPanes records which captures a pane read made, so a test can tell
// one tmux call from two.
type countingPanes struct {
	plain, styled string
	err           error
	plainCalls    *int
	styledCalls   *int
}

func (c countingPanes) CapturePane(osUser, session string) (string, error) {
	*c.plainCalls++
	return c.plain, c.err
}
func (c countingPanes) State(osUser, session string) string { return "done" }
func (c countingPanes) CapturePaneStyled(osUser, session string) (string, error) {
	*c.styledCalls++
	return c.styled, c.err
}

func newCountingPanes(plain, styled string, err error) countingPanes {
	return countingPanes{plain: plain, styled: styled, err: err, plainCalls: new(int), styledCalls: new(int)}
}

// A foot drawn the way CLI 2.1.28x on tmux 3.4 draws it: the box, the
// statusLine row (with an OSC 8 link) and the mode line.
func styledFoot(rows ...string) string {
	rule := "\x1b[38;5;244m────────────────\x1b[39m"
	foot := "answer\n" + rule + "\n\x1b[39m❯\u00a0\n" + rule + "\n"
	for _, r := range rows {
		foot += r + "\n"
	}
	return foot + "\x1b[38;5;244m  \x1b[38;5;220m⏵⏵ auto mode on\x1b[39m \x1b[38;5;248m(shift+tab to cycle)\x1b[39m\n"
}

// chips.follow-pane: with ?status=1 the poll still makes one tmux call, a
// styled capture, and the plain pane comes from it with every escape removed.
func TestPaneStatusRows_chipsFollowPane(t *testing.T) {
	row := "\x1b[39m  \x1b[32m\x1b]8;;file:///tmp/x\x1b\\/tmp/x\x1b]8;;\x1b\\ \x1b[38;5;248m| \x1b[33m💰 $0.00\x1b[39m"
	p := newCountingPanes("unused plain capture", styledFoot(row), nil)
	w := servePaneURL(t, p, "/pane/s1?status=1")
	var body struct {
		Pane   string    `json:"pane"`
		State  string    `json:"state"`
		Status *[]string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET /pane?status=1 = %d %q (%v)", w.Code, w.Body.String(), err)
	}
	want := []string{"\x1b[39m\x1b[32m/tmp/x \x1b[38;5;248m| \x1b[33m💰 $0.00\x1b[39m"}
	if body.Status == nil || !reflect.DeepEqual(*body.Status, want) {
		t.Errorf("status = %#v, want %q", body.Status, want)
	}
	if strings.Contains(body.Pane, "\x1b") || !strings.Contains(body.Pane, "/tmp/x | 💰 $0.00") ||
		!strings.Contains(body.Pane, "⏵⏵ auto mode on (shift+tab to cycle)") {
		t.Errorf("pane = %q, want the styled capture with its escapes removed", body.Pane)
	}
	if *p.plainCalls != 0 || *p.styledCalls != 1 {
		t.Errorf("captures: %d plain, %d styled, want 0 and 1", *p.plainCalls, *p.styledCalls)
	}

	both := newCountingPanes("unused", styledFoot(row), nil)
	w = servePaneURL(t, both, "/pane/s1?status=1&draft=1")
	if !strings.Contains(w.Body.String(), `"draft":""`) || *both.styledCalls != 1 || *both.plainCalls != 0 {
		t.Errorf("status and draft together: %q with %d plain, %d styled captures, want one styled",
			w.Body.String(), *both.plainCalls, *both.styledCalls)
	}

	gone := newCountingPanes("", "", errors.New("can't find session"))
	if w := servePaneURL(t, gone, "/pane/gone1?status=1"); w.Code != http.StatusNotFound {
		t.Errorf("GET /pane?status=1 of a missing session = %d, want 404", w.Code)
	}
}

// chips.keep-last: a box and mode line with nothing between is "status":[]; a
// foot that cannot be read leaves the field out, so the client keeps its last
// reading.
func TestPaneStatusRows_chipsKeepLast(t *testing.T) {
	w := servePaneURL(t, newCountingPanes("", styledFoot(), nil), "/pane/s1?status=1")
	if !strings.Contains(w.Body.String(), `"status":[]`) {
		t.Errorf("nothing between box and mode line: %q, want \"status\":[]", w.Body.String())
	}
	dialog := "  \x1b[1mSelect model\x1b[0m\n    1. Default\n"
	w = servePaneURL(t, newCountingPanes("", dialog, nil), "/pane/s1?status=1")
	if strings.Contains(w.Body.String(), `"status"`) {
		t.Errorf("a dialog over the foot: %q, want no status field", w.Body.String())
	}
}

// chips.follow-pane: a read that does not ask for the status is the body it
// was before, from the plain capture alone.
func TestPaneWithoutStatus_chipsFollowPaneBodyUnchanged(t *testing.T) {
	p := newCountingPanes("plain", styledFoot("  row"), nil)
	w := servePaneURL(t, p, "/pane/s1")
	if got, want := w.Body.String(), "{\"pane\":\"plain\",\"state\":\"done\"}\n"; got != want {
		t.Errorf("GET /pane = %q, want %q", got, want)
	}
	if *p.plainCalls != 1 || *p.styledCalls != 0 {
		t.Errorf("captures: %d plain, %d styled, want 1 and 0", *p.plainCalls, *p.styledCalls)
	}
}
