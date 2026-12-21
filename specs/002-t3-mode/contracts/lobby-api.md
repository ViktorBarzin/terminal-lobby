# Contract: lobby side

## Session list (`GET /sessions`, tmux-api)

T3 rows keep today's shape (alias `t3_<12 base32>`, `origin: user`, project from the layout). Two fields are added to a T3 row:

| Field | Type | Meaning |
|---|---|---|
| `t3.url` | string | The deep link `https://<t3 host>/<environmentId>/<threadId>` that the T3 mode frames. Present only for the row's owner (`mode.owner-only`). |
| `t3.stale` | bool | True while the owner's T3 did not answer the last poll and the row shows its last known state (`list.kept-while-t3-down`). |

Membership follows the T3 list ([data-model.md](../data-model.md)), not T3's `settled` flag.

## Close (`DELETE /sessions/{alias}` for a T3 alias)

1. Archive the thread in T3 (`t3_thread_organize`, as today).
2. On success, remove the entry from the T3 list and the alias from the layout.
3. If T3 refuses, keep the entry and return the error. The row stays.

The frontend confirmation names the thread title (`mode.row-names-thread`).

## Links (`POST /links`)

The body may name a T3 alias in place of a tmux session. A T3 link is refused with `409 no-transcript` until a mod hello has mapped the thread to a transcript. The other link routes (`/link/redeem`, `/link/transcript`, `/link/result`, images) are unchanged.

## Mod hello (claude-mod to the lobby)

The hello gains one optional field:

| Field | Type | Meaning |
|---|---|---|
| `t3Thread` | string | The value of `T3CODE_THREAD_ID` in the Claude process's environment, when T3 started it |

With `t3Thread` set, the receiver records `(user, t3Thread) -> transcript`. The mod sends the hello for T3-started Claude processes as well as tmux ones. A T3-started process has no tmux pane, so the tmux-only fields are empty.

## Frontend

- `ViewMode = "text" | "terminal" | "t3"`. `"t3"` is the only mode for a T3 row and is never offered for a tmux row (`mode.t3-for-t3-rows-only`).
- Selecting a T3 row sets the single T3 iframe's `src` to the row's `t3.url` (`mode.in-pane`, `mode.follows-selection`). It never calls `window.open`.
- The iframe has `allow="publickey-credentials-get; clipboard-read; clipboard-write"`.
- The pane header offers "Open in new tab" and "Open in T3 app" (`mode.open-elsewhere`).
- If the frame does not load within 10 s, or fires `error`, the pane covers it with "T3 is not answering" and Retry (`mode.unreachable`). Each such failed open counts in `tl_t3_open_failures_total{user,cause}` with cause `timeout` or `error` (`observe.t3-open-failures`).
- A `t3.stale` row means tmux-api's MCP poll failed, which a busy T3 also causes while its web page works. The pane shows a note with Retry above the frame, never covers or reloads it, and counts nothing; `T3LobbyCallsFailing` covers failed polls.
