package sessionio

import (
	"reflect"
	"testing"
)

// The fixtures are styled captures (capture-pane -e -p) of scratch Haiku panes
// on CLI 2.1.28x, tmux 3.4, 120x30, taken 2026-12-27, and of a scratch shell
// pane that printf'd a foot with a truecolor part and an OSC 8 link. The
// *.plain.txt files are capture-pane -p of the same pane at the same moment.

// chips.mirror-statusline: the rows between the input box's closing rule and
// the permission-mode line are the statusLine, colours kept, indent dropped,
// in every mode.
func TestStatusRows_chipsMirrorStatusline(t *testing.T) {
	row := "\x1b[39m\x1b[32m/tmp/qa-sl \x1b[38;5;248m| \x1b[35m🤖 haiku-5.5 \x1b[38;5;208m↯fast " +
		"\x1b[38;5;248m| \x1b[32m🧠 0% \x1b[38;5;248m| \x1b[33m💰 $0.00\x1b[39m"
	for _, name := range []string{"statusline-auto.txt", "statusline-plan.txt"} {
		got := StatusLineRows(fixture(t, name))
		if !reflect.DeepEqual(got, []string{row}) {
			t.Errorf("%s: StatusLineRows = %q, want %q", name, got, []string{row})
		}
	}
}

// chips.mirror-statusline: a row with a truecolor part and an OSC 8 link keeps
// its SGR codes as drawn and loses the link escapes; a second row is its own
// row.
func TestStatusRows_chipsMirrorStatuslineKeepsSGRDropsOSC(t *testing.T) {
	got := StatusLineRows(fixture(t, "statusline-truecolor-osc8.txt"))
	want := []string{
		"\x1b[39m\x1b[38;2;120;200;80mPR #1 \x1b[38;5;248m| \x1b[1m\x1b[38;5;208mbranch main\x1b[0m",
		"\x1b[38;5;244mline two\x1b[39m",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StatusLineRows = %q, want %q", got, want)
	}
}

// chips.keep-last: "nothing between the box and the mode line" is an empty
// reading, and a foot that cannot be read (a dialog over it) is no reading at
// all, so the client keeps the last one.
func TestStatusRows_chipsKeepLast(t *testing.T) {
	empty := StatusLineRows(fixture(t, "statusline-empty.txt"))
	if empty == nil || len(empty) != 0 {
		t.Errorf("a statusLine that prints nothing: StatusLineRows = %#v, want an empty, non-nil slice", empty)
	}
	if got := StatusLineRows(fixture(t, "statusline-dialog.txt")); got != nil {
		t.Errorf("a dialog over the foot: StatusLineRows = %q, want nil", got)
	}
	// The transcript above the dialog holds a mode phrase under an earlier
	// rule; the foot is still unreadable, as PaneMode reads it.
	under := fixture(t, "statusline-dialog-transcript-mode.txt")
	if got := StatusLineRows(under); got != nil {
		t.Errorf("a dialog under a transcript mode phrase: StatusLineRows = %q, want nil", got)
	}
	if mode := PaneMode(StripEscapes(under)); mode != "" {
		t.Errorf("fixture check: PaneMode = %q, want none under the dialog", mode)
	}
	if got := StatusLineRows(""); got != nil {
		t.Errorf("an empty pane: StatusLineRows = %q, want nil", got)
	}
}

// chips.follow-pane: the plain pane derived from the one styled capture is the
// plain capture of the same pane, since the client reads the mode, the trust
// dialog and the model from it.
func TestStripEscapes_chipsFollowPaneMatchesPlainCapture(t *testing.T) {
	for _, name := range []string{"statusline-auto", "statusline-truecolor-osc8"} {
		got, want := StripEscapes(fixture(t, name+".txt")), fixture(t, name+".plain.txt")
		if got != want {
			t.Errorf("%s: StripEscapes(styled) =\n%q\nwant the plain capture\n%q", name, got, want)
		}
	}
}
