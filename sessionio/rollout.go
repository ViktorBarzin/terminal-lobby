package sessionio

import (
	"errors"
	"os/exec"
	"regexp"
	"strings"
)

// What restarting a Claude that predates the lobby's mod needs (ADR-0036).
//
// A Claude started before the mod existed has no event stream, and the only
// way to give it one is to start it again on the same conversation. That is
// done only once it is safe: Claude idle, no background work, no dialog, and
// nothing typed on its input line. These are the readings that decide it, and
// the command that restarts it.

// PoolSlotPrefix names the lobby's prewarmed sessions: a Claude started ahead
// of need with no conversation yet, so it restarts as it was started.
const PoolSlotPrefix = "__terminal_lobby_prewarmed_pool_slot__"

// RolloutSession is one tmux session as the restart reads it.
type RolloutSession struct {
	Name       string
	State      string // @claude_state
	Background string // @claude_bg
	Ask        string // @claude_ask
	Transcript string // @claude_transcript
	Suspended  string // @tl_suspended
	Start      string // #{pane_start_command}
	Cwd        string // #{pane_current_path}
}

// rolloutFields is the list-sessions format, one tab-separated field each.
var rolloutFields = []string{
	"#{session_name}", "#{" + OptionState + "}", "#{" + OptionBackground + "}", "#{" + OptionAsk + "}",
	"#{" + OptionTranscript + "}", "#{" + OptionSuspended + "}", "#{pane_start_command}", "#{pane_current_path}",
}

// RolloutSessions lists the user's sessions with what the restart reads. No
// tmux server is an empty list.
func (in *Injector) RolloutSessions(osUser string) ([]RolloutSession, error) {
	out, err := in.Command(osUser, "list-sessions", "-F", strings.Join(rolloutFields, "\t")).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && noServer(string(ee.Stderr)) {
			return nil, nil
		}
		return nil, err
	}
	return parseRolloutSessions(string(out)), nil
}

func parseRolloutSessions(out string) []RolloutSession {
	var list []RolloutSession
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != len(rolloutFields) || f[0] == "" {
			continue
		}
		list = append(list, RolloutSession{Name: f[0], State: f[1], Background: f[2], Ask: f[3],
			Transcript: f[4], Suspended: f[5], Start: f[6], Cwd: f[7]})
	}
	return list
}

// CapturePaneStyled is CapturePane with the escape sequences kept, which is
// how a placeholder in the input box is told from words somebody typed.
func (in *Injector) CapturePaneStyled(osUser, session string) (string, error) {
	out, err := in.Command(osUser, "capture-pane", "-e", "-p", "-t", exactPane(session)).Output()
	return string(out), err
}

var sgrRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// BoxDraft reads a styled capture's input box: whether it holds words somebody
// typed, and whether there is a box at all. Claude draws a suggestion in an
// empty box dimmed (SGR 2, measured on CLI 2.1.287 on 2026-10-02:
// "❯ \x1b[2mhow do I declare it online\x1b[0m"), so dimmed text is not a
// draft.
func BoxDraft(styled string) (draft, ok bool) {
	text, ok := BoxText(styled)
	return text != "", ok
}

// BoxText is what somebody typed in a styled capture's input box, and whether
// there is a box at all: every row down to the rule that closes it, each row's
// wrap indent dropped and the rows joined by a space, and dimmed text left out.
// Claude wraps a long draft at a word, so the space is where the wrap was.
// A prompt recalled from history (historyRule above the box) was sent before,
// so it reads as an empty box: taken as a draft, an Up pressed or scrolled in
// the Terminal put an answered question back into the Text box (switch record
// 2026-12-22).
func BoxText(styled string) (string, bool) {
	lines := strings.Split(styled, "\n")
	for i := len(lines) - 1; i > 0; i-- {
		line := strings.TrimPrefix(lines[i], "\x1b[39m")
		rest, found := strings.CutPrefix(line, promptMark)
		above := sgrRe.ReplaceAllString(lines[i-1], "")
		if !found || !isBoxRule(above) {
			continue
		}
		if historyRule.MatchString(above) {
			return "", true
		}
		rows := []string{undimmed(rest)}
		for j := i + 1; j < len(lines) && !isBoxRule(sgrRe.ReplaceAllString(lines[j], "")); j++ {
			rows = append(rows, undimmed(lines[j]))
		}
		var kept []string
		for _, r := range rows {
			if r = strings.TrimSpace(strings.ReplaceAll(r, "\u00a0", " ")); r != "" {
				kept = append(kept, r)
			}
		}
		return strings.Join(kept, " "), true
	}
	return "", false
}

