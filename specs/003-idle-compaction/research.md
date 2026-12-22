# Research: Idle compaction

All facts measured on the devvm on 2026-12-21 unless dated otherwise.

## R1. Claude Code's built-in idle compaction

- **Decision**: The lobby compacts Claude sessions itself, through the Claude mod. `compact.built-in-first` stays in the spec. It holds again once the built-in fires in a lobby session.
- **Rationale**: Claude Code 2.1.353 documents `idleCompaction` (default true), but it did not fire through the Agent Pool in two live tries:
  - Try 1: a forked 157k-token session, 1h cache, idle 65 min, then one message. Result: a full rewrite of 141k tokens, and no idle or precompute lines in `--debug-file`.
  - Try 2: the same, with `CLAUDE_CODE_IDLE_THRESHOLD_MINUTES=10`, `CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS=100000`, `CLAUDE_CODE_IDLE_TOKEN_THRESHOLD=100000`, and `idleCompaction` and `precomputeCompactionEnabled` set to true. Result: 16 min idle and nothing.
  - The gate is compiled bytecode. Over 30 days, emo's 94 compactions were all `auto`, at about 200k tokens.
- **Alternatives considered**: a third try without the Pool. Rejected, because every lobby user is on the Pool, so a pass off it would not change the design.

## R2. How the mod compacts a Claude session

- **Decision**: Call `$.session.compact()` (plugin API, `claude-code.d.ts:4084-4096`). It is the same call `/compact` makes, and it rejects while a turn runs.
- **Rationale**: Compared with `$.command.run("/compact")`, it returns a promise to log, and it refuses on its own to run mid-turn.
- **Alternatives considered**:
  - `$.command.run("/compact")`. It is queued until idle and gives no result.
  - Typing `/compact` with tmux. That is a race with the person's typing.

## R3. When a Claude session counts as idle, and when its cache expires

- **Decision**: Wait for the main turn to end, then for `session.state` with `status: 'idle'` and no `waitingFor`. Then read `$.session.usage()`:
  - A main turn ends with `classic.Stop`, `classic.Interrupt` or a main-thread `classic.StopFailure`. The Stop's `background_tasks` list says whether the turn left a background shell, Monitor, agent or workflow running. While the last Stop listed any, the session stays busy.
  - `context.tokens` gives the context size.
  - `promptCache.expiresAt` and `ttl` give the expiry.
  - The mod arms one `$.clock.after` timer for `expiresAt - 5 min`.
  - It compacts only when the TTL is `1h`.
  - A main-loop `turn.start`, or a state other than idle, cancels the timer. A `turn.start` that carries an `agentId` is a subagent's or a fork's loop, the mod's own summarizer among them, and leaves the timer alone.
- **Rationale**:
  - `session.state` is busy while "a turn or a background agent runs". It stays idle while a background shell or a Monitor runs. The Stop's `background_tasks` is the one signal for those, so the mod needs both.
  - `expiresAt` moves with every request, subagents and background agents included. So the timer always tracks the real expiry.
  - With a 5-minute TTL, "5 min before expiry" is the turn's own end. Compacting then would compact after every pause. So the rule is off on 5-minute installs.
- **Alternatives considered**:
  - A fixed 55 min after `turn.complete`. Rejected, because it ignores requests from background agents that refresh the cache.
  - `turn_end` usage. Rejected, because it is the turn's summed usage, not the context size.

## R4. pi

- **Decision**:
  - Arm a timer in `agent_settled` for 55 min. `TL_PI_IDLE_COMPACT_AFTER` overrides the delay.
  - Clear the timer on `agent_start`, `input`, `ui_prompt_start`, `session_compact` and `session_shutdown`.
  - When it fires, compact with `ctx.compact()` only if all of these hold: `ctx.isIdle()`, no queued messages, no pi-subagents background run of this session still out, `ctx.getContextUsage().tokens >= 100000`, and no compaction since the last turn.
  - Arm whatever pi's cache lifetime is.
  - Run only in lobby sessions, using the existing `lobby(ctx)` gate.
