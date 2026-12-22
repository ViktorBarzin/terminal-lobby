package sessionio

import "testing"

func TestBoxDraft(t *testing.T) {
	rule := "\x1b[38;5;244m────────────────\x1b[39m \x1b[38;5;208m↯\x1b[39m \x1b[38;5;244m─"
	below := "\x1b[38;5;244m────────────────"
	for _, c := range []struct {
		name      string
		box       string
		draft, ok bool
	}{
		{"empty", "\x1b[39m❯ ", false, true},
		{"suggestion", "\x1b[39m❯ \x1b[2mhow do I declare it online\x1b[0m", false, true},
		{"typed", "\x1b[39m❯ fix the build\x1b[7m \x1b[27m", true, true},
	} {
		draft, ok := BoxDraft("history\n" + rule + "\n" + c.box + "\n" + below + "\n")
		if draft != c.draft || ok != c.ok {
			t.Errorf("%s: BoxDraft = %v, %v; want %v, %v", c.name, draft, ok, c.draft, c.ok)
		}
	}
	if _, ok := BoxDraft("Do you want to proceed?\n❯ 1. Yes\n  2. No\n"); ok {
		t.Error("a menu cursor read as an input box")
	}
}

func TestResumeCommand(t *testing.T) {
	sid := "eefe8a5b-fa7b-4679-8a64-f3fcb919002e"
	for _, c := range []struct{ start, want string }{
		{`/bin/zsh -lic "claude --dangerously-skip-permissions"`,
			`/bin/zsh -lic "claude --dangerously-skip-permissions --resume ` + sid + `"`},
		{`zsh -lic "claude --resume 11111111-2222-3333-4444-555555555555 --dangerously-skip-permissions --effort max --model claude-opus-5-5"`,
			`zsh -lic "claude --dangerously-skip-permissions --effort max --model claude-opus-5-5 --resume ` + sid + `"`},
		{`/bin/zsh -lic "claude --continue --name x"`, `/bin/zsh -lic "claude --name x --resume ` + sid + `"`},
		{`/bin/zsh -lic "claude"`, `/bin/zsh -lic "claude --resume ` + sid + `"`},
	} {
		got, ok := ResumeCommand(c.start, sid)
		if !ok || got != c.want {
			t.Errorf("ResumeCommand(%q) = %q, %v; want %q", c.start, got, ok, c.want)
		}
	}
	for _, start := range []string{"bash", `/bin/zsh -lic "pi"`, `/bin/zsh -lic "claude; rm -rf /"`} {
		if got, ok := ResumeCommand(start, sid); ok {
			t.Errorf("ResumeCommand(%q) = %q, want refused", start, got)
		}
	}
	if _, ok := ResumeCommand(`/bin/zsh -lic "claude"`, "not-a-uuid"); ok {
		t.Error("a sid that is not a uuid was accepted")
	}
}

func TestParseRolloutSessions(t *testing.T) {
	got := parseRolloutSessions("a\tdone\t\t\t/p/x.jsonl\t\t/bin/zsh -lic \"claude\"\t/home/u\nbroken\n")
	if len(got) != 1 || got[0].Name != "a" || got[0].State != "done" || got[0].Transcript != "/p/x.jsonl" || got[0].Cwd != "/home/u" {
		t.Fatalf("parse = %+v", got)
	}
}

// BoxText is what somebody typed in the box: every row of it, the dim
// suggestion Claude draws in an empty box left out, and the cursor's inverse
// cell read as the character under it.
func TestBoxText(t *testing.T) {
	rule := "\x1b[38;5;244m────────────────\x1b[39m \x1b[38;5;208m↯\x1b[39m \x1b[38;5;244m─"
	below := "\x1b[38;5;244m────────────────"
	for _, c := range []struct {
		name string
		box  string
		want string
		ok   bool
	}{
		{"empty", "\x1b[39m❯ ", "", true},
		{"suggestion", "\x1b[39m❯ \x1b[2mTry \"fix lint errors\"\x1b[0m", "", true},
		{"typed", "\x1b[39m❯ fix the build\x1b[7m \x1b[27m", "fix the build", true},
		{"cursor mid-word", "\x1b[39m❯ fix th\x1b[7me\x1b[27m build", "fix the build", true},
		// Measured on CLI 2.1.287, 2026-12-15: a 100-column pane wraps a long
		// draft onto a second row indented by two spaces.
		{"wrapped", "\x1b[39m❯ виж този модул: past the hundred\n  width /var/lib/clipboard-store/emo/x/p.jpg",
			"виж този модул: past the hundred width /var/lib/clipboard-store/emo/x/p.jpg", true},
	} {
		got, ok := BoxText("history\n" + rule + "\n" + c.box + "\n" + below + "\n")
		if got != c.want || ok != c.ok {
			t.Errorf("%s: BoxText = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
	if _, ok := BoxText("Do you want to proceed?\n❯ 1. Yes\n  2. No\n"); ok {
		t.Error("a menu cursor read as an input box")
	}
}

// A prompt recalled from history under a "History N/M" rule was sent before:
// nobody typed it, so it is no draft. Read as one it came back into the Text
// box as a stale question (switch record 2026-12-22).
func TestBoxTextLeavesOutAHistoryRecall(t *testing.T) {
	recalled := "\x1b[38;5;244m─── History 100/100 ────────────────\x1b[39m\n" +
		"\x1b[39m❯ reply with the single word ok\x1b[7m \x1b[27m\n" +
		"\x1b[38;5;244m────────────────\n"
	got, ok := BoxText("history\n" + recalled)
	if got != "" || !ok {
		t.Errorf("BoxText = %q, %v; want \"\", true", got, ok)
	}
}

// The line is emptied after a Text send only while it holds what the Text box
// took from it: a wrap or a space the box drew does not matter, a word typed
// since in the Terminal does.
func TestBoxHolds(t *testing.T) {
	for _, c := range []struct {
		box, want string
		ok        bool
	}{
		{"will it work? answer in 3 words:/p.jpg", "will it work? answer in 3  words:/p.jpg", true},
		{"will it work? /p.jpg", "will it work? /p.jpg", true},
		{"will it work? and one more thing", "will it work?", false},
		{"", "will it work?", false},
	} {
		if got := boxHolds(c.box, c.want); got != c.ok {
			t.Errorf("boxHolds(%q, %q) = %v, want %v", c.box, c.want, got, c.ok)
		}
	}
}
