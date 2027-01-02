package main

// The inbox's store (specs/001-agent-inbox/data-model.md): the interface the
// socket's rules use, and its Postgres implementation. agent-api is the
// database's only client (store.one-client).

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"terminal-lobby/inboxwire"
)

// errInboxNotFound and errInboxNotInConversation are the store's answers for
// a message or conversation id that does not exist, and one the caller is not
// part of. The handler maps them to not_found and not_in_conversation; any
// other store error is store_unavailable.
var (
	errInboxNotFound          = errors.New("no such message or conversation")
	errInboxNotInConversation = errors.New("not part of the conversation")
)

// inboxFile is one attached file as sent.
type inboxFile struct {
	Name, Mime string
	Data       []byte
}

// inboxDraft is a message to store. Recipient is set for a new conversation;
// a reply's comes from its decision.
type inboxDraft struct {
	Sender, Recipient string
	Body              string
	ByPerson          bool
	Tool              inboxwire.Tool
	Session           string
	T3Thread          string // "" outside T3 (owner.last-sender)
	At                time.Time
	Files             []inboxFile
}

// inboxConversation is one row of inbox_conversation.
type inboxConversation struct {
	ID             int64
	Starter, Other string
	Topic          string
	CreatedAt      time.Time
}

// has reports whether user is one of the conversation's two people.
func (c inboxConversation) has(user string) bool { return user == c.Starter || user == c.Other }

// peer is the conversation's other person as seen by user.
func (c inboxConversation) peer(user string) string {
	if user == c.Starter {
		return c.Other
	}
	return c.Starter
}

// inboxStoredFile is one file as stored. Data is nil when the file was not
// loaded or has expired.
type inboxStoredFile struct {
	Name, Mime string
	Size       int64
	Data       []byte
	Expired    bool
}

// inboxMessage is one stored message with its conversation's topic.
type inboxMessage struct {
	ID, Conversation int64
	Topic            string
	Sender           string
	Recipient        string
	Body             string
	Hop              int
	ByPerson         bool
	SenderTool       inboxwire.Tool
	SenderSession    string
	SenderT3Thread   string
	// OwnerT3Thread and RecipientSent are as of this message: the T3
	// thread of the recipient's latest earlier message in the conversation
	// ("" when none, or sent outside T3), and whether there is one
	// (owner.last-sender).
	OwnerT3Thread string
	RecipientSent bool
	CreatedAt     time.Time
	ReadAt        *time.Time
	ReadByTool    inboxwire.Tool
	ReadBySession string
	// FirstRead is true when the Read that returned it was the first.
	FirstRead bool
	Files     []inboxStoredFile
}

// inboxListQuery picks the conversations List returns: at most Limit, and
// with UnreadOnly only those holding a message to the user still unread.
type inboxListQuery struct {
	UnreadOnly bool
	Limit      int
}

// inboxListPage is what List returns: the conversations, and how many more
// match the query.
type inboxListPage struct {
	Conversations []inboxListed
	More          int
}

// inboxListed is one conversation with its latest messages, oldest first,
// how many messages to the user in it are unread, and how many it holds.
type inboxListed struct {
	Conversation inboxConversation
	Unread       int
	Total        int
	Messages     []inboxListedMessage
}

// inboxListedMessage is one message as list shows it: its first line, never
// its text, so a list never loads whole texts.
type inboxListedMessage struct {
	ID        int64
	Sender    string
	CreatedAt time.Time
	ReadAt    *time.Time
	FirstLine string
}

// replyDecision runs inside Reply with the conversation locked
// (data-model.md, Hop rule): it gets the conversation and the hop of its
// latest message, and names the reply's recipient and hop or refuses.
type replyDecision func(c inboxConversation, lastHop int) (recipient string, hop int, err error)

