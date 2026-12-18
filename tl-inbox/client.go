package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strings"
	"syscall"

	"terminal-lobby/inboxwire"
)

// inboxClient is agent-api's inbox socket as tl-inbox uses it. Contacts
// returns a *inboxwire.Refusal when agent-api refuses the caller.
type inboxClient interface {
	Contacts(ctx context.Context) ([]inboxwire.Contact, error)
	Send(ctx context.Context, req inboxwire.SendRequest, files []File) (inboxwire.Result, error)
}

// realPathHeader is the MIME header of a file part that names the file's real
// path, symlinks resolved, escaped with url.PathEscape. agent-api reads it
// under the same name (agent-api/inbox.go inboxRealPathHeader) and checks it
// against the replier's ~/code for a reply from a Supervised thread
// (reply.files-under-code-when-supervised); it never opens the path, since it
// gets the bytes in the part (send.files-as-sender).
const realPathHeader = "X-Tl-Inbox-Real-Path"

// notMember is what a 403 means when agent-api's body gives no reason: the
// caller's uid has no T3 server here, so it is nobody agent-api delivers for.
const notMember = "you have no T3 server on this machine"

// forbidden is agent-api's 403 as a refusal. agent-api says why in the body,
// for instance that it could not read who has a T3 server, so its message is
// passed through; notMember stands in only when the body has none.
func forbidden(resp *http.Response) *inboxwire.Refusal {
	var res inboxwire.Result
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res); err != nil || res.Message == "" {
		return inboxwire.Refuse(inboxwire.ReasonUnknownMember, "%s", notMember)
	}
	reason := res.Reason
	if reason == "" {
		reason = inboxwire.ReasonUnknownMember
	}
	return inboxwire.Refuse(reason, "%s", res.Message)
}

// maybeDelivered is the answer when the request reached agent-api and no
// answer came back: agent-api may have delivered it, so a resend would be a
// duplicate that also takes a second rate slot or hop.
func maybeDelivered(err error) inboxwire.Result {
	return inboxwire.Result{Status: inboxwire.StatusMaybeDelivered, Message: fmt.Sprintf(
		"The inbox service gave no answer (%v), so the message may have been delivered. Do not send it again; if it arrived, the answer comes to this thread.", err)}
}

// isDial says err happened before a connection to agent-api existed, so
// nothing was sent.
func isDial(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// socketClient speaks HTTP to agent-api over its Unix socket.
type socketClient struct{ http *http.Client }

// NewClient talks to agent-api at sock. The host in every URL is ignored.
func NewClient(sock string) inboxClient {
	return &socketClient{http: &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}},
		// Above agent-api's slowest reply and below its 2-minute write
		// timeout; TestTheClientOutwaitsAgentAPIsSlowestReply reads
		// agent-api's numbers.
		Timeout: inboxwire.ClientTimeout,
	}}
}

func (c *socketClient) do(req *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(req)
	if err != nil && (errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)) {
		return nil, errNoService
	}
	return resp, err
}

func (c *socketClient) Contacts(ctx context.Context) ([]inboxwire.Contact, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://inbox"+inboxwire.PathContacts, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return nil, forbidden(resp)
	default:
		return nil, statusError(resp)
	}
	var list []inboxwire.Contact
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("agent-api's contacts are not a list: %w", err)
	}
	return list, nil
}

// Send posts req and the files as multipart/form-data, streamed through a
// pipe so no file is held in memory. Exactly each File's Size bytes are sent,
// the size the limits were checked against.
func (c *socketClient) Send(ctx context.Context, sreq inboxwire.SendRequest, files []File) (inboxwire.Result, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	done := make(chan struct{})
	var writeErr error
	go func() {
		defer close(done)
		writeErr = writeBody(mw, sreq, files)
		pw.CloseWithError(writeErr)
	}()
	// A server that answers without reading the whole body leaves the writer
	// blocked; closing the read end frees it, and waiting means no file is
	// read after Send returns and its caller closes them.
	defer func() {
		pr.Close()
		<-done
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://inbox"+inboxwire.PathSend, pr)
	if err != nil {
		return inboxwire.Result{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.do(req)
	if err != nil {
		if errors.Is(err, errNoService) || isDial(err) {
			return inboxwire.Result{}, err
		}
		// A file that failed to read cut the body short, and agent-api
		// delivers nothing from a cut body. Any other failure came after
		// the request reached agent-api.
		pr.Close()
		<-done
		if writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) {
			return inboxwire.Result{}, writeErr
		}
		return maybeDelivered(err), nil
	}
	defer resp.Body.Close()
	// The socket contract's statuses (inboxwire.HTTPStatus): 200 delivered,
	// 202 maybe_delivered, 409 busy_no_files, 413 too_large, 422 any other
	// refusal, 502 delivery_failed, 503 offline. Each carries a Result.
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusConflict, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity,
		http.StatusBadGateway, http.StatusServiceUnavailable:
	case http.StatusForbidden:
		return forbidden(resp).Result(), nil
	default:
		return inboxwire.Result{}, statusError(resp)
	}
	var res inboxwire.Result
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || res.Status == "" {
		return inboxwire.Result{}, fmt.Errorf("agent-api answered %s without a result", resp.Status)
	}
	return res, nil
}

func writeBody(mw *multipart.Writer, sreq inboxwire.SendRequest, files []File) error {
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="`+inboxwire.RequestPart+`"`)
	h.Set("Content-Type", "application/json")
	part, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(part).Encode(sreq); err != nil {
		return err
	}
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", multipart.FileContentDisposition(inboxwire.FilePart, filepath.Base(f.Path)))
		h.Set("Content-Type", "application/octet-stream")
		h.Set(realPathHeader, url.PathEscape(f.Real))
		part, err := mw.CreatePart(h)
		if err != nil {
			return err
		}
		if _, err := io.CopyN(part, f.Body, f.Size); err != nil {
			return fmt.Errorf("read %s: %w", f.Path, err)
		}
	}
	return mw.Close()
}

func statusError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("agent-api answered %s: %s", resp.Status, strings.TrimSpace(string(b)))
}
