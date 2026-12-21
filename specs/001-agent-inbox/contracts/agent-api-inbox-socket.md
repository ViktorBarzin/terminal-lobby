# Contract: agent-api inbox socket

HTTP/1.1 over the Unix socket `/run/agent-api/inbox.sock` (mode 0666, in a 0755 runtime directory). The socket exists only when `TL_INBOX_DATABASE_URL` is set and the database answered at start. The caller is the connection's `SO_PEERCRED` uid, mapped to an OS user. No route takes a sender, reader or caller field. A caller that is not a member gets `403 not_member` on every route.

Every request that records who acted carries `tool` (`claude`, `t3`, `pi`, `codex`, `terminal`) and `session` (string, may be empty), as the CLI resolves them (research R4).

## Routes

| Method and path | Body or query | Success |
|---|---|---|
| `GET /inbox/contacts` | none | `200 [{"user","display"}]`, every member but the caller |
| `POST /inbox/send` | `multipart/form-data`: part `request` JSON `{"to","text","person","tool","session"}`, up to 8 parts `file` (filename = base name) | `200 {"conversation","message","hop","watch","with_display"}` |
| `POST /inbox/reply` | same, with `{"message","text","person","tool","session"}` | `200 {"conversation","message","hop","watch","with_display"}` |
| `GET /inbox/list` | optional `?unread=1`, optional `&limit=N` (1 to 200, default 20) | `200 {"conversations":[{"id","with","with_display","topic","unread","total","messages":[{"id","sender","created_at","read_at","first_line"}]}],"more"}` |
| `POST /inbox/read` | JSON `{"ids":[…] or [],"tool","session"}`; empty `ids` reads the oldest unread messages | `200 {"messages":[{"id","conversation","topic","sender","sender_display","recipient","hop","by_person","created_at","body","read":{"at","tool","session","first":bool},"files":[{"name","size","mime","data"(base64) or "expired":true}]}],"more"}` |
| `GET /inbox/watch` | exactly one of `?conversation=<id>`, `?all=1`; optional `&after=<message id>` | `200`, `application/x-ndjson`, one object a line, never ends by itself |

`watch` in `"watch"` results is the CLI command line that watches the conversation from the new message on. `with_display` is the recipient's display name.

`list` returns at most `limit` conversations: those holding a message to the caller still unread first, then by newest message. Each carries its latest 5 messages, oldest first, `unread` (messages to the caller not yet read) and `total` (messages in it). `first_line` is the first non-blank line of the text, cut to 120 characters; the list never carries a whole text. `more` is how many further conversations match. With `unread=1`, only conversations with unread messages to the caller are listed, each with its latest 5 of those messages.

`read` with empty `ids` returns the caller's unread messages oldest first, as many as fit 25 MB of files and 1000 messages, and marks those read. `more` is how many messages to the caller are still unread after it; the next read takes them. A read that names `ids` whose files exceed 25 MB together is refused as `too_large`.

### Watch lines

- `{"type":"start","after"}` first, once the watch is listening. `after` is the `after` the request gave, else the newest message to the caller in the watch's scope (0, and then left out, when there is none). A watch that stops can start again with that id and miss nothing.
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

The lobby reaches this socket through tmux-api as the signed-in person (research R12). tmux-api adds, under `/api/sessions/inbox/`: `GET list`, `POST read` (`tool: "lobby"`), `POST reply` (`person: true`, `tool: "lobby"`), `GET unread` (the count), and `POST handoff` with `{"message": id, "session": name}` or `{"message": id, "thread": t3 id}`, which sends the R14 prompt. Each passes this socket's answer and status through unchanged, except `handoff`, which answers `{"sent": true}` or the prompt route's error.
