# Feature Specification: Idle compaction

**Feature Branch**: `t3/compact-after-cache-expiry`

**Created**: 2026-12-21

**Status**: Draft

**Input**: User description: "I'd like to optimise cost for emo. He has a lot of long running sessions that he keeps coming back to. I like what t3 code does - compact after resuming. Probably after the cache expires. Let's get the idea from there and do something similar." Later: "It should also work for pi too", and Codex "should work the same way as t3 code". On 2026-12-22, after three review rounds, Viktor deferred Codex (see Out of scope).

## Context

A person who comes back to a long Session after its prompt cache expired makes a **Cold return** (CONTEXT.md): the whole conversation goes to the model again at the price of writing it to the cache. In the 30 days to 2026-12-21, emo made 97 such returns. Their median context was 124k tokens, and they cost about $180 of his $1,611 at list prices. Compacting each one to about 20k tokens first would have saved about $156 in those 30 days, mostly on the cheaper reads of the turns that follow.

This spec covers **Idle compaction** (CONTEXT.md): the lobby makes sure a large, idle Session is compacted before its cache goes cold, so the next return sends a short summary.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - A long Claude session is cheap to come back to (Priority: P1)

emo works on `ha-updates` in a Claude Session in the lobby. The conversation has grown to 150k tokens. He stops for lunch and comes back two hours later. Before the cache expired, the Session compacted its conversation. His next message sends a short summary instead of 150k tokens. He sees a compaction marker in the conversation where this happened and carries on as before.

**Why this priority**: emo's cold returns are all Claude sessions in the lobby. This story delivers almost all of the saving.

**Independent Test**: Bring a Claude Session to 100k+ tokens and leave it idle for longer than its cache lifetime. Check that it compacted before the cache expired, that the transcript shows one compaction marker, and that the next message writes a small cache entry instead of the whole context.

**Acceptance Scenarios**:

1. **Given** a Claude Session with at least 100k tokens of context and nothing running, **When** it stays idle until its compaction delay passes, **Then** it is compacted before its prompt cache expires.
2. **Given** that Session was compacted while idle, **When** the person sends the next message after the cache expired, **Then** the request writes the summary-sized context, not the full conversation.
3. **Given** a compaction happened while idle, **When** the person opens the Session in the terminal or the text view, **Then** they see the compaction marker and no other prompt, dialog or message.

---

### User Story 2 - A pi session gets the same rule (Priority: P2)

Viktor works in a pi Session in the lobby and leaves it for the evening at 130k tokens. pi has no idle compaction of its own. The lobby compacts it after the same delay as a Claude Session.

**Why this priority**: pi is Viktor's second harness, at about $803 in the last 30 days. The rule should not depend on which harness a person picked.

**Independent Test**: Bring a pi Session to 100k+ tokens and leave it idle past its compaction delay. Check that it compacts once and that the next message after the cache expired sends the summary.

**Acceptance Scenarios**:

1. **Given** a pi Session on its one-hour cache with at least 100k tokens of context and nothing running, **When** it stays idle until its compaction delay passes, **Then** it is compacted before its prompt cache expires.
2. **Given** a pi Session compacted while idle, **When** the person sends the next message, **Then** pi continues from the summary and the message is not lost.
3. **Given** a pi Session on pi's 5-minute cache with at least 100k tokens of context, **When** it stays idle until its compaction delay passes, **Then** it is compacted all the same.
4. **Given** a pi Session with a pi-subagents background run still going, **When** its compaction delay passes, **Then** it is not compacted.

---

### User Story 3 - Pauses under an hour stay cheap (Priority: P1)

Since the Agent Pool switch on 2026-12-21, Claude and pi on the devvm write their prompt cache for only 5 minutes, because Claude Code picks the 5-minute cache on API-key sign-in. A person who pauses for 10 minutes then pays to rewrite the whole conversation. On the devvm, the cache lifetime is one hour again for Claude main threads, Claude subagents and pi.

