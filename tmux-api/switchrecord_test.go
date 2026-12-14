package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// POST /sessions/{name}/switch-record (ADR-0050): the one place a screen copy
// is kept. The suite drives the real route with the user map on a fixture,
// tmux on a stub, and the store root and clock on test seams.

func withSwitchRecordRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "switches")
	old := switchRecordRoot
	switchRecordRoot = root
	t.Cleanup(func() { switchRecordRoot = old })
	return root
}

func withSwitchRecordClock(t *testing.T, now time.Time) {
	t.Helper()
	old := switchRecordNow
	switchRecordNow = func() time.Time { return now }
	t.Cleanup(func() { switchRecordNow = old })
}

// recordFiles lists every record file under root, relative to it.
func recordFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

const switchBody = `{"id":"r_abc123","phase":"text_to_terminal",` +
	`"facts":{"tl.state":"working","tl.rows":12,"tl.at_bottom":true,"tl.nested":{"x":1},"user.id":"mallory"},` +
	`"text":"Ran 2 commands\nI'll check the router next."}`

func TestSwitchRecordWritesBothScreens(t *testing.T) {
	osSelf, _ := twoLocalUsers(t)
	withUserMap(t, "alice="+osSelf+"\n")
	root := withSwitchRecordRoot(t)
	withSwitchRecordClock(t, time.Date(2026, 12, 14, 13, 16, 16, 498_000_000, time.UTC))
	// capture-pane prints the screen; display-message prints the command.
	argvFile := withTmuxStub(t, `case "$1" in capture-pane) printf 'emo@devvm:~$ ls\nREADME.md\n';; display-message) printf 'claude\n';; esac`)

	rec := httptest.NewRecorder()
	handleSessionByName(rec, sessionReq(http.MethodPost, "/sessions/work/switch-record", switchBody, "alice"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d, want 204 (body %q)", rec.Code, rec.Body.String())
	}
	argv := recordedArgv(t, argvFile)
	if !strings.Contains(argv, "capture-pane\n-p\n-J\n-t\nwork\n") {
		t.Fatalf("pane not captured: argv %q", argv)
	}

	files := recordFiles(t, root)
	want := filepath.Join(osSelf, "2026-12-14", "20261214T131616.498Z-work-text_to_terminal.json")
	if len(files) != 1 || files[0] != want {
		t.Fatalf("files: got %v, want [%s]", files, want)
	}
	path := filepath.Join(root, want)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, want 0600", info.Mode().Perm())
	}
	for _, d := range []string{filepath.Join(root, osSelf), filepath.Join(root, osSelf, "2026-12-14")} {
		di, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if di.Mode().Perm() != 0o700 {
			t.Fatalf("dir %s mode %v, want 0700", d, di.Mode().Perm())
		}
	}

	raw, _ := os.ReadFile(path)
	var got switchRecord
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "r_abc123" || got.Phase != "text_to_terminal" || got.User != osSelf || got.Session != "work" {
		t.Fatalf("identity fields wrong: %+v", got)
	}
	if got.TS != "2026-12-14T13:16:16.498Z" {
		t.Fatalf("ts %q", got.TS)
	}
	if got.Pane != "emo@devvm:~$ ls\nREADME.md\n" || got.PaneCmd != "claude" {
		t.Fatalf("pane %q cmd %q", got.Pane, got.PaneCmd)
	}
	if got.TextView != "Ran 2 commands\nI'll check the router next." {
		t.Fatalf("text_view %q", got.TextView)
	}
	// Facts are flat tl.* scalars, as on the telemetry intake: a client cannot
	// nest objects or set the fields the server owns.
	if got.Facts["tl.state"] != "working" || got.Facts["tl.rows"] != float64(12) || got.Facts["tl.at_bottom"] != true {
		t.Fatalf("facts %v", got.Facts)
	}
	if _, ok := got.Facts["tl.nested"]; ok {
		t.Fatal("nested fact kept")
	}
	if _, ok := got.Facts["user.id"]; ok {
		t.Fatal("non tl.* fact kept")
	}
}

func TestSwitchRecordRefusesBadRequests(t *testing.T) {
	osSelf, _ := twoLocalUsers(t)
	cases := []struct {
		name, method, path, body, auth string
		want                           int
	}{
		{"no auth", http.MethodPost, "/sessions/work/switch-record", switchBody, "", http.StatusUnauthorized},
		{"unmapped user", http.MethodPost, "/sessions/work/switch-record", switchBody, "stranger", http.StatusForbidden},
		{"GET", http.MethodGet, "/sessions/work/switch-record", "", "alice", http.StatusMethodNotAllowed},
		{"bad JSON", http.MethodPost, "/sessions/work/switch-record", "{", "alice", http.StatusBadRequest},
		{"bad phase", http.MethodPost, "/sessions/work/switch-record", `{"id":"r_abc123","phase":"whenever"}`, "alice", http.StatusBadRequest},
		{"bad id", http.MethodPost, "/sessions/work/switch-record", `{"id":"../../etc","phase":"terminal_end"}`, "alice", http.StatusBadRequest},
		{"too big", http.MethodPost, "/sessions/work/switch-record", `{"id":"r_abc123","phase":"terminal_end","text":"` + strings.Repeat("x", 70<<10) + `"}`, "alice", http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withUserMap(t, "alice="+osSelf+"\n")
			root := withSwitchRecordRoot(t)
			argvFile := withTmuxStub(t, "exit 0")
			rec := httptest.NewRecorder()
			handleSessionByName(rec, sessionReq(tc.method, tc.path, tc.body, tc.auth))
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}
			if a := recordedArgv(t, argvFile); a != "" {
				t.Fatalf("tmux ran for a refused request: %q", a)
			}
			if f := recordFiles(t, root); len(f) != 0 {
				t.Fatalf("wrote %v for a refused request", f)
			}
		})
	}
}

