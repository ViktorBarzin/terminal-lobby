package t3client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"terminal-lobby/telemetry"
)

// uploadRig is a T3 stand-in that serves only the attachment upload route,
// and a Client holding a stored token for it, so no sign-in runs.
type uploadRig struct {
	c       *Client
	metrics *telemetry.Metrics

	mu     sync.Mutex
	paths  []string
	bodies [][]byte
	types  []string
	auths  []string
	status int
}

func newUploadRig(t *testing.T) *uploadRig {
	t.Helper()
	r := &uploadRig{status: http.StatusNoContent}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.paths = append(r.paths, req.Method+" "+req.URL.Path)
		r.bodies = append(r.bodies, b)
		r.types = append(r.types, req.Header.Get("Content-Type"))
		r.auths = append(r.auths, req.Header.Get("Authorization"))
		status := r.status
		r.mu.Unlock()
		if status != http.StatusNoContent {
			writeJSON(w, status, map[string]any{"error": "bad_upload", "message": "size mismatch"})
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	store := TokenStore{Dir: t.TempDir()}
	if err := store.Save("ivanpetrov", Token{AccessToken: "TOK", IssuedAt: now, ExpiresAt: now.Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r.metrics = telemetry.NewMetrics()
	r.c = New(Config{
		Service:     "agent-api",
		Locator:     &Locator{Ports: fixedPort(t, srv.URL)},
		Credentials: &Credentials{Store: store, Now: func() time.Time { return now }},
		Metrics:     r.metrics,
		Now:         func() time.Time { return now },
	})
	return r
}

// send.text-and-files: the inbox uploads each file to the recipient's own
// T3 at the loopback base plus the relativeUrl t3_attachment_prepare_upload
// returned, with the exact bytes.
func TestUploadPostsBytesToLoopbackRelativeURL(t *testing.T) {
	r := newUploadRig(t)
	body := []byte("hello file")
	if err := r.c.Upload(context.Background(), "ivanpetrov", "/api/attachments/upload/signed-abc", "text/plain", body); err != nil {
		t.Fatal(err)
	}
	if len(r.paths) != 1 || r.paths[0] != "POST /api/attachments/upload/signed-abc" {
		t.Fatalf("requests %v", r.paths)
	}
	if string(r.bodies[0]) != "hello file" || r.types[0] != "text/plain" || r.auths[0] != "Bearer TOK" {
		t.Fatalf("body %q type %q auth %q", r.bodies[0], r.types[0], r.auths[0])
	}
	var out strings.Builder
	r.metrics.Render(&out)
	if !strings.Contains(out.String(), `tool="attachment_upload"`) || !strings.Contains(out.String(), `result="ok"`) {
		t.Fatalf("upload not counted:\n%s", out.String())
	}
}

func TestUploadRefusesOtherPaths(t *testing.T) {
	r := newUploadRig(t)
	for _, u := range []string{"https://t3.example/api/attachments/upload/x", "/mcp", "/api/attachments/x", ""} {
		if err := r.c.Upload(context.Background(), "ivanpetrov", u, "text/plain", []byte("x")); err == nil {
			t.Errorf("Upload(%q) was allowed", u)
		}
	}
	if len(r.paths) != 0 {
		t.Fatalf("a refused URL was posted: %v", r.paths)
	}
}

func TestUploadNon2xxIsHTTPError(t *testing.T) {
	r := newUploadRig(t)
	r.status = http.StatusBadRequest
	err := r.c.Upload(context.Background(), "ivanpetrov", "/api/attachments/upload/s", "image/png", []byte("x"))
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusBadRequest || !strings.Contains(he.Message, "size mismatch") {
		t.Fatalf("err = %v", err)
	}
}
