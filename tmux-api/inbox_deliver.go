package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"

	"terminal-lobby/inboxwire"
	"terminal-lobby/slug"
	"terminal-lobby/t3client"
)

// Inbox delivery (spec 001 User Story 9, research R14-R19, ADR-0056): each
// new message to a person goes, as a queued turn, to the T3 thread that owns
// its conversation, the Conversation owner; a conversation someone else
// started, which the person never answered, gets an Answer thread of its own.
// Whatever cannot be delivered stays at the bell, which the watch already
// counts and pushes.

const (
	// inboxDeliveryDir holds one delivery.json per member.
	inboxDeliveryDir = "/var/lib/tmux-api/inbox-delivery"

	// inboxAnswerSentence ends the prompt to an Answer thread
	// (auto.read-only-scope).
	inboxAnswerSentence = "You were started for this message while I may be away: answer it and make only read-only checks. Ask me in this thread before a command that changes something, a file edit or a message to a third person."
	// inboxWaitSentence ends the prompt to a thread the person sent from
	// (owner.sender-asks).
	inboxWaitSentence = "Show me this message and wait: reply only when I tell you to."
)

// inboxDeliverT3 is what delivery asks of a person's T3. t3ClientAPI
// provides it.
type inboxDeliverT3 interface {
	HasT3(user string) bool
	ProjectForDir(ctx context.Context, user, dir string) (t3client.Project, error)
	Launch(ctx context.Context, user string, r t3client.LaunchRequest) (t3client.Launched, error)
	ThreadInfo(ctx context.Context, user, threadID string) (t3client.ThreadMeta, error)
	Send(ctx context.Context, user, threadID, message, mode string) (t3client.Sent, error)
}

// inboxDelivery is one member's delivery.json.
type inboxDelivery struct {
	// LastMessage is the highest message id handled; the watch resumes
	// after it (owner.once).
	LastMessage int64 `json:"lastMessage"`
	// Threads maps a conversation id, in decimal, to its Answer thread.
	Threads map[string]string `json:"threads"`
}

// inboxRouteKind is where one message goes.
type inboxRouteKind int

const (
	inboxToBell inboxRouteKind = iota
	inboxToThread
	inboxToNewThread
)

type inboxRouteResult struct {
	kind   inboxRouteKind
	thread string
	// answer picks the Answer prompt over the Wait prompt.
	answer bool
}

// inboxRoute decides where a message goes. threads is the member's Answer
// threads by conversation.
func inboxRoute(l inboxwire.WatchLine, threads map[string]string, autoAnswer, hasT3 bool) inboxRouteResult {
	answerThread := threads[strconv.FormatInt(l.Conversation, 10)]
	switch {
	case !hasT3:
		return inboxRouteResult{kind: inboxToBell}
	case l.OwnerT3Thread != "":
		// owner.last-sender, owner.sender-asks
		return inboxRouteResult{kind: inboxToThread, thread: l.OwnerT3Thread, answer: l.OwnerT3Thread == answerThread}
	case l.RecipientSent:
		// The person last sent outside T3 (owner.gone-bell-only).
		return inboxRouteResult{kind: inboxToBell}
	case answerThread != "":
		return inboxRouteResult{kind: inboxToThread, thread: answerThread, answer: true}
	case autoAnswer:
		// The other person started it and the person never sent in it
		// (auto.thread-per-conversation).
		return inboxRouteResult{kind: inboxToNewThread, answer: true}
	default:
		return inboxRouteResult{kind: inboxToBell}
	}
}

// inboxSenderDisplay is the name a prompt and a title give the sender.
func inboxSenderDisplay(l inboxwire.WatchLine) string {
	if l.SenderDisplay != "" {
		return l.SenderDisplay
	}
	return l.Sender
}

// inboxDeliverPrompt is a delivered message's prompt: ids and the sender's
// name only, never its text or topic (auto.prompt-ids-only).
func inboxDeliverPrompt(l inboxwire.WatchLine, answer bool) string {
	base := inboxHandoffPrompt(inboxSenderDisplay(l), false, l.ID, l.Conversation)
	if answer {
		return base + " " + inboxAnswerSentence
	}
	return base + " " + inboxWaitSentence
}

