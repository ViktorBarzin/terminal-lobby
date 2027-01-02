package main

import (
	"bufio"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"terminal-lobby/inboxwire"
)

func TestInboxBridgeCommandIsTheGrantedBinary(t *testing.T) {
	// lobby.as-the-person: the child runs as the person, through the per-user
	// sudo grant on /usr/local/bin/tmux-api (release/users.go).
	got := inboxBridgeCommand("emo", "/usr/local/bin/tmux-api")
	want := []string{sudoBinary, "-n", "-u", "emo", "/usr/local/bin/tmux-api", "-privop", "inbox-bridge"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv %q, want %q", got, want)
	}
}

func TestInboxSocketIsAgentInboxs(t *testing.T) {
	// lobby.as-the-person: the bell reads the agent-inbox service (agent-inbox
	// ADR-0001), so the socket the bridge child dials is that service's, the
	// one inboxwire names for every client.
	if inboxSocketDefault != "/run/agent-inbox/inbox.sock" || inboxwire.SocketPath != inboxSocketDefault {
		t.Fatalf("tmux-api dials %s and inboxwire names %s, want /run/agent-inbox/inbox.sock for both", inboxSocketDefault, inboxwire.SocketPath)
	}
}

func TestRunInboxBridgeRelaysBothWays(t *testing.T) {
	// lobby.as-the-person: the child relays bytes, so the socket's peer is
	// the child's own uid.
	dir, err := os.MkdirTemp("", "tlib")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		line, _ := bufio.NewReader(c).ReadString('\n')
		c.Write([]byte("echo " + line))
	}()

	var out strings.Builder
	if err := runInboxBridge(sock, strings.NewReader("hello\n"), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "echo hello\n" {
		t.Fatalf("relayed %q", out.String())
	}
}

func TestRunInboxBridgeWithoutTheSocketFails(t *testing.T) {
	var out strings.Builder
	if err := runInboxBridge("/nonexistent/inbox.sock", strings.NewReader(""), &out); err == nil {
		t.Fatal("a bridge to no socket succeeded")
	}
}

func TestPrivopRefusesUnknownOps(t *testing.T) {
	for _, args := range [][]string{{}, {"browser-bridge"}, {"inbox-bridge", "/tmp/other.sock"}} {
		if code := runPrivopArgs(args); code == 0 {
			t.Fatalf("-privop %q exited 0", args)
		}
	}
}

// TestInboxBridgeHelperProcess is the bridge child when the sudo stub below
// starts this test binary. It is no test on its own.
func TestInboxBridgeHelperProcess(t *testing.T) {
	sock := os.Getenv("TL_TEST_INBOX_BRIDGE_SOCK")
	if sock == "" {
		return
	}
	if err := runInboxBridge(sock, os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestInboxReachesAnotherPersonThroughTheSudoBridge(t *testing.T) {
	// lobby.as-the-person: for an account that is not tmux-api's own, the
	// request goes through `sudo -n -u <user> tmux-api -privop inbox-bridge`.
	me := inboxCaller(t)
	actAs(t, "tmux-api-service-account") // so the caller is someone else
	f := startFakeAgentAPI(t, listHandler)
	withInboxBridgeSocket(t, f.sock)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argvFile := withSudoStub(t, "TL_TEST_INBOX_BRIDGE_SOCK='"+f.sock+"' exec '"+exe+"' -test.run='^TestInboxBridgeHelperProcess$'")

	rec := serveInbox(handleInboxList, inboxReq(http.MethodGet, "/inbox/list", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"with_display":"Viktor"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	argv, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("sudo was never called: %v", err)
	}
	if got := strings.Fields(string(argv)); len(got) != 6 || got[0] != "-n" || got[1] != "-u" || got[2] != me || got[4] != "-privop" || got[5] != inboxBridgeOp {
		t.Fatalf("sudo argv %q", got)
	}
	if seen := f.requests(); len(seen) != 1 || seen[0].path != inboxwire.PathList {
		t.Fatalf("agent-inbox saw %+v", seen)
	}
}

func TestInboxBridgeFailureIsUnavailable(t *testing.T) {
	// The child could not start or dial: the panel hears the inbox is down.
	inboxCaller(t)
	actAs(t, "tmux-api-service-account")
	f := startFakeAgentAPI(t, listHandler)
	withInboxBridgeSocket(t, f.sock)
	withSudoStub(t, "exit 1")
	rec := serveInbox(handleInboxList, inboxReq(http.MethodGet, "/inbox/list", ""))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"inbox_unavailable"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

// withInboxBridgeSocket makes sock the socket the bridge child dials, as the
// live one is in production, so the sudo path is open for the test.
func withInboxBridgeSocket(t *testing.T, sock string) {
	t.Helper()
	old := inboxBridgeSocket
	inboxBridgeSocket = sock
	t.Cleanup(func() { inboxBridgeSocket = old })
}

func TestInboxOnAPrivateSocketNeverBridgesToAnotherPerson(t *testing.T) {
	// lobby.as-the-person: the bridge child always dials the live socket, so
	// a tmux-api on a private one (TL_INBOX_SOCKET, a dev or test harness)
	// must not start it: that would read or answer a real person's inbox.
	inboxCaller(t)
	actAs(t, "tmux-api-service-account")
	f := startFakeAgentAPI(t, listHandler) // private: inboxBridgeSocket stays the live one
	argvFile := withSudoStub(t, "exit 0")
	rec := serveInbox(handleInboxList, inboxReq(http.MethodGet, "/inbox/list", ""))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"inbox_unavailable"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(argvFile); err == nil {
		t.Fatal("sudo started a bridge child to the live socket")
	}
	if len(f.requests()) != 0 {
		t.Fatal("the private socket answered for another person")
	}
}

func TestInboxWatchOnAPrivateSocketFollowsOnlyItsOwnAccount(t *testing.T) {
	// lobby.push: a dev or test tmux-api must not watch, and so push, real
	// people's messages.
	me := inboxCaller(t) // maps alice to the account running the tests
	withUserMap(t, "alice="+me+"\nemo=emo\n")
	live := []string{"emo", me}
	sort.Strings(live)
	if got := inboxWatchMembers(); !reflect.DeepEqual(got, live) {
		t.Fatalf("live socket: members %q, want %q", got, live)
	}
	withInboxSocket(t, "/tmp/tlib-private/inbox.sock")
	if got := inboxWatchMembers(); !reflect.DeepEqual(got, []string{me}) {
		t.Fatalf("private socket: members %q, want only %q", got, me)
	}
	actAs(t, "tmux-api-service-account")
	if got := inboxWatchMembers(); len(got) != 0 {
		t.Fatalf("private socket, own account not a member: members %q", got)
	}
}