// ClearBoxIfHolds empties Claude's input line when it still holds want, the
// words the Text view took from it into its own box before a send. Claude
// takes that send through its mod and leaves the line alone, so without this
// the words stayed and came back into the Text box (live check 2026-12-15).
// Anything else on the line, such as words typed since in the Terminal, is
// left. Reports whether it cleared.
func (in *Injector) ClearBoxIfHolds(osUser, session, want string) (bool, error) {
	styled, err := in.CapturePaneStyled(osUser, session)
	if err != nil {
		return false, err
	}
	box, ok := BoxText(styled)
	if !ok || !boxHolds(box, want) {
		return false, nil
	}
	_, err = in.clearInput(osUser, session)
	return err == nil, err
}

// boxHolds reports whether the line reads as want, whitespace aside.
func boxHolds(box, want string) bool {
	got := squashSpace(box)
	return got != "" && got == squashSpace(want)
}

// undimmed is a styled row's text with its escape sequences removed and the
// runs drawn dim (SGR 2, until 0 or 22) left out.
func undimmed(row string) string {
	var b strings.Builder
	dim := false
	at := 0
	for _, m := range sgrRe.FindAllStringIndex(row, -1) {
		if !dim {
			b.WriteString(row[at:m[0]])
		}
		for _, p := range strings.Split(row[m[0]+2:m[1]-1], ";") {
			switch p {
			case "2":
				dim = true
			case "", "0", "22":
				dim = false
			}
		}
		at = m[1]
	}
	if !dim {
		b.WriteString(row[at:])
	}
	return b.String()
}

// startRe is the shape the lobby starts Claude in: a login shell running one
// quoted command (`/bin/zsh -lic "claude --dangerously-skip-permissions"`).
var startRe = regexp.MustCompile(`^(\S*(?:zsh|bash)) -lic "(claude(?: [^"]*)?)"$`)

// flagsWithValue are the Claude flags that take the next argument, for the
// ones a lobby start command carries that also name a conversation.
var conversationFlags = map[string]bool{"--resume": true, "-r": true, "--session-id": true}

// ResumeCommand is the pane command that starts the session's Claude again on
// conversation sid, with the flags it was started with: the start command with
// any conversation flags replaced by --resume. ok=false for a start command
// that is not the shape the lobby writes, which is left alone.
func ResumeCommand(start, sid string) (string, bool) {
	m := startRe.FindStringSubmatch(start)
	if m == nil || !uuidRe.MatchString(sid) {
		return "", false
	}
	args := strings.Fields(m[2])[1:]
	kept := []string{"claude"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case conversationFlags[a]:
			i++ // and its value
		case a == "--continue" || a == "-c":
		case strings.HasPrefix(a, "--resume=") || strings.HasPrefix(a, "--session-id="):
		default:
			kept = append(kept, a)
		}
	}
	kept = append(kept, "--resume", sid)
	return m[1] + ` -lic "` + strings.Join(kept, " ") + `"`, true
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Respawn replaces the session's pane process with cmd, in dir.
func (in *Injector) Respawn(osUser, session, dir, cmd string) error {
	args := []string{"respawn-pane", "-k", "-t", exactPane(session)}
	if dir != "" {
		args = append(args, "-c", dir)
	}
	return in.Command(osUser, append(args, cmd)...).Run()
}
