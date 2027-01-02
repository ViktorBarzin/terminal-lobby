package inboxwire

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// SocketPath is the default inbox socket. agent-api honours TL_INBOX_SOCKET
// over it; the homelab CLI connects here.
const SocketPath = "/run/agent-api/inbox.sock"

const (
	MaxTextChars    = 100_000  // send.text-limit: 1 to 100,000 characters
	MaxFilesBytes   = 25 << 20 // send.file-limits: 25 MB of files in total
	MaxFiles        = 8        // send.file-limits: at most 8 files
	MaxHops         = 6        // loop.cap-six
	MaxSessionBytes = 200      // a session id longer than this is not one
	MaxFileName     = 255      // a file name longer than this is not a base name
	TopicChars      = 60       // spec Assumptions: the topic is cut to 60 characters
	FirstLineChars  = 120      // watch.line-is-notice and list: the first line, cut
	// list.inbox: GET /inbox/list returns ListDefaultLimit conversations
	// unless ?limit= names 1 to ListMaxLimit, each with its latest
	// ListMessages messages.
	ListDefaultLimit = 20
	ListMaxLimit     = 200
	ListMessages     = 5
	// MaxBodyBytes bounds one send or reply: the files, the text at 4 bytes a
	// character, and 1 MB for the multipart framing. 413 above it.
	MaxBodyBytes = MaxFilesBytes + 4*MaxTextChars + 1<<20
	RequestPart  = "request" // multipart part holding the request JSON
	FilePart     = "file"    // one multipart part per file; filename = base name

	PathContacts = "/inbox/contacts"
	PathSend     = "/inbox/send"
	PathReply    = "/inbox/reply"
	PathList     = "/inbox/list"
	PathRead     = "/inbox/read"
	PathWatch    = "/inbox/watch"
)

// Tool names the agent tool a request came from (research R4).
type Tool string

const (
	ToolClaude   Tool = "claude"
	ToolT3       Tool = "t3"
	ToolPi       Tool = "pi"
	ToolCodex    Tool = "codex"
	ToolTerminal Tool = "terminal"
	// ToolLobby is the lobby's bell panel, which tmux-api sends as the
	// signed-in person (lobby.open-in-panel, lobby.reply-as-person).
	ToolLobby Tool = "lobby"
)

// Valid reports whether t is one of the six tools.
func (t Tool) Valid() bool {
	switch t {
	case ToolClaude, ToolT3, ToolPi, ToolCodex, ToolTerminal, ToolLobby:
		return true
	}
	return false
}

// Contact is one entry of GET /inbox/contacts (contacts.every-member).
type Contact struct {
	User    string `json:"user"`
	Display string `json:"display"`
}

// SendRequest is part "request" of POST /inbox/send. No field names the
// sender (send.sender-from-os).
type SendRequest struct {
	To      string `json:"to"`
	Text    string `json:"text"`
	Person  bool   `json:"person"` // loop.person-is-terminal
	Tool    Tool   `json:"tool"`
	Session string `json:"session"`
	// T3Thread is the T3 thread the send came from, "" outside T3
	// (owner.last-sender).
	T3Thread string `json:"t3_thread"`
}

// ReplyRequest is part "request" of POST /inbox/reply (reply.by-message-id).
type ReplyRequest struct {
	Message  int64  `json:"message"`
	Text     string `json:"text"`
	Person   bool   `json:"person"`
	Tool     Tool   `json:"tool"`
	Session  string `json:"session"`
	T3Thread string `json:"t3_thread"` // as in SendRequest
}

// SendResult answers a stored send or reply (send.says-how-to-watch).
// WithDisplay is the recipient's display name, so the CLI names them without
// another request.
type SendResult struct {
	Conversation int64  `json:"conversation"`
	Message      int64  `json:"message"`
	Hop          int    `json:"hop"`
	Watch        string `json:"watch"`
	WithDisplay  string `json:"with_display"`
}

// ListResult answers GET /inbox/list (list.inbox): at most ?limit=
// conversations, and More, how many more match.
type ListResult struct {
	Conversations []ListConversation `json:"conversations"`
	More          int                `json:"more"`
}

