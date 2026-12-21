package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"terminal-lobby/inboxwire"
)

// The spec's addressing rules and outcomes, end to end over the socket.

func TestInboxAddressing(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("address.person: every session of a person shares one inbox", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "for emo, whichever session")
			// Two sessions of emo in two tools see the same unread message.
			for range 2 {
				var l inboxwire.ListResult
				r.as("emo").get(inboxwire.PathList+"?unread=1", &l)
				if len(l.Conversations) != 1 || l.Conversations[0].Messages[0].ID != q.Message {
					t.Fatalf("unread %+v", l)
				}
			}
			got, _, ref := r.read(nil, inboxwire.ToolClaude, "claude-A")
			if ref != nil || len(got.Messages) != 1 || got.Messages[0].ID != q.Message {
				t.Fatalf("session A read %+v %+v", got, ref)
			}
			// Session B finds it read by A, and nothing unread left.
			none, _, _ := r.read(nil, inboxwire.ToolPi, "pi-B")
			if len(none.Messages) != 0 {
				t.Fatalf("session B read %d unread messages", len(none.Messages))
			}
			byID, _, _ := r.read([]int64{q.Message}, inboxwire.ToolPi, "pi-B")
			if rd := byID.Messages[0].Read; rd == nil || rd.First || rd.Session != "claude-A" || rd.Tool != inboxwire.ToolClaude {
				t.Fatalf("session B sees %+v", rd)
			}
		})
		t.Run("send.async: a send returns once stored, with no reply waited for", func(t *testing.T) {
			done := make(chan inboxwire.SendResult, 1)
			go func() { done <- r.as("wizard").mustSend("ivanpetrov", "answer when you can") }()
			var res inboxwire.SendResult
			select {
			case res = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the send waited")
			}
			l, err := r.store.List(context.Background(), "ivanpetrov", inboxListQuery{Limit: inboxwire.ListMaxLimit})
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range l.Conversations {
				if c.Conversation.ID == res.Conversation {
					if len(c.Messages) != 1 || c.Messages[0].ReadAt != nil {
						t.Fatalf("%+v", c.Messages)
					}
					return
				}
			}
			t.Fatal("the message was not stored")
		})
	})
}

func TestInboxOutcomes(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		// The rig's Inbox has no T3 client at all: delivery is the store alone.
		for _, tool := range []inboxwire.Tool{inboxwire.ToolClaude, inboxwire.ToolT3, inboxwire.ToolPi, inboxwire.ToolCodex, inboxwire.ToolTerminal} {
			t.Run(fmt.Sprintf("outcome.round-trip-no-relay, outcome.every-tool: the answer from %s reaches the asking session", tool), func(t *testing.T) {
				q := r.as("wizard").mustSend("emo", "Does tv still use the old stream host?")
				w, code, ref := r.watch(fmt.Sprintf("conversation=%d&after=%d", q.Conversation, q.Message))
				if ref != nil {
					t.Fatalf("%d %+v", code, ref)
				}
				got, _, ref := r.as("emo").read(nil, tool, "s-1")
				if ref != nil || len(got.Messages) != 1 || got.Messages[0].Body != "Does tv still use the old stream host?" {
					t.Fatalf("%s read %+v %+v", tool, got, ref)
				}
				var a inboxwire.SendResult
				code, ref = r.do(r.multipart(inboxwire.PathReply, mustJSON(inboxwire.ReplyRequest{Message: q.Message, Text: "Yes, the old host.", Tool: tool, Session: "s-1"})), &a)
				if ref != nil {
					t.Fatalf("%s reply %d %+v", tool, code, ref)
				}
				if l := w.next(); l.ID != a.Message || l.Sender != "emo" {
					t.Fatalf("%+v", l)
				}
				answer, _, _ := r.as("wizard").read([]int64{a.Message}, inboxwire.ToolClaude, "")
				if answer.Messages[0].Body != "Yes, the old host." {
					t.Fatalf("%+v", answer.Messages[0])
				}
			})
		}
	})
}

// slowStartStore holds the first Start after it stored the message, like a
// transaction whose 25 MB file insert commits late.
type slowStartStore struct {
	*memInboxStore
	entered, release chan struct{}
	calls            chan struct{}
}

func (s *slowStartStore) Start(ctx context.Context, d inboxDraft, topic string) (inboxMessage, error) {
	m, err := s.memInboxStore.Start(ctx, d, topic)
	select {
	case s.calls <- struct{}{}:
		close(s.entered)
		<-s.release
	default:
	}
	return m, err
}

func TestInboxWatchOrder(t *testing.T) {
	t.Run("watch.resume: watch lines go out in id order when a lower id commits late", func(t *testing.T) {
		store := &slowStartStore{memInboxStore: newMemInboxStore(), entered: make(chan struct{}), release: make(chan struct{}), calls: make(chan struct{}, 1)}
		r := newInboxRig(t, store)
		w, _, ref := r.as("ivanpetrov").watch("all=1")
		if ref != nil {
			t.Fatalf("%+v", ref)
		}
		slow := make(chan inboxwire.SendResult, 1)
		go func() { slow <- r.as("wizard").mustSend("ivanpetrov", "with a big file") }()
		<-store.entered
		fast := make(chan inboxwire.SendResult, 1)
		go func() { fast <- r.as("emo").mustSend("ivanpetrov", "text only") }()
		select {
		case <-fast:
			t.Fatal("a later send was stored while an earlier one had not committed")
		case <-time.After(150 * time.Millisecond):
		}
		close(store.release)
		a, b := <-slow, <-fast
		if a.Message >= b.Message {
			t.Fatalf("ids %d, %d", a.Message, b.Message)
		}
		if l := w.next(); l.ID != a.Message {
			t.Fatalf("first line %d, want %d", l.ID, a.Message)
		}
		if l := w.next(); l.ID != b.Message {
			t.Fatalf("second line %d, want %d", l.ID, b.Message)
		}
	})
}

func TestInboxReadBatch(t *testing.T) {
	// read.once-per-person: a read with no ids is bounded, so a read that
	// commits is one the reader can receive.
	cases := []struct {
		name   string
		unread []unreadSize
		want   []int64
	}{
		{"nothing unread", nil, []int64{}},
		{"all fit", []unreadSize{{1, 10}, {2, 10}, {3, 5}}, []int64{1, 2, 3}},
		{"stops at the budget, oldest first", []unreadSize{{1, 10}, {2, 10}, {3, 10}}, []int64{1, 2}},
		{"one message always goes", []unreadSize{{1, 40}, {2, 1}}, []int64{1}},
		{"a small later message does not jump the queue", []unreadSize{{1, 20}, {2, 10}, {3, 1}}, []int64{1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := readBatch(c.unread, 25)
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Fatalf("%v, want %v", got, c.want)
			}
		})
	}
	t.Run("at most inboxMaxReadIDs messages", func(t *testing.T) {
		var many []unreadSize
		for i := range inboxMaxReadIDs + 5 {
			many = append(many, unreadSize{int64(i + 1), 0})
		}
		if got := readBatch(many, 25); len(got) != inboxMaxReadIDs {
			t.Fatalf("%d", len(got))
		}
	})
}
