package release

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// deliver.no-lobby (viktor/agent-inbox, ADR-0001 there): the inbox is the
// agent-inbox service, which the infra devvm playbook installs, so no lobby
// unit creates its socket's directory and agent-api carries no inbox store.
// The bell reaches that service at inboxwire.SocketPath.
func TestTheLobbyServesNoInbox(t *testing.T) {
	m := regexp.MustCompile(`SocketPath\s*=\s*"([^"]+)"`).FindStringSubmatch(repoFile(t, "inboxwire", "wire.go"))
	if m == nil {
		t.Fatal("no SocketPath constant in inboxwire/wire.go, so nothing here knows where the inbox socket is")
	}
	if m[1] != "/run/agent-inbox/inbox.sock" {
		t.Errorf("inboxwire.SocketPath is %s, want agent-inbox's /run/agent-inbox/inbox.sock", m[1])
	}
	units, err := filepath.Glob(filepath.Join("..", "devvm", "*.service"))
	if err != nil || len(units) == 0 {
		t.Fatalf("no units under devvm/: %v", err)
	}
	for _, u := range units {
		name := unitKey(repoFile(t, "devvm", filepath.Base(u)), "RuntimeDirectory")
		if name != "" && filepath.Join("/run", name) == filepath.Dir(m[1]) {
			t.Errorf("%s creates %s, agent-inbox's socket directory; only agent-inbox's own unit may", filepath.Base(u), filepath.Dir(m[1]))
		}
	}
	left, _ := filepath.Glob(filepath.Join("..", "agent-api", "inbox*"))
	if len(left) > 0 {
		t.Errorf("agent-api still carries the inbox: %v", left)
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
