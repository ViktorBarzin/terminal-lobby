package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"terminal-lobby/inboxwire"
)

// inboxStoreKind opens a fresh, empty store for one test.
type inboxStoreKind struct {
	name string
	open func(t *testing.T) inboxStore
}

// inboxStores is the in-memory store, plus the Postgres store when
// TL_TEST_DATABASE_URL names a server (devpg locally, a postgres:18 service
// in the release workflow). Each Postgres test gets its own database.
func inboxStores(t *testing.T) []inboxStoreKind {
	kinds := []inboxStoreKind{{"mem", func(*testing.T) inboxStore { return newMemInboxStore() }}}
	if os.Getenv("TL_TEST_DATABASE_URL") != "" {
		kinds = append(kinds, inboxStoreKind{"pg", func(t *testing.T) inboxStore { return openTestPG(t) }})
	} else {
		t.Log("TL_TEST_DATABASE_URL is not set; the Postgres store is not tested")
	}
	return kinds
}

// testDatabaseURL creates an empty database on TL_TEST_DATABASE_URL's server
// and returns its URL; the database is dropped when the test ends.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	admin := os.Getenv("TL_TEST_DATABASE_URL")
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect to TL_TEST_DATABASE_URL: %v", err)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	name := "inbox_test_" + hex.EncodeToString(b)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		conn.Close(ctx)
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop database: %v", err)
		}
		conn.Close(ctx)
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("TL_TEST_DATABASE_URL is not a URL")
	}
	u.Path = "/" + name
	return u.String()
}

