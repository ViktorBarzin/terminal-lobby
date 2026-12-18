package main

// tl-inbox: a T3 session's agent-inbox MCP server, through which a person's
// agent messages other people's agents on the same machine.
//
// Claude is configured with this binary as its "tl-inbox" MCP server over
// stdio, so it runs as the person whose agent calls it and inherits the T3
// thread id of the thread it runs in. It offers contacts, send and reply, and
// talks HTTP to agent-api over a local Unix socket. agent-api learns the
// sender from the socket's peer credentials and delivers into the
// recipient's T3; tl-inbox's own part is to name the sending thread and to
// read the attached files with the sender's permissions.
//
// Decision: docs/adr/0051-*.md
// Design:   specs/001-agent-inbox/

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"terminal-lobby/inboxwire"
)

// buildID is the commit the package was built from; build-deb.sh sets it.
var buildID = "dev"

func main() {
	flag.Usage = func() {
		os.Stderr.WriteString("usage: tl-inbox\n\n" +
			"Speaks MCP on stdin/stdout. Claude starts it; there is nothing to pass.\n" +
			"TL_INBOX_SOCKET overrides the socket (default " + inboxwire.SocketPath + ").\n")
	}
	flag.Parse()

	logger := log.New(os.Stderr, "tl-inbox: ", 0) // Claude's MCP log stamps the lines

	// Claude closing our stdin is the usual end; SIGTERM and SIGHUP end the
	// same way. A Ctrl-C reaching the pane's process group is not a reason to
	// stop, and a write to a Claude that has gone should fail, not kill us.
	signal.Ignore(syscall.SIGINT, syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	srv := &Server{
		In:     os.Stdin,
		Out:    os.Stdout,
		Log:    logger,
		Thread: os.Getenv("T3CODE_THREAD_ID"),
		Client: NewClient(socketPath(os.Getenv)),
	}
	if err := srv.Run(ctx); err != nil {
		logger.Printf("stopped: %v", err)
	}
}

// socketPath is TL_INBOX_SOCKET if set, else the shared default.
func socketPath(getenv func(string) string) string {
	if p := getenv("TL_INBOX_SOCKET"); p != "" {
		return p
	}
	return inboxwire.SocketPath
}