// inboxAnswerTitle is an Answer thread's title, the one place the topic
// goes.
func inboxAnswerTitle(l inboxwire.WatchLine) string {
	if l.Topic == "" {
		return slug.CleanTitle(inboxSenderDisplay(l))
	}
	return slug.CleanTitle(inboxSenderDisplay(l) + ": " + l.Topic)
}

// opusModelRe is a plain Opus model id, without a context suffix such as
// [1m].
var opusModelRe = regexp.MustCompile(`^claude-opus-[0-9][0-9a-z-]*$`)

// newestOpusModel is the model an Answer thread runs on: the first Opus in
// the managed settings' model picker, which lists the newest first, else the
// box default when it is an Opus, else "".
func newestOpusModel() string {
	if b, err := os.ReadFile(managedSettingsPath); err == nil {
		var s struct {
			ModelPicker struct {
				Options []struct {
					Model string `json:"model"`
				} `json:"options"`
			} `json:"modelPicker"`
		}
		if json.Unmarshal(b, &s) == nil {
			for _, o := range s.ModelPicker.Options {
				if opusModelRe.MatchString(o.Model) {
					return o.Model
				}
			}
		}
	}
	if m := boxDefaultModel(); opusModelRe.MatchString(m) {
		return m
	}
	return ""
}

// inboxAutoAnswer is the person's notify.autoAnswer, on when their prefs
// cannot be read (auto.default-on).
func inboxAutoAnswer(osUser string) bool {
	doc, err := prefsStoreInstance.load(osUser)
	if err != nil {
		log.Printf("inbox delivery: prefs for %s: %v; auto-answer stays on", osUser, err)
		return true
	}
	return parseNotifyPrefs(doc).autoAnswer
}

// inboxRememberLaunch shows a launched Answer thread in the person's
// sidebar, as handleT3Create does.
func inboxRememberLaunch(osUser, threadID string) {
	if t3PollerInstance == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), t3CallTimeout)
	defer cancel()
	loc, err := t3PollerInstance.api.Locate(ctx, osUser)
	if err != nil {
		log.Printf("inbox delivery: locating %s's T3: %v", osUser, err)
	} else {
		t3PollerInstance.remember(osUser, threadID, loc.EnvironmentID)
	}
	t3Changed(osUser)
}

// inboxDeliverer delivers each member's messages in order, on one worker per
// member, so the watch's scanner never waits on T3.
type inboxDeliverer struct {
	t3         inboxDeliverT3
	dir        string
	autoAnswer func(osUser string) bool
	model      func() string
	home       func(osUser string) string
	launched   func(osUser, threadID string)

	// A failed T3 call is tried again after retryMin, doubling to retryMax,
	// until giveUp has passed since the first try.
	retryMin, retryMax, giveUp time.Duration
	callTimeout                time.Duration

	fileMu sync.Mutex
	mu     sync.Mutex
	queues map[string]*inboxDeliverQueue
}

type inboxDeliverQueue struct {
	lines   []inboxwire.WatchLine
	running bool
}

// inboxDelivererInstance is set by main; nil delivers nothing.
var inboxDelivererInstance *inboxDeliverer

func newInboxDeliverer(t3 inboxDeliverT3) *inboxDeliverer {
	dir := inboxDeliveryDir
	if d := os.Getenv("TMUX_API_INBOX_DELIVERY_DIR"); d != "" {
		dir = d
	}
	return &inboxDeliverer{
		t3:          t3,
		dir:         dir,
		autoAnswer:  inboxAutoAnswer,
		model:       newestOpusModel,
		home:        homeOfUser,
		launched:    inboxRememberLaunch,
		retryMin:    time.Second,
		retryMax:    time.Minute,
		giveUp:      time.Hour,
		callTimeout: t3CallTimeout,
		queues:      map[string]*inboxDeliverQueue{},
	}
}

func (d *inboxDeliverer) path(osUser string) string {
	return filepath.Join(d.dir, osUser+".json")
}