// A session that is gone has no screen to copy and is refused, so a loop of
// made-up names writes nothing.
func TestSwitchRecordUnknownSession(t *testing.T) {
	osSelf, _ := twoLocalUsers(t)
	withUserMap(t, "alice="+osSelf+"\n")
	root := withSwitchRecordRoot(t)
	withTmuxStub(t, "echo \"can't find pane: nope\" >&2; exit 1")
	rec := httptest.NewRecorder()
	handleSessionByName(rec, sessionReq(http.MethodPost, "/sessions/nope/switch-record", switchBody, "alice"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("got %d, want 404", rec.Code)
	}
	if f := recordFiles(t, root); len(f) != 0 {
		t.Fatalf("wrote %v", f)
	}
}

// The text is clipped to 32 KB on the server too, whatever the client sent.
func TestSwitchRecordClipsText(t *testing.T) {
	osSelf, _ := twoLocalUsers(t)
	withUserMap(t, "alice="+osSelf+"\n")
	root := withSwitchRecordRoot(t)
	withTmuxStub(t, "exit 0")
	body := `{"id":"r_abc123","phase":"text_to_terminal","text":"` + strings.Repeat("y", 40<<10) + `"}`
	rec := httptest.NewRecorder()
	handleSessionByName(rec, sessionReq(http.MethodPost, "/sessions/work/switch-record", body, "alice"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d", rec.Code)
	}
	files := recordFiles(t, root)
	raw, _ := os.ReadFile(filepath.Join(root, files[0]))
	var got switchRecord
	_ = json.Unmarshal(raw, &got)
	if len(got.TextView) != maxSwitchRecordText {
		t.Fatalf("text_view %d bytes, want %d", len(got.TextView), maxSwitchRecordText)
	}
}

// Records live 30 days: a write prunes this user's older date folders and
// leaves newer ones and anything that is not a date alone.
func TestSwitchRecordPrunesOldDays(t *testing.T) {
	osSelf, _ := twoLocalUsers(t)
	withUserMap(t, "alice="+osSelf+"\n")
	root := withSwitchRecordRoot(t)
	withSwitchRecordClock(t, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	withTmuxStub(t, "exit 0")
	userDir := filepath.Join(root, osSelf)
	for _, d := range []string{"2026-11-13", "2026-11-14", "2026-12-01", "notes"} {
		if err := os.MkdirAll(filepath.Join(userDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	handleSessionByName(rec, sessionReq(http.MethodPost, "/sessions/work/switch-record",
		`{"id":"r_abc123","phase":"terminal_end"}`, "alice"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d", rec.Code)
	}
	entries, _ := os.ReadDir(userDir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "2026-11-14,2026-12-01,2026-12-14,notes" {
		t.Fatalf("after prune: %v", names)
	}
}

// An admin looking at someone's session through ?as= is the admin switching,
// not the person they watch: the record goes under the admin's own name, or
// Viktor's own switches would be read as emo's.
func TestSwitchRecordUnderActAsFilesTheAdmin(t *testing.T) {
	admin, other := actAsFixture(t)
	root := withSwitchRecordRoot(t)
	withSwitchRecordClock(t, time.Date(2026, 12, 14, 13, 16, 16, 0, time.UTC))
	withTmuxStub(t, `case "$1" in capture-pane) printf 'screen\n';; display-message) printf 'claude\n';; esac`)

	rec := httptest.NewRecorder()
	handleSessionByName(rec, sessionReq(http.MethodPost, "/sessions/work/switch-record?as="+other, switchBody, "adminauth"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d, want 204 (body %q)", rec.Code, rec.Body.String())
	}
	files := recordFiles(t, root)
	if len(files) != 1 || !strings.HasPrefix(files[0], admin+string(filepath.Separator)) {
		t.Fatalf("files %v, want one under %s", files, admin)
	}
	raw, _ := os.ReadFile(filepath.Join(root, files[0]))
	var got switchRecord
	_ = json.Unmarshal(raw, &got)
	if got.User != admin {
		t.Fatalf("user %q, want %q", got.User, admin)
	}
}