// inboxStore keeps conversations, messages, read state and files
// (store.database).
type inboxStore interface {
	Ping(ctx context.Context) error
	// CountStarted is how many conversations starter opened at or after
	// since, and the oldest of them (rate.new-conversations).
	CountStarted(ctx context.Context, starter string, since time.Time) (int, time.Time, error)
	// Start stores a new conversation with topic and its first message, at
	// hop 1 (send.new-conversation).
	Start(ctx context.Context, d inboxDraft, topic string) (inboxMessage, error)
	// Reply stores d in the conversation of message to, as decide names it
	// (reply.by-message-id). A refusal from decide comes back unchanged.
	Reply(ctx context.Context, to int64, d inboxDraft, decide replyDecision) (inboxMessage, error)
	// Conversation is one conversation.
	Conversation(ctx context.Context, id int64) (inboxConversation, error)
	// List is user's conversations as q picks them (list.inbox): those
	// holding a message to user still unread first, then by newest message,
	// each with its latest inboxwire.ListMessages messages (with UnreadOnly,
	// its latest unread messages to user).
	List(ctx context.Context, user string, q inboxListQuery) (inboxListPage, error)
	// Read returns messages with their files, oldest first, marks those to
	// user read (read.once-per-person), and says how many messages to user
	// are still unread after it. Empty ids reads user's unread messages
	// oldest first, as many as readBatch lets one answer hold; the rest stay
	// unread for the next read. Each id must exist and be in one of user's
	// conversations, and the ids together must fit one answer
	// (checkReadBudget).
	Read(ctx context.Context, user string, ids []int64, tool inboxwire.Tool, session string, at time.Time) (msgs []inboxMessage, more int, err error)
	// Since is the messages to user after id after, oldest first, in
	// conversation or, when it is 0, in every conversation. No files.
	Since(ctx context.Context, user string, conversation, after int64) ([]inboxMessage, error)
	// Newest is the id of the latest message to user, in conversation or,
	// when it is 0, in every conversation; 0 when there is none.
	Newest(ctx context.Context, user string, conversation int64) (int64, error)
	// ExpireFiles drops the bytes of files whose message was stored before
	// cutoff, and says how many it dropped (store.files-30-days).
	ExpireFiles(ctx context.Context, cutoff, at time.Time) (int64, error)
	Close()
}

//go:embed inbox_sql/*.sql
var inboxMigrations embed.FS

// inboxMigrationLock is the advisory lock key that serialises migrations, in
// case two agent-api processes start against one database.
const inboxMigrationLock = 0x7462_6f78 // "tbox"

// pgInboxStore is the Postgres store.
type pgInboxStore struct {
	pool *pgxpool.Pool
}

var _ inboxStore = (*pgInboxStore)(nil)

// inboxMaxConns stays under the inbox role's CONNECTION LIMIT 4 (research
// R1), leaving one for a person running psql as the role.
const inboxMaxConns = 3

// openPGInboxStore connects, checks the database answers, and applies the
// embedded migrations.
func openPGInboxStore(ctx context.Context, url string) (*pgInboxStore, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The URL holds the password; never repeat it.
		return nil, errors.New("TL_INBOX_DATABASE_URL is not a valid Postgres connection string")
	}
	if cfg.MaxConns > inboxMaxConns {
		cfg.MaxConns = inboxMaxConns
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s := &pgInboxStore{pool: pool}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// migrate applies every embedded migration not yet recorded in
// inbox_migration, each in its own transaction, in version order.
func (s *pgInboxStore) migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS inbox_migration (
		version int PRIMARY KEY,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(inboxMigrations, "inbox_sql/*.sql")
	if err != nil {
		return err
	}
	type migration struct {
		version int
		name    string
	}
	var list []migration
	for _, n := range names {
		base := strings.TrimPrefix(n, "inbox_sql/")
		num, _, _ := strings.Cut(base, "_")
		v, err := strconv.Atoi(num)
		if err != nil {
			return fmt.Errorf("migration %s has no version number", base)
		}
		list = append(list, migration{v, n})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].version < list[j].version })
	for _, m := range list {
		body, err := inboxMigrations.ReadFile(m.name)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(inboxMigrationLock)); err != nil {
				return err
			}
			var done bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbox_migration WHERE version = $1)`, m.version).Scan(&done); err != nil {
				return err
			}
			if done {
				return nil
			}
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return fmt.Errorf("%s: %w", m.name, err)
			}
			_, err := tx.Exec(ctx, `INSERT INTO inbox_migration (version) VALUES ($1)`, m.version)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *pgInboxStore) Close() { s.pool.Close() }

func (s *pgInboxStore) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *pgInboxStore) CountStarted(ctx context.Context, starter string, since time.Time) (int, time.Time, error) {
	var n int
	var oldest *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT count(*), min(created_at) FROM inbox_conversation WHERE starter = $1 AND created_at >= $2`,
		starter, since).Scan(&n, &oldest)
	if err != nil || oldest == nil {
		return n, time.Time{}, err
	}
	return n, *oldest, nil
}