// load reads the member's state; exists is false when there is no file.
func (d *inboxDeliverer) load(osUser string) (st inboxDelivery, exists bool, err error) {
	d.fileMu.Lock()
	defer d.fileMu.Unlock()
	raw, err := os.ReadFile(d.path(osUser))
	if errors.Is(err, os.ErrNotExist) {
		return inboxDelivery{Threads: map[string]string{}}, false, nil
	}
	if err != nil {
		return inboxDelivery{}, true, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		// A corrupt file is set aside and delivery starts fresh. Losing
		// threads is safe: a launch again for a conversation finds the same
		// Answer thread through its client request id (owner.once).
		aside := d.path(osUser) + ".corrupt"
		if rerr := os.Rename(d.path(osUser), aside); rerr != nil {
			return inboxDelivery{}, true, fmt.Errorf("corrupt %s, and setting it aside failed: %w", d.path(osUser), rerr)
		}
		log.Printf("inbox delivery: corrupt %s (%v), moved to %s; starting fresh", d.path(osUser), err, aside)
		return inboxDelivery{Threads: map[string]string{}}, false, nil
	}
	if st.Threads == nil {
		st.Threads = map[string]string{}
	}
	return st, true, nil
}

func (d *inboxDeliverer) save(osUser string, st inboxDelivery) error {
	d.fileMu.Lock()
	defer d.fileMu.Unlock()
	return writeAtomicJSON(d.dir, osUser+".*.tmp", d.path(osUser), st)
}

// startAfter is where a member's watch starts: after the last message
// handled, or -1 (from now) when none was ever handled, so the first rollout
// opens no Answer thread for old messages.
func (d *inboxDeliverer) startAfter(osUser string) int64 {
	st, exists, err := d.load(osUser)
	if err != nil {
		log.Printf("inbox delivery: %v; %s's watch starts from now", err, osUser)
		return -1
	}
	if !exists {
		return -1
	}
	return st.LastMessage
}

// enqueue hands a line to the member's worker and returns at once.
func (d *inboxDeliverer) enqueue(osUser string, l inboxwire.WatchLine) {
	if d == nil {
		return
	}
	d.mu.Lock()
	q := d.queues[osUser]
	if q == nil {
		q = &inboxDeliverQueue{}
		d.queues[osUser] = q
	}
	q.lines = append(q.lines, l)
	start := !q.running
	q.running = true
	d.mu.Unlock()
	if start {
		go d.work(osUser, q)
	}
}

func (d *inboxDeliverer) work(osUser string, q *inboxDeliverQueue) {
	for {
		d.mu.Lock()
		if len(q.lines) == 0 {
			q.running = false
			d.mu.Unlock()
			return
		}
		l := q.lines[0]
		q.lines = q.lines[1:]
		d.mu.Unlock()
		d.deliver(osUser, l)
	}
}

// deliver handles one message. It never pushes: the watch already did
// (auto.no-extra-push).
func (d *inboxDeliverer) deliver(osUser string, l inboxwire.WatchLine) {
	st, _, err := d.load(osUser)
	if err != nil {
		log.Printf("inbox delivery: %v; message %d stays at %s's bell", err, l.ID, osUser)
		return
	}
	// A message at or below the cursor was handled before a restart of
	// this member's watch (owner.once).
	if l.ID <= st.LastMessage {
		return
	}
	hasT3 := d.t3 != nil && d.t3.HasT3(osUser)
	r := inboxRoute(l, st.Threads, d.autoAnswer(osUser), hasT3)
	switch r.kind {
	case inboxToBell:
		d.handled(osUser, &st, l.ID)
	case inboxToThread:
		// At most once: the cursor passes the message before T3 sees it,
		// so a crash mid-send leaves it at the bell, never sent twice.
		if !d.handled(osUser, &st, l.ID) {
			return
		}
		d.send(osUser, r.thread, l, r.answer)
	case inboxToNewThread:
		d.launch(osUser, &st, l)
	}
}

// handled moves the cursor past id and saves it.
func (d *inboxDeliverer) handled(osUser string, st *inboxDelivery, id int64) bool {
	st.LastMessage = id
	if err := d.save(osUser, *st); err != nil {
		log.Printf("inbox delivery: saving %s's state: %v; message %d stays at the bell", osUser, err, id)
		return false
	}
	return true
}

