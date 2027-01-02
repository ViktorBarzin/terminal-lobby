package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"

	"terminal-lobby/inboxwire"
)

// The lobby reaches the agent-inbox service's socket as the signed-in person
// (lobby.as-the-person, research R12). agent-inbox names the caller by the
// connection's SO_PEERCRED uid and takes no caller field, so tmux-api, which
// runs as its own account, opens the socket through a child running as that
// person:
//
//	sudo -n -u <user> /usr/local/bin/tmux-api -privop inbox-bridge
//
// The child dials the socket and copies bytes both ways, the shape of
// session-events' browser-bridge. For tmux-api's own account there is no
// sudo: it dials the socket itself. The per-user grant on
// /usr/local/bin/tmux-api is in release/users.go (RenderSudoers) and infra's
// roster_engine.py.

// inboxSocketDefault is the agent-inbox service's socket
// (viktor/agent-inbox, specs/001-agent-inbox/contracts/inbox-socket.md).
const inboxSocketDefault = inboxwire.SocketPath

// inboxBridgeOp is the privop argument that starts the bridge child.
const inboxBridgeOp = "inbox-bridge"

// inboxSocket is the socket this process checks and, for its own account,
// dials. TL_INBOX_SOCKET overrides it for tests and the dev harness.
var inboxSocket = func() string {
	if p := os.Getenv("TL_INBOX_SOCKET"); p != "" {
		return p
	}
	return inboxSocketDefault
}()

// inboxBridgeSocket is the socket a bridge child dials: always the live one.
// TL_INBOX_SOCKET does not reach the child, because sudo resets the
// environment, and argv is not the place for a path either: the grant has no
// argument spec, so a caller-chosen path would let the child open any socket
// the person can. A var only so a test can point it at its fake.
var inboxBridgeSocket = inboxSocketDefault

// inboxBridged reports whether other people's inboxes are reachable: only
// when this process uses the socket the bridge child dials. A dev or test
// tmux-api on a private socket reaches its own account's inbox alone, so it
// never reads, answers or watches a real person's conversations.
func inboxBridged() bool { return inboxSocket == inboxBridgeSocket }

// errInboxUnavailable is any failure to get an answer from the socket: it is
// missing, the bridge child could not start or dial, or the connection broke
// before a response.
var errInboxUnavailable = errors.New("inbox unavailable")

// runPrivopArgs is the `-privop` entry point, run before any of the service's
// own setup. It returns the exit code. Only `inbox-bridge`, with no further
// argument, is an op.
func runPrivopArgs(args []string) int {
	if len(args) != 1 || args[0] != inboxBridgeOp {
		log.Printf("privop: unknown arguments %q", args)
		return 2
	}
	if err := runInboxBridge(inboxBridgeSocket, os.Stdin, os.Stdout); err != nil {
		log.Printf("privop %s: %v", inboxBridgeOp, err)
		return 1
	}
	return 0
}

// runInboxBridge is the child's whole life: dial the socket as this process's
// own user and copy bytes both ways until the socket side ends.
func runInboxBridge(sock string, in io.Reader, out io.Writer) error {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		io.Copy(conn, in)
		// The parent finished its request (or went away): half-close, so
		// agent-inbox sees the end of the request and the copy below ends with
		// its answer.
		if uc, ok := conn.(*net.UnixConn); ok {
			uc.CloseWrite()
		} else {
			conn.Close()
		}
	}()
	_, err = io.Copy(out, conn)
	return err
}

// inboxBridgeCommand is the exact command line of the bridge child.
func inboxBridgeCommand(osUser, exe string) []string {
	return []string{sudoBinary, "-n", "-u", osUser, exe, "-privop", inboxBridgeOp}
}

// inboxBridgeConn is the parent's end of a bridge child.
type inboxBridgeConn struct {
	io.Reader
	stdin io.WriteCloser
	cmd   *exec.Cmd
	once  sync.Once
}

func (c *inboxBridgeConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

func (c *inboxBridgeConn) Close() error {
	c.once.Do(func() {
		c.stdin.Close()
		if c.cmd.Process != nil {
			c.cmd.Process.Kill()
		}
		c.cmd.Wait()
	})
	return nil
}

// inboxDial opens a connection to the inbox socket as osUser. A var as a test
// seam.
var inboxDial = dialInbox

func dialInbox(ctx context.Context, osUser string) (io.ReadWriteCloser, error) {
	// A box without the agent-inbox service has no socket. Checking first keeps
	// that case from costing a sudo call per poll.
	if _, err := os.Stat(inboxSocket); err != nil {
		return nil, fmt.Errorf("%w: %v", errInboxUnavailable, err)
	}
	if osUser == selfUser {
		var d net.Dialer
		c, err := d.DialContext(ctx, "unix", inboxSocket)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errInboxUnavailable, err)
		}
		return c, nil
	}
	if !inboxBridged() {
		return nil, fmt.Errorf("%w: %s uses the private socket %s, so it reaches only %s's inbox, not %s's", errInboxUnavailable, selfUser, inboxSocket, selfUser, osUser)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: locating this binary: %v", errInboxUnavailable, err)
	}
	// A deploy replaces the binary under the running process; sudo would
	// refuse the decorated path against a grant written for the real one.
	exe = strings.TrimSuffix(exe, " (deleted)")
	argv := inboxBridgeCommand(osUser, exe)
	cmd := exec.Command(argv[0], argv[1:]...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: starting a bridge for %s: %v", errInboxUnavailable, osUser, err)
	}
	return &inboxBridgeConn{Reader: stdout, stdin: stdin, cmd: cmd}, nil
}

// inboxBody closes the connection with the response body, and stops the
// context watch that would otherwise close it.
type inboxBody struct {
	io.ReadCloser
	conn io.Closer
	stop func() bool
}

func (b *inboxBody) Close() error {
	b.stop()
	b.ReadCloser.Close()
	return b.conn.Close()
}

// inboxRoundTrip sends one HTTP request to the inbox socket as osUser and
// returns agent-inbox's response, whatever its status. One connection per
// request: the request says Connection: close. Cancelling ctx closes the
// connection, which also ends a watch stream. The caller closes the body.
func inboxRoundTrip(ctx context.Context, osUser string, req *http.Request) (*http.Response, error) {
	conn, err := inboxDial(ctx, osUser)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	req.Close = true
	go func() {
		if err := req.Write(conn); err != nil {
			conn.Close()
		}
	}()
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		stop()
		conn.Close()
		return nil, fmt.Errorf("%w: %v", errInboxUnavailable, err)
	}
	resp.Body = &inboxBody{ReadCloser: resp.Body, conn: conn, stop: stop}
	return resp, nil
}
