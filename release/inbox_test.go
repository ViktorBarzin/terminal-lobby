package release

import (
	"path/filepath"
	"regexp"
	"testing"
)

// The inbox socket (specs/001-agent-inbox, contracts/agent-api-inbox-socket.md)
// lives in the unit's RuntimeDirectory=, which systemd creates as User= under
// /run and hands over as $RUNTIME_DIRECTORY. agent-api runs as wizard and
// cannot create a directory under /run itself, so without it the inbox is
// off. The directory is 0755 so every account can reach the 0666 socket:
// identity is SO_PEERCRED, not reachability. tl-inbox looks for the socket
// at inboxwire.SocketPath, so the unit's directory must be that path's.
func TestTheInboxSocketDirectoryIsDeclaredWhereTLInboxLooks(t *testing.T) {
	unit := repoFile(t, "devvm", "agent-api.service")
	m := regexp.MustCompile(`SocketPath\s*=\s*"([^"]+)"`).FindStringSubmatch(repoFile(t, "inboxwire", "wire.go"))
	if m == nil {
		t.Fatal("no SocketPath constant in inboxwire/wire.go, so nothing here knows where tl-inbox connects")
	}
	name := unitKey(unit, "RuntimeDirectory")
	if name == "" {
		t.Fatal("devvm/agent-api.service declares no RuntimeDirectory; the inbox socket would have nowhere to live")
	}
	// RuntimeDirectory= is relative to /run for a system unit.
	if got, want := filepath.Join("/run", name), filepath.Dir(m[1]); got != want {
		t.Errorf("the unit creates %s and tl-inbox connects to %s", got, m[1])
	}
	if mode := unitKey(unit, "RuntimeDirectoryMode"); mode != "0755" {
		t.Errorf("RuntimeDirectoryMode=%q, want 0755 so every account reaches the socket", mode)
	}
}
