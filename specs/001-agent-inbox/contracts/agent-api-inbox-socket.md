# Contract: agent-api inbox socket

- Path: `/run/agent-api/inbox.sock`, mode `0666`, directory `0755` (systemd `RuntimeDirectory=agent-api`).
- Protocol: HTTP/1.1 over the Unix socket.
- Identity: `SO_PEERCRED` uid of the connection, mapped to an OS user. A uid that is not a member gets `403`.

## GET /inbox/contacts

`200 [{ "user": "...", "display": "..." }]`

## POST /inbox/send

`multipart/form-data`. Part `request` (JSON) holds the send request from [data-model.md](../data-model.md), and one part per file holds the bytes.

| Outcome | Status | Body |
|---|---|---|
| delivered | `200` | `{ "status": "delivered", "thread": "<user>/<thread id>" }` |
| refused by a rule | `422` | `{ "status": "refused", "reason": "...", "message": "..." }`; `rate_limited` adds `retry_after_s` |
| outcome unknown: the message post timed out | `202` | `{ "status": "maybe_delivered", ... }`; do not resend blindly |
| caller is not a member | `403` | refusal |
| target waits for approval and the reply has files | `409` | `reason: busy_no_files` |
| recipient T3 does not answer the first call | `503` | `reason: offline` (and only this cause) |
| recipient T3 answered but refused or timed out a later step | `502` | `reason: delivery_failed` |
| body over 25 MB + 1 MB of overhead | `413` | `reason: too_large` |

## Order of checks on a send

1. Peer is a member, and `thread` exists on the sender's own T3 (`send.from-t3-thread-only`).
2. `new`: `to` is a member and not the sender (`send.no-self`), and the rate window has room (`rate.new-conversations`).
3. `reply`: the token's MAC is valid and its recipient is the caller (`reply.from-any-own-thread`). The target is the token's reply address.
4. Hop from the sending thread is ≤ 6 (`loop.cap-six`).
5. The recipient's T3 answers (`send.fail-fast-offline`).
6. `new`: refuse with `supervised_no_new` if the sending thread is Supervised. Reuse or create the recipient's `~/code` project, launch a thread titled `<display>: <topic>` with `runtimeMode: approval-required`, and put it in the recipient's T3 thread group "Inbox" (`t3_thread_group`; a failure here never fails the delivery). `reply`: the target thread exists (`reply.dead-thread-fails`).
7. Upload the attachments, then send the header and text with `mode: auto`.
8. `reply` from a thread other than the token's first-delivered Inbox thread: archive that Inbox thread if it is idle (`inbox.archives-after-takeover`). A failure here is logged and never fails the reply.

## Observability

- `tl_inbox_sends_total{kind,result}` on agent-api's `/metrics`.
- One trace line per send: sender, recipient, kind, result, hop and size, never the text.
