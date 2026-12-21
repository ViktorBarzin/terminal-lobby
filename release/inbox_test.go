package release

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// store.one-client: the inbox socket (specs/001-agent-inbox,
// contracts/agent-api-inbox-socket.md) is how `homelab inbox` reaches the
// store. It lives in the unit's RuntimeDirectory=, which systemd creates as
// User= under /run and hands over as $RUNTIME_DIRECTORY. agent-api runs as
// wizard and cannot create a directory under /run itself, so without it the
// inbox is off. The directory is 0755 so every account can reach the 0666
// socket: identity is SO_PEERCRED, not reachability. The socket path is
// inboxwire.SocketPath, so the unit's directory must be that path's.
func TestTheInboxSocketDirectoryIsDeclaredWhereTheSocketLives(t *testing.T) {
	unit := repoFile(t, "devvm", "agent-api.service")
	m := regexp.MustCompile(`SocketPath\s*=\s*"([^"]+)"`).FindStringSubmatch(repoFile(t, "inboxwire", "wire.go"))
	if m == nil {
		t.Fatal("no SocketPath constant in inboxwire/wire.go, so nothing here knows where the inbox socket is")
	}
	name := unitKey(unit, "RuntimeDirectory")
	if name == "" {
		t.Fatal("devvm/agent-api.service declares no RuntimeDirectory; the inbox socket would have nowhere to live")
	}
	// RuntimeDirectory= is relative to /run for a system unit.
	if got, want := filepath.Join("/run", name), filepath.Dir(m[1]); got != want {
		t.Errorf("the unit creates %s and the socket is at %s", got, m[1])
	}
	if mode := unitKey(unit, "RuntimeDirectoryMode"); mode != "0755" {
		t.Errorf("RuntimeDirectoryMode=%q, want 0755 so every account reaches the socket", mode)
	}
}

// store.one-client: people and agents reach the inbox only through
// `homelab inbox`, so the first version's tl-inbox MCP server is gone
// (ADR-0052). dpkg deletes /usr/local/bin/tl-inbox on the upgrade that stops
// shipping it; the build must not keep compiling a module that no longer
// exists.
func TestTheRetiredInboxToolIsNotShipped(t *testing.T) {
	for _, f := range Package.Files {
		if strings.Contains(f.Src, "tl-inbox") || strings.Contains(f.Dest, "tl-inbox") {
			t.Errorf("the manifest still ships %s -> %s; the tl-inbox MCP server was retired by ADR-0052", f.Src, f.Dest)
		}
	}
	for i, line := range strings.Split(repoFile(t, "packaging", "build-deb.sh"), "\n") {
		if strings.Contains(line, "tl-inbox") && !strings.HasPrefix(strings.TrimSpace(line), "#") {
			t.Errorf("packaging/build-deb.sh:%d still builds tl-inbox: %s", i+1, line)
		}
	}
	// verify-deb.sh may name tl-inbox only to assert it is absent: a count
	// that must be 0.
	absent := false
	for i, line := range strings.Split(repoFile(t, "packaging", "verify-deb.sh"), "\n") {
		if !strings.Contains(line, "tl-inbox") || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if !strings.HasSuffix(strings.TrimSpace(line), `|| true)" 0`) {
			t.Errorf("packaging/verify-deb.sh:%d expects tl-inbox in the package: %s", i+1, line)
			continue
		}
		absent = true
	}
	if !absent {
		t.Error("packaging/verify-deb.sh does not check that tl-inbox is absent, so a built package that still carries it passes")
	}
}

// store.one-client: the first version signed reply tokens with a key in
// agent-api's state directory. The stored inbox has no tokens, so the key is
// dead weight holding a secret; postinst removes it, best effort under set -e.
func TestPostinstRemovesTheRetiredInboxKey(t *testing.T) {
	const want = "rm -f /var/lib/agent-api/inbox.key"
	if !strings.Contains(PostinstScript, want) {
		t.Errorf("postinst does not %q, so the retired reply-token key stays on every upgraded box", want)
	}
	// The unit's StateDirectory= is what puts the key under /var/lib.
	if dir := unitKey(repoFile(t, "devvm", "agent-api.service"), "StateDirectory"); dir != "agent-api" {
		t.Errorf("agent-api's StateDirectory is %q; postinst removes the key from /var/lib/agent-api", dir)
	}
}
