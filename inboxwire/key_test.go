package inboxwire

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLoadOrCreateKey(t *testing.T) {
	t.Run("reply.from-any-own-thread: a missing key is created 0600 and 32 bytes", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "inbox.key")
		k, err := LoadOrCreateKey(p)
		if err != nil {
			t.Fatal(err)
		}
		if len(k) != KeySize {
			t.Fatalf("len = %d", len(k))
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v", fi.Mode().Perm())
		}
		if left, _ := filepath.Glob(p + ".tmp*"); len(left) != 0 {
			t.Fatalf("temp files left behind: %v", left)
		}
		if bytes.Equal(k, make([]byte, KeySize)) {
			t.Fatal("key is all zeros")
		}
	})
	t.Run("reply.from-any-own-thread: a second call reuses the key so open conversations survive restarts", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "inbox.key")
		k1, err := LoadOrCreateKey(p)
		if err != nil {
			t.Fatal(err)
		}
		k2, err := LoadOrCreateKey(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(k1, k2) {
			t.Fatal("key changed between calls")
		}
	})
	t.Run("reply.from-any-own-thread: concurrent first starts agree on one key and leave no temp files", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "inbox.key")
		const n = 16
		keys := make([][]byte, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				keys[i], errs[i] = LoadOrCreateKey(p)
			}()
		}
		wg.Wait()
		onDisk, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("call %d: %v", i, errs[i])
			}
			if !bytes.Equal(keys[i], onDisk) {
				t.Fatalf("call %d returned a key that is not the one on disk", i)
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Fatalf("directory holds %v, want only inbox.key", names)
		}
	})
	t.Run("reply.from-any-own-thread: a stale temp file from a crash does not block creation", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "inbox.key")
		if err := os.WriteFile(p+".tmp", []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreateKey(p); err != nil {
			t.Fatal(err)
		}
	})
	refuse := []struct {
		name    string
		content []byte
		mode    os.FileMode
		wantMsg string
	}{
		{"reply.from-any-own-thread: a group-readable key is refused, not replaced", bytes.Repeat([]byte{7}, KeySize), 0o644, "mode"},
		{"reply.from-any-own-thread: a short key is refused, not replaced", []byte("short"), 0o600, "bytes"},
		{"reply.from-any-own-thread: a long key is refused, not replaced", bytes.Repeat([]byte{7}, KeySize+1), 0o600, "bytes"},
	}
	for _, tc := range refuse {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "inbox.key")
			if err := os.WriteFile(p, tc.content, tc.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, tc.mode); err != nil {
				t.Fatal(err)
			}
			_, err := LoadOrCreateKey(p)
			if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want mention of %q", err, tc.wantMsg)
			}
			got, rerr := os.ReadFile(p)
			if rerr != nil || !bytes.Equal(got, tc.content) {
				t.Fatal("key file was changed")
			}
		})
	}
	t.Run("reply.from-any-own-thread: a missing parent directory is an error", func(t *testing.T) {
		if _, err := LoadOrCreateKey(filepath.Join(t.TempDir(), "nope", "inbox.key")); err == nil {
			t.Fatal("err = nil")
		}
	})
}
