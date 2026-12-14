package main

// Switch records (ADR-0050): when someone leaves the Text view for the
// Terminal, the lobby keeps what both views were showing, so we can see what
// the Text view got wrong at that moment.
//
//	POST /sessions/{name}/switch-record {id, phase, facts, text}
//
// phase "text_to_terminal" is the switch itself and carries the Text view's
// visible lines; "terminal_end" closes the Terminal visit and carries none.
// Both get the pane's visible screen and its running command, captured here
// rather than sent by the browser, so the copy is what tmux had.
//
// This is the one exception to ADR-0006's rule that usage data holds no
// content. It never reaches Loki: a record is a file under
// /var/lib/tmux-api/switches/<os user>/<UTC date>/, 0700 folders and 0600
// files owned by the service's own user, so only an admin reads it. A write
// prunes that person's date folders older than 30 days.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	// switchRecordRoot and switchRecordNow are test seams.
	switchRecordRoot = "/var/lib/tmux-api/switches"
	switchRecordNow  = time.Now
)

const (
	maxSwitchRecordBody = 64 << 10
	maxSwitchRecordText = 32 << 10
	switchRecordDays    = 30
)

// The id joins a record to its view.switched and terminal.visit events. It
// lands in no path, but is still held to a plain shape.
var switchRecordIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)

var switchRecordPhases = map[string]bool{"text_to_terminal": true, "terminal_end": true}

type switchRecordRequest struct {
	ID    string         `json:"id"`
	Phase string         `json:"phase"`
	Facts map[string]any `json:"facts"`
	Text  string         `json:"text"`
}

// switchRecord is the file's shape.
type switchRecord struct {
	ID       string         `json:"id"`
	Phase    string         `json:"phase"`
	User     string         `json:"user"`
	Session  string         `json:"session"`
	TS       string         `json:"ts"`
	Facts    map[string]any `json:"facts"`
	TextView string         `json:"text_view,omitempty"`
	Pane     string         `json:"pane"`
	PaneCmd  string         `json:"pane_cmd"`
	Build    string         `json:"build,omitempty"`
}

// recordSwitch handles the route. osUser is the server the session lives in;
// viewer is the person who switched, which is a guest's own account when
// they were looking at someone else's session.
func recordSwitch(w http.ResponseWriter, r *http.Request, osUser, viewer, name string) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSwitchRecordBody))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	var req switchRecordRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if !switchRecordPhases[req.Phase] {
		http.Error(w, "invalid phase", http.StatusBadRequest)
		return
	}
	if !switchRecordIDRe.MatchString(req.ID) {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	pane, err := tmuxCmd(osUser, "capture-pane", "-p", "-J", "-t", name).Output()
	if err != nil {
		var msg string
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			msg = string(exitErr.Stderr)
		}
		if isNoSuchTarget(msg) {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		// The screen is half the record; the other half is still worth
		// keeping, so a failed capture is logged and written empty.
		log.Printf("switch-record: capture-pane %s as %s failed: %v: %s", name, osUser, err, msg)
	}
	cmd, _ := tmuxCmd(osUser, "display-message", "-p", "-t", name, "#{pane_current_command}").Output()

	now := switchRecordNow().UTC()
	rec := switchRecord{
		ID:       req.ID,
		Phase:    req.Phase,
		User:     viewer,
		Session:  name,
		TS:       now.Format("2006-01-02T15:04:05.000Z"),
		Facts:    map[string]any(sanitizeAttrs(req.Facts)),
		TextView: clipUTF8(req.Text, maxSwitchRecordText),
		Pane:     string(pane),
		PaneCmd:  strings.TrimSpace(string(cmd)),
		Build:    buildID,
	}
	userDir := filepath.Join(switchRecordRoot, viewer)
	dayDir := filepath.Join(userDir, now.Format("2006-01-02"))
	file := fmt.Sprintf("%s-%s-%s.json", now.Format("20060102T150405.000Z"), name, req.Phase)
	if err := os.MkdirAll(userDir, 0o700); err != nil {
		log.Printf("switch-record: %v", err)
		http.Error(w, "could not store", http.StatusInternalServerError)
		return
	}
	if err := writeAtomicJSON(dayDir, "switch.*.tmp", filepath.Join(dayDir, file), rec); err != nil {
		log.Printf("switch-record: %v", err)
		http.Error(w, "could not store", http.StatusInternalServerError)
		return
	}
	pruneSwitchRecords(userDir, now)
	w.WriteHeader(http.StatusNoContent)
}

// pruneSwitchRecords removes the date folders under userDir older than the
// keep window. A folder whose name is not a date is left alone.
func pruneSwitchRecords(userDir string, now time.Time) {
	entries, err := os.ReadDir(userDir)
	if err != nil {
		return
	}
	cutoff := now.AddDate(0, 0, -switchRecordDays).Format("2006-01-02")
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := time.Parse("2006-01-02", e.Name()); err != nil {
			continue
		}
		if e.Name() < cutoff {
			if err := os.RemoveAll(filepath.Join(userDir, e.Name())); err != nil {
				log.Printf("switch-record prune: %v", err)
			}
		}
	}
}

// clipUTF8 cuts s to at most max bytes without splitting a character: the
// Text view is often Cyrillic, two bytes a letter.
func clipUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "")
}
