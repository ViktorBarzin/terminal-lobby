package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The display name is the first word of the account's full name, read fresh
// on every call (spec Assumptions; contacts.every-member). Go's user.Lookup
// answers for the process's own account from a copy cached at start, so a
// full name set after agent-api started showed the account name instead.
func TestDisplayNameReadsTheFullNameFresh(t *testing.T) {
	passwd := filepath.Join(t.TempDir(), "passwd")
	write := func(body string) {
		if err := os.WriteFile(passwd, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := passwdPath
	passwdPath = passwd
	t.Cleanup(func() { passwdPath = old })

	write("wizard:x:1000:1000::/home/wizard:/bin/bash\n")
	if got := displayName("wizard"); got != "wizard" {
		t.Fatalf("no full name: got %q, want the account name", got)
	}
	write("wizard:x:1000:1000:Viktor Barzin,,,:/home/wizard:/bin/bash\nemo:x:1001:1001:Emil Barzin:/home/emo:/bin/bash\n")
	for user, want := range map[string]string{"wizard": "Viktor", "emo": "Emil"} {
		if got := displayName(user); got != want {
			t.Errorf("displayName(%q) = %q after the full name was set, want %q", user, got, want)
		}
	}
	if got := displayName("nobody-here"); got != "nobody-here" {
		t.Errorf("unknown account: got %q, want the account name", got)
	}
}
