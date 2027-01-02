package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"terminal-lobby/inboxwire"
)

func withFreshUnreadCache(t *testing.T) {
	t.Helper()
	old := unreadCache
	unreadCache = newInboxUnreadCache(time.Hour)
	t.Cleanup(func() { unreadCache = old })
}

func watchLine(w http.ResponseWriter, l inboxwire.WatchLine) {
	json.NewEncoder(w).Encode(l)
	w.(http.Flusher).Flush()
}

func TestInboxWatcherResumesAfterTheLastMessage(t *testing.T) {
	// lobby.push: one watch per member; a dropped stream starts again after
	// the last message it saw, so no message is missed or pushed twice.
	me := inboxCaller(t)
	var mu sync.Mutex
	connections := 0
	f := startFakeAgentAPI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		connections++
		n := connections
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-ndjson")
		if n == 1 {
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart, After: 5})
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchMessage, ID: 6, Conversation: 12, Sender: "wizard", SenderDisplay: "Viktor", FirstLine: "Does tv still use the old stream host?"})
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchHeartbeat})
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchMessage, ID: 7, Conversation: 12, Sender: "wizard", SenderDisplay: "Viktor", FirstLine: "And which port?"})
			return // the stream drops
		}
		watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart, After: 7})
		<-r.Context().Done()
	})

	got := make(chan inboxwire.WatchLine, 8)
	w := newInboxWatcher(func() []string { return []string{me} }, func(user string, l inboxwire.WatchLine) {
		if user == me {
			got <- l
		}
	})
	w.backoffMin, w.backoffMax = time.Millisecond, 10*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.run(ctx)

	for _, want := range []int64{6, 7} {
		select {
		case l := <-got:
			if l.ID != want || l.Conversation != 12 || l.SenderDisplay != "Viktor" {
				t.Fatalf("got %+v, want message %d", l, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no message %d", want)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		seen := f.requests()
		if len(seen) >= 2 {
			if seen[0].query != "all=1" || seen[1].query != "after=7&all=1" {
				t.Fatalf("watch queries %q then %q", seen[0].query, seen[1].query)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the watch did not start again: %+v", seen)
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case l := <-got:
		t.Fatalf("a message was delivered twice: %+v", l)
	default:
	}
}

func TestInboxWatcherResumesAMemberWithNoMessagesYet(t *testing.T) {
	// lobby.push, watch.resume: a member with no messages gets a start line
	// with no after. A stream that drops starts again after 0, so a message
	// stored in the gap is still pushed.
	me := inboxCaller(t)
	var mu sync.Mutex
	connections := 0
	f := startFakeAgentAPI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		connections++
		n := connections
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-ndjson")
		if n == 1 {
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart})
			return // the stream drops before any message
		}
		watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart})
		watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchMessage, ID: 1, Conversation: 1, Sender: "wizard", FirstLine: "Sent in the gap"})
		<-r.Context().Done()
	})
	got := make(chan inboxwire.WatchLine, 4)
	w := newInboxWatcher(func() []string { return []string{me} }, func(_ string, l inboxwire.WatchLine) { got <- l })
	w.backoffMin, w.backoffMax = time.Millisecond, 10*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.run(ctx)

	select {
	case l := <-got:
		if l.ID != 1 {
			t.Fatalf("got %+v", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the message sent in the gap was not pushed")
	}
	seen := f.requests()
	if len(seen) < 2 || seen[0].query != "all=1" || seen[1].query != "after=0&all=1" {
		t.Fatalf("watch queries %+v", seen)
	}
}

func TestInboxWatcherStopsAMemberWhoLeft(t *testing.T) {
	// members.roster: a person who leaves the map loses their watch.
	me := inboxCaller(t)
	started := make(chan struct{}, 4)
	ended := make(chan struct{}, 4)
	startFakeAgentAPI(t, func(w http.ResponseWriter, r *http.Request) {
		watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart})
		started <- struct{}{}
		<-r.Context().Done()
		ended <- struct{}{}
	})
	var mu sync.Mutex
	members := []string{me}
	w := newInboxWatcher(func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), members...)
	}, func(string, inboxwire.WatchLine) {})
	w.rescan = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.run(ctx)

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the member's watch never started")
	}
	mu.Lock()
	members = nil
	mu.Unlock()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch outlived the member")
	}
}

func TestInboxWatchLineInvalidatesTheCount(t *testing.T) {
	// lobby.bell-count: a new message shows on the bell at the next poll.
	withFreshUnreadCache(t)
	unreadCache.set("emo", 1, unreadCache.generation("emo"))
	onInboxLine("emo", inboxwire.WatchLine{Type: inboxwire.WatchMessage, ID: 9, Conversation: 3, Sender: "wizard"})
	if _, ok := unreadCache.get("emo"); ok {
		t.Fatal("the cached count survived a new message")
	}
}

func TestInboxWatchersReplayOnlyToDelivery(t *testing.T) {
	// auto.no-extra-push, lobby.push: after a restart the delivery watch
	// replays the messages after lastMessage, and the push watch starts from
	// now, so none of them is pushed a second time or late.
	me := inboxCaller(t)
	startFakeAgentAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		if r.URL.Query().Get("after") == "9" {
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart, After: 9})
			for id := int64(10); id <= 12; id++ {
				l := viktorSays(id)
				l.OwnerT3Thread, l.RecipientSent = "t-a", true
				watchLine(w, l)
			}
		} else {
			watchLine(w, inboxwire.WatchLine{Type: inboxwire.WatchStart, After: 12})
		}
		<-r.Context().Done()
	})
	ft := newFakeDeliverT3()
	ft.open("t-a")
	d := newTestDeliverer(t, ft)
	d.save(me, inboxDelivery{LastMessage: 9})
	var mu sync.Mutex
	var pushed []int64
	ws := newInboxWatchers(func() []string { return []string{me} }, func(_ string, l inboxwire.WatchLine) {
		mu.Lock()
		pushed = append(pushed, l.ID)
		mu.Unlock()
	}, d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, w := range ws {
		go w.run(ctx)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if sends, _ := ft.recorded(); len(sends) == 3 {
			break
		}
		if time.Now().After(deadline) {
			sends, _ := ft.recorded()
			t.Fatalf("sends %+v, want 3", sends)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(pushed) != 0 {
		t.Fatalf("replayed messages pushed: %v", pushed)
	}
}