// errInboxGone is a thread that can take no message.
var errInboxGone = errors.New("the thread is gone or closed")

func (d *inboxDeliverer) send(osUser, thread string, l inboxwire.WatchLine, answer bool) {
	prompt := inboxDeliverPrompt(l, answer)
	err := d.retry(func(ctx context.Context) (bool, error) {
		meta, err := d.t3.ThreadInfo(ctx, osUser, thread)
		if errors.Is(err, t3client.ErrThreadGone) || err == nil && meta.Archived {
			return true, errInboxGone
		}
		if err != nil {
			return inboxRefused(err), err
		}
		_, err = d.t3.Send(ctx, osUser, thread, prompt, inboxHandoffMode)
		if t3client.IsToolError(err, "thread_not_found") {
			return true, errInboxGone
		}
		// Only a refused connection proves T3 never got the send. Any other
		// error (a timeout, a dropped reply) may follow a queued turn, so
		// it is not retried: at most once (owner.once).
		return !errors.Is(err, syscall.ECONNREFUSED), err
	})
	if err != nil {
		log.Printf("inbox delivery: message %d to %s's thread %s: %v; it stays at the bell", l.ID, osUser, thread, err)
		return
	}
	log.Printf("inbox delivery: message %d to %s's thread %s", l.ID, osUser, thread)
}

func (d *inboxDeliverer) launch(osUser string, st *inboxDelivery, l inboxwire.WatchLine) {
	conv := strconv.FormatInt(l.Conversation, 10)
	model := d.model()
	home := d.home(osUser)
	if model == "" || home == "" {
		log.Printf("inbox delivery: no Answer thread for message %d to %s: model %q, home %q; it stays at the bell", l.ID, osUser, model, home)
		d.handled(osUser, st, l.ID)
		return
	}
	var launched t3client.Launched
	err := d.retry(func(ctx context.Context) (bool, error) {
		project, err := d.t3.ProjectForDir(ctx, osUser, filepath.Join(home, "code", "infra"))
		if err != nil {
			return inboxRefused(err), err
		}
		// The client request id makes a retry, or a launch again after a
		// restart, find the same thread (owner.once).
		launched, err = d.t3.Launch(ctx, osUser, t3client.LaunchRequest{
			ProjectID:       project.ID,
			Title:           inboxAnswerTitle(l),
			Prompt:          inboxDeliverPrompt(l, true),
			Model:           model,
			Effort:          "high",
			RuntimeMode:     "full-access",
			ClientRequestID: "inbox-" + conv,
		})
		return inboxRefused(err), err
	})
	if err != nil {
		log.Printf("inbox delivery: Answer thread for message %d to %s: %v; it stays at the bell", l.ID, osUser, err)
		d.handled(osUser, st, l.ID)
		return
	}
	st.Threads[conv] = launched.ThreadID
	d.handled(osUser, st, l.ID)
	log.Printf("inbox delivery: message %d to %s started Answer thread %s", l.ID, osUser, launched.ThreadID)
	d.launched(osUser, launched.ThreadID)
}

// inboxRefused reports whether err is T3 refusing the call. A refusal does
// not change on retry, and retrying it would hold every later line in the
// member's queue for the whole give-up time, so only transport and timeout
// errors are retried.
func inboxRefused(err error) bool {
	var te *t3client.ToolError
	return errors.As(err, &te)
}

// retry calls try until it succeeds, says its error is permanent, or giveUp
// has passed since the first call.
func (d *inboxDeliverer) retry(try func(ctx context.Context) (permanent bool, err error)) error {
	first := time.Now()
	wait := d.retryMin
	for {
		ctx, cancel := context.WithTimeout(context.Background(), d.callTimeout)
		permanent, err := try(ctx)
		cancel()
		if err == nil || permanent {
			return err
		}
		if time.Since(first)+wait > d.giveUp {
			return fmt.Errorf("gave up after %s: %w", d.giveUp, err)
		}
		time.Sleep(wait)
		wait = min(wait*2, d.retryMax)
	}
}
