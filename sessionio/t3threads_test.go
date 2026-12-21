package sessionio

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestT3ThreadDocNote(t *testing.T) {
	t.Run("share.t3-from-agent-files: transcripts per thread keep first-seen order, dedupe, cap, and evict the oldest thread", func(t *testing.T) {
		var d T3ThreadDoc
		d.Note("mcp:a", "/r/a1.jsonl", 3)
		d.Note("mcp:b", "/r/b1.jsonl", 3)
		d.Note("mcp:a", "/r/a2.jsonl", 3)
		if d.Note("mcp:a", "/r/a1.jsonl", 3) {
			t.Error("a path seen before was noted again")
		}
		if got := d.Paths("mcp:a"); !reflect.DeepEqual(got, []string{"/r/a1.jsonl", "/r/a2.jsonl"}) {
			t.Fatalf("paths for a = %q", got)
		}
		// The paths per thread are capped like a link's transcripts.
		for i := 0; i < MaxT3ThreadPaths+5; i++ {
			d.Note("mcp:c", fmt.Sprintf("/r/c%d.jsonl", i), 3)
		}
		if n := len(d.Paths("mcp:c")); n != MaxT3ThreadPaths {
			t.Fatalf("paths for c = %d, want the cap %d", n, MaxT3ThreadPaths)
		}
		// The thread count is bounded: a fourth thread evicts the one noted
		// longest ago. a was noted after b, so b goes.
		d.Note("mcp:d", "/r/d1.jsonl", 3)
		if d.Paths("mcp:b") != nil {
			t.Fatal("the oldest thread was kept past the bound")
		}
		if d.Paths("mcp:a") == nil || d.Paths("mcp:d") == nil {
			t.Fatal("a recent thread was evicted")
		}
	})
}

func TestT3ThreadStore(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(t.TempDir(), "t3threads")
	s := NewT3ThreadStore(dir, home)
	root := ProjectsRoot(home, "alice")
	in := filepath.Join(root, "-home-alice-code", "11111111-2222-3333-4444-555555555555.jsonl")

	t.Run("share.t3-from-agent-files: a noted transcript reads back through a fresh store", func(t *testing.T) {
		if err := s.Note("alice", "thread:abc", in); err != nil {
			t.Fatal(err)
		}
		if err := s.Note("alice", "thread:abc", in); err != nil {
			t.Fatal(err)
		}
		got, err := NewT3ThreadStore(dir, home).Paths("alice", "thread:abc")
		if err != nil || !reflect.DeepEqual(got, []string{in}) {
			t.Fatalf("Paths = %q, %v", got, err)
		}
		if got, err := s.Paths("alice", "thread:other"); err != nil || got != nil {
			t.Fatalf("an unknown thread = %q, %v", got, err)
		}
		if got, err := s.Paths("bob", "thread:abc"); err != nil || got != nil {
			t.Fatalf("another user's thread = %q, %v", got, err)
		}
		fi, err := os.Stat(filepath.Join(dir, "alice.json"))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("store file mode = %v, %v; want 0600", fi, err)
		}
	})

	t.Run("share.t3-from-agent-files: paths outside the projects root, bad ids and bad users are refused", func(t *testing.T) {
		cases := []struct{ user, thread, path string }{
			{"alice", "thread:abc", filepath.Join(home, "alice", "notes.jsonl")},
			{"alice", "thread:abc", filepath.Join(ProjectsRoot(home, "bob"), "x", "y.jsonl")},
			{"alice", "thread:abc", filepath.Join(root, "x", "y.txt")},
			{"alice", "thread:abc", "relative/y.jsonl"},
			{"alice", "../etc", in},
			{"alice", "", in},
			{"../alice", "thread:abc", in},
			{"", "thread:abc", in},
		}
		for _, c := range cases {
			if err := s.Note(c.user, c.thread, c.path); err == nil {
				t.Errorf("Note(%q, %q, %q) was accepted", c.user, c.thread, c.path)
			}
		}
		got, _ := s.Paths("alice", "thread:abc")
		if !reflect.DeepEqual(got, []string{in}) {
			t.Fatalf("a refused note changed the store: %q", got)
		}
	})
}

func TestValidT3ThreadID(t *testing.T) {
	for id, want := range map[string]bool{
		"thread:subagent:db779cf675290259":     true,
		"874af632-4c05-4c8e-adc6-f2a57f8af7d2": true,
		"import:claudeAgent:b":                 true,
		"":                                     false,
		"a/b":                                  false,
		"a b":                                  false,
	} {
		if got := ValidT3ThreadID(id); got != want {
			t.Errorf("ValidT3ThreadID(%q) = %v, want %v", id, got, want)
		}
	}
}