// insertMessage inserts d with its files into conversation conv.
func insertMessage(ctx context.Context, tx pgx.Tx, conv int64, d inboxDraft, hop int) (int64, time.Time, error) {
	var id int64
	var created time.Time
	err := tx.QueryRow(ctx, `INSERT INTO inbox_message
		(conversation_id, sender, recipient, body, hop, by_person, sender_tool, sender_session, sender_t3_thread, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), NULLIF($9, ''), $10)
		RETURNING id, created_at`,
		conv, d.Sender, d.Recipient, d.Body, hop, d.ByPerson, string(d.Tool), d.Session, d.T3Thread, d.At).Scan(&id, &created)
	if err != nil {
		return 0, time.Time{}, err
	}
	for _, f := range d.Files {
		if _, err := tx.Exec(ctx, `INSERT INTO inbox_file (message_id, name, size, mime, bytes) VALUES ($1, $2, $3, $4, $5)`,
			id, f.Name, int64(len(f.Data)), f.Mime, f.Data); err != nil {
			return 0, time.Time{}, err
		}
	}
	return id, created, nil
}

// stored is the inboxMessage a successful Start or Reply returns.
func stored(id, conv int64, topic string, d inboxDraft, hop int, created time.Time) inboxMessage {
	files := make([]inboxStoredFile, 0, len(d.Files))
	for _, f := range d.Files {
		files = append(files, inboxStoredFile{Name: f.Name, Mime: f.Mime, Size: int64(len(f.Data))})
	}
	return inboxMessage{
		ID: id, Conversation: conv, Topic: topic,
		Sender: d.Sender, Recipient: d.Recipient, Body: d.Body, Hop: hop, ByPerson: d.ByPerson,
		SenderTool: d.Tool, SenderSession: d.Session, SenderT3Thread: d.T3Thread, CreatedAt: created, Files: files,
	}
}

func (s *pgInboxStore) Start(ctx context.Context, d inboxDraft, topic string) (inboxMessage, error) {
	var out inboxMessage
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var conv int64
		if err := tx.QueryRow(ctx,
			`INSERT INTO inbox_conversation (starter, other, topic, created_at) VALUES ($1, $2, $3, $4) RETURNING id`,
			d.Sender, d.Recipient, topic, d.At).Scan(&conv); err != nil {
			return err
		}
		id, created, err := insertMessage(ctx, tx, conv, d, 1)
		if err != nil {
			return err
		}
		out = stored(id, conv, topic, d, 1, created)
		return nil
	})
	return out, err
}

func (s *pgInboxStore) Reply(ctx context.Context, to int64, d inboxDraft, decide replyDecision) (inboxMessage, error) {
	var out inboxMessage
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var convID int64
		err := tx.QueryRow(ctx, `SELECT conversation_id FROM inbox_message WHERE id = $1`, to).Scan(&convID)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("message %d: %w", to, errInboxNotFound)
		}
		if err != nil {
			return err
		}
		// The row lock serialises every reply in this conversation, so the
		// latest message read next is the one the new hop follows.
		var c inboxConversation
		if err := tx.QueryRow(ctx,
			`SELECT id, starter, other, topic, created_at FROM inbox_conversation WHERE id = $1 FOR UPDATE`,
			convID).Scan(&c.ID, &c.Starter, &c.Other, &c.Topic, &c.CreatedAt); err != nil {
			return err
		}
		var last int
		if err := tx.QueryRow(ctx,
			`SELECT hop FROM inbox_message WHERE conversation_id = $1 ORDER BY id DESC LIMIT 1`, convID).Scan(&last); err != nil {
			return err
		}
		recipient, hop, err := decide(c, last)
		if err != nil {
			return err
		}
		d.Recipient = recipient
		var owner string
		var sent bool
		err = tx.QueryRow(ctx, `SELECT coalesce(sender_t3_thread, ''), true FROM inbox_message
			WHERE conversation_id = $1 AND sender = $2 ORDER BY id DESC LIMIT 1`, convID, recipient).Scan(&owner, &sent)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id, created, err := insertMessage(ctx, tx, convID, d, hop)
		if err != nil {
			return err
		}
		out = stored(id, convID, c.Topic, d, hop, created)
		out.OwnerT3Thread, out.RecipientSent = owner, sent
		return nil
	})
	return out, err
}

