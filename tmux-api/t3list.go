package main

// The T3 list (specs/002-t3-mode/data-model.md): which T3 threads are on a
// user's lobby list. T3 settles threads by itself, so the lobby keeps its own
// record of the threads a person is working on, and a thread leaves it only
// when it is closed in the lobby or archived in T3 (list.stays-until-closed).
//
// One JSON document per OS user, <layoutDir>/<user>.t3list.json, beside the
// layout and written whole the same way. Group and position stay in the
// layout, under the thread's alias. The poller writes it from its goroutine
// and the DELETE and launch routes from their handlers, so every write goes
// through update under one mutex.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"terminal-lobby/t3client"
)

const t3ListVersion = 1

// How a thread joined the list.
const (
	t3ViaLobby = "lobby"
	t3ViaT3    = "t3"
)

// t3ListEntry is one thread on the list.
type t3ListEntry struct {
	ThreadID      string    `json:"threadId"`
	EnvironmentID string    `json:"environmentId"`
	JoinedAt      time.Time `json:"joinedAt"`
	Via           string    `json:"via"`
	// Last is the thread as the last good poll saw it, so a restarted
	// tmux-api shows the row before T3 answers (list.kept-while-t3-down).
	Last *t3EntryState `json:"last,omitempty"`
}

// t3EntryState is what a row shows of a thread.
type t3EntryState struct {
	Title     string `json:"title"`
	Status    string `json:"status"`
	ProjectID string `json:"projectId"`
	// Root is the project's workspace root, which groups the row.
	Root      string `json:"root,omitempty"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// thread is the entry as a thread: its last known state, else its id alone.
func (e t3ListEntry) thread() t3client.Thread {
	t := t3client.Thread{ThreadID: e.ThreadID}
	if s := e.Last; s != nil {
		t.Title, t.Status, t.ProjectID, t.CreatedAt, t.UpdatedAt = s.Title, s.Status, s.ProjectID, s.CreatedAt, s.UpdatedAt
	}
	return t
}

// t3ListDoc is one user's list. Threads keep the order they joined in.
type t3ListDoc struct {
	Version   int       `json:"version"`
	CutoverAt time.Time `json:"cutoverAt"`
	// Host and EnvironmentID are where the user's T3 answered last, for
	// the rows' addresses before it answers again.
	Host          string        `json:"host,omitempty"`
	EnvironmentID string        `json:"environmentId,omitempty"`
	Threads       []t3ListEntry `json:"threads"`
}

func (d t3ListDoc) has(threadID string) bool {
	return d.index(threadID) >= 0
}

func (d t3ListDoc) index(threadID string) int {
	for i, e := range d.Threads {
		if e.ThreadID == threadID {
			return i
		}
	}
	return -1
}

// join adds a thread that is not on the list yet. Reports whether it did.
func (d *t3ListDoc) join(e t3ListEntry) bool {
	if d.has(e.ThreadID) {
		return false
	}
	d.Threads = append(d.Threads, e)
	return true
}

// leave removes a thread. Reports whether it was there.
func (d *t3ListDoc) leave(threadID string) bool {
	i := d.index(threadID)
	if i < 0 {
		return false
	}
	d.Threads = append(d.Threads[:i], d.Threads[i+1:]...)
	return true
}

type t3ListStore struct {
	mu  sync.Mutex
	dir string
}

func newT3ListStore(dir string) *t3ListStore { return &t3ListStore{dir: dir} }

func (s *t3ListStore) path(osUser string) string {
	return filepath.Join(s.dir, osUser+".t3list.json")
}

// load returns the user's list and whether one exists. A missing list is no
// error: the user's first poll writes it (list.cutover-open-only).
func (s *t3ListStore) load(osUser string) (t3ListDoc, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(osUser)
}

func (s *t3ListStore) loadLocked(osUser string) (t3ListDoc, bool, error) {
	raw, err := os.ReadFile(s.path(osUser))
	if errors.Is(err, os.ErrNotExist) {
		return t3ListDoc{Version: t3ListVersion, Threads: []t3ListEntry{}}, false, nil
	}
	if err != nil {
		return t3ListDoc{}, false, err
	}
	var d t3ListDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		return t3ListDoc{}, false, fmt.Errorf("corrupt T3 list for %s: %w", osUser, err)
	}
	if d.Threads == nil {
		d.Threads = []t3ListEntry{}
	}
	return d, true, nil
}

// update loads the list, applies fn and saves it when fn reports a change.
// fn sees whether a list existed; a list that did not is written by any
// change, cutoverAt included. Returns the list as it now stands.
func (s *t3ListStore) update(osUser string, fn func(d *t3ListDoc, existed bool) bool) (t3ListDoc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, existed, err := s.loadLocked(osUser)
	if err != nil {
		return t3ListDoc{}, err
	}
	if !fn(&d, existed) {
		return d, nil
	}
	d.Version = t3ListVersion
	return d, writeAtomicJSON(s.dir, osUser+".t3list.*.tmp", s.path(osUser), d)
}
