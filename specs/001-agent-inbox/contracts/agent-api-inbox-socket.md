# Contract: agent-api inbox socket

HTTP/1.1 over the Unix socket `/run/agent-api/inbox.sock` (mode 0666, in a 0755 runtime directory). The socket exists only when `TL_INBOX_DATABASE_URL` is set and the database answered at start. The caller is the connection's `SO_PEERCRED` uid, mapped to an OS user. No route takes a sender, reader or caller field. A caller that is not a member gets `403 not_member` on every route.

Every request that records who acted carries `tool` (`claude`, `t3`, `pi`, `codex`, `terminal`) and `session` (string, may be empty), as the CLI resolves them (research R4).

## Routes

| Method and path | Body or query | Success |
|---|---|---|
| `GET /inbox/contacts` | none | `200 [{"user","display"}]`, every member but the caller |
| `POST /inbox/send` | `multipart/form-data`: part `request` JSON `{"to","text","person","tool","session"}`, up to 8 parts `file` (filename = base name) | `200 {"conversation","message","hop","watch"}` |
| `POST /inbox/reply` | same, with `{"message","text","person","tool","session"}` | `200 {"conversation","message","hop","watch"}` |
| `GET /inbox/list` | `?unread=1` optional | `200 {"conversations":[{"id","with","with_display","topic","messages":[{"id","sender","created_at","read_at","first_line"}]}]}`, unread first |
| `POST /inbox/read` | JSON `{"ids":[…] or [],"tool","session"}`; empty `ids` reads every unread message | `200 {"messages":[{"id","conversation","topic","sender","sender_display","recipient","hop","by_person","created_at","body","read":{"at","tool","session","first":bool},"files":[{"name","size","mime","data"(base64) or "expired":true}]}]}` |
| `GET /inbox/notice` | none | `200 {"unread":n,"from":[{"user","display","topic","count","conversation"}]}` |
| `GET /inbox/watch` | exactly one of `?conversation=<id>`, `?all=1`, `?session=<id>`; optional `&after=<message id>` | `200`, `application/x-ndjson`, one object a line, never ends by itself |

`watch` in `"watch"` results is the CLI command line that watches the conversation from the new message on.

### Watch lines

- `{"type":"message","id","conversation","sender","sender_display","first_line"}` for each message to the caller that matches, after `after` first, then live. Each id appears once.
- `{"type":"heartbeat"}` every 25 s.
- `session=<id>` matches messages to the caller in conversations where some message from the caller has `sender_session = <id>`.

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
