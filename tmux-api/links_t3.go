package main

// Public links on T3 threads (specs/002-t3-mode, share.t3-links).
//
// A T3 link names its thread (Link.T3Thread) where a tmux link names its
// session. Its transcripts are the Claude transcripts the thread's Claude
// processes wrote, as the mod's T3 hello reported them to session-events,
// which keeps them in the sessionio T3 thread store
// (share.t3-from-agent-files). Nothing here asks tmux.
//
// A T3 link is live while its thread is on the owner's T3 list (t3list.go),
// read from disk because the owner's poller runs only while they look. While
// it is live, each sweep adds the transcripts the thread wrote since
// (share.t3-read-only-live). Once the thread leaves the list, closed in the
// lobby or archived in T3, the link is marked ended and keeps the
// transcripts it had (share.t3-archived-frozen). A list that cannot be read
// says nothing, and the link stays as it is.

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"terminal-lobby/sessionio"
	"terminal-lobby/t3client"
)

// t3ThreadStoreInstance is the thread-to-transcripts store session-events
// writes. tmux-api only reads it, so it needs no home base. main points it
// at TL_T3_THREADS_DIR when that is set; tests at a temp dir.
var t3ThreadStoreInstance = sessionio.NewT3ThreadStore(sessionio.T3ThreadsDir, "")

// t3NoTranscript is the body of POST /links's 409 for a T3 thread the lobby
// has no transcript for yet: the share dialog shows it as it comes, so it
// says what to do. The X-TL-Reason header carries the code, no-transcript.
const t3NoTranscript = "Nothing to share yet: the lobby has not seen this thread's conversation. " +
	"Send the thread a message, then try again."

// t3Listing is whether a thread is on its owner's T3 list.
type t3Listing int

const (
	t3ListingUnknown t3Listing = iota
	t3Listed
	t3Unlisted
)

// t3ListingOf reads the owner's T3 list. A list that is missing or cannot be
// read is unknown.
func t3ListingOf(owner, threadID string) t3Listing {
	if t3PollerInstance == nil {
		return t3ListingUnknown
	}
	d, existed, err := t3PollerInstance.list.load(owner)
	if err != nil || !existed {
		return t3ListingUnknown
	}
	if d.has(threadID) {
		return t3Listed
	}
	return t3Unlisted
}

// newT3Link is the T3 half of POST /links: the owner's thread behind alias,
// with every transcript the thread has written. It answers the request
// itself and reports false when there is no link to make: 404 for an alias
// not on the owner's list, 409 no-transcript (t3NoTranscript) before the
// thread's Claude has said hello.
func newT3Link(w http.ResponseWriter, osUser, alias string) (Link, liveSession, bool) {
	threadID, ok := t3PollerInstance.threadFor(osUser, alias)
	if !ok {
		http.Error(w, "no such running session", http.StatusNotFound)
		return Link{}, liveSession{}, false
	}
	paths, err := t3ThreadStoreInstance.Paths(osUser, threadID)
	if err != nil {
		logAndFail(w, "link create for %s failed: %v", osUser, err)
		return Link{}, liveSession{}, false
	}
	l := Link{T3Thread: threadID, Title: alias}
	if t, ok := t3PollerInstance.polled(osUser, alias); ok && strings.TrimSpace(t.Title) != "" {
		l.Title = t.Title
	}
	for _, p := range paths {
		l.appendTranscript(p)
	}
	if len(l.Transcripts) == 0 {
		w.Header().Set("X-TL-Reason", "no-transcript")
		http.Error(w, t3NoTranscript, http.StatusConflict)
		return Link{}, liveSession{}, false
	}
	return l, liveSession{Name: alias, Title: l.Title}, true
}

// syncT3Links brings the owner's T3 links up to date: an expired one goes,
// one whose thread left the list ends, and a live one gains the transcripts
// its thread wrote since and the thread's current title.
//
// An ended link keeps only the lines its transcripts held when it ended
// (Link.Frozen): a thread brought back from the archive resumes the same
// Claude session, which writes on in the same file. When the owner's
// transcripts cannot be read at all, the link ends on a later sweep.
func syncT3Links(owner string) {
	now := linkNow()
	if _, err := revokeLinks(func(l Link) bool {
		return l.Owner == owner && l.T3Thread != "" && l.expired(now)
	}); err != nil {
		log.Printf("link prune for %s failed: %v", owner, err)
	}
	ls, err := linkStoreInstance.load()
	if err != nil {
		log.Printf("link: loading links for %s failed: %v", owner, err)
		return
	}
	listing := map[string]t3Listing{}
	var ending []string // the transcripts of the links that end now
	for _, l := range ls.Links {
		if l.Owner != owner || l.T3Thread == "" || l.EndedAt != 0 {
			continue
		}
		st, ok := listing[l.T3Thread]
		if !ok {
			st = t3ListingOf(owner, l.T3Thread)
			listing[l.T3Thread] = st
		}
		if st == t3Unlisted {
			ending = append(ending, l.Transcripts...)
		}
	}
	lines, frozen := t3LineCounts(owner, ending)
	err = linkStoreInstance.update(func(ls *LinkSet) error {
		changed := false
		for i := range ls.Links {
			l := &ls.Links[i]
			if l.Owner != owner || l.T3Thread == "" || l.EndedAt != 0 {
				continue
			}
			if listing[l.T3Thread] == t3Unlisted {
				if !frozen {
					continue
				}
				l.Frozen = make([]int, len(l.Transcripts))
				for j, p := range l.Transcripts {
					l.Frozen[j] = lines[p]
				}
				l.EndedAt = now.Unix()
				changed = true
				log.Printf("link: %s link %s to T3 thread %s now shows its finished conversation", l.Owner, l.ID, l.T3Thread)
				continue
			}
			paths, err := t3ThreadStoreInstance.Paths(owner, l.T3Thread)
			if err != nil {
				log.Printf("link: reading T3 transcripts for %s: %v", owner, err)
				continue
			}
			for _, p := range paths {
				if l.appendTranscript(p) {
					changed = true
				}
			}
			if t, ok := t3PollerInstance.polled(owner, t3client.Alias(l.T3Thread)); ok && strings.TrimSpace(t.Title) != "" && t.Title != l.Title {
				l.Title = t.Title
				changed = true
			}
		}
		if !changed {
			return errNoLinkChange
		}
		return nil
	})
	if err != nil && !errors.Is(err, errNoLinkChange) {
		log.Printf("link: updating T3 links for %s failed: %v", owner, err)
	}
}

// t3LineCounts is how many lines each transcript holds now, read as the
// visitor page reads them. A file that cannot be read counts 0: the thread
// has left the list, and its conversation is not shown past this point. ok
// is false when the owner's transcripts cannot be read at all.
func t3LineCounts(owner string, paths []string) (map[string]int, bool) {
	if len(paths) == 0 {
		return nil, true
	}
	rd, err := newTranscriptReader(owner)
	if err != nil {
		log.Printf("link: reading %s's transcripts to end T3 links: %v", owner, err)
		return nil, false
	}
	defer rd.close()
	out := make(map[string]int, len(paths))
	for _, p := range paths {
		if _, ok := out[p]; ok {
			continue
		}
		lines, err := rd.lines(p)
		if err != nil {
			log.Printf("link: reading %s to end a T3 link: %v", p, err)
		}
		out[p] = len(lines)
	}
	return out, true
}