func (s *pgInboxStore) Conversation(ctx context.Context, id int64) (inboxConversation, error) {
	var c inboxConversation
	err := s.pool.QueryRow(ctx, `SELECT id, starter, other, topic, created_at FROM inbox_conversation WHERE id = $1`, id).
		Scan(&c.ID, &c.Starter, &c.Other, &c.Topic, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, fmt.Errorf("conversation %d: %w", id, errInboxNotFound)
	}
	return c, err
}

// messageColumns are the inbox_message columns scanMessage reads, with the
// conversation's topic, from "inbox_message m JOIN inbox_conversation c".
const messageColumns = `m.id, m.conversation_id, c.topic, m.sender, m.recipient, m.body, m.hop, m.by_person,
	m.sender_tool, coalesce(m.sender_session, ''), coalesce(m.sender_t3_thread, ''), m.created_at, m.read_at, coalesce(m.read_by_tool, ''), coalesce(m.read_by_session, '')`

// scanMessage reads messageColumns, then extra for any columns that follow.
func scanMessage(row pgx.Row, extra func(*inboxMessage) []any) (inboxMessage, error) {
	var m inboxMessage
	var tool, readTool string
	dest := []any{&m.ID, &m.Conversation, &m.Topic, &m.Sender, &m.Recipient, &m.Body, &m.Hop, &m.ByPerson,
		&tool, &m.SenderSession, &m.SenderT3Thread, &m.CreatedAt, &m.ReadAt, &readTool, &m.ReadBySession}
	if extra != nil {
		dest = append(dest, extra(&m)...)
	}
	err := row.Scan(dest...)
	m.SenderTool, m.ReadByTool = inboxwire.Tool(tool), inboxwire.Tool(readTool)
	return m, err
}

func collectMessages(rows pgx.Rows) ([]inboxMessage, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (inboxMessage, error) { return scanMessage(row, nil) })
}

// inboxListSQL picks the page of conversations, then each one's latest
// messages. The first line is cut in SQL, one character past
// inboxwire.FirstLineChars so inboxwire.FirstLine still knows to add its
// ellipsis, and the text itself never leaves the database.
const inboxListSQL = `WITH conv AS (
		SELECT c.id, c.starter, c.other, c.topic, c.created_at,
			count(*) FILTER (WHERE m.recipient = $1 AND m.read_at IS NULL) AS unread,
			count(*) AS total,
			max(m.id) AS last_id
		FROM inbox_conversation c JOIN inbox_message m ON m.conversation_id = c.id
		WHERE c.starter = $1 OR c.other = $1
		GROUP BY c.id
	), page AS (
		SELECT *, count(*) OVER () AS matching FROM conv
		WHERE NOT $2::boolean OR unread > 0
		ORDER BY unread > 0 DESC, last_id DESC
		LIMIT $3
	)
	SELECT p.id, p.starter, p.other, p.topic, p.created_at, p.unread, p.total, p.matching,
		lm.id, lm.sender, lm.created_at, lm.read_at, lm.first_line
	FROM page p CROSS JOIN LATERAL (
		SELECT m.id, m.sender, m.created_at, m.read_at,
			coalesce(left(substring(m.body FROM '\S[^\n]*'), $5), '') AS first_line
		FROM inbox_message m
		WHERE m.conversation_id = p.id AND (NOT $2::boolean OR (m.recipient = $1 AND m.read_at IS NULL))
		ORDER BY m.id DESC LIMIT $4
	) lm
	ORDER BY p.unread > 0 DESC, p.last_id DESC, lm.id`

func (s *pgInboxStore) List(ctx context.Context, user string, q inboxListQuery) (inboxListPage, error) {
	page := inboxListPage{Conversations: []inboxListed{}}
	rows, err := s.pool.Query(ctx, inboxListSQL, user, q.UnreadOnly, q.Limit, inboxwire.ListMessages, inboxwire.FirstLineChars+1)
	if err != nil {
		return page, err
	}
	matching := 0
	var c inboxConversation
	var unread, total int
	var m inboxListedMessage
	_, err = pgx.ForEachRow(rows, []any{&c.ID, &c.Starter, &c.Other, &c.Topic, &c.CreatedAt, &unread, &total, &matching,
		&m.ID, &m.Sender, &m.CreatedAt, &m.ReadAt, &m.FirstLine}, func() error {
		n := len(page.Conversations)
		if n == 0 || page.Conversations[n-1].Conversation.ID != c.ID {
			page.Conversations = append(page.Conversations, inboxListed{Conversation: c, Unread: unread, Total: total})
			n++
		}
		m.FirstLine = inboxwire.FirstLine(m.FirstLine)
		page.Conversations[n-1].Messages = append(page.Conversations[n-1].Messages, m)
		m = inboxListedMessage{}
		return nil
	})
	if err != nil {
		return inboxListPage{}, err
	}
	page.More = matching - len(page.Conversations)
	return page, nil
}

