# Quickstart: prove idle compaction works

Prerequisites: the new terminal-lobby package is installed on the devvm, and the 1h cache is live (infra `04165650`).

Lower the pi delay so its test runs in minutes, in `/etc/terminal-lobby.local.conf`, then restart session-events:

```
TL_PI_IDLE_COMPACT_AFTER=3m
```

Claude's delay comes from the cache expiry and cannot be shortened. Its test uses a session resumed from a large transcript and a one-hour wait.

## Claude (US1)

1. In the lobby, start a Claude session from a 100k+ token transcript: `claude --resume <id> --fork-session`. Send `Reply with OK`.
2. Leave it idle for 56 min.
3. Expect: a compaction marker in the terminal and the text view, and `session.idle_compacted harness=claude` in Loki.
4. Send a message. Expect: its request writes a summary-sized cache entry, under 40k tokens, in the transcript `usage.cache_creation`.

## pi (US2)

1. In a lobby pi session, read enough files to pass 100k tokens. Let it settle.
2. Wait 3 min. Expect: pi shows a compaction, and Loki has `session.idle_compacted harness=pi`.
3. Type a message while a compaction runs. Expect: it is sent after the compaction ends, unchanged.
4. Start pi with `PI_CACHE_RETENTION=short pi` in a lobby session and repeat steps 1 and 2. Expect: the same compaction and `session.idle_compacted harness=pi` (`compact.uncached-any-ttl`).
5. In a 100k+ token pi session, start a pi-subagents background run that outlasts the delay, and let the session settle. Expect: no compaction, and `session.idle_compact_skipped harness=pi reason=busy` in Loki.

## Off switch

Set `TL_IDLE_COMPACT=off`, restart the services, and repeat the pi test. Expect no compaction and no event.

## Cache lifetime (US3)

Already verified on 2026-12-21. A Claude request wrote `ephemeral_1h_input_tokens: 187015`, and a pi request wrote `cacheWrite1h: 31528`.
