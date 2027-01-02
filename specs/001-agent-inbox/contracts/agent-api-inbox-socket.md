# Contract: the lobby's routes onto the inbox socket

**Changed**: 2027-01-02. The inbox socket is no longer agent-api's. It is served by the agent-inbox service at `/run/agent-inbox/inbox.sock`, and its contract is viktor/agent-inbox [`specs/001-agent-inbox/contracts/inbox-socket.md`](https://forgejo.viktorbarzin.me/viktor/agent-inbox/src/branch/master/specs/001-agent-inbox/contracts/inbox-socket.md) (ADR-0001 there). This file keeps only the routes tmux-api serves to the lobby, which are clients of that contract. "This socket" below means agent-inbox's.

tmux-api uses these routes of that contract, with the shapes it gives: `GET /inbox/list` (`unread=1`, `limit`), `POST /inbox/read` (`ids`, `tool`, `session`), `POST /inbox/reply` (part `request` with `message`, `text`, `person`, `tool`, `session`) and `GET /inbox/watch?all=1` with `after`. It uses none of `?deliver=1`, `POST /inbox/delivered` or `/inbox/settings`: delivery into T3 and the "Agents answer new conversations" switch belong to agent-inbox and each member's `homelab inbox deliver`.

## Lobby routes (tmux-api, 2026-12-21)

The lobby reaches this socket through tmux-api as the signed-in person (research R12). The browser calls `/api/sessions/inbox/...`; the ingress strips `/api/sessions`, so tmux-api serves `/inbox/...`. Each route resolves the browser's OS user with `resolveOSUser`, so admin act-as is honoured (`lobby.as-the-person`), and opens this socket through a per-request child `sudo -n -u <user> /usr/local/bin/tmux-api -privop inbox-bridge`, which dials the socket and copies bytes both ways, so `SO_PEERCRED` names that person. For tmux-api's own account there is no sudo. The child always dials `/run/agent-inbox/inbox.sock`. `TL_INBOX_SOCKET` points tmux-api at a private socket for tests and the dev harness; such a tmux-api reaches its own account's inbox only. It starts no bridge child, so every other person gets `503 inbox_unavailable`, and it watches only its own account when that account is a member. A dev or test lobby so never reads, answers or pushes a real person's messages.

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
| `inbox_unavailable` | 503 | the socket is missing, the bridge child could not start or dial, or the connection broke: "The inbox service (agent-inbox) is not running." |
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