- **Rationale**:
  - pi queues input typed during a compaction (`interactive-mode.js:2889-2898`), which satisfies `compact.keeps-the-message`.
  - pi's compaction never reads the session's prompt cache. In pi 1.11.0, `completeSummarization` (`dist/core/compaction/compaction.js:480-486`) sets `cacheRetention: "none"`, and the summary request sends the conversation as text in one user message under its own system prompt. So the request prefix never matches the session's cached prefix, and a compaction costs the same uncached input on a warm or a cold cache. A gate on `PI_CACHE_RETENTION` would turn the feature off on the 5-minute cache with no cost benefit (`compact.uncached-any-ttl`).
  - The 55-min delay still matters on the 1h cache: a return within the hour reads the cache at a tenth of the input price, which is cheaper than any compaction.
  - pi reports the session idle while a pi-subagents background run goes on. pi-subagents 0.91.0 emits `subagent:async-started` (with `id` and `sessionId`) and `subagent:async-complete` (with `runId`) on `pi.events`. The extension keeps the runs still out, per pi process, and skips as `busy` while one of this session's runs is out. Without that, a run's result can start a turn while `compact()` still summarizes, because pi 1.11 `_startRun` does not check for a running compaction.
  - Reading the current setting when the timer fires reuses the usage post. The totals have not moved since the settle, so the post carries `settingOnly: true` and session-events records nothing. Recording it would move the spend row's last activity 55 min past the last turn.
- **Alternatives considered**: reading pi's cache expiry. pi exposes none to extensions.

## R5. Codex: deferred

- **Decision**: Codex is out of scope. It comes back when someone uses Codex in the lobby.
- **Rationale**:
  - No lobby Codex Session ran in the 30 days to 2026-12-21, so the saving today is close to zero.
  - Codex has no idle compaction and no hook or call that can compact. The lobby would have to type `/compact` into a live Codex pane.
  - A tmux-api sweep that did that was built and went through three review rounds, which found typing into a live Codex pane fragile. The sweep depended on reading Codex's menu and draft state off the screen, and reading another user's rollout needed `tmux run-shell` as the pane's owner. Viktor deferred it on 2026-12-22.
- **Alternatives considered**:
  - The sweep above. Rejected as fragile for a harness nobody uses in the lobby today.
  - The `codex queue` CLI. Untested, and it may send `/compact` to the model as text.
  - The app-server `thread/compact/start`. The TUI owns that connection.

## R6. Off switch and configuration

- **Decision**: Set `TL_IDLE_COMPACT=off` in `/etc/terminal-lobby.local.conf`. It defaults to on.
  - session-events returns it in the mod's hello reply and in the reply to pi's existing usage post.
  - The mod and the pi extension do nothing until a reply says on.
- **Rationale**: every Go service already loads `/etc/terminal-lobby.conf` and `.local.conf` (`devvm/*.service`), and `TL_CALLER_SUSPEND_AFTER` is the precedent. Neither harness process reads machine files today.
- **Alternatives considered**: a file read by each harness process. It adds a second configuration channel.

## R7. Logging

- **Decision**: Add three TLEVENT names to the closed catalog in `telemetry/events.go`: `session.idle_compacted`, `session.idle_compact_skipped` and `session.idle_compact_failed`.
  - Fields: harness (`claude` or `pi`), tokens before, reason.
  - The mod and the pi extension send one wire event per outcome to session-events, which emits it.
- **Rationale**: journald TLEVENT lines already reach Loki (`{job="devvm-journal"} |= "TLEVENT"`). `session.suspended` is the precedent.

## R8. Scope edges

- **Agent-api conversations** are interactive Claudes in tmux, so the mod runs there and compacts them by the same rule. They make cold returns too, and nothing in the spec excludes them.
- **T3 Claude and pi threads** are skipped by the existing gates. The mod needs `isInteractive` and `TMUX_PANE`. pi needs TUI mode and a pane.
- **Pool slots** have no conversation, so they never reach 100k tokens. **Suspended sessions** have no harness process.
