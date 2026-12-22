# The lobby compacts idle sessions itself

Status: accepted 2026-12-21.

Viktor, 2026-12-21: *"I'd like to optimise cost for emo. He has a lot of long
running sessions that he keeps coming back to. I like what t3 code does -
compact after resuming. Probably after the cache expires."* Later: *"It should
also work for pi too"*, and Codex *"should work the same way as t3 code"*.

A person who comes back to a long Session after its prompt cache expired makes
a **Cold return** (CONTEXT.md). In the 30 days to 2026-12-21, emo made 97 of
them, at a median context of 124k tokens and about $180 at list prices.
**Idle compaction** (CONTEXT.md) compacts a large, quiet Session before its
cache goes cold, so the next return sends a summary.

Requirements and plan:
[specs/003-idle-compaction](../../specs/003-idle-compaction/spec.md).

## What we decided

| Question | Decision |
|---|---|
| Who compacts a Claude Session | The lobby's Claude mod, not Claude Code's built-in. Claude Code 2.1.353 documents `idleCompaction` (default true), but it did not fire through the Agent Pool in two live tries: a 157k-token session idle 65 min, then the same with every idle threshold lowered and idle 16 min. Both returns rewrote the full context (research R1). `compact.built-in-first` stays in the spec: the mod skips its timer when Claude reports a compaction since the last turn, and the lobby can stop compacting once the built-in fires in a lobby Session |
| Where each harness compacts | In the integration that already talks to it (`compact.harnesses`: Claude Code and pi). The mod calls `$.session.compact()` 5 min before the reported `promptCache.expiresAt`, only on a `1h` TTL. The pi extension calls `ctx.compact()` 55 min after a run settles, on any cache lifetime. There is no new service |
| Codex | Deferred until someone uses Codex in the lobby. No lobby Codex session ran in the 30 days to 2026-12-21, so the saving today is close to zero. Codex has no compaction call an integration can make, so the lobby would have to type `/compact` into a live Codex pane. Three review rounds of a tmux-api sweep that did that found it fragile: it depended on reading Codex's menu and draft state off the screen, and a wrong read types into a person's work. The spec lists Codex as out of scope (research R5) |
| Timing | Each delay ends before that harness's cache expires (`compact.before-cache-expires`). Claude follows the expiry Claude reports, so background agents that refresh the cache move the timer. On a 5-minute TTL the mod does not compact, or it would compact after every pause. pi has no expiry to read, so it compacts 55 min after a settle. pi's compaction never reads the prompt cache: pi 1.11 sends the summary request with `cacheRetention: "none"` and the conversation as text, so it costs the same on a warm or a cold cache (research R4). So pi compacts on any cache lifetime (`compact.uncached-any-ttl`). The 55 min still matters on pi's 1h cache, which the devvm's Agent Pool entry turns on (infra `04165650`): a return within the hour reads the cache, which costs less than a compaction |
| Background work | Claude: `session.state` is busy while a background agent runs, and the turn end's `classic.Stop` lists background shells and Monitors, which leave `session.state` idle. pi reports the session idle while a pi-subagents background run goes on, so the extension follows `subagent:async-started` and `subagent:async-complete` on `pi.events` and skips as `busy` while a run of the session is out (`compact.idle-means-quiet`) |
| Configuration | Three `TL_*` keys in `/etc/terminal-lobby.local.conf`, read by session-events only (research R6, `compact.off-switch`). `TL_IDLE_COMPACT` is on unless it is `off`, `false`, `0` or `no`. `TL_IDLE_COMPACT_MIN_TOKENS` defaults to 100000. `TL_PI_IDLE_COMPACT_AFTER` defaults to 55m. Neither harness process reads machine files, so session-events hands the mod `idleCompact: {enabled, minTokens}` in its hello reply and the pi extension `idleCompact: {enabled, minTokens, afterMs}` in the `POST /hooks/pi-usage` reply. A reply without the key means off, so an older session-events never turns the feature on. When the pi timer fires, the extension posts its unchanged totals again with `settingOnly: true` to read the current setting. session-events answers it and records no reading, so the spend row's last activity stays at the session's last turn |
| Logging | Three TLEVENT names in the closed catalog (research R7, `compact.logs-each-run`): `session.idle_compacted`, `session.idle_compact_skipped` and `session.idle_compact_failed`, with `tl.session`, `tl.harness` (`claude` or `pi`), `tl.tokens` (context before, 0 when unknown) and `tl.reason`. The mod sends an `idle_compact` event on its existing event queue, and the pi extension posts `POST /hooks/pi-idle-compact`. session-events emits for both |
| Reasons | A skip reason comes from a closed list: `below-threshold`, `busy`, `already-compacted`, `short-ttl`, `cache-cold` and `vetoed`. session-events logs any other skip reason as `other`. A failure's reason is the error text on one line, at most 200 runes |

## Consequences

- A Session nobody returns to is still compacted once, at about $0.30 to
  $0.60. The spec accepts that.
- A skip is logged when a timer fired and was declined. A timer that a new
  turn cleared logs nothing. The mod logs `short-ttl` at most once per module
  load, because a 5-minute install would otherwise log a skip after every
  turn. pi never logs `short-ttl`.
- The mod marks its own compaction on the `compacting` level with
  `idleCompacting: true`, and session-events then leaves `@claude_state` at
  `done` (`compact.silent`), so tmux-api pushes nothing and the sidebar shows
  nothing. A person's `/compact` and Claude's auto-compaction carry no flag
  and read `running` as before. A first draft guessed from quiet time (45
  minutes since the last prompt or turn end) instead; review showed that a
  turn ending late, such as a permission denied 20 minutes after its request,
  made the guess wrong and sent a stray "finished" push.
- A Claude hot reload starts idle and arms no timer until the next turn ends.
  That matches the spec's edge case: the idle clock restarts with the
  harness's next model request.
- When pi's own compaction fails, pi prints a "Compaction failed" line in its
  TUI. While pi compacts it binds Esc to stop the compaction, and a person who
  presses Esc sees a "Compaction cancelled" line, which the extension logs as
  a failure. An extension cannot hide either line. They are accepted as the
  only visible signs other than the compaction marker (`compact.silent`).
- A Claude turn can end without a Stop: Esc, a denied permission or a rewind
  raises Interrupt, and an API error raises StopFailure. The mod treats both
  as a turn end and arms its timer, so an interrupted session still compacts.
  Neither event lists background work, and Claude Code reports a Session as
  idle while a background shell or Monitor runs. So a background shell or
  Monitor started in a turn that then ends by Interrupt or StopFailure is not
  seen, and the Session can be compacted while it runs. The spec states this
  as a known gap; the shell or Monitor keeps running, and its result arrives
  after the summary.
- The query for the outcomes is
  `{job="devvm-journal"} |= "TLEVENT" |= "idle_compact"`. Measuring the saving
  is out of scope; these records make it possible later.