**Why this priority**: Every pause between 5 minutes and an hour rewrites the full context today. That costs more than cold returns after an hour, and idle compaction at about 55 minutes depends on a one-hour cache.

**Independent Test**: In a new Claude Session and a new pi Session on the devvm, send one message and read the request's cache-write record. It is a one-hour entry. Repeat for a Claude subagent.

**Acceptance Scenarios**:

1. **Given** a Claude Session on the devvm signed in through the Agent Pool, **When** it sends a request, **Then** the cache entry it writes lives one hour.
2. **Given** a Claude subagent on the devvm, **When** it sends a request, **Then** the cache entry it writes lives one hour.
3. **Given** a pi Session on the devvm, **When** it sends a request to an Anthropic model, **Then** the cache entry it writes lives one hour.

---

### Edge Cases

- **Context below 100k tokens**: the Session is never compacted while idle. Below about 65k tokens a compaction costs more than it saves.
- **Running turn, background work or a pending question**: a Session that is running, has background work in flight, or waits on the person for an answer is not idle. Compaction waits until it is. Background work includes a Claude background shell, Monitor, agent or workflow, and a pi-subagents background run in pi. One known gap: a Claude background shell or Monitor started in a turn that ends by Interrupt or StopFailure is not seen, because neither event lists background work and Claude Code reports the Session as idle. Such a Session can be compacted while that shell runs; the shell keeps running and its result arrives after the summary.
- **The person comes back during compaction**: their message is not lost. It is sent after the compaction ends, or the compaction gives way to it.
- **Already compacted**: a Session compacted while idle is not compacted again until it has had at least one new turn.
- **Never returned to**: a Session nobody returns to is still compacted once, at about $0.30 to $0.60. That is accepted.
- **Suspended Session, pool slot, plain shell, T3 thread**: never compacted by this feature. T3 has its own idle compaction.
- **Compaction fails**: the Session stays as it was, a later return pays the full rewrite, and the failure is logged. Nothing retries in a loop. A failed pi compaction shows pi's own "Compaction failed" line in the conversation. If the person presses Esc while pi compacts, pi stops the compaction, shows its own "Compaction cancelled" line, and the lobby logs it as a failure. pi draws both lines and an extension cannot hide them, so they stay.
- **Harness restarted or upgraded mid-idle**: the idle clock restarts with the harness's next model request. The rule then applies as usual.

## Requirements *(mandatory)*

### Functional Requirements

- **compact.when-idle-and-large**: The system MUST compact a lobby Session once its harness has been idle for that harness's compaction delay, while its context is at least 100k tokens.
- **compact.before-cache-expires**: Each harness's compaction delay MUST end before its prompt cache expires: about 55 minutes for a one-hour cache. A harness whose compaction reads the prompt cache, as Claude Code's does, is not compacted when its cache lasts only 5 minutes, because its cache is cold long before the delay ends.
- **compact.uncached-any-ttl**: A harness whose compaction never reads the prompt cache, as pi's does not, MUST be compacted after the same delay whatever its cache lifetime. Its compaction costs the same on a warm or a cold cache.
- **compact.idle-means-quiet**: A Session MUST count as idle only while no turn runs, no background work runs, no question or approval waits on the person, and no model request has been sent since the clock started.
- **compact.once-per-quiet-spell**: A Session compacted while idle MUST NOT be compacted again until it has had at least one new turn.
- **compact.harnesses**: Idle compaction MUST cover Claude Code and pi Sessions in the lobby, for every lobby user.
- **compact.skips-others**: Idle compaction MUST NOT touch Sessions below 100k tokens, Suspended sessions, pool slots, plain shells or T3 threads.
- **compact.silent**: Idle compaction MUST NOT prompt, notify or message anyone. The compaction marker in the conversation is its only visible sign, except for two lines pi draws itself: "Compaction failed" when a pi compaction fails, and "Compaction cancelled" when the person presses Esc during one.
- **compact.keeps-the-message**: A message the person sends while an idle compaction runs MUST reach the harness after the compaction ends, unchanged.
- **compact.built-in-first**: Where a harness compacts idle sessions by itself under this rule, as Claude Code's idle compaction can, the lobby MUST rely on it instead of compacting the Session a second time. A compaction the harness ran since the Session's last turn counts as this quiet spell's compaction.
- **compact.off-switch**: One machine-wide setting MUST turn idle compaction off for every Session.
- **compact.logs-each-run**: Each idle compaction, skip reason and failure MUST be logged with the Session, the harness and the context size, so cost can be checked later.
- **cache.one-hour**: On the devvm, Claude main threads, Claude subagents and pi MUST write their prompt cache with a one-hour lifetime, whatever sign-in they use.

