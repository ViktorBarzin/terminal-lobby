package main

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"time"

	"terminal-lobby/inboxwire"
)

// The push a new inbox message sends (lobby.push), built like share_push.go.
// It sets no app_badge: the page adds the inbox count to the badge while it
// is open (lobby.bell-count). It carries the person's unread total instead,
// which sw.js puts on the badge while the app is shut.

// kindInbox is the push kind, in the sender's one log line per push and in
// the payload, so sw.js can tell this push from a session's.
const kindInbox = "inbox"

// inboxPushPayload is what the service worker receives. The flat keys are
// pushPayload's (title, body, tag, session), with session empty: this push is
// about no session. url is where a tap opens the lobby: the bell's panel on
// the conversation. kind and inbox (the conversation id) let sw.js and the
// page tell it apart and open the panel on it. unread is the person's unread
// total, absent when their list could not be read: sw.js then keeps the
// badge's inbox half and adds one, where a 0 would clear it.
type inboxPushPayload struct {
	WebPush      int                      `json:"web_push,omitempty"`
	Notification *declarativeNotification `json:"notification,omitempty"`

	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Tag     string `json:"tag"`
	Session string `json:"session"`
	URL     string `json:"url"`
	Inbox   int64  `json:"inbox"`
	Unread  *int   `json:"unread,omitempty"`
}

// inboxPushContext is what a push needs that a watch line does not carry,
// from the person's list: the conversation's topic, and their unread total,
// nil when the list could not be read.
type inboxPushContext struct {
	topic  string
	unread *int
}

// inboxOpenPath opens the lobby with the bell's panel on one conversation.
func inboxOpenPath(conversation int64) string {
	return "/?inbox=" + strconv.FormatInt(conversation, 10)
}

// inboxPushTitle is "<sender> sent you a message: <topic>" (lobby.push). With
// no topic to hand it ends at "a message".
func inboxPushTitle(who, topic string) string {
	if topic == "" {
		return who + " sent you a message"
	}
	return who + " sent you a message: " + topic
}

// buildInboxPushPayload builds the push for one watch line, with pc from
// lookupInboxPushContext.
func buildInboxPushPayload(l inboxwire.WatchLine, pc inboxPushContext, origin string) []byte {
	who := l.SenderDisplay
	if who == "" {
		who = l.Sender
	}
	body := l.FirstLine
	if body == "" {
		body = "Open it from the bell in the lobby."
	}
	p := inboxPushPayload{
		Kind:   kindInbox,
		Title:  inboxPushTitle(who, pc.topic),
		Body:   body,
		Tag:    "tl-inbox-" + strconv.FormatInt(l.Conversation, 10),
		URL:    inboxOpenPath(l.Conversation),
		Inbox:  l.Conversation,
		Unread: pc.unread,
	}
	if origin != "" {
		p.WebPush = declarativeWebPushVersion
		p.Notification = &declarativeNotification{
			Title: p.Title, Body: p.Body, Navigate: origin + p.URL, Tag: p.Tag,
			Data: &declarativeData{Inbox: p.Inbox, Unread: p.Unread},
		}
	}
	b, _ := json.Marshal(p)
	return b
}

// pushInbox tells every device of the recipient, unless they turned inbox
// pushes off (notify.onInbox). A box with push switched off has no sender.
func pushInbox(osUser string, l inboxwire.WatchLine) {
	p := pushSenderInstance
	if p == nil || !p.notifyPrefsFor(osUser).onInbox {
		return
	}
	go func() {
		pc := lookupInboxPushContext(osUser, l.Conversation)
		sent, _ := p.send(osUser, "", func(origin string) []byte {
			return buildInboxPushPayload(l, pc, origin)
		}, kindInbox)
		log.Printf("inbox push: message %d in conversation %d to %s, %d device(s)", l.ID, l.Conversation, osUser, sent)
	}()
}

// inboxTopicTimeout bounds the list call that finds a push's topic and
// unread total; a push without them beats a late one.
const inboxTopicTimeout = 10 * time.Second

// lookupInboxPushContext reads the person's list once: the topic of
// conversation, "" when the list does not hold it, and the sum of every
// listed conversation's unread count. The list puts conversations with
// unread messages first, up to 200 of them, so the one that just got a
// message is in its page and the sum is the whole total below that. When the
// list cannot be read, both are left unknown.
func lookupInboxPushContext(osUser string, conversation int64) inboxPushContext {
	ctx, cancel := context.WithTimeout(context.Background(), inboxTopicTimeout)
	defer cancel()
	res, err := inboxList(ctx, osUser, false)
	if err != nil {
		log.Printf("inbox push: topic of conversation %d for %s: %v", conversation, osUser, err)
		return inboxPushContext{}
	}
	var pc inboxPushContext
	unread := 0
	for _, c := range res.Conversations {
		unread += c.Unread
		if c.ID == conversation {
			pc.topic = c.Topic
		}
	}
	pc.unread = &unread
	return pc
}
