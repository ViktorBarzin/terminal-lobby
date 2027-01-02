package main

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"terminal-lobby/inboxwire"
)

// memInboxStore is the in-memory inboxStore the rule tests run against. The
// store suite (inbox_store_test.go) runs the same cases against it and the
// Postgres store, so the two answer alike.
type memInboxStore struct {
	mu       sync.Mutex
	convs    []inboxConversation
	messages []inboxMessage
	files    map[int64][]inboxStoredFile
	// fail, when set, is every call's error (store_unavailable).
	fail error
}

var _ inboxStore = (*memInboxStore)(nil)

func newMemInboxStore() *memInboxStore { return &memInboxStore{files: map[int64][]inboxStoredFile{}} }

func (s *memInboxStore) setFail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = err
}

func (s *memInboxStore) Close() {}

func (s *memInboxStore) Ping(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fail
}

func (s *memInboxStore) CountStarted(_ context.Context, starter string, since time.Time) (int, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return 0, time.Time{}, s.fail
	}
	n := 0
	var oldest time.Time
	for _, c := range s.convs {
		if c.Starter == starter && !c.CreatedAt.Before(since) {
			if n == 0 || c.CreatedAt.Before(oldest) {
				oldest = c.CreatedAt
			}
			n++
		}
	}
	return n, oldest, nil
}

func (s *memInboxStore) conv(id int64) (inboxConversation, bool) {
	if id < 1 || int(id) > len(s.convs) {
		return inboxConversation{}, false
	}
	return s.convs[id-1], true
}

func (s *memInboxStore) msg(id int64) (*inboxMessage, bool) {
	if id < 1 || int(id) > len(s.messages) {
		return nil, false
	}
	return &s.messages[id-1], true
}

func (s *memInboxStore) insert(conv inboxConversation, d inboxDraft, hop int) inboxMessage {
	m := inboxMessage{
		ID: int64(len(s.messages) + 1), Conversation: conv.ID, Topic: conv.Topic,
		Sender: d.Sender, Recipient: d.Recipient, Body: d.Body, Hop: hop, ByPerson: d.ByPerson,
		SenderTool: d.Tool, SenderSession: d.Session, SenderT3Thread: d.T3Thread, CreatedAt: d.At,
	}
	m.OwnerT3Thread, m.RecipientSent = s.owner(conv.ID, d.Recipient)
	s.messages = append(s.messages, m)
	var files []inboxStoredFile
	for _, f := range d.Files {
		files = append(files, inboxStoredFile{Name: f.Name, Mime: f.Mime, Size: int64(len(f.Data)), Data: append([]byte(nil), f.Data...)})
	}
	s.files[m.ID] = files
	out := stored(m.ID, conv.ID, conv.Topic, d, hop, d.At)
	out.OwnerT3Thread, out.RecipientSent = m.OwnerT3Thread, m.RecipientSent
	return out
}

// owner is the T3 thread of recipient's latest message so far in
// conversation conv, and whether there is one (owner.last-sender). insert
// keeps it on each message, as of that message, as the Postgres store's
// lateral join computes it.
func (s *memInboxStore) owner(conv int64, recipient string) (string, bool) {
	for i := len(s.messages) - 1; i >= 0; i-- {
		if m := s.messages[i]; m.Conversation == conv && m.Sender == recipient {
			return m.SenderT3Thread, true
		}
	}
	return "", false
}

func (s *memInboxStore) Start(_ context.Context, d inboxDraft, topic string) (inboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return inboxMessage{}, s.fail
	}
	c := inboxConversation{ID: int64(len(s.convs) + 1), Starter: d.Sender, Other: d.Recipient, Topic: topic, CreatedAt: d.At}
	s.convs = append(s.convs, c)
	return s.insert(c, d, 1), nil
}

func (s *memInboxStore) Reply(_ context.Context, to int64, d inboxDraft, decide replyDecision) (inboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return inboxMessage{}, s.fail
	}
	m, ok := s.msg(to)
	if !ok {
		return inboxMessage{}, fmt.Errorf("message %d: %w", to, errInboxNotFound)
	}
	c, _ := s.conv(m.Conversation)
	last := 0
	for _, x := range s.messages {
		if x.Conversation == c.ID {
			last = x.Hop
		}
	}
	recipient, hop, err := decide(c, last)
	if err != nil {
		return inboxMessage{}, err
	}
	d.Recipient = recipient
	return s.insert(c, d, hop), nil
}

func (s *memInboxStore) Conversation(_ context.Context, id int64) (inboxConversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return inboxConversation{}, s.fail
	}
	c, ok := s.conv(id)
	if !ok {
		return c, fmt.Errorf("conversation %d: %w", id, errInboxNotFound)
	}
	return c, nil
}

