package sessionio

// The transcripts each T3 thread's Claude processes wrote (specs/002-t3-mode,
// share.t3-from-agent-files).
//
// T3 starts Claude with T3CODE_THREAD_ID in its environment, and the lobby's
// mod reports it in its hello beside the transcript path. A public link to a
// T3 thread is built from those transcripts, as a tmux session's link is built
// from its @claude_transcript stamp. One thread can resume several Claude
// sessions over its life, so a thread keeps every path it used, in order.
//
// Two processes share the store, as they share spendstore: session-events
// writes it from the mod hello, and tmux-api reads it when a link is made and
// swept. Both run as the same OS user, and every write lands through
// tmp+rename, so a reader sees the previous document or the next one. One
// document per OS user, <dir>/<user>.json.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
)

const (
	// T3ThreadsDir matches the other per-user stores under /var/lib/tmux-api.
	T3ThreadsDir = "/var/lib/tmux-api/t3threads"
	// MaxT3ThreadPaths bounds the transcripts one thread keeps, as
	// maxLinkTranscripts bounds a link's.
	MaxT3ThreadPaths = 50
	// MaxT3Threads bounds the threads one user's document keeps. Every Claude
	// T3 starts says hello, an agent's thread included, so the oldest noted
	// thread goes first.
	MaxT3Threads = 2000

	t3ThreadsVersion = 1
)

var (
	t3ThreadIDRe = regexp.MustCompile(`^[A-Za-z0-9:_.-]{1,128}$`)
	t3UserRe     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
)

// ValidT3ThreadID reports whether id has the shape of a T3 thread id.
func ValidT3ThreadID(id string) bool {
	return t3ThreadIDRe.MatchString(id) && id != "." && id != ".."
}

// T3ThreadEntry is one thread's transcripts, oldest first.
type T3ThreadEntry struct {
	ThreadID string   `json:"threadId"`
	Paths    []string `json:"paths"`
}

// T3ThreadDoc is one user's document. Threads run from the one noted longest
// ago to the one noted last.
type T3ThreadDoc struct {
	Version int             `json:"version"`
	Threads []T3ThreadEntry `json:"threads"`
}

// Note records that thread wrote path, keeping first-seen order and at most
// MaxT3ThreadPaths paths. The thread moves to the newest end, and past
// maxThreads the oldest thread is dropped. Reports whether the document
// changed. Pure.
func (d *T3ThreadDoc) Note(thread, path string, maxThreads int) bool {
	i := d.index(thread)
	changed := false
	var e T3ThreadEntry
	if i < 0 {
		e = T3ThreadEntry{ThreadID: thread}
		changed = true
	} else {
		e = d.Threads[i]
		if i != len(d.Threads)-1 {
			changed = true
		}
		d.Threads = append(d.Threads[:i], d.Threads[i+1:]...)
	}
	if !slices.Contains(e.Paths, path) && len(e.Paths) < MaxT3ThreadPaths {
		e.Paths = append(e.Paths, path)
		changed = true
	}
	d.Threads = append(d.Threads, e)
	if over := len(d.Threads) - maxThreads; over > 0 {
		d.Threads = append([]T3ThreadEntry(nil), d.Threads[over:]...)
	}
	return changed
}

// Paths is the thread's transcripts, oldest first; nil for a thread never
// noted.
func (d T3ThreadDoc) Paths(thread string) []string {
	if i := d.index(thread); i >= 0 {
		return append([]string(nil), d.Threads[i].Paths...)
	}
	return nil
}

func (d T3ThreadDoc) index(thread string) int {
	for i, e := range d.Threads {
		if e.ThreadID == thread {
			return i
		}
	}
	return -1
}

// T3ThreadStore keeps each user's T3ThreadDoc on disk. Its mutex serialises
// writers inside one process, which is all that is needed while
// session-events is the only writer.
type T3ThreadStore struct {
	mu       sync.Mutex
	dir      string
	homeBase string
}

// NewT3ThreadStore stores under dir. homeBase locates each user's Claude
// projects root (ProjectsRoot), the only place a noted transcript may be.
func NewT3ThreadStore(dir, homeBase string) *T3ThreadStore {
	return &T3ThreadStore{dir: dir, homeBase: homeBase}
}

func (s *T3ThreadStore) path(user string) string {
	return filepath.Join(s.dir, user+".json")
}

// Note records that the user's thread wrote the transcript at path. A path
// outside the user's projects root, or a malformed user or thread id, is
// refused and changes nothing.
func (s *T3ThreadStore) Note(user, thread, path string) error {
	if !t3UserRe.MatchString(user) || !ValidT3ThreadID(thread) {
		return fmt.Errorf("sessionio: bad T3 thread key %q/%q", user, thread)
	}
	if !WithinProjects(ProjectsRoot(s.homeBase, user), path) {
		return fmt.Errorf("sessionio: %q is not a transcript of %s's", path, user)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.load(user)
	if err != nil {
		return err
	}
	if !d.Note(thread, path, MaxT3Threads) {
		return nil
	}
	return writeJSONAtomic(s.dir, user+".*.tmp", s.path(user), d)
}

// Paths is the transcripts the user's thread wrote, oldest first; nil when
// none was noted.
func (s *T3ThreadStore) Paths(user, thread string) ([]string, error) {
	if !t3UserRe.MatchString(user) || !ValidT3ThreadID(thread) {
		return nil, nil
	}
	d, err := s.load(user)
	if err != nil {
		return nil, err
	}
	return d.Paths(thread), nil
}

func (s *T3ThreadStore) load(user string) (T3ThreadDoc, error) {
	raw, err := os.ReadFile(s.path(user))
	if errors.Is(err, os.ErrNotExist) {
		return T3ThreadDoc{Version: t3ThreadsVersion}, nil
	}
	if err != nil {
		return T3ThreadDoc{}, err
	}
	var d T3ThreadDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		return T3ThreadDoc{}, fmt.Errorf("sessionio: corrupt T3 thread store for %s: %w", user, err)
	}
	return d, nil
}

// writeJSONAtomic writes v to path through a 0600 temp file in dir.
func writeJSONAtomic(dir, tmpPattern, path string, v any) error {
	doc, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(doc, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
