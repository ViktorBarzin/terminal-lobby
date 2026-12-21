package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"terminal-lobby/inboxwire"
)

var inboxPushLine = inboxwire.WatchLine{Type: inboxwire.WatchMessage, ID: 41, Conversation: 12, Sender: "wizard", SenderDisplay: "Viktor", FirstLine: "Does tv still use the old stream host?"}

func TestInboxPushNamesTheSenderAndOpensTheConversation(t *testing.T) {
	// lobby.push
	var p inboxPushPayload
	if err := json.Unmarshal(buildInboxPushPayload(inboxPushLine, inboxPushContext{topic: "tv stream host"}, "https://lobby.example"), &p); err != nil {
		t.Fatal(err)
	}
	if p.Kind != "inbox" || p.Title != "Viktor sent you a message: tv stream host" || p.Body != "Does tv still use the old stream host?" ||
		p.URL != "/?inbox=12" || p.Tag != "tl-inbox-12" || p.Session != "" || p.Inbox != 12 {
		t.Fatalf("flat payload %+v", p)
	}
	n := p.Notification
	if p.WebPush != declarativeWebPushVersion || n == nil || n.Navigate != "https://lobby.example/?inbox=12" || n.Title != p.Title || n.Body != p.Body || n.AppBadge != nil {
		t.Fatalf("declarative half %+v %+v", p.WebPush, n)
	}
	if len(buildInboxPushPayload(inboxPushLine, inboxPushContext{topic: "tv stream host"}, "https://lobby.example")) > maxPushPayloadBytes {
		t.Fatal("over the encrypted payload budget")
	}
}

func TestInboxPushWithoutAnOriginIsFlat(t *testing.T) {
	// lobby.push: a device that recorded no origin gets no declarative half,
	// whose relative URL would drop the whole message on iOS.
	var raw map[string]json.RawMessage
	json.Unmarshal(buildInboxPushPayload(inboxPushLine, inboxPushContext{topic: "tv stream host"}, ""), &raw)
	if _, ok := raw["notification"]; ok {
		t.Fatalf("declarative half without an origin: %v", raw)
	}
}

func TestInboxPushFallsBackToTheAccountName(t *testing.T) {
	// lobby.push
	l := inboxPushLine
	l.SenderDisplay, l.FirstLine = "", ""
	var p inboxPushPayload
	json.Unmarshal(buildInboxPushPayload(l, inboxPushContext{}, ""), &p)
	if p.Title != "wizard sent you a message" || p.Body == "" {
		t.Fatalf("%+v", p)
	}
}

func TestInboxPushTopicComesFromTheList(t *testing.T) {
	// lobby.push: a watch line carries no topic; the push finds it in the
	// recipient's list, and goes without it when the inbox is unreachable.
	me := inboxCaller(t)
	startFakeAgentAPI(t, listHandler)
	if got := lookupInboxPushContext(me, 12); got.topic != "tv stream host" {
		t.Fatalf("topic %q", got.topic)
	}
	if got := lookupInboxPushContext(me, 99); got.topic != "" {
		t.Fatalf("topic of an unlisted conversation %q", got.topic)
	}
	withInboxSocket(t, "/nonexistent/inbox.sock")
	if got := lookupInboxPushContext(me, 12); got.topic != "" || got.unread != nil {
		t.Fatalf("with no inbox %+v", got)
	}
}

func TestInboxPushCarriesTheUnreadTotal(t *testing.T) {
	// lobby.bell-count, lobby.push: the push carries the person's exact
	// unread total, summed from the same list, so the closed app's badge can
	// go down as well as up. Unknown, it is left out, and the badge keeps
	// what it had.
	me := inboxCaller(t)
	startFakeAgentAPI(t, listHandler)
	pc := lookupInboxPushContext(me, 12)
	if pc.unread == nil || *pc.unread != 3 {
		t.Fatalf("unread %v, want 3", pc.unread)
	}
	var raw map[string]json.RawMessage
	json.Unmarshal(buildInboxPushPayload(inboxPushLine, pc, ""), &raw)
	if string(raw["unread"]) != "3" {
		t.Fatalf("payload unread %s", raw["unread"])
	}
	// The declarative half carries it too, in the data sw.js reads back when
	// event.data is null.
	var p inboxPushPayload
	json.Unmarshal(buildInboxPushPayload(inboxPushLine, pc, "https://lobby.example"), &p)
	if d := p.Notification.Data; d == nil || d.Inbox != 12 || d.Unread == nil || *d.Unread != 3 || d.Session != "" {
		t.Fatalf("declarative data %+v", d)
	}
	zero := 0
	json.Unmarshal(buildInboxPushPayload(inboxPushLine, inboxPushContext{unread: &zero}, ""), &raw)
	if string(raw["unread"]) != "0" {
		t.Fatalf("an exact zero was dropped: %s", raw["unread"])
	}
	raw = nil
	json.Unmarshal(buildInboxPushPayload(inboxPushLine, inboxPushContext{}, ""), &raw)
	if _, ok := raw["unread"]; ok {
		t.Fatalf("an unknown total was sent: %s", raw["unread"])
	}
}

func TestOnInboxPrefDefaultsOn(t *testing.T) {
	// lobby.push: on by default, with its own setting to turn it off.
	for doc, want := range map[string]bool{
		``:                                    true,
		`{}`:                                  true,
		`{"notify":{"onDone":false}}`:         true,
		`{"notify":{"onInbox":"no"}}`:         true,
		`{"notify":{"onInbox":false}}`:        false,
		`{"notify":{"onInbox":true}}`:         true,
		`{"notify":{"onInbox":false,"x":1}}`:  false,
		`{"notify":{"onAwaiting":false}}`:     true,
		`{"notify":{"onInbox":null}}`:         true,
		`not json`:                            true,
		`{"notify":{"onInbox":false},"a":[]}`: false,
	} {
		if got := parseNotifyPrefs([]byte(doc)).onInbox; got != want {
			t.Errorf("%q: onInbox %v, want %v", doc, got, want)
		}
	}
	if !(&pushSender{}).notifyPrefsFor("emo").onInbox {
		t.Fatal("no prefs loader: inbox pushes default off")
	}
}

func TestInboxPushPayloadMatchesServiceWorker(t *testing.T) {
	// lobby.push, lobby.bell-count: the flat keys are exactly what sw.js
	// reads (readPush: kind, title, body, tag, session, inbox, unread; url
	// for the page), so a drift fails here rather than on a phone.
	three := 3
	var got map[string]any
	if err := json.Unmarshal(buildInboxPushPayload(inboxPushLine, inboxPushContext{topic: "tv stream host", unread: &three}, ""), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"kind":    "inbox",
		"title":   "Viktor sent you a message: tv stream host",
		"body":    "Does tv still use the old stream host?",
		"tag":     "tl-inbox-12",
		"session": "",
		"url":     "/?inbox=12",
		"inbox":   float64(12),
		"unread":  float64(3),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("inbox push shape drift:\n got %v\nwant %v", got, want)
	}
}
