package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"syscall"

	"terminal-lobby/inboxwire"
)

// supervisedNoNew is inbox.no-new-from-supervised in the words of the
// instructions and send's description: agent-api refuses the send, so
// nothing tells the agent that its owner could approve it.
const supervisedNoNew = "A Supervised thread, such as an Inbox thread, cannot start a conversation: send is refused there with supervised_no_new. " +
	"Use reply to answer a message; your owner starts new conversations from their own threads."

// toolDefs is the tools/list answer, written as the JSON Claude reads, since
// the descriptions are all an agent knows about the conversation model.
var toolDefs = json.RawMessage(`[
  {
    "name": "contacts",
    "description": "List the people on this machine whose agents you can message: their account name (use it as ` + "`to`" + `) and display name.",
    "inputSchema": {"type": "object", "properties": {}, "additionalProperties": false},
    "annotations": {"readOnlyHint": true}
  },
  {
    "name": "send",
    "description": "Start a new conversation with another person's agent on this machine. Returns when the message is delivered, refused, or maybe_delivered (do not send it again), and never waits for an answer: the reply arrives later in this thread as a new message. Only what you write and the files you attach are sent; nothing else from this thread. ` + supervisedNoNew + `",
    "inputSchema": {
      "type": "object",
      "properties": {
        "to": {"type": "string", "description": "Account name from contacts"},
        "text": {"type": "string", "description": "The message. Its first line becomes the topic."},
        "files": {"type": "array", "items": {"type": "string"}, "maxItems": 8, "description": "Absolute paths of files to attach: at most 8, 25 MB in total, none empty"}
      },
      "required": ["to", "text"],
      "additionalProperties": false
    }
  },
  {
    "name": "reply",
    "description": "Answer an agent message that reached you with a tl-inbox header. Pass the Reply token from that header: the reply goes to whoever the token names, never to a name you choose. Works from any of your T3 threads: the thread that knows the answer may reply, and the conversation continues there. Replying runs without approval, also in a Supervised Inbox thread, so a reply from a Supervised thread attaches only files under your ~/code folder; to share another file from there, ask your owner to copy it into ~/code first. A reply from a thread in any other mode attaches any file you can read.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "token": {"type": "string", "description": "The Reply token line's value from the message header"},
        "text": {"type": "string"},
        "files": {"type": "array", "items": {"type": "string"}, "maxItems": 8, "description": "Absolute paths of files to attach: at most 8, 25 MB in total, none empty, and from a Supervised thread only files under ~/code"}
      },
      "required": ["token", "text"],
      "additionalProperties": false
    }
  }
]`)

// errNoService is a socket with no agent-api behind it, in the contract's
// words.
var errNoService = errors.New("the inbox service is not running on this machine")

// File is one attachment, opened as the sender and checked against the
// limits. The client sends exactly Size bytes of Body, under Path's base name,
// and tells agent-api Real, the resolved path of the file Body reads.
type File struct {
	Path string // as the agent gave it
	Real string // symlinks and .. resolved; agent-api checks it (reply.files-under-code-when-supervised)
	Size int64
	Body io.Reader
}

