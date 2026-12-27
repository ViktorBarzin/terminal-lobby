package sessionio

import (
	"regexp"
	"strings"
)

// oscRe is an OSC sequence, ended by ST or BEL. tmux 3.4's capture-pane -e
// keeps OSC 8 hyperlinks ("\x1b]8;;url\x1b\\text\x1b]8;;\x1b\\"), which sgrRe
// leaves in the text (measured 2026-12-27).
var oscRe = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")

// csiRe is any CSI sequence, SGR included.
var csiRe = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")

// StripEscapes is a styled capture as capture-pane -p draws it: SGR and every
// other CSI and OSC sequence removed.
func StripEscapes(styled string) string {
	return csiRe.ReplaceAllString(oscRe.ReplaceAllString(styled, ""), "")
}

// keepSGR is a styled row with every escape sequence but SGR removed.
func keepSGR(row string) string {
	row = oscRe.ReplaceAllString(row, "")
	return csiRe.ReplaceAllStringFunc(row, func(seq string) string {
		if sgrRe.FindString(seq) == seq {
			return seq
		}
		return ""
	})
}

// StatusLineRows is the statusLine Claude draws at the foot of a styled
// capture: the non-blank rows between the rule that closes the input box and
// the permission-mode line, SGR codes kept, other escapes removed and the
// two-space indent dropped.
//
// nil when the foot cannot be read, as under a dialog, where there is no mode
// line; the caller keeps its last reading. An empty slice when the box and the
// mode line have nothing between them: the statusLine draws nothing.
//
// The foot is anchored as PaneMode anchors it: the last rule line closes the
// box, also under a draft of several rows, and the mode line is the last line
// below it whose text opens with a mode phrase (reModeLine). A mode phrase
// above that rule is the conversation, so a dialog under such a transcript
// still reads as nil.
func StatusLineRows(styled string) []string {
	lines := strings.Split(styled, "\n")
	plain := make([]string, len(lines))
	rule := -1
	for i := len(lines) - 1; i >= 0; i-- {
		plain[i] = StripEscapes(lines[i])
		if rule < 0 && isRuleLine(plain[i]) {
			rule = i
		}
	}
	if rule < 0 {
		return nil
	}
	mode := -1
	for i := len(lines) - 1; i > rule; i-- {
		if reModeLine.MatchString(strings.TrimSpace(plain[i])) {
			mode = i
			break
		}
	}
	if mode < 0 {
		return nil
	}
	rows := []string{}
	for i := rule + 1; i < mode; i++ {
		if strings.TrimSpace(plain[i]) == "" {
			continue
		}
		rows = append(rows, dropIndent(keepSGR(lines[i])))
	}
	return rows
}

// dropIndent removes the first two visible characters of a row when they are
// spaces, keeping any escape sequence before them: tmux draws the indent after
// an SGR ("\x1b[39m  ").
func dropIndent(row string) string {
	var b strings.Builder
	rest := row
	for dropped := 0; dropped < 2; {
		if loc := sgrRe.FindStringIndex(rest); loc != nil && loc[0] == 0 {
			b.WriteString(rest[:loc[1]])
			rest = rest[loc[1]:]
			continue
		}
		if !strings.HasPrefix(rest, " ") {
			break
		}
		rest = rest[1:]
		dropped++
	}
	return b.String() + rest
}