func (s *memInboxStore) List(_ context.Context, user string, q inboxListQuery) (inboxListPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return inboxListPage{}, s.fail
	}
	type found struct {
		l      inboxListed
		lastID int64
	}
	var all []found
	for _, c := range s.convs {
		if !c.has(user) {
			continue
		}
		f := found{l: inboxListed{Conversation: c}}
		var shown []inboxListedMessage
		for _, m := range s.messages {
			if m.Conversation != c.ID {
				continue
			}
			f.l.Total++
			f.lastID = m.ID
			unread := m.Recipient == user && m.ReadAt == nil
			if unread {
				f.l.Unread++
			}
			if !q.UnreadOnly || unread {
				shown = append(shown, inboxListedMessage{ID: m.ID, Sender: m.Sender, CreatedAt: m.CreatedAt, ReadAt: m.ReadAt, FirstLine: inboxwire.FirstLine(m.Body)})
			}
		}
		if q.UnreadOnly && f.l.Unread == 0 {
			continue
		}
		f.l.Messages = shown[max(0, len(shown)-inboxwire.ListMessages):]
		all = append(all, f)
	}
	sort.SliceStable(all, func(i, j int) bool {
		if ui, uj := all[i].l.Unread > 0, all[j].l.Unread > 0; ui != uj {
			return ui
		}
		return all[i].lastID > all[j].lastID
	})
	page := inboxListPage{Conversations: []inboxListed{}}
	for i, f := range all {
		if i == q.Limit {
			page.More = len(all) - i
			break
		}
		page.Conversations = append(page.Conversations, f.l)
	}
	return page, nil
}

func (s *memInboxStore) Read(_ context.Context, user string, ids []int64, tool inboxwire.Tool, session string, at time.Time) ([]inboxMessage, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return nil, 0, s.fail
	}
	liveBytes := func(id int64) int64 {
		var n int64
		for _, f := range s.files[id] {
			if !f.Expired {
				n += f.Size
			}
		}
		return n
	}
	want := dedupeIDs(ids)
	if len(want) > 0 {
		found := map[int64]inboxConversation{}
		size := map[int64]int64{}
		for _, id := range want {
			if m, ok := s.msg(id); ok {
				found[id], _ = s.conv(m.Conversation)
				size[id] = liveBytes(id)
			}
		}
		if err := checkReadable(user, want, found); err != nil {
			return nil, 0, err
		}
		if err := checkReadBudget(want, size, inboxReadBudget); err != nil {
			return nil, 0, err
		}
	} else {
		var unread []unreadSize
		for _, m := range s.messages {
			if m.Recipient == user && m.ReadAt == nil {
				unread = append(unread, unreadSize{id: m.ID, bytes: liveBytes(m.ID)})
			}
		}
		want = readBatch(unread, inboxReadBudget)
	}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	out := []inboxMessage{}
	for _, id := range want {
		m, _ := s.msg(id)
		first := false
		if m.Recipient == user && m.ReadAt == nil {
			t := at
			m.ReadAt, m.ReadByTool, m.ReadBySession, first = &t, tool, session, true
		}
		c := *m
		c.FirstRead = first
		c.Files = []inboxStoredFile{}
		for _, f := range s.files[id] {
			c.Files = append(c.Files, f)
		}
		out = append(out, c)
	}
	more := 0
	for _, m := range s.messages {
		if m.Recipient == user && m.ReadAt == nil {
			more++
		}
	}
	return out, more, nil
}

func (s *memInboxStore) Since(_ context.Context, user string, conversation, after int64) ([]inboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return nil, s.fail
	}
	var out []inboxMessage
	for _, m := range s.messages {
		if m.Recipient == user && m.ID > after && (conversation == 0 || m.Conversation == conversation) {
			out = append(out, m)
			if len(out) == inboxSinceLimit {
				break
			}
		}
	}
	return out, nil
}

func (s *memInboxStore) Newest(_ context.Context, user string, conversation int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return 0, s.fail
	}
	var id int64
	for _, m := range s.messages {
		if m.Recipient == user && (conversation == 0 || m.Conversation == conversation) {
			id = m.ID
		}
	}
	return id, nil
}

func (s *memInboxStore) ExpireFiles(_ context.Context, cutoff, _ time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return 0, s.fail
	}
	var n int64
	for _, m := range s.messages {
		if !m.CreatedAt.Before(cutoff) {
			continue
		}
		for i := range s.files[m.ID] {
			f := &s.files[m.ID][i]
			if !f.Expired {
				f.Data, f.Expired = nil, true
				n++
			}
		}
	}
	return n, nil
}