func openTestPG(t *testing.T) inboxStore {
	t.Helper()
	s, err := openPGInboxStore(context.Background(), testDatabaseURL(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// at is a fixed instant at Postgres's microsecond precision.
var inboxT0 = time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)

func draft(from, to, body string, at time.Time, files ...inboxFile) inboxDraft {
	return inboxDraft{Sender: from, Recipient: to, Body: body, Tool: inboxwire.ToolClaude, Session: "s-" + from, At: at, Files: files}
}

// agentHop is the decision an agent reply makes: to the other person, by
// the hop rule.
func agentHop(me string, person bool) replyDecision {
	return func(c inboxConversation, last int) (string, int, error) {
		if !c.has(me) {
			return "", 0, inboxwire.Refuse(inboxwire.CodeNotInConversation, "no")
		}
		hop, ref := nextHop(person, last)
		if ref != nil {
			return "", 0, ref
		}
		return c.peer(me), hop, nil
	}
}

func TestInboxStore(t *testing.T) {
	ctx := context.Background()
	for _, kind := range inboxStores(t) {
		t.Run(kind.name, func(t *testing.T) {
			t.Run("store.database: a message and its files round-trip", func(t *testing.T) {
				s := kind.open(t)
				m, err := s.Start(ctx, draft("wizard", "emo", "hello\nworld", inboxT0,
					inboxFile{Name: "a.txt", Mime: "text/plain", Data: []byte("AAA")},
					inboxFile{Name: "b.png", Mime: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}), "hello")
				if err != nil {
					t.Fatal(err)
				}
				if m.ID < 1 || m.Conversation < 1 || m.Hop != 1 || m.Recipient != "emo" || m.Topic != "hello" || !m.CreatedAt.Equal(inboxT0) {
					t.Fatalf("stored %+v", m)
				}
				got, _, err := s.Read(ctx, "emo", []int64{m.ID}, inboxwire.ToolPi, "pi-1", inboxT0.Add(time.Minute))
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != 1 {
					t.Fatalf("%d messages", len(got))
				}
				g := got[0]
				if g.Body != "hello\nworld" || g.Sender != "wizard" || g.SenderTool != inboxwire.ToolClaude || g.SenderSession != "s-wizard" || g.Topic != "hello" {
					t.Fatalf("read %+v", g)
				}
				if len(g.Files) != 2 || g.Files[0].Name != "a.txt" || !bytes.Equal(g.Files[0].Data, []byte("AAA")) || g.Files[0].Size != 3 ||
					g.Files[1].Mime != "image/png" || g.Files[1].Expired {
					t.Fatalf("files %+v", g.Files)
				}
			})
			t.Run("read.once-per-person, read.records-reader: the first read is recorded once", func(t *testing.T) {
				s := kind.open(t)
				m, _ := s.Start(ctx, draft("wizard", "emo", "q", inboxT0), "q")
				first, _, err := s.Read(ctx, "emo", []int64{m.ID}, inboxwire.ToolPi, "pi-1", inboxT0.Add(time.Minute))
				if err != nil {
					t.Fatal(err)
				}
				if !first[0].FirstRead || first[0].ReadAt == nil || !first[0].ReadAt.Equal(inboxT0.Add(time.Minute)) || first[0].ReadByTool != inboxwire.ToolPi || first[0].ReadBySession != "pi-1" {
					t.Fatalf("first read %+v", first[0])
				}
				again, _, err := s.Read(ctx, "emo", []int64{m.ID}, inboxwire.ToolClaude, "c-2", inboxT0.Add(2*time.Minute))
				if err != nil {
					t.Fatal(err)
				}
				if again[0].FirstRead || !again[0].ReadAt.Equal(inboxT0.Add(time.Minute)) || again[0].ReadBySession != "pi-1" {
					t.Fatalf("second read %+v", again[0])
				}
				// The sender reading their own message does not mark it.
				m2, _ := s.Start(ctx, draft("wizard", "emo", "q2", inboxT0), "q2")
				own, _, err := s.Read(ctx, "wizard", []int64{m2.ID}, inboxwire.ToolClaude, "", inboxT0)
				if err != nil {
					t.Fatal(err)
				}
				if own[0].FirstRead || own[0].ReadAt != nil {
					t.Fatalf("the sender's read marked it: %+v", own[0])
				}
			})
			t.Run("read.once-per-person: concurrent reads mark a message once", func(t *testing.T) {
				s := kind.open(t)
				m, _ := s.Start(ctx, draft("wizard", "emo", "q", inboxT0), "q")
				var wg sync.WaitGroup
				firsts := make(chan bool, 8)
				for i := 0; i < 8; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						got, _, err := s.Read(ctx, "emo", nil, inboxwire.ToolPi, "p", inboxT0)
						if err != nil {
							t.Error(err)
							return
						}
						for _, g := range got {
							if g.ID == m.ID && g.FirstRead {
								firsts <- true
							}
						}
					}()
				}
				wg.Wait()
				close(firsts)
				if n := len(firsts); n != 1 {
					t.Fatalf("%d first reads, want 1", n)
				}
			})
			t.Run("read: empty ids reads every unread message to the reader, oldest first", func(t *testing.T) {
				s := kind.open(t)
				a, _ := s.Start(ctx, draft("wizard", "emo", "one", inboxT0), "one")
				s.Start(ctx, draft("emo", "wizard", "to wizard", inboxT0), "x")
				b, _ := s.Start(ctx, draft("ivanpetrov", "emo", "two", inboxT0), "two")
				got, _, err := s.Read(ctx, "emo", nil, inboxwire.ToolT3, "t", inboxT0)
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != 2 || got[0].ID != a.ID || got[1].ID != b.ID || !got[0].FirstRead {
					t.Fatalf("%+v", got)
				}
				again, _, _ := s.Read(ctx, "emo", nil, inboxwire.ToolT3, "t", inboxT0)
				if len(again) != 0 {
					t.Fatalf("read twice: %+v", again)
				}
			})
			t.Run("read.once-per-person: a read says how many messages it left unread", func(t *testing.T) {
				s := kind.open(t)
				big := bytes.Repeat([]byte{7}, 15<<20)
				a, _ := s.Start(ctx, draft("wizard", "emo", "one", inboxT0, inboxFile{Name: "a.bin", Mime: "application/octet-stream", Data: big}), "one")
				b, _ := s.Start(ctx, draft("ivanpetrov", "emo", "two", inboxT0, inboxFile{Name: "b.bin", Mime: "application/octet-stream", Data: big}), "two")
				s.Start(ctx, draft("emo", "wizard", "to wizard", inboxT0), "x")
				got, more, err := s.Read(ctx, "emo", nil, inboxwire.ToolPi, "", inboxT0)
				if err != nil || len(got) != 1 || got[0].ID != a.ID || more != 1 {
					t.Fatalf("first read: %d messages, more %d, %v", len(got), more, err)
				}
				got, more, err = s.Read(ctx, "emo", nil, inboxwire.ToolPi, "", inboxT0)
				if err != nil || len(got) != 1 || got[0].ID != b.ID || more != 0 {
					t.Fatalf("second read: %d messages, more %d, %v", len(got), more, err)
				}
			})
			t.Run("read.once-per-person: named ids over 25 MB of files are refused and stay unread", func(t *testing.T) {
				s := kind.open(t)
				big := bytes.Repeat([]byte{7}, 15<<20)
				a, _ := s.Start(ctx, draft("wizard", "emo", "one", inboxT0, inboxFile{Name: "a.bin", Mime: "application/octet-stream", Data: big}), "one")
				b, _ := s.Start(ctx, draft("wizard", "emo", "two", inboxT0, inboxFile{Name: "b.bin", Mime: "application/octet-stream", Data: big}), "two")
				var ref *inboxwire.Refusal
				if _, _, err := s.Read(ctx, "emo", []int64{a.ID, b.ID}, inboxwire.ToolPi, "", inboxT0); !errors.As(err, &ref) || ref.Code != inboxwire.CodeTooLarge {
					t.Fatalf("over budget: %v", err)
				}
				// The sender is held to the same budget.
				if _, _, err := s.Read(ctx, "wizard", []int64{a.ID, b.ID}, inboxwire.ToolPi, "", inboxT0); !errors.As(err, &ref) || ref.Code != inboxwire.CodeTooLarge {
					t.Fatalf("sender over budget: %v", err)
				}
				got, more, err := s.Read(ctx, "emo", []int64{b.ID}, inboxwire.ToolPi, "", inboxT0)
				if err != nil || len(got) != 1 || !got[0].FirstRead || more != 1 {
					t.Fatalf("one id: %d messages, more %d, %v", len(got), more, err)
				}
			})
			t.Run("read: an unknown id or another conversation's message refuses the whole read", func(t *testing.T) {
				s := kind.open(t)
				mine, _ := s.Start(ctx, draft("wizard", "emo", "mine", inboxT0), "m")
				theirs, _ := s.Start(ctx, draft("wizard", "ivanpetrov", "theirs", inboxT0), "t")
				if _, _, err := s.Read(ctx, "emo", []int64{mine.ID, 999}, inboxwire.ToolPi, "", inboxT0); !errors.Is(err, errInboxNotFound) {
					t.Fatalf("unknown id: %v", err)
				}
				if _, _, err := s.Read(ctx, "emo", []int64{mine.ID, theirs.ID}, inboxwire.ToolPi, "", inboxT0); !errors.Is(err, errInboxNotInConversation) {
					t.Fatalf("other conversation: %v", err)
				}
				got, _, _ := s.Read(ctx, "emo", []int64{mine.ID}, inboxwire.ToolPi, "", inboxT0)
				if !got[0].FirstRead {
					t.Fatal("a refused read marked the message")
				}
			})
			t.Run("reply.by-message-id, loop.person-is-terminal: a reply joins the conversation with the next hop", func(t *testing.T) {
				s := kind.open(t)
				m, _ := s.Start(ctx, draft("wizard", "emo", "q", inboxT0), "q")
				var seen inboxConversation
				var seenLast int
				r, err := s.Reply(ctx, m.ID, draft("emo", "", "a", inboxT0), func(c inboxConversation, last int) (string, int, error) {
					seen, seenLast = c, last
					return agentHop("emo", false)(c, last)
				})
				if err != nil {
					t.Fatal(err)
				}
				if seen.Starter != "wizard" || seen.Other != "emo" || seen.ID != m.Conversation || seenLast != 1 {
					t.Fatalf("decide saw %+v last %d", seen, seenLast)
				}
				if r.Conversation != m.Conversation || r.Recipient != "wizard" || r.Hop != 2 || r.Topic != "q" {
					t.Fatalf("reply %+v", r)
				}
				p, err := s.Reply(ctx, r.ID, draft("wizard", "", "typed", inboxT0), agentHop("wizard", true))
				if err != nil || p.Hop != 1 {
					t.Fatalf("person's reply: %+v %v", p, err)
				}
				if _, err := s.Reply(ctx, 999, draft("wizard", "", "x", inboxT0), agentHop("wizard", false)); !errors.Is(err, errInboxNotFound) {
					t.Fatalf("unknown message: %v", err)
				}
			})
			t.Run("loop.cap-six: a refusal from the decision stores nothing", func(t *testing.T) {
				s := kind.open(t)
				m, _ := s.Start(ctx, draft("wizard", "emo", "q", inboxT0), "q")
				_, err := s.Reply(ctx, m.ID, draft("ivanpetrov", "", "x", inboxT0), agentHop("ivanpetrov", false))
				var ref *inboxwire.Refusal
				if !errors.As(err, &ref) || ref.Code != inboxwire.CodeNotInConversation {
					t.Fatalf("%v", err)
				}
				l, _ := s.List(ctx, "wizard", inboxListQuery{Limit: inboxwire.ListMaxLimit})
				if len(l.Conversations) != 1 || l.Conversations[0].Total != 1 {
					t.Fatalf("stored after a refusal: %+v", l)
				}
			})
			t.Run("loop.cap-six: concurrent agent replies get distinct hops and stop at 6", func(t *testing.T) {
				s := kind.open(t)
				m, _ := s.Start(ctx, draft("wizard", "emo", "q", inboxT0), "q")
				var wg sync.WaitGroup
				hops := make(chan int, 12)
				for i := 0; i < 12; i++ {
					wg.Add(1)
					go func(i int) {
						defer wg.Done()
						from := []string{"wizard", "emo"}[i%2]
						r, err := s.Reply(ctx, m.ID, draft(from, "", "x", inboxT0), agentHop(from, false))
						var ref *inboxwire.Refusal
						switch {
						case err == nil:
							hops <- r.Hop
						case errors.As(err, &ref) && ref.Code == inboxwire.CodeLoopCap:
						default:
							t.Error(err)
						}
					}(i)
				}
				wg.Wait()
				close(hops)
				seen := map[int]bool{}
				for h := range hops {
					if seen[h] {
						t.Errorf("hop %d stored twice", h)
					}
					seen[h] = true
				}
				if len(seen) != 5 || !seen[2] || !seen[6] {
					t.Fatalf("hops %v, want 2..6", seen)
				}
			})
			t.Run("rate.new-conversations: CountStarted counts a starter's window", func(t *testing.T) {
				s := kind.open(t)
				s.Start(ctx, draft("wizard", "emo", "old", inboxT0.Add(-2*time.Hour)), "old")
				s.Start(ctx, draft("wizard", "emo", "a", inboxT0.Add(-30*time.Minute)), "a")
				s.Start(ctx, draft("wizard", "ivanpetrov", "b", inboxT0.Add(-10*time.Minute)), "b")
				s.Start(ctx, draft("emo", "wizard", "c", inboxT0), "c")
				n, oldest, err := s.CountStarted(ctx, "wizard", inboxT0.Add(-time.Hour))
				if err != nil || n != 2 || !oldest.Equal(inboxT0.Add(-30*time.Minute)) {
					t.Fatalf("n=%d oldest=%v err=%v", n, oldest, err)
				}
				if n, _, _ := s.CountStarted(ctx, "ivanpetrov", inboxT0.Add(-time.Hour)); n != 0 {
					t.Fatalf("ivanpetrov %d", n)
				}
			})
			t.Run("watch.resume: Since is the messages to the user after an id", func(t *testing.T) {
				s := kind.open(t)
				a, _ := s.Start(ctx, draft("wizard", "emo", "a", inboxT0), "a")
				b, _ := s.Start(ctx, draft("ivanpetrov", "emo", "b", inboxT0), "b")
				r, _ := s.Reply(ctx, a.ID, draft("wizard", "", "a2", inboxT0), agentHop("wizard", false))
				s.Reply(ctx, a.ID, draft("emo", "", "to wizard", inboxT0), agentHop("emo", false))
				all, err := s.Since(ctx, "emo", 0, a.ID)
				if err != nil || len(all) != 2 || all[0].ID != b.ID || all[1].ID != r.ID {
					t.Fatalf("all: %+v %v", all, err)
				}
				conv, _ := s.Since(ctx, "emo", a.Conversation, 0)
				if len(conv) != 2 || conv[0].ID != a.ID || conv[1].ID != r.ID {
					t.Fatalf("conversation: %+v", conv)
				}
			})
			t.Run("owner.last-sender: each message names the recipient's latest earlier T3 thread in its conversation", func(t *testing.T) {
				s := kind.open(t)
				from := func(sender, thread string) inboxDraft {
					d := draft(sender, "", "x", inboxT0)
					d.T3Thread = thread
					return d
				}
				type want struct {
					owner string
					sent  bool
				}
				check := func(what string, m inboxMessage, w want) {
					t.Helper()
					if m.OwnerT3Thread != w.owner || m.RecipientSent != w.sent {
						t.Fatalf("%s: owner %q, recipient sent %v; want %q, %v", what, m.OwnerT3Thread, m.RecipientSent, w.owner, w.sent)
					}
				}
				start := from("wizard", "wiz-1")
				start.Recipient = "emo"
				m1, err := s.Start(ctx, start, "q")
				if err != nil {
					t.Fatal(err)
				}
				// emo has not sent in it: no owner, and the other person started it.
				check("start", m1, want{"", false})
				reply := func(to int64, sender, thread string) inboxMessage {
					t.Helper()
					m, err := s.Reply(ctx, to, from(sender, thread), agentHop(sender, false))
					if err != nil {
						t.Fatal(err)
					}
					return m
				}
				m2 := reply(m1.ID, "emo", "emo-1")
				check("emo's first reply", m2, want{"wiz-1", true})
				m3 := reply(m2.ID, "wizard", "wiz-2")
				check("wizard from another thread", m3, want{"emo-1", true})
				// emo answers from outside T3 (the lobby panel, Pi, a terminal).
				m4 := reply(m3.ID, "emo", "")
				check("emo outside T3", m4, want{"wiz-2", true})
				// The owner moves to the session of wizard's that sent last.
				m5 := reply(m4.ID, "wizard", "wiz-3")
				check("after emo sent outside T3", m5, want{"", true})
				m6 := reply(m5.ID, "emo", "emo-2")
				check("owner moved", m6, want{"wiz-3", true})

				// The backlog names the same owners as the stored messages,
				// computed as of each message, not as of now.
				byID := map[int64]inboxMessage{}
				for _, u := range []string{"wizard", "emo"} {
					got, err := s.Since(ctx, u, 0, 0)
					if err != nil {
						t.Fatal(err)
					}
					for _, m := range got {
						byID[m.ID] = m
					}
				}
				for _, m := range []inboxMessage{m1, m2, m3, m4, m5, m6} {
					b, ok := byID[m.ID]
					if !ok {
						t.Fatalf("message %d not in the backlog", m.ID)
					}
					check(fmt.Sprintf("backlog %d", m.ID), b, want{m.OwnerT3Thread, m.RecipientSent})
					if b.SenderT3Thread != m.SenderT3Thread || b.Topic != "q" {
						t.Fatalf("backlog %d: sender thread %q, topic %q; want %q, q", m.ID, b.SenderT3Thread, b.Topic, m.SenderT3Thread)
					}
				}
				if m4.SenderT3Thread != "" || m6.SenderT3Thread != "emo-2" {
					t.Fatalf("sender threads %q %q", m4.SenderT3Thread, m6.SenderT3Thread)
				}
				// A conversation's owner is its own: another conversation of
				// the same two people starts with none.
				other, _ := s.Start(ctx, draft("wizard", "emo", "y", inboxT0), "y")
				check("other conversation", other, want{"", false})
				if got, _ := s.Since(ctx, "emo", 0, m6.ID); len(got) != 1 || got[0].OwnerT3Thread != "" || got[0].RecipientSent {
					t.Fatalf("other conversation backlog %+v", got)
				}
			})
			t.Run("store.files-30-days: expired files lose their bytes and say so", func(t *testing.T) {
				s := kind.open(t)
				old, _ := s.Start(ctx, draft("wizard", "emo", "old", inboxT0.Add(-31*24*time.Hour), inboxFile{Name: "o", Mime: "text/plain", Data: []byte("o")}), "old")
				fresh, _ := s.Start(ctx, draft("wizard", "emo", "new", inboxT0, inboxFile{Name: "n", Mime: "text/plain", Data: []byte("n")}), "new")
				n, err := s.ExpireFiles(ctx, inboxT0.Add(-30*24*time.Hour), inboxT0)
				if err != nil || n != 1 {
					t.Fatalf("expired %d, %v", n, err)
				}
				if n, _ := s.ExpireFiles(ctx, inboxT0.Add(-30*24*time.Hour), inboxT0); n != 0 {
					t.Fatalf("expired again: %d", n)
				}
				got, _, _ := s.Read(ctx, "emo", []int64{old.ID, fresh.ID}, inboxwire.ToolPi, "", inboxT0)
				if got[0].Body != "old" || !got[0].Files[0].Expired || got[0].Files[0].Data != nil || got[0].Files[0].Size != 1 {
					t.Fatalf("old %+v", got[0].Files)
				}
				if got[1].Files[0].Expired || string(got[1].Files[0].Data) != "n" {
					t.Fatalf("fresh %+v", got[1].Files)
				}
			})
			t.Run("list.inbox: unread first, then newest activity, limited, latest messages with counts", func(t *testing.T) {
				s := kind.open(t)
				d, _ := s.Start(ctx, draft("emo", "wizard", "emo asks\nmore", inboxT0), "emo asks")
				a, _ := s.Start(ctx, draft("wizard", "emo", "a", inboxT0), "a")
				b, _ := s.Start(ctx, draft("ivanpetrov", "emo", "  \n b first\nb rest", inboxT0), "b first")
				s.Start(ctx, draft("wizard", "ivanpetrov", "not emo's", inboxT0), "c")
				s.Read(ctx, "emo", []int64{a.ID}, inboxwire.ToolPi, "", inboxT0)
				var replies []int64
				for i := 0; i < 6; i++ {
					r, err := s.Reply(ctx, a.ID, draft("emo", "", fmt.Sprintf("reply %d\nsecond line", i), inboxT0), agentHop("emo", true))
					if err != nil {
						t.Fatal(err)
					}
					replies = append(replies, r.ID)
				}
				l, err := s.List(ctx, "emo", inboxListQuery{Limit: inboxwire.ListDefaultLimit})
				if err != nil || len(l.Conversations) != 3 || l.More != 0 {
					t.Fatalf("%+v %v", l, err)
				}
				got := []int64{l.Conversations[0].Conversation.ID, l.Conversations[1].Conversation.ID, l.Conversations[2].Conversation.ID}
				if got[0] != b.Conversation || got[1] != a.Conversation || got[2] != d.Conversation {
					t.Fatalf("order %v, want unread %d, then newest %d, then %d", got, b.Conversation, a.Conversation, d.Conversation)
				}
				ub := l.Conversations[0]
				if ub.Unread != 1 || ub.Total != 1 || len(ub.Messages) != 1 || ub.Messages[0].FirstLine != "b first" || ub.Messages[0].Sender != "ivanpetrov" || ub.Messages[0].ReadAt != nil {
					t.Fatalf("unread conversation %+v", ub)
				}
				la := l.Conversations[1]
				if la.Unread != 0 || la.Total != 7 || len(la.Messages) != inboxwire.ListMessages ||
					la.Conversation.Starter != "wizard" || la.Conversation.Other != "emo" || la.Conversation.Topic != "a" {
					t.Fatalf("busy conversation %+v", la)
				}
				for i, m := range la.Messages {
					if want := replies[1+i]; m.ID != want || m.FirstLine != fmt.Sprintf("reply %d", 1+i) || !m.CreatedAt.Equal(inboxT0) {
						t.Fatalf("message %d: %+v, want the latest 5 oldest first, id %d", i, m, want)
					}
				}
				if ld := l.Conversations[2]; ld.Unread != 0 || ld.Total != 1 || ld.Messages[0].FirstLine != "emo asks" {
					t.Fatalf("emo's own conversation %+v", ld)
				}

				two, _ := s.List(ctx, "emo", inboxListQuery{Limit: 2})
				if len(two.Conversations) != 2 || two.More != 1 || two.Conversations[1].Conversation.ID != a.Conversation {
					t.Fatalf("limit 2: %+v", two)
				}
				unread, _ := s.List(ctx, "emo", inboxListQuery{UnreadOnly: true, Limit: 20})
				if len(unread.Conversations) != 1 || unread.More != 0 || unread.Conversations[0].Conversation.ID != b.Conversation {
					t.Fatalf("unread only: %+v", unread)
				}
				wiz, _ := s.List(ctx, "wizard", inboxListQuery{UnreadOnly: true, Limit: 20})
				if len(wiz.Conversations) != 2 || wiz.Conversations[0].Conversation.ID != a.Conversation || wiz.Conversations[0].Unread != 6 ||
					len(wiz.Conversations[0].Messages) != inboxwire.ListMessages || wiz.Conversations[1].Conversation.ID != d.Conversation {
					t.Fatalf("wizard unread only: %+v", wiz)
				}
			})
			t.Run("list.inbox: a long text lists as its first line, cut", func(t *testing.T) {
				s := kind.open(t)
				long := strings.Repeat("ж", 2*inboxwire.FirstLineChars) + "\n" + strings.Repeat("x", 90_000)
				s.Start(ctx, draft("wizard", "emo", long, inboxT0), "t")
				l, err := s.List(ctx, "emo", inboxListQuery{Limit: 20})
				if err != nil || len(l.Conversations) != 1 {
					t.Fatalf("%+v %v", l, err)
				}
				if got := l.Conversations[0].Messages[0].FirstLine; got != inboxwire.FirstLine(long) {
					t.Fatalf("first line %q, want %q", got, inboxwire.FirstLine(long))
				}
			})
			t.Run("watch.resume: Newest is the latest message to the user in a scope", func(t *testing.T) {
				s := kind.open(t)
				if n, err := s.Newest(ctx, "emo", 0); err != nil || n != 0 {
					t.Fatalf("empty store: %d %v", n, err)
				}
				a, _ := s.Start(ctx, draft("wizard", "emo", "a", inboxT0), "a")
				b, _ := s.Start(ctx, draft("ivanpetrov", "emo", "b", inboxT0), "b")
				s.Reply(ctx, a.ID, draft("emo", "", "to wizard", inboxT0), agentHop("emo", false))
				if n, _ := s.Newest(ctx, "emo", 0); n != b.ID {
					t.Fatalf("all: %d, want %d", n, b.ID)
				}
				if n, _ := s.Newest(ctx, "emo", a.Conversation); n != a.ID {
					t.Fatalf("conversation: %d, want %d (emo's own reply does not count)", n, a.ID)
				}
			})
			t.Run("not_found: an unknown conversation", func(t *testing.T) {
				s := kind.open(t)
				if _, err := s.Conversation(ctx, 42); !errors.Is(err, errInboxNotFound) {
					t.Fatalf("%v", err)
				}
			})
		})
	}
}

func TestPGInboxMigrations(t *testing.T) {
	if os.Getenv("TL_TEST_DATABASE_URL") == "" {
		t.Skip("TL_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	u := testDatabaseURL(t)
	for i := 0; i < 2; i++ {
		s, err := openPGInboxStore(ctx, u)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM inbox_migration`).Scan(&n); err != nil || n != 2 {
			t.Fatalf("open %d: %d migrations recorded, %v", i, n, err)
		}
		s.Close()
	}
	// store.files-30-days and send.no-self hold in the schema too.
	s, _ := openPGInboxStore(ctx, u)
	defer s.Close()
	if _, err := s.pool.Exec(ctx, `INSERT INTO inbox_conversation (starter, other, topic) VALUES ('a', 'a', 't')`); err == nil {
		t.Fatal("a conversation with oneself was stored")
	}
	if _, err := openPGInboxStore(ctx, "not a url ://"); err == nil || bytes.Contains([]byte(err.Error()), []byte("://")) {
		t.Fatalf("a bad URL: %v", err)
	}
}
