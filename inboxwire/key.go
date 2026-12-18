package inboxwire

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// LoadOrCreateKey returns the reply-token key at path (agent-api uses
// "inbox.key" in its StateDirectory). An existing file must be exactly
// KeySize bytes with no group or other permission bits; anything else is an
// error, never a silent replacement, because a new key breaks every open
// conversation. A missing file is created with KeySize random bytes, mode
// 0600: written to a per-process temporary file, then hard-linked into
// place, so a key another process installed first is never replaced and is
// read back instead. The parent directory must exist.
func LoadOrCreateKey(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	switch {
	case err == nil:
		return readKey(path, fi)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("inboxwire: key %s: %w", path, err)
	}

	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("inboxwire: generate key: %w", err)
	}
	// CreateTemp makes the file 0600 under a name no other process uses.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return nil, fmt.Errorf("inboxwire: create key: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(key); err != nil {
		f.Close()
		return nil, fmt.Errorf("inboxwire: write key: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, fmt.Errorf("inboxwire: sync key: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("inboxwire: close key: %w", err)
	}
	if err := os.Link(tmp, path); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("inboxwire: install key: %w", err)
		}
		// Another process installed its key between our Stat and Link.
		fi, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("inboxwire: key %s: %w", path, err)
		}
		return readKey(path, fi)
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		// Best effort: persist the link. The key is already in place.
		_ = d.Sync()
		d.Close()
	}
	return key, nil
}

func readKey(path string, fi fs.FileInfo) ([]byte, error) {
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("inboxwire: key %s is not a regular file", path)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("inboxwire: key %s has mode %#o; it must be readable by its owner only (0600)", path, perm)
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("inboxwire: read key: %w", err)
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("inboxwire: key %s is %d bytes, want %d bytes", path, len(key), KeySize)
	}
	return key, nil
}
