package inboxwire

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// SocketPath is the default inbox socket. agent-api and tl-inbox both
// honour TL_INBOX_SOCKET over it.
const SocketPath = "/run/agent-api/inbox.sock"

const (
	MaxTextBytes  = 64 << 10                             // send.text-and-files: text is 1 byte..64 KiB
	MaxFilesBytes = 25 << 20                             // send.file-limits: 25 MiB total of attached files
	MaxFiles      = 8                                    // send.file-limits: T3 0.1.16 attachments maxItems 8
	MaxHops       = 6                                    // loop.cap-six
	MaxBodyBytes  = MaxFilesBytes + MaxTextBytes + 1<<20 // 413 above this (contract: 25 MB + 1 MB overhead)
	RequestPart   = "request"                            // multipart part holding the SendRequest JSON
	FilePart      = "file"                               // one multipart part per file; part filename = base name shown to the recipient
	PathContacts  = "/inbox/contacts"
	PathSend      = "/inbox/send"
)

// ClientTimeout is how long tl-inbox waits for agent-api's answer to one
// request. agent-api's slowest send must end inside it, so tl-inbox never
// reports a failure for a message agent-api then delivers; tl-inbox's and
// agent-api's budget tests both check against it.
const ClientTimeout = 90 * time.Second

// Kind says whether a send opens a conversation or answers one.
type Kind string

const (
	KindNew   Kind = "new"
	KindReply Kind = "reply"
)

// SendRequest is part "request" of POST /inbox/send. Files are not listed
// here; they are the FilePart parts, in order.
type SendRequest struct {
	Kind   Kind   `json:"kind"`
	To     string `json:"to,omitempty"`    // required for new: a member user
	Token  string `json:"token,omitempty"` // required for reply
	Text   string `json:"text"`
	Thread string `json:"thread"` // sender's T3CODE_THREAD_ID; required
}