func (s *pgInboxStore) Read(ctx context.Context, user string, ids []int64, tool inboxwire.Tool, session string, at time.Time) ([]inboxMessage, int, error) {
	var out []inboxMessage
	var more int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		want := dedupeIDs(ids)
		if len(want) > 0 {
			rows, err := tx.Query(ctx, `SELECT m.id, c.starter, c.other,
					(SELECT coalesce(sum(f.size), 0) FROM inbox_file f WHERE f.message_id = m.id AND f.expired_at IS NULL)::bigint
				FROM inbox_message m JOIN inbox_conversation c ON c.id = m.conversation_id
				WHERE m.id = ANY($1)`, want)
			if err != nil {
				return err
			}
			found := map[int64]inboxConversation{}
			size := map[int64]int64{}
			var id, n int64
			var c inboxConversation
			if _, err := pgx.ForEachRow(rows, []any{&id, &c.Starter, &c.Other, &n}, func() error {
				found[id], size[id] = c, n
				return nil
			}); err != nil {
				return err
			}
			if err := checkReadable(user, want, found); err != nil {
				return err
			}
			if err := checkReadBudget(want, size, inboxReadBudget); err != nil {
				return err
			}
		} else {
			rows, err := tx.Query(ctx, `SELECT m.id, coalesce(sum(f.size) FILTER (WHERE f.expired_at IS NULL), 0)::bigint
				FROM inbox_message m LEFT JOIN inbox_file f ON f.message_id = m.id
				WHERE m.recipient = $1 AND m.read_at IS NULL
				GROUP BY m.id ORDER BY m.id`, user)
			if err != nil {
				return err
			}
			var unread []unreadSize
			var u unreadSize
			if _, err := pgx.ForEachRow(rows, []any{&u.id, &u.bytes}, func() error {
				unread = append(unread, u)
				return nil
			}); err != nil {
				return err
			}
			want = readBatch(unread, inboxReadBudget)
			if len(want) == 0 {
				return nil
			}
		}

		// read.once-per-person, read.records-reader: one UPDATE sets the first
		// read; a concurrent read finds read_at set and changes nothing.
		rows, err := tx.Query(ctx, `UPDATE inbox_message SET read_at = $2, read_by_tool = $3, read_by_session = NULLIF($4, '')
			WHERE id = ANY($5) AND recipient = $1 AND read_at IS NULL RETURNING id`, user, at, string(tool), session, want)
		if err != nil {
			return err
		}
		first, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT `+messageColumns+`
			FROM inbox_message m JOIN inbox_conversation c ON c.id = m.conversation_id
			WHERE m.id = ANY($1) ORDER BY m.id`, want)
		if err != nil {
			return err
		}
		out, err = collectMessages(rows)
		if err != nil {
			return err
		}
		isFirst := map[int64]bool{}
		for _, id := range first {
			isFirst[id] = true
		}
		index := map[int64]int{}
		for i := range out {
			out[i].FirstRead = isFirst[out[i].ID]
			out[i].Files = []inboxStoredFile{}
			index[out[i].ID] = i
		}
		rows, err = tx.Query(ctx, `SELECT message_id, name, size, mime, bytes, expired_at IS NOT NULL
			FROM inbox_file WHERE message_id = ANY($1) ORDER BY id`, want)
		if err != nil {
			return err
		}
		var mid int64
		var f inboxStoredFile
		if _, err := pgx.ForEachRow(rows, []any{&mid, &f.Name, &f.Size, &f.Mime, &f.Data, &f.Expired}, func() error {
			i := index[mid]
			out[i].Files = append(out[i].Files, f)
			f = inboxStoredFile{}
			return nil
		}); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM inbox_message WHERE recipient = $1 AND read_at IS NULL`, user).Scan(&more)
	})
	return out, more, err
}