// ListConversation is one conversation of the caller's: its latest
// ListMessages messages, oldest first, how many messages to the caller in it
// are unread, and how many messages it holds.
type ListConversation struct {
	ID          int64         `json:"id"`
	With        string        `json:"with"`
	WithDisplay string        `json:"with_display"`
	Topic       string        `json:"topic"`
	Unread      int           `json:"unread"`
	Total       int           `json:"total"`
	Messages    []ListMessage `json:"messages"`
}

// ListMessage is one message in a listed conversation. ReadAt is null while
// the message's recipient has not read it.
type ListMessage struct {
	ID        int64      `json:"id"`
	Sender    string     `json:"sender"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at"`
	FirstLine string     `json:"first_line"`
}

// ReadRequest is the body of POST /inbox/read. Empty IDs reads every unread
// message to the caller.
type ReadRequest struct {
	IDs     []int64 `json:"ids"`
	Tool    Tool    `json:"tool"`
	Session string  `json:"session"`
}

// ReadResult answers POST /inbox/read. More is how many messages to the
// caller are still unread after this read: a read with no ids returns at most
// 25 MB of files and 1000 messages, and leaves the rest for the next read.
type ReadResult struct {
	Messages []Message `json:"messages"`
	More     int       `json:"more"`
}

// Message is one message as read. Read is the recipient's first read
// (read.records-reader); it is null only when the caller sent the message
// and the recipient has not read it yet. SenderTool is the tool the sender
// sent it from, so a trust header can say a person typed it in the lobby.
type Message struct {
	ID            int64      `json:"id"`
	Conversation  int64      `json:"conversation"`
	Topic         string     `json:"topic"`
	Sender        string     `json:"sender"`
	SenderDisplay string     `json:"sender_display"`
	SenderTool    Tool       `json:"sender_tool"`
	Recipient     string     `json:"recipient"`
	Hop           int        `json:"hop"`
	ByPerson      bool       `json:"by_person"`
	CreatedAt     time.Time  `json:"created_at"`
	Body          string     `json:"body"`
	Read          *ReadState `json:"read"`
	Files         []File     `json:"files"`
}

// ReadState is when and by which session a message was first read. First
// is true when this request was that read.
type ReadState struct {
	At      time.Time `json:"at"`
	Tool    Tool      `json:"tool"`
	Session string    `json:"session"`
	First   bool      `json:"first"`
}

// File is one attached file. Data is base64 in JSON; it is absent and
// Expired is true once the 30 days have passed (store.files-30-days).
type File struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Mime    string `json:"mime"`
	Data    []byte `json:"data,omitempty"`
	Expired bool   `json:"expired,omitempty"`
}

// WatchLine types.
const (
	WatchStart     = "start"
	WatchMessage   = "message"
	WatchHeartbeat = "heartbeat"
)

// WatchLine is one line of GET /inbox/watch (watch.line-is-notice). The
// first line is a start line whose After is the id the watch prints messages
// after: ?after= when given, else the newest message to the caller in its
// scope, so a client always has a cursor to resume from (watch.resume).
type WatchLine struct {
	Type          string `json:"type"`
	After         int64  `json:"after,omitempty"`
	ID            int64  `json:"id,omitempty"`
	Conversation  int64  `json:"conversation,omitempty"`
	Sender        string `json:"sender,omitempty"`
	SenderDisplay string `json:"sender_display,omitempty"`
	FirstLine     string `json:"first_line,omitempty"`
	// OwnerT3Thread is the T3 thread of the recipient's latest message in
	// the conversation before this one, "" when there is none or it was sent
	// outside T3 (owner.last-sender).
	OwnerT3Thread string `json:"owner_t3_thread,omitempty"`
	// RecipientSent is true when the recipient sent in the conversation
	// before this message; false means the other person started it and the
	// recipient never answered (auto.thread-per-conversation).
	RecipientSent bool `json:"recipient_sent,omitempty"`
	// Topic is the conversation's topic. It is only for an Answer thread's
	// title and enters no prompt (auto.prompt-ids-only).
	Topic string `json:"topic,omitempty"`
}

// Code is a refusal code.
type Code string

