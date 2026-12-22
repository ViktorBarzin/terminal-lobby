# Implementation Plan: Idle compaction

**Branch**: `t3/compact-after-cache-expiry` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/003-idle-compaction/spec.md`

## Summary

A large lobby Session that goes quiet is compacted shortly before its prompt cache expires, so a person who returns later sends a summary, not the whole conversation. Claude Code's own idle compaction does not fire through the Agent Pool (research R1). So the lobby does it in each harness's own integration:

- the Claude mod calls `$.session.compact()` 5 min before the reported cache expiry;
- the pi extension calls `ctx.compact()` 55 min after a run settles, whatever pi's cache lifetime, because pi's compaction never reads the cache (research R4).

The 1h cache lifetime that this timing needs (`cache.one-hour`) is already live through infra `04165650`. Codex is out of scope (spec, Out of scope; research R5).

## Technical Context

**Language/Version**: TypeScript on Claude Code's mod runtime (claude-mod, no Node APIs in `hooks/`), plain JavaScript for the pi extension (Node 24), Go 1.24 for session-events and telemetry

**Primary Dependencies**: Claude Code ≥ 2.1.353 plugin API (`$.session.compact`, `$.session.usage`, `session.state`, `$.clock`); pi 1.11 extension API (`ctx.compact`, `ctx.getContextUsage`, `pi.events`); pi-subagents 0.91 events `subagent:async-started` and `subagent:async-complete`; sessionio

**Storage**: none; state lives in memory per harness process

**Testing**: `node --test` for claude-mod `hooks/lib`, vitest for `frontend-v2/test/pi-extension.test.ts`, Go table tests with `-race` for session-events, sessionio and telemetry

**Target Platform**: Linux devvm, Debian package

**Project Type**: multi-service lobby: Go services plus in-harness plugins

**Performance Goals**: one extra usage post per pi quiet spell, marked `settingOnly` so it records no reading

**Constraints**: never compact during a turn, background work or a pending question; nothing is shown to the person, except pi's own "Compaction failed" line when a pi compaction fails and its "Compaction cancelled" line when the person presses Esc during one

**Scale/Scope**: about 5 users and tens of Sessions

## Constitution Check

| Principle | Status |
|---|---|
| Every request runs as its own OS user | Pass. The mod and the pi extension run inside the user's harness, and session-events checks each post's user against the caller's peer credentials. |
| Runnable by anyone | Pass. The configuration is `TL_*` keys with defaults. Claude's timing follows the cache expiry Claude reports and turns off on a 5-minute cache, so an install without the 1h cache never compacts after every pause. pi compacts 55 min after a settle on any cache, because its compaction costs the same either way. |
| The box installs a versioned package | Pass. Ships in the terminal-lobby package. The mod bumps `MOD_VERSION` and `plugin.json`. |
| The lobby lists every session | Not affected |
| Shared rules live in one Go module | Pass. The mod wire's `idle_compact` event type lives in sessionio beside the other mod events. |
| Test first | Pass. Each unit below starts with a failing test that names its requirement ID. |

Re-checked after design: no violations.

## Design

| Unit | Where | Requirement IDs |
|---|---|---|
| Idle-compaction decision (pure) | `claude-mod/hooks/lib/idlecompact.ts` | `compact.when-idle-and-large`, `compact.before-cache-expires`, `compact.once-per-quiet-spell`, `compact.idle-means-quiet` |
| Mod wiring | `claude-mod/hooks/register.ts`, listening to `session.state`, the main loop's `turn.start`, `session.compact`, and the turn ends `classic.Stop` (with its `background_tasks` list), `classic.Interrupt` and main-thread `classic.StopFailure`, with `$.clock.after` and `$.session.compact()` | `compact.harnesses`, `compact.silent`, `compact.idle-means-quiet`, `compact.keeps-the-message` (Claude queues input during `/compact`) |
| pi wiring | `devvm/pi-extension.js`; arms on any cache lifetime, and follows pi-subagents' background runs on `pi.events` to skip as `busy` while one is out | the mod's IDs, `compact.uncached-any-ttl` |
| Switch and settings | session-events hello and pi-usage replies; the pi timer's `settingOnly` re-read records no reading | `compact.off-switch` |
| Events | `telemetry/events.go`, three TLEVENT names; session-events emits for the mod and pi | `compact.logs-each-run` |
| Built-in first | the mod skips its own timer when `session.compact` already reported a compaction since the turn | `compact.built-in-first` |
| Cache lifetime | done in infra `04165650` | `cache.one-hour` |
| Scope guards | the existing mod gate (interactive, `TMUX_PANE`), pi `lobby(ctx)` | `compact.skips-others` |

Details: [research.md](research.md), [data-model.md](data-model.md), [contracts/idle-compaction.md](contracts/idle-compaction.md), [quickstart.md](quickstart.md).

## Project Structure

### Documentation (this feature)

```text
specs/003-idle-compaction/
├── spec.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/idle-compaction.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
claude-mod/hooks/lib/idlecompact.ts     # new: pure decision
claude-mod/hooks/register.ts            # timer, compact call, outcome event
claude-mod/test/idlecompact.test.ts     # new
devvm/pi-extension.js                   # timer, compact call, outcome post
frontend-v2/test/pi-extension.test.ts   # extended
session-events/                         # hello/pi-usage replies, outcome -> TLEVENT
sessionio/modsource.go                  # the mod wire's idle_compact event
telemetry/events.go                     # three event names
docs/adr/0054-the-lobby-compacts-idle-sessions-itself.md
```

**Structure Decision**: each harness keeps its compaction in the integration that already talks to it. There is no new service.

## Complexity Tracking

None.