var threadID = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,200}$`)

// Validate checks the request's shape. It returns a *Refusal with
// ReasonNotT3Thread for an empty thread (send.from-t3-thread-only),
// ReasonTooLarge for text over MaxTextBytes (send.text-and-files), and
// ReasonBadRequest for anything else malformed.
func (r SendRequest) Validate() error {
	if r.Thread == "" {
		return Refuse(ReasonNotT3Thread, "Send from a T3 thread: no T3 thread id was given.")
	}
	if !threadID.MatchString(r.Thread) {
		return Refuse(ReasonBadRequest, "The thread id is not a T3 thread id.")
	}
	switch r.Kind {
	case KindNew:
		if r.To == "" {
			return Refuse(ReasonBadRequest, "A new message needs a recipient.")
		}
		if r.Token != "" {
			return Refuse(ReasonBadRequest, "A new message takes no reply token; use reply to answer a message.")
		}
	case KindReply:
		if r.Token == "" {
			return Refuse(ReasonBadRequest, "A reply needs the reply token from the message header.")
		}
		if r.To != "" {
			return Refuse(ReasonBadRequest, "A reply takes no recipient; the reply token names it.")
		}
	default:
		return Refuse(ReasonBadRequest, "Unknown kind %q: use new or reply.", r.Kind)
	}
	if r.Text == "" {
		return Refuse(ReasonBadRequest, "The message text is empty.")
	}
	if len(r.Text) > MaxTextBytes {
		return Refuse(ReasonTooLarge, "The text is %d bytes; the limit is %d.", len(r.Text), MaxTextBytes)
	}
	return nil
}

// Reason is the code of a refused send.
type Reason string

const (
	ReasonNotT3Thread     Reason = "not_t3_thread"
	ReasonUnknownMember   Reason = "unknown_member"
	ReasonSelf            Reason = "self"
	ReasonOffline         Reason = "offline" // send.fail-fast-offline: the recipient's T3 does not answer, and no other cause
	ReasonDeadThread      Reason = "dead_thread"
	ReasonBadToken        Reason = "bad_token"
	ReasonLoopCap         Reason = "loop_cap"
	ReasonRateLimited     Reason = "rate_limited"
	ReasonTooLarge        Reason = "too_large"
	ReasonUnreadableFile  Reason = "unreadable_file"
	ReasonBadRequest      Reason = "bad_request"       // spec Assumptions: malformed request, such as empty text or unknown kind; send.file-limits: an empty file
	ReasonSupervisedNoNew Reason = "supervised_no_new" // inbox.no-new-from-supervised: a new conversation from a Supervised thread
	ReasonBusyNoFiles     Reason = "busy_no_files"     // the target waits for its owner's approval and the reply carries files
	// ReasonDeliveryFailed: the recipient's T3 answered but refused or timed
	// out a later step, or agent-api failed before delivering. offline is
	// kept for a first call that gets no answer (send.fail-fast-offline).
	ReasonDeliveryFailed Reason = "delivery_failed"
)

const (
	StatusDelivered      = "delivered"
	StatusMaybeDelivered = "maybe_delivered" // T3 timed out after the launch or post; the sender must not resend blindly
	StatusRefused        = "refused"
)

// Result is the body of every /inbox/send answer and what tl-inbox returns
// to the agent as structuredContent.
type Result struct {
	Status        string `json:"status"`                    // delivered | maybe_delivered | refused
	Thread        string `json:"thread,omitempty"`          // delivered: Address.String() of the recipient thread
	Reason        Reason `json:"reason,omitempty"`          // refused only
	Message       string `json:"message,omitempty"`         // one sentence for the agent
	RetryAfterS   int    `json:"retry_after_s,omitempty"`   // rate_limited only
	InboxLeftOpen string `json:"inbox_left_open,omitempty"` // "busy" when inbox.archives-after-takeover left the Inbox thread open
}

// Refusal is the error form of a refused Result; agent-api returns it from
// its rule checks.
type Refusal struct {
	Reason      Reason
	Message     string
	RetryAfterS int
}

func (r *Refusal) Error() string { return string(r.Reason) + ": " + r.Message }

// Result is the refused Result that carries r.
func (r *Refusal) Result() Result {
	return Result{Status: StatusRefused, Reason: r.Reason, Message: r.Message, RetryAfterS: r.RetryAfterS}
}

// Refuse builds a Refusal whose message is fmt.Sprintf(format, args...).
func Refuse(reason Reason, format string, args ...any) *Refusal {
	return &Refusal{Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// HTTPStatus maps a result to the socket contract's status: delivered 200,
// maybe_delivered 202, offline 503, delivery_failed 502, too_large 413,
// busy_no_files 409, any other refusal 422.
func HTTPStatus(res Result) int {
	switch res.Status {
	case StatusDelivered:
		return http.StatusOK
	case StatusMaybeDelivered:
		return http.StatusAccepted
	}
	switch res.Reason {
	case ReasonOffline:
		return http.StatusServiceUnavailable
	case ReasonDeliveryFailed:
		return http.StatusBadGateway
	case ReasonTooLarge:
		return http.StatusRequestEntityTooLarge
	case ReasonBusyNoFiles:
		return http.StatusConflict
	default:
		return http.StatusUnprocessableEntity
	}
}

// Contact is one entry of GET /inbox/contacts.
type Contact struct {
	User    string `json:"user"`
	Display string `json:"display"`
}

// Address is a reply address: a person and one of their T3 threads.
type Address struct{ User, Thread string }

// String renders "user/thread".
func (a Address) String() string { return a.User + "/" + a.Thread }

// ParseAddress splits "user/thread" on the first "/"; both parts must be
// non-empty.
func ParseAddress(s string) (Address, error) {
	user, thread, ok := strings.Cut(s, "/")
	if !ok || user == "" || thread == "" {
		return Address{}, errors.New("inboxwire: address is not user/thread")
	}
	return Address{User: user, Thread: thread}, nil
}