### Key Entities

- **Session** (CONTEXT.md): one tmux session running a harness. Carries its harness, context size and idle clock.
- **Idle clock**: time since the Session's last model request. Usually that is the end of its last turn. Watching or attaching to a Session does not reset it.
- **Compaction delay**: how long a harness's Session must be idle before it is compacted. It is set per harness from that harness's cache lifetime.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.cold-returns-send-summaries**: After rollout, at least 90% of cold returns to Sessions that were idle with 100k+ tokens send a summary-sized context instead of the full conversation.
- **outcome.short-pauses-read-cache**: After rollout, a pause between 5 and 55 minutes in a Claude or pi Session on the devvm reads the cache instead of rewriting it.
- **outcome.no-lost-messages**: No message a person sends to a Session is dropped or changed by an idle compaction.
- **outcome.nobody-interrupted**: Idle compaction never shows a person a prompt or dialog, and never runs while a turn, background work or a question is open, except for the background-shell gap after an interrupted Claude turn named under Edge Cases.

## Assumptions

- The one-hour cache lifetime is devvm configuration delivered by the infra playbook. Another install of the lobby keeps its harnesses' default cache lifetime. Claude's compaction follows that lifetime; pi's does not depend on it.
- The Agent Pool keeps a Session on the same upstream account for an hour, so a cache written in one request is still there for the next one within the hour.
- A summary of about 20k tokens keeps enough of the conversation to continue the work. The harness's own compaction prompt is used unchanged.
- Measuring the saving after rollout is out of scope. The logs from `compact.logs-each-run` make it possible later.

## Out of scope

- **Codex**: deferred until someone uses it in the lobby. No lobby Codex Session ran in the 30 days to 2026-12-21. Codex offers no compaction call to an integration, so the lobby would have to type `/compact` into a live Codex pane. Three review rounds found that fragile.

## What the build taught

- Claude Code's built-in idle compaction does not fire through the Agent Pool. Two live tries, one with every idle threshold lowered, ended in a full rewrite (research R1). So the lobby compacts Claude Sessions itself, and `compact.built-in-first` holds again only once the built-in fires in a lobby Session.
- A Claude turn ends in three ways: a Stop, an Interrupt (Esc, a denied permission or a rewind) and a StopFailure (an API error). Each one ends the turn and starts the idle clock.
- Claude Code reports a Session as idle while a background shell or Monitor still runs. Only the Stop that ends a turn lists that work, so a Session whose last turn left work running stays busy until a later turn ends with none. A turn that ends by Interrupt or StopFailure lists nothing, which is the gap named under Edge Cases.
- session-events cannot tell the mod's compaction from a person's `/compact` by timing: a turn can end long after its last model request. The mod marks its own compaction on the level instead (`idleCompacting`).
- pi's compaction never reads the prompt cache: pi 1.11 sends its summary request with caching off and the conversation as text (research R4). So a pi Session compacts after 55 minutes on any cache lifetime (`compact.uncached-any-ttl`). pi uses its one-hour cache only when `PI_CACHE_RETENTION` is `long`; that still matters for pauses under an hour (`cache.one-hour`).
- pi reports a Session as idle while a pi-subagents background run goes on. The lobby follows those runs on pi's event bus and treats the Session as busy until each run's result is delivered.