// inboxReadBudget bounds the file bytes one read returns, with ids or
// without, so one answer never holds more than this in memory. The read is
// recorded when its transaction commits, before the answer is written, so an
// answer too big to hold or to deliver in time would mark messages read that
// no one saw. One message's files fit (send.file-limits).
const inboxReadBudget = int64(inboxwire.MaxFilesBytes)

// unreadSize is an unread message and the bytes of its unexpired files.
type unreadSize struct {
	id, bytes int64
}

// readBatch is the ids a read with no ids takes from unread, which is oldest
// first: the first always, then each next one while the file bytes stay
// within budget and the count within inboxMaxReadIDs.
func readBatch(unread []unreadSize, budget int64) []int64 {
	out := []int64{}
	var total int64
	for _, u := range unread {
		if len(out) > 0 && (total+u.bytes > budget || len(out) >= inboxMaxReadIDs) {
			break
		}
		total += u.bytes
		out = append(out, u.id)
	}
	return out
}

// checkReadBudget refuses a read of the named ids want whose files, by size,
// would not fit one answer: readBatch would leave some of them out. One id
// always fits, as one message's files do.
func checkReadBudget(want []int64, size map[int64]int64, budget int64) error {
	sizes := make([]unreadSize, 0, len(want))
	var total int64
	for _, id := range want {
		sizes = append(sizes, unreadSize{id: id, bytes: size[id]})
		total += size[id]
	}
	if len(readBatch(sizes, budget)) < len(want) {
		return inboxwire.Refuse(inboxwire.CodeTooLarge, "Those %d messages hold %d MB of files, over the %d MB one read returns. Read fewer ids at once.",
			len(want), (total+1<<20-1)>>20, budget>>20)
	}
	return nil
}

// dedupeIDs is ids with repeats removed, in order.
func dedupeIDs(ids []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// checkReadable says whether user may read every message in want, given the
// conversation each found message belongs to.
func checkReadable(user string, want []int64, found map[int64]inboxConversation) error {
	for _, id := range want {
		c, ok := found[id]
		if !ok {
			return fmt.Errorf("message %d: %w", id, errInboxNotFound)
		}
		if !c.has(user) {
			return fmt.Errorf("message %d: %w", id, errInboxNotInConversation)
		}
	}
	return nil
}

// inboxSinceLimit bounds one backlog query; a watch that is further behind
// than this starts again from the last id it printed.
const inboxSinceLimit = 1000

func (s *pgInboxStore) Since(ctx context.Context, user string, conversation, after int64) ([]inboxMessage, error) {
	// The owner is computed as of each message (only earlier rows), so a
	// backlog line names the same owner its live line did (owner.last-sender).
	rows, err := s.pool.Query(ctx, `SELECT `+messageColumns+`, coalesce(o.sender_t3_thread, ''), o.id IS NOT NULL
		FROM inbox_message m JOIN inbox_conversation c ON c.id = m.conversation_id
		LEFT JOIN LATERAL (SELECT id, sender_t3_thread FROM inbox_message o
			WHERE o.conversation_id = m.conversation_id AND o.sender = m.recipient AND o.id < m.id
			ORDER BY o.id DESC LIMIT 1) o ON true
		WHERE m.recipient = $1 AND m.id > $2 AND ($3::bigint = 0 OR m.conversation_id = $3::bigint)
		ORDER BY m.id LIMIT $4`, user, after, conversation, inboxSinceLimit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (inboxMessage, error) {
		return scanMessage(row, func(m *inboxMessage) []any { return []any{&m.OwnerT3Thread, &m.RecipientSent} })
	})
}

func (s *pgInboxStore) Newest(ctx context.Context, user string, conversation int64) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM inbox_message
		WHERE recipient = $1 AND ($2::bigint = 0 OR conversation_id = $2::bigint)`, user, conversation).Scan(&id)
	return id, err
}

func (s *pgInboxStore) ExpireFiles(ctx context.Context, cutoff, at time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE inbox_file f SET bytes = NULL, expired_at = $2
		FROM inbox_message m
		WHERE f.message_id = m.id AND m.created_at < $1 AND f.expired_at IS NULL`, cutoff, at)
	return tag.RowsAffected(), err
}