const (
	CodeBadRequest        Code = "bad_request"
	CodeNotMember         Code = "not_member"
	CodeUnknownMember     Code = "unknown_member"
	CodeSelf              Code = "self"
	CodeNotFound          Code = "not_found"
	CodeNotInConversation Code = "not_in_conversation"
	CodeLoopCap           Code = "loop_cap"
	CodeRateLimited       Code = "rate_limited"
	CodeTooLarge          Code = "too_large"
	CodeStoreUnavailable  Code = "store_unavailable"
)

// Status is the HTTP status of a refusal with this code.
func (c Code) Status() int {
	switch c {
	case CodeNotMember:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeStoreUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusUnprocessableEntity
	}
}

// Refusal is the body of every refused request.
type Refusal struct {
	Code        Code   `json:"error"`
	Message     string `json:"message"`
	RetryAfterS int    `json:"retry_after_s,omitempty"` // rate_limited only
}

func (r *Refusal) Error() string { return string(r.Code) + ": " + r.Message }

// Refuse builds a Refusal whose message is fmt.Sprintf(format, args...).
func Refuse(code Code, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, args...)}
}

// LoopCapMessage is the loop_cap refusal's sentence (loop.cap-six).
const LoopCapMessage = "ask your person before this conversation continues: agents have sent 6 messages in a row in it, and a person must write in it before agents go on"

// WatchCommand is the CLI command that watches conversation from message
// after on (send.says-how-to-watch).
func WatchCommand(conversation, after int64) string {
	return "homelab inbox watch --conversation " + strconv.FormatInt(conversation, 10) + " --after " + strconv.FormatInt(after, 10)
}

// storable reports why s cannot be kept in a Postgres text column, or "".
func storable(s string) string {
	if !utf8.ValidString(s) {
		return "is not valid UTF-8"
	}
	if strings.ContainsRune(s, 0) {
		return "holds a NUL character"
	}
	return ""
}

// CheckText applies send.text-limit.
func CheckText(text string) *Refusal {
	if strings.TrimSpace(text) == "" {
		return Refuse(CodeBadRequest, "The message text is empty.")
	}
	if why := storable(text); why != "" {
		return Refuse(CodeBadRequest, "The message text %s.", why)
	}
	if n := utf8.RuneCountInString(text); n > MaxTextChars {
		return Refuse(CodeBadRequest, "The message text is %d characters; the limit is %d.", n, MaxTextChars)
	}
	return nil
}

// CheckActor checks the tool and session a request names.
func CheckActor(tool Tool, session string) *Refusal {
	if !tool.Valid() {
		return Refuse(CodeBadRequest, "Unknown tool %q: use claude, t3, pi, codex, terminal or lobby.", tool)
	}
	if len(session) > MaxSessionBytes {
		return Refuse(CodeBadRequest, "The session id is over %d bytes.", MaxSessionBytes)
	}
	if why := storable(session); why != "" {
		return Refuse(CodeBadRequest, "The session id %s.", why)
	}
	return nil
}

// CheckT3Thread checks the T3 thread id a send or reply names: "" or an id
// of at most MaxSessionBytes bytes that Postgres can store.
func CheckT3Thread(thread string) *Refusal {
	if len(thread) > MaxSessionBytes {
		return Refuse(CodeBadRequest, "The T3 thread id is over %d bytes.", MaxSessionBytes)
	}
	if why := storable(thread); why != "" {
		return Refuse(CodeBadRequest, "The T3 thread id %s.", why)
	}
	return nil
}

// CheckFileName checks a file part's name: a base name of at most
// MaxFileName bytes that Postgres can store.
func CheckFileName(name string) *Refusal {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') || len(name) > MaxFileName || storable(name) != "" {
		return Refuse(CodeBadRequest, "A file part has no usable base name.")
	}
	return nil
}

// firstLine is the first non-blank line of text, trimmed.
func firstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// Topic is a conversation's topic: the first line of its first message, cut
// to TopicChars characters.
func Topic(text string) string {
	l := firstLine(text)
	if utf8.RuneCountInString(l) > TopicChars {
		l = string([]rune(l)[:TopicChars])
	}
	return l
}

// FirstLine is the first line of a message as a watch line and the list show
// it: cut to FirstLineChars characters, with an ellipsis when cut.
func FirstLine(text string) string {
	l := firstLine(text)
	if utf8.RuneCountInString(l) > FirstLineChars {
		l = string([]rune(l)[:FirstLineChars]) + "…"
	}
	return l
}
