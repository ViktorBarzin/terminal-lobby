package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"terminal-lobby/inboxwire"
)

// fakeAgentAPI is agent-api's inbox socket, answered by a handler a test
// writes. It records every request it served, so a test can check what the
// lobby routes forwarded. Nothing here reaches /run/agent-api/inbox.sock,
// which holds real people's conversations.
type fakeAgentAPI struct {
	sock string

	mu   sync.Mutex
	seen []seenInboxRequest
}

type seenInboxRequest struct {
	method, path, query, contentType string
	body                             []byte
}

func (f *fakeAgentAPI) requests() []seenInboxRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenInboxRequest(nil), f.seen...)
}

// startFakeAgentAPI serves h on a fresh unix socket and points inboxSocket at
// it for the test. The directory comes from os.MkdirTemp rather than
// t.TempDir because a socket path must fit in 108 bytes, and t.TempDir
// embeds the test's whole name.
func startFakeAgentAPI(t *testing.T, h http.HandlerFunc) *fakeAgentAPI {
	t.Helper()
	dir, err := os.MkdirTemp("", "tlib")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeAgentAPI{sock: filepath.Join(dir, "inbox.sock")}
	ln, err := net.Listen("unix", f.sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.seen = append(f.seen, seenInboxRequest{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), body})
		f.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		h(w, r)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		srv.Close()
	})
	withInboxSocket(t, f.sock)
	return f
}

func withInboxSocket(t *testing.T, sock string) {
	t.Helper()
	old := inboxSocket
	inboxSocket = sock
	t.Cleanup(func() { inboxSocket = old })
}

// inboxListFixture is one conversation from Viktor to the caller with two
// unread messages, and one the caller started, with one unread answer.
func inboxListFixture() inboxwire.ListResult {
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	return inboxwire.ListResult{Conversations: []inboxwire.ListConversation{
		{ID: 12, With: "wizard", WithDisplay: "Viktor", Topic: "tv stream host", Unread: 2, Total: 2, Messages: []inboxwire.ListMessage{
			{ID: 40, Sender: "wizard", CreatedAt: at, FirstLine: "Does tv still use the old stream host?"},
			{ID: 41, Sender: "wizard", CreatedAt: at.Add(time.Minute), FirstLine: "And which port?"},
		}},
		{ID: 13, With: "ivanpetrov", WithDisplay: "Ivan", Topic: "backup", Unread: 1, Total: 2, Messages: []inboxwire.ListMessage{
			{ID: 50, Sender: "emo", CreatedAt: at, FirstLine: "Is the backup done?"},
			{ID: 51, Sender: "ivanpetrov", CreatedAt: at.Add(time.Minute), FirstLine: "Yes."},
		}},
	}}
}
