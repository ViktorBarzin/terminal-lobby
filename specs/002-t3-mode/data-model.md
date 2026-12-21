# Data model: T3 mode

## T3 list (per user)

One JSON document per OS user, `layoutDir/<user>.t3list.json`, written whole, like the layout.

| Field | Type | Meaning |
|---|---|---|
| `version` | int | 1 |
| `cutoverAt` | RFC 3339 time | When this user's list was first built. Set once. |
| `threads` | list of entry | Threads on the user's lobby list |

Entry:

| Field | Type | Meaning |
|---|---|---|
| `threadId` | string | T3 thread id |
| `environmentId` | string | The T3 environment that runs it |
| `joinedAt` | RFC 3339 time | When it joined the list |
| `via` | `lobby` or `t3` | Launched from the lobby, or first seen in T3 |

Group and position stay in the layout, under the thread's alias `t3_<12 base32>`, as today.

### Transitions

```text
(not on list) --launch from lobby-----------------------------> on list (via=lobby)
(not on list) --poll sees createdBy=user, not settled---------> on list (via=t3)
(not on list) --cutover: thread open at cutoverAt-------------> on list (via=t3)
on list       --T3 settles it---------------------------------> on list (no change)
on list       --closed in the lobby: archive in T3, then------> (not on list)
on list       --poll sees archived or deleted-----------------> (not on list)
on list       --poll refused or timed out---------------------> on list, last known state
```

Rules: `list.stays-until-closed`, `list.close-archives`, `list.cutover-open-only`, `list.people-threads-only`, `list.kept-while-t3-down`.

A thread that is settled and created by a person, but never on the list, does not join on a later poll. The list only grows through launch, a not-settled sighting, or cutover.

## Thread transcripts (in memory, tmux-api)

Map from `(osUser, threadId)` to the ordered list of Claude transcript paths that the thread's Claude processes wrote. It is fed by the mod hello's `t3Thread` field. It is rebuilt after a tmux-api restart from the next hello of each running Claude. A link that was created earlier keeps the transcript paths it recorded, as links do today (`links.go:228`).

## Public link (extended)

Today's link record gains `t3Thread` (thread id) beside the tmux session id. Exactly one of the two is set. For a T3 link, the transcripts come from the thread map at creation time and grow as the thread resumes new Claude sessions while the link is live.
