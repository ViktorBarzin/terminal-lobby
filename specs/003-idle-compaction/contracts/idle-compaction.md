# Contracts: Idle compaction

## Machine configuration (`/etc/terminal-lobby.local.conf`)

session-events reads these keys through the systemd EnvironmentFile.

| Key | Default | Read by | Meaning |
|---|---|---|---|
| `TL_IDLE_COMPACT` | `on` | session-events | `off`, `false`, `0` or `no`, in any case and with spaces trimmed, turns idle compaction off for every Session (`compact.off-switch`). Every other value, unset included, is on. |
| `TL_IDLE_COMPACT_MIN_TOKENS` | `100000` | session-events | Smallest context that is compacted. Must be a positive decimal integer; any other value keeps the default and logs one line. |
| `TL_PI_IDLE_COMPACT_AFTER` | `55m` | session-events | pi compaction delay, passed to the extension in the reply below. Must be a positive Go duration; otherwise the default stands and one line is logged. |

Claude has no key. The mod fires 5 min before `promptCache.expiresAt` (`IDLE_COMPACT_MARGIN_MS = 300_000`), and only when the TTL is `1h`.

## pi's cache lifetime and background runs

The pi extension arms its timer whatever `PI_CACHE_RETENTION` says. pi's compaction sends its summary request with `cacheRetention: "none"` and the conversation as text, so it costs the same on a warm or a cold cache (`compact.uncached-any-ttl`, research R4).

pi reports a session idle while a pi-subagents background run goes on. The extension listens on `pi.events` for `subagent:async-started` (`id`, `sessionId`) and `subagent:async-complete` (`runId`, or `id`). It keeps the runs still out on `globalThis`, because a run outlives a `/reload` and pi loads the module again for each runtime. When the timer fires and a run of this session is still out, the outcome is `skipped` with reason `busy`. pi-subagents names a run's session by the session file, or by the session id when there is no file; a run with no session counts for every session. A run whose complete event never comes keeps its session busy until pi exits, so the error is a skipped compaction, never one during background work.

## session-events replies

- **Mod hello reply** (`POST /mod/v1/hello`): `{"token": "...", "history": bool, "idleCompact": {"enabled": bool, "minTokens": number}}`. A reply without `idleCompact`, or with malformed fields, means off, so an older session-events never turns the feature on. The T3 hello reply, `{"t3": true}`, does not change.
- **pi usage-post reply** (`POST /hooks/pi-usage`): now 200 with `{"idleCompact": {"enabled": bool, "minTokens": number, "afterMs": number}}`, where it was 204 with no body. `afterMs` is `TL_PI_IDLE_COMPACT_AFTER` in milliseconds. The error paths do not change. No body, a 204, or a malformed body means off.
- **pi setting read**: when the idle timer fires, the extension posts the same body again with `"settingOnly": true` if its totals have not moved since its last post. session-events validates it like any usage post, answers with the same reply, and records no reading, so the spend row's last activity stays at the session's last turn. Totals that moved are posted without the flag and recorded. An older session-events ignores the field and records the reading again.

## Outcome events (mod and pi to session-events)

One message per idle-compaction outcome, on the channel each integration already uses. `tokens` is the context size before compaction, or 0 when unknown.

**Claude mod**: a `ModEvent` on the existing `POST /mod/v1/events` queue, mod 0.9.0. The mod wire's `type` field names it. There is no harness field: the channel says it is claude. The golden is `testdata/mod-wire/idle_compact.json`:

```json
{"type":"idle_compact","t":1790900000000,"outcome":"skipped","tokens":152000,"reason":"below-threshold"}
```

session-events logs it and does not feed it to the session's log or state. It is handled for a Claude that does not hold its session too, and an event no newer than the last one logged on that connection, from a resent batch, is logged once.

The mod's compaction itself sends the `compacting` level that a person's `/compact` does, with `idleCompacting: true` added while the compaction is the mod's own idle compaction (the timer's `$.session.compact()`, trigger `plugin`). session-events leaves `@claude_state` alone for that level (`compact.silent`), because a `running` to `done` pair would make tmux-api push the last turn's reply again and show the session working in the sidebar. Every other compacting level, a person's `/compact` or Claude's own auto-compaction, reads `running` as before. A mod older than 0.9.0 never sends the flag.

**pi extension**: `POST /hooks/pi-idle-compact`, loopback only and behind `peerOwnsClaim`, answered 204:

```json
{"user":"<os user>","tmux_session":"<name>","sessionId":"<pi id>","outcome":"compacted"|"skipped"|"failed","tokens":64000,"reason":"<omitted when compacted>"}
```

The body is bounded as the usage post is. A bad `user`, `tmux_session`, `sessionId`, an unknown `outcome` or negative `tokens` is answered 400. The extension's URL comes from `TL_PI_IDLE_COMPACT_ENDPOINT`, default `http://localhost:7685/hooks/pi-idle-compact`, a test override that production never sets.

## Reasons

| Outcome | `reason` |
|---|---|
| `compacted` | none |
| `skipped` | one of `below-threshold`, `busy`, `already-compacted`, `short-ttl`, `cache-cold`, `vetoed`. session-events logs any other value as `other` |
| `failed` | the error text. session-events replaces line breaks with spaces and keeps at most 200 runes |

Which harness sends which skip:

- claude: `below-threshold`, `busy`, `already-compacted`, `cache-cold`, `vetoed`, and `short-ttl` at most once per module load.
- pi: `below-threshold`, `busy` (pi not idle, messages queued, or a background run of this session still out), and `already-compacted`.

`short-ttl` departs from data-model.md's "skipped (logged)" transition: on a 5-minute install a skip after every turn would flood the journal, so the mod logs it once per module load.

A failed pi compaction also shows pi's own "Compaction failed" line in the TUI. While pi compacts, it binds Esc to stop the compaction. A person who presses Esc then sees pi's "Compaction cancelled" line, and the extension posts `failed` with reason `Compaction cancelled`. pi draws both lines, and an extension cannot hide them (`compact.silent`).

session-events drops an outcome other than `compacted`, `skipped` or `failed` and logs one line.

## TLEVENT records (`telemetry/events.go`)

The user is the record's OS user. These are not Product events.

| Name | Attributes |
|---|---|
| `session.idle_compacted` | `tl.session` (tmux session name), `tl.harness` (`claude` or `pi`), `tl.tokens` |
| `session.idle_compact_skipped` | the same, plus `tl.reason` |
| `session.idle_compact_failed` | the same, plus `tl.reason` |

session-events emits them.

Query: `{job="devvm-journal"} |= "TLEVENT" |= "idle_compact"`.

When the feature is off there is no timer and no event. A timer cleared by a new turn logs nothing. A skip is logged once per quiet spell, only when a timer fired and was declined.
