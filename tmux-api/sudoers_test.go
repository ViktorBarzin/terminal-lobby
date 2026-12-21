package main

import (
	"os"
	"strings"
	"testing"
)

// lobby.as-the-person: the inbox routes re-exec this binary as the signed-in
// person (`-privop inbox-bridge`, inbox_bridge.go), and sudo matches the
// target binary's path against the grant. The template is the reference copy
// of the per-user grant; release/users.go renders the same list.
const sudoersGrantTarget = "/usr/local/bin/tmux-api"

func TestSudoersTemplateGrantsThisBinary(t *testing.T) {
	raw, err := os.ReadFile("../devvm/sudoers.d-ttyd-users.template")
	if err != nil {
		t.Fatalf("read the sudoers template: %v", err)
	}
	if !grantsBinary(string(raw), sudoersGrantTarget) {
		t.Errorf("no NOPASSWD line in devvm/sudoers.d-ttyd-users.template grants %s, "+
			"so the inbox bridge has nothing to run under", sudoersGrantTarget)
	}
}

// grantsBinary reports whether any NOPASSWD line permits the binary. Comment
// lines are skipped, so the prose above each grant does not count.
func grantsBinary(sudoers, binary string) bool {
	for _, line := range strings.Split(sudoers, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		_, cmds, ok := strings.Cut(line, "NOPASSWD:")
		if !ok {
			continue
		}
		for _, c := range strings.Split(cmds, ",") {
			if strings.TrimSpace(c) == binary {
				return true
			}
		}
	}
	return false
}

func TestGrantsBinaryIgnoresComments(t *testing.T) {
	if grantsBinary("#   /usr/local/bin/tmux-api   re-execs ITSELF\n", sudoersGrantTarget) {
		t.Error("a comment mentioning the binary must not count as a grant")
	}
	if !grantsBinary("wizard ALL=(bob) NOPASSWD: /usr/bin/tmux, /usr/local/bin/tmux-api\n", sudoersGrantTarget) {
		t.Error("a real NOPASSWD line must count as a grant")
	}
}