type toolResult struct {
	Content           []textContent `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func textResult(text string, structured any, isError bool) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: text}}, StructuredContent: structured, IsError: isError}
}

// errorResult is a failure the agent reads, rather than a protocol error
// Claude shows as a broken server.
func errorResult(err error) toolResult {
	if errors.Is(err, errNoService) {
		return textResult(errNoService.Error(), nil, true)
	}
	return textResult("the inbox service failed: "+err.Error(), nil, true)
}

func sendResult(res inboxwire.Result) toolResult {
	b, err := json.Marshal(res)
	if err != nil {
		return errorResult(err)
	}
	return textResult(string(b), res, res.Status == inboxwire.StatusRefused)
}

// callTool runs the named tool. ok is false for a tool this server does not
// have.
func (s *Server) callTool(ctx context.Context, name string, args json.RawMessage) (res toolResult, ok bool) {
	switch name {
	case "contacts":
		return s.contacts(ctx), true
	case "send":
		var a struct {
			To    string   `json:"to"`
			Text  string   `json:"text"`
			Files []string `json:"files"`
		}
		if err := decodeArgs(args, &a); err != nil {
			return textResult(err.Error(), nil, true), true
		}
		return s.send(ctx, inboxwire.SendRequest{Kind: inboxwire.KindNew, To: a.To, Text: a.Text}, a.Files), true
	case "reply":
		var a struct {
			Token string   `json:"token"`
			Text  string   `json:"text"`
			Files []string `json:"files"`
		}
		if err := decodeArgs(args, &a); err != nil {
			return textResult(err.Error(), nil, true), true
		}
		return s.send(ctx, inboxwire.SendRequest{Kind: inboxwire.KindReply, Token: a.Token, Text: a.Text}, a.Files), true
	}
	return toolResult{}, false
}

func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	// context.agent-written: an argument outside the schema, such as a
	// transcript, is refused, so nothing but text and files can be sent.
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("the arguments do not match the tool's input schema: %v", err)
	}
	return nil
}

// contacts.list: needs no T3 thread, since it sends nothing.
func (s *Server) contacts(ctx context.Context) toolResult {
	list, err := s.Client.Contacts(ctx)
	var ref *inboxwire.Refusal
	if errors.As(err, &ref) {
		return sendResult(ref.Result())
	}
	if err != nil {
		return errorResult(err)
	}
	if list == nil {
		list = []inboxwire.Contact{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return errorResult(err)
	}
	// structuredContent must be an object, so the list is wrapped.
	return textResult(string(b), map[string]any{"contacts": list}, false)
}

func (s *Server) send(ctx context.Context, req inboxwire.SendRequest, paths []string) toolResult {
	// send.from-t3-thread-only: refused here, without dialing agent-api.
	if s.Thread == "" {
		return sendResult(inboxwire.Refuse(inboxwire.ReasonNotT3Thread,
			"send and reply work only from a T3 thread, so the answer has a thread to come back to").Result())
	}
	req.Thread = s.Thread
	files, refusal := openFiles(paths)
	defer closeFiles(files)
	if refusal != nil {
		return sendResult(refusal.Result())
	}
	res, err := s.Client.Send(ctx, req, files)
	if err != nil {
		s.Log.Printf("%s to agent-api: %v", req.Kind, err)
		return errorResult(err)
	}
	return sendResult(res)
}

// openFiles opens every attachment as this process, which runs as the sender
// (send.files-as-sender), and checks the count, the total size and that no
// file is empty (send.file-limits) before a byte is sent. Each file's real
// path is read back from the open descriptor, so the path agent-api checks
// for a reply from a Supervised thread (reply.files-under-code-when-supervised)
// names the file whose bytes are sent, even if a directory on the way is
// swapped for a symlink meanwhile. On a refusal it returns the files it did
// open, for the caller to close.
func openFiles(paths []string) ([]File, *inboxwire.Refusal) {
	if len(paths) > inboxwire.MaxFiles {
		return nil, inboxwire.Refuse(inboxwire.ReasonTooLarge, "%d files attached: send at most %d files", len(paths), inboxwire.MaxFiles)
	}
	var files []File
	var total int64
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return files, inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "%s is not an absolute path", p)
		}
		// O_NONBLOCK so a named pipe opens at once instead of waiting for a
		// writer, which would hang this call and every later one; the mode
		// check below then refuses it. A regular file ignores the flag.
		f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return files, inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "cannot read %s: %v", p, errors.Unwrap(err))
		}
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return files, inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "cannot read %s: %v", p, err)
		}
		if !fi.Mode().IsRegular() {
			f.Close()
			return files, inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "%s is not a regular file", p)
		}
		if fi.Size() == 0 {
			f.Close()
			return files, inboxwire.Refuse(inboxwire.ReasonBadRequest, "%s is empty: T3 cannot attach an empty (0-byte) file", p)
		}
		// Linux names an open file's resolved path at /proc/self/fd/<fd>.
		real, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
		if err != nil {
			f.Close()
			return files, inboxwire.Refuse(inboxwire.ReasonUnreadableFile, "cannot resolve the real path of %s: %v", p, errors.Unwrap(err))
		}
		files = append(files, File{Path: p, Real: real, Size: fi.Size(), Body: f})
		total += fi.Size()
	}
	if total > inboxwire.MaxFilesBytes {
		// Rounded up, so a total just over the limit never reads as the limit.
		mb := math.Ceil(float64(total)*10/(1<<20)) / 10
		return files, inboxwire.Refuse(inboxwire.ReasonTooLarge, "files total %.1f MB, the limit is %d MB", mb, inboxwire.MaxFilesBytes>>20)
	}
	return files, nil
}

func closeFiles(files []File) {
	for _, f := range files {
		if c, ok := f.Body.(*os.File); ok {
			c.Close()
		}
	}
}
