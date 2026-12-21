# Contract: agent-api inbox socket

HTTP/1.1 over the Unix socket `/run/agent-api/inbox.sock` (mode 0666, in a 0755 runtime directory). The socket exists only when `TL_INBOX_DATABASE_URL` is set and the database answered at start. The caller is the connection's `SO_PEERCRED` uid, mapped to an OS user. No route takes a sender, reader or caller field. A caller that is not a member gets `403 not_member` on every route.

Every request that records who acted carries `tool` (`claude`, `t3`, `pi`, `codex`, `terminal`, or `lobby` from the lobby's bell panel through tmux-api) and `session` (string, may be empty), as the CLI resolves them (research R4).

## Routes

| Method and path | Body or query | Success |
|---|---|---|
| `GET /inbox/contacts` | none | `200 [{"user","display"}]`, every member but the caller |
| `POST /inbox/send` | `multipart/form-data`: part `request` JSON `{"to","text","person","tool","session"}`, up to 8 parts `file` (filename = base name) | `200 {"conversation","message","hop","watch","with_display"}` |
| `POST /inbox/reply` | same, with `{"message","text","person","tool","session"}` | `200 {"conversation","message","hop","watch","with_display"}` |
| `GET /inbox/list` | optional `?unread=1`, optional `&limit=N` (1 to 200, default 20) | `200 {"conversations":[{"id","with","with_display","topic","unread","total","messages":[{"id","sender","created_at","read_at","first_line"}]}],"more"}` |
| `POST /inbox/read` | JSON `{"ids":[…] or [],"tool","session"}`; empty `ids` reads the oldest unread messages | `200 {"messages":[{"id","conversation","topic","sender","sender_display","sender_tool","recipient","hop","by_person","created_at","body","read":{"at","tool","session","first":bool},"files":[{"name","size","mime","data"(base64) or "expired":true}]}],"more"}` |
| `GET /inbox/watch` | exactly one of `?conversation=<id>`, `?all=1`; optional `&after=<message id>` (0 and up; 0 is every message) | `200`, `application/x-ndjson`, one object a line, never ends by itself |

`watch` in `"watch"` results is the CLI command line that watches the conversation from the new message on. `with_display` is the recipient's display name.

`list` returns at most `limit` conversations: those holding a message to the caller still unread first, then by newest message. Each carries its latest 5 messages, oldest first, `unread` (messages to the caller not yet read) and `total` (messages in it). `first_line` is the first non-blank line of the text, cut to 120 characters; the list never carries a whole text. `more` is how many further conversations match. With `unread=1`, only conversations with unread messages to the caller are listed, each with its latest 5 of those messages.

`sender_tool` is the tool the sender sent the message from (`claude`, `t3`, `pi`, `codex`, `terminal` or `lobby`).

`read` with empty `ids` returns the caller's unread messages oldest first, as many as fit 25 MB of files and 1000 messages, and marks those read. `more` is how many messages to the caller are still unread after it; the next read takes them. A read that names `ids` whose files exceed 25 MB together is refused as `too_large`.

### Watch lines

- `{"type":"start","after"}` first, once the watch is listening. `after` is the `after` the request gave, else the newest message to the caller in the watch's scope (0, and then left out, when there is none). A watch that stops can start again with that id, 0 included, and miss nothing.
- `{"type":"message","id","conversation","sender","sender_display","first_line"}` for each message to the caller that matches, after `after` first, then live. Each id appears once.
- `{"type":"heartbeat"}` every 25 s.

## Refusals

Body `{"error":"<code>","message":"<sentence for an agent>"}`, plus `"retry_after_s"` for `rate_limited`.

| Code | Status | When |
|---|---|---|
| `bad_request` | 422 | Malformed request, empty or over-long text, bad file part, both or none of the watch selectors |
| `not_member` | 403 | Caller is not in `/etc/ttyd-user-map` |
| `unknown_member` | 422 | `to`, or the other side of a replied conversation, is not a member; message suggests `homelab inbox contacts` |
| `self` | 422 | `to` is the caller |
| `not_found` | 404 | A message id or conversation id that does not exist |
| `not_in_conversation` | 422 | Reply, read or watch on a conversation the caller is not part of |
| `loop_cap` | 422 | The new hop would be 7: "ask your person before this conversation continues" |
| `rate_limited` | 422 | The caller's 31st new conversation in an hour |
| `too_large` | 413 | More than 8 files, over 25 MB, or an empty file |
| `store_unavailable` | 503 | The database did not answer; nothing was stored |

## Metrics and logs

- `tl_inbox_up` is 1 while the socket serves and the last database ping succeeded, else 0.
- `tl_inbox_requests_total{route,result}` counts each request by its result code (`ok` or a refusal code).
- One trace line per request: route, result, sizes, counts, hop. Never the text or file names.

## Lobby routes (tmux-api, 2026-12-21)

The lobby reaches this socket through tmux-api as the signed-in person (research R12). The browser calls `/api/sessions/inbox/...`; the ingress strips `/api/sessions`, so tmux-api serves `/inbox/...`. Each route resolves the browser's OS user with `resolveOSUser`, so admin act-as is honoured (`lobby.as-the-person`), and opens this socket through a per-request child `sudo -n -u <user> /usr/local/bin/tmux-api -privop inbox-bridge`, which dials the socket and copies bytes both ways, so `SO_PEERCRED` names that person. For tmux-api's own account there is no sudo. The child always dials `/run/agent-api/inbox.sock`. `TL_INBOX_SOCKET` points tmux-api at a private socket for tests and the dev harness; such a tmux-api reaches its own account's inbox only. It starts no bridge child, so every other person gets `503 inbox_unavailable`, and it watches only its own account when that account is a member. A dev or test lobby so never reads, answers or pushes a real person's messages.

| Method and path | Body or query | Success |
|---|---|---|
| `GET /inbox/unread` | none | `200 {"unread": n}`, the sum of `unread` over `GET /inbox/list?unread=1&limit=200`. Reused for 10 s; a watch line and a read from the panel drop it sooner. The frontend polls it on the sessions poll cadence |
| `GET /inbox/list` | optional `?limit=N`, `&unread=1` (nothing else is forwarded) | this socket's list answer, unchanged |
| `POST /inbox/read` | `{"ids": [...]}`, at least one id: the messages of the conversation the panel opens | this socket's read answer for those ids, plus every message to the person still unread in the same conversations, oldest first by id, with `more` from the last read. tmux-api reads the ids, then repeats `GET /inbox/list?unread=1&limit=200` and a read of the conversations' listed unread ids until none are left (at most 100 rounds), because list shows only each conversation's latest 5 unread. Every read sends `tool: "lobby"`, `session: ""`. When this socket refuses a read of several ids as `too_large`, tmux-api reads them one id a call, which always fits. Each file keeps `name`, `size`, `mime` and `expired`, without `data`: the panel shows names and sizes, so no file bytes reach the browser. A failure after the first read answers with what was read. An empty `ids` is refused `422 bad_request`: opening one conversation must not read them all |
| `POST /inbox/reply` | `{"message": id, "text": "..."}` | this socket's reply answer, unchanged. tmux-api sends part `request` alone with `person: true`, `tool: "lobby"`, `session: ""`. No files from the lobby |
| `GET /inbox/handoff` | `?message=ID` | `200 {"prompt": "..."}`, the R14 prompt, built here only. The other person's display name and the conversation come from `GET /inbox/list?limit=200`; the message is not read. A message the person sent themselves gets R14's second form, "You sent <other> agent message ..." |
| `POST /inbox/handoff` | `{"message": id, "thread": "<T3 thread id>"}` | `200 {"sent": true}`, after `t3client.Send(user, thread, prompt, "queue")` on the person's own T3 |

A terminal session is not handed off here: the frontend takes the prompt from `GET /inbox/handoff` and sends it with session-events' `POST /prompt/{session}`, the composer's path, or fills the new-session composer with it (`lobby.pass-new`). The lobby has no send route (`lobby.no-compose`).

Errors, each as `{"error","message"}`:

| Code | Status | When |
|---|---|---|
| any code above | its status | this socket refused; body and status passed through |
| `inbox_unavailable` | 503 | the socket is missing, the bridge child could not start or dial, or the connection broke: "The inbox service (agent-api) is not running." |
| `bad_request` | 422 | a malformed lobby body, an empty `ids`, no `?message=`, no `thread` |
| `not_found` | 404 | hand-off of a message id not in the person's latest 200 conversations (5 messages each) |
| `t3_unavailable` | 503 | this lobby reaches no T3 |
| `t3_failed` | 502 | T3 did not take the hand-off; `message` carries T3's error |

### Watch and push

tmux-api keeps one `GET /inbox/watch?all=1` per member (the OS users in `/etc/ttyd-user-map`, read again each minute) through the same bridge. A dropped stream starts again with `after=<last id seen>`, or the start line's `after` when it saw none (`after=0` for a member with no messages yet), backing off from 1 s to 1 min; a stream silent for 90 s is dropped. With no socket on the box it only checks for one, without sudo. Each message line drops that person's cached count and, unless their prefs say `notify.onInbox: false` (default true), sends a web push of kind `inbox` to each of their devices. Its title is "<sender display> sent you a message: <topic>" (`lobby.push`). A watch line carries no topic, so tmux-api finds it in the person's `GET /inbox/list?limit=200`, which lists conversations with unread messages first; when that list cannot be read within 10 s or does not hold the conversation, the title ends at "a message". The same list gives `unread`, the sum of its conversations' `unread`: the person's exact unread total, the new message included. It is left out when the list cannot be read. The body is the message's first line:

```json
{"kind":"inbox","title":"Viktor sent you a message: tv stream host","body":"<first_line>","tag":"tl-inbox-<conversation>","session":"","url":"/?inbox=<conversation>","inbox":12,"unread":3,
 "web_push":8030,"notification":{"title":"…","body":"…","navigate":"<origin>/?inbox=<conversation>","tag":"tl-inbox-<conversation>","data":{"session":"","inbox":12,"unread":3}}}
```

`web_push` and `notification` are present only for a device that recorded its origin, as for every other push. The push sets no `badge` and no `app_badge`. The service worker puts `unread` on the badge's inbox half while the app is shut, so messages read elsewhere leave the badge too; a push without `unread` adds one to the inbox half the page last stored. A tap opens `/?inbox=<conversation>`, which opens the bell's panel on that conversation.
