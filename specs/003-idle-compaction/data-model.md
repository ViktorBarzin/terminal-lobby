# Data model: Idle compaction

Nothing is stored. Each harness integration keeps one small state in memory.

## Idle compaction state (per Session, in the harness process)

| Field | Claude mod | pi extension |
|---|---|---|
| `armedFor` | `expiresAt - 5 min` from `$.session.usage().promptCache` | `agent_settled` time + 55 min |
| `contextTokens` | `$.session.usage().context.tokens` | `ctx.getContextUsage().tokens` |
| `compactedSinceTurn` | set on any compaction after the turn ended, cleared on `turn.start` | set on an idle compaction or a `session_compact` outside a turn, cleared on `agent_start` |
| `enabled` | hello reply from session-events, and the TTL is `1h` | usage-post reply from session-events, on any cache lifetime |
| `shortTtlLogged` | per module load | none: pi is not gated on its cache lifetime |
| background work | the last `classic.Stop` listed `background_tasks`, or `session.state` is busy | a pi-subagents run of this session is out, from `pi.events`, kept per pi process on `globalThis` |

## State transitions

```
busy --turn ends, state idle--> armed --timer fires--> check
check --tokens < 100k | not idle | background work | compactedSinceTurn--> skipped (logged)
busy --turn ends, Claude cache short (ttl != 1h)--> skipped short-ttl (logged at most once per module load)
check --ok--> compacting --done--> compacted (logged) --next turn--> busy
compacting --error--> failed (logged, no retry until the next turn)
armed --turn starts | state busy/waiting--> busy (timer cleared, nothing logged)
```

When the feature is off, nothing is armed and nothing is logged. The logged outcomes and their reasons are in [contracts/idle-compaction.md](contracts/idle-compaction.md).

## Validation rules

- `compact.when-idle-and-large`: the threshold is 100,000 tokens. `TL_IDLE_COMPACT_MIN_TOKENS` overrides it.
- `compact.once-per-quiet-spell`: at most one idle compaction between two turns.
- `compact.before-cache-expires`:
  - Claude fires 5 min before the reported expiry, and only on a 1h TTL.
  - pi fires at 55 min.
- `compact.uncached-any-ttl`: pi fires on any cache lifetime, because its compaction never reads the cache.
