# Usage events ride the journal we already ship, not a new collector

We could not answer "which parts of the lobby earn their keep?" — nothing
recorded usage. Every service and both frontends now emit **usage events**:
one line per meaningful action, carrying the OS user who took it.

The transport is the pipeline that was already there. The devvm's journal is
shipped to the cluster's Loki by `promtail.service`, so a line written to
stdout is queryable in Grafana within seconds — no new service, no new host,
no cost. Verified before building: `{job="devvm-journal",unit="tmux-api.service"}`
already returns live lines.

Each event is a `TLEVENT` marker followed by a JSON object using
**OpenTelemetry log-record naming** (`event.name`, `service.name`,
`service.version`, `user.id`, `attrs`). The names are the OTel ones on purpose:
the payload can be pointed at a real OTLP collector later without touching a
single call site.

```
TLEVENT {"ts":"2026-08-03T00:12:31Z","event.name":"session.selected",
         "service.name":"tmux-api","service.version":"65e8b57","user.id":"wizard",
         "attrs":{"tl.session":"worktree","tl.kind":"own","tl.client":"lobby-v2"}}
```

```mermaid
flowchart TD
    subgraph browser["Browser"]
        V1["vanilla lobby<br/>tlTrack()"]
        V2["v2 lobby<br/>track()"]
    end

    subgraph devvm["devvm services"]
        API["tmux-api<br/>POST /telemetry<br/>auth · catalog · rate cap"]
        CU["clipboard-upload"]
        FA["file-api"]
        SE["session-events"]
        AT["tmux-user-attach<br/>(every session start)"]
    end

    J["journald"]
    P["promtail.service"]
    L["Loki<br/>30-day retention"]
    G["Grafana<br/>Terminal Lobby Usage"]

    V1 -- "batched POST<br/>sendBeacon on pagehide" --> API
    V2 -- "batched POST<br/>sendBeacon on pagehide" --> API
    API -- "TLEVENT + JSON" --> J
    CU --> J
    FA --> J
    SE --> J
    AT -- "logger" --> J
    J --> P --> L --> G
```

## Considered Options

- **Real OTLP into the cluster's Alloy** — Grafana Alloy already runs as a
  6-pod DaemonSet and is OTel-native, so this looked like the obvious answer.
  It exposes only port 12345 with **no OTLP receiver configured**, so it would
  need a Terraform change plus an authenticated ingress for browser traffic —
  new moving parts for a payload we can already deliver. Kept as the upgrade
  path, which is why the field names are OTel's.
- **Full OTel with traces (add Tempo)** — there is no trace backend in the
  cluster. Spans would answer latency questions this feature never asked.
- **JSONL files on disk** — the shape `clipboard-upload`'s existing
  `/telemetry` route uses for selection diagnostics. Rejected here: files on
  the devvm are not queryable from Grafana, which is where the questions get
  asked. **Note the name collision:** `/clipboard/telemetry` is unrelated
  trackpad-selection debugging; usage events go to `/api/sessions/telemetry`.

## Constraints that shaped it

- **Loki is a shared single anonymous tenant with a global 5000-active-stream
  cap.** `promtail`'s config strips labels deliberately to stay under it —
  exceeding it 429s new streams *for every service in the homelab*. So every
  attribute lives inside the JSON line and **nothing here becomes a label**.
  The naive "label by user × event × session" design would have taken down
  homelab logging.
- **Loki retention is 30 days** (`720h`). This is a rolling window, not
  history. Long-term trends would need counters in Prometheus (26 weeks),
  which this ADR does not build.
- **Session and project names are user-supplied.** A raw newline in one would
  let anyone who can name a session forge whole telemetry records in the
  journal, so values are JSON-escaped onto one line and length-bounded.
- **The event vocabulary is closed** (`telemetry/events.go`). A typo would
  otherwise mint a series nobody queries, and the browser intake accepts names
  from the client — an open vocabulary there would let a tab write anything.

## What is recorded, and what is not

Events record **which feature ran**: ids, names, counts, kinds. Never
conversation content, prompt text, file contents, or keystrokes.
`claude.prompt_sent` carries the prompt's *length*, never its text.

Events carry `user.id` — the whole point is to compare how each of us works —
resolved **server-side** from the Authentik header. The browser never states
who it is, and a tab cannot attribute an event to another user.

An administrator's act-as tab (`?as=<user>`) is still the administrator at the
keyboard, so its events carry the administrator's `user.id` and the target as
`tl.as`, which only the server sets. Until 2026-12-28 they carried the target's
`user.id`, and Viktor's `?as=emo` tab read as emo leaving the Text view.

Events also carry `tl.device`, a random per-installation id the browser mints
once and keeps in localStorage (`frontend-v2/src/telemetry/device.ts`), mirrored
into IndexedDB db `tl-device` so the service worker can stamp the same value.
It names a browser installation and says nothing about the person, who is
already attributed server-side. Without it one person's phone and laptop are a
single series, which is why a tap record written on the phone could not be
joined to the read that consumed it.

## Where events come from

| Source | Events |
|---|---|
| `tmux-api` | session kill/rename/retitle/restore, the auto-title rule (`session.autonamed`), session→project moves, project CRUD + mode/co-own, shares, layout reorder, copy-mode, push subscribe, the stale grid-pin sweep (`session.grid_repinned`, one per repaired session, `tl.client=sweep`), a pinned window pointed at the client reading it (`session.grid_sized`, `tl.kind` = the grid asked for; emitted only when something moved, so an unpinned session is silent), workspace membership written (`workspace.arranged`, `tl.count` = how many workspaces the user holds afterwards, `tl.tiles` = sessions across them, `tl.max` = the largest one; the split TREE is per-device and never arrives, ADR-0027, but the member count does) |
| `clipboard-upload` | image upload, gallery list, `show-image` registration, non-image transfers, files kept beside a session (`file.attached`, `tl.count` = bytes) |
| `file-api` | file preview, file save (by extension) |
| `session-events` | prompt sent, cancel (`claude.cancelled`; since 2026-09-27 `tl.count` = how many queued prompts a Stop took off Claude's queue and handed back to the composer, present only when it did), SSE stream open/close, a session browser's viewer stream open/close (since 2026-10-01, `browser.stream_opened` with `tl.mode` = `control`\|`watch` from the attach-mode ceiling, `tl.client` = `api`, and `tl.to` = the session's owner when that is not the viewer (a shared session, or a Lens), `browser.stream_closed` with `tl.ms`; both carry `tl.session` and no URLs or page content), a blocking prompt answered (`claude.answered`, `tl.client` = `api` for keys or `api-text` for free text, `tl.count` = the answer's size; since 2026-09-23 not emitted for a multi-select toggle, so one multi-select answer counts once, at its commit, where before every tap committed and counted; since 2026-09-24 emitted once for each applied plan answer, and since 2026-09-27 once for each permission prompt declined with words, as `api-text` with the words' length, and since 2026-09-28 once for each permission row picked, as `api` with 1), each text-view answer request (one `text.answer_sent` or `text.answer_failed`, `tl.client` = `api-answer`, `tl.action` = `choose`\|`toggle`\|`commit`\|`back`\|`submit`\|`keys`, or since 2026-09-24 `plan-approve`\|`plan-feedback` for the plan-approval dialog, or since 2026-09-27 `permission-decline` for a tool permission prompt declined with words, or since 2026-09-28 `permission-pick` for a row of it picked by its number, `tl.questions`, `tl.multi`, `tl.source` = `transcript`\|`pane`, `tl.reason` when it failed, `tl.markers_missing` when an open question's screen could only be partly read), a permission-mode request on `POST /model/{session}` (since 2026-09-24, the same `text.answer_sent` or `text.answer_failed` with `tl.client` = `api-mode`, `tl.action` = `mode`, `tl.from` and `tl.to` = the CLI's mode identifiers, `tl.count` = the Shift+Tab presses the walk took, `tl.reason` when it was refused; no `claude.answered`, since it answers no prompt), and since 2026-10-02 (ADR-0036) a Claude's mod saying hello (`mod.hello`, `tl.version` = the CLI's version, `tl.mod` = the mod's, `tl.history` = whether the session's log was rebuilt) and a session restarted on the same conversation so it gets a mod (`mod.rollout_restart`, `tl.session`), and since 2026-10-04 a command the mod acked but could not carry out (`mod.command_failed`, `tl.session`, `tl.kind` = the op), with `tl.count` on `mod.hello` = events the mod's queue shed since it loaded (0 from mods before 0.3.0, which do not report it); since 2026-10-11 a permission prompt the mod holds (`claude.permission_asked`, `tl.session`, `tl.tool`, `tl.tool_id`, `tl.agent` = whether a subagent asked, `tl.reason` = Claude Code's own words for why the call needs approval, capped at 200 runes; never the command or other tool input, which `tl.tool_id` finds in the transcript; added to find out why sessions started in bypass mode still ask); since 2026-12-21 each idle-compaction outcome the Claude mod or the pi extension reports (`session.idle_compacted`, `session.idle_compact_skipped`, `session.idle_compact_failed`, `tl.session`, `tl.harness` = `claude`\|`pi`, `tl.tokens` = context before, 0 when unknown, `tl.reason` on a skip, from a closed list with `other` for anything outside it, or on a failure, the error text capped at 200 runes; ADR-0054); `question.hold` stopped with the question hook it described |
| `skills-api` | skill install/remove/delete, plugin install/update/uninstall, enable/disable, the editor's write (`skill.edited`, `tl.key`), Claude respawned to load a new skill set |
| `tmux-user-attach` | `session.attached` — **every** session start flows through this script, including plain ttyd URLs that never touch the lobby |
| both lobbies | tab boot, selection, creation, palette/commands, view switch, sidebar + group collapse, theme, prefs, gallery/editor opens, paste/drop, soft keys, notification opt-in/delivery, self-updates applied (`app.reloaded`) or given up on (`app.update_failed`, ADR-0007), errors the user saw |
| service worker (`frontend-v2/public/sw.js`) | the iOS cold-launch chain, which nothing else can see: the tap record written at push time (`notify.stash_written`), the tap itself and which arm the click handler took (`notify.tap`, `tl.kind` = `acked`\|`posted`\|`opened`\|`focused`\|`failed`), and whether the app-icon count could be drawn (`notify.badge_set`). The page reports the other half, `notify.stash_read` |
| v2 lobby | which view a session was switched to (`view.switched`, `tl.to` = `text`\|`terminal`, `tl.session`; `t3` also appears from 2026-10-12 until ADR-0046 retired the T3 view of docs/plans/2026-10-12-t3-view-design.md); how a member chose to join a session, read-only or read-write (`watch.switched`, `tl.to` = `ro`\|`rw`, plus `tl.as` when the joiner is acting as another user); a picture opened full size in the Text view (`text.picture_opened`, `tl.kind` = `file`\|`block`, `tl.source` = `bubble`\|`prose`\|`tool`, never the path or the image); since 2026-10-01 the session browser: its panel opened (`browser.panel_open`, `tl.kind` = `card`\|`bar` for where it was opened from, `tl.to` = `text`\|`terminal` for the view beside it), a person taking control from the agent (`browser.take_control`), and handing it back (`browser.hand_back`, `tl.ms` = how long they held it); no URLs or page content |

Client events deliberately do **not** duplicate what a service already
records. Kills, renames, moves, shares, saves and uploads are emitted
server-side only — emitting them in the browser too would double every count.

## The browser intake

The pages cannot write to the journal, so they batch events and POST them to
`tmux-api`'s `/telemetry`, which already authenticates every request. It is
client-facing, so: body capped at 64 KiB, 50 events per batch, 600 events per
minute per user (token bucket), event names checked against the catalog,
attributes restricted to flat `tl.*` scalars, and identity taken from the auth
header. Telemetry never breaks a page — failures are swallowed, buffers are
bounded, a dead intake costs one dropped batch. The final flush of a closing
tab rides `sendBeacon` on `pagehide`.

## Querying

Two things have to be right for any of these to return rows. Both were
corrected on 2026-08-14, after the queries as first written were found to
return nothing:

- **A journal line is not JSON.** Go's `log` package stamps a date and time
  ahead of the marker, so `| json` on the raw line raises `JSONParserErr`.
  Lines from the attach script arrive through `logger` with no prefix at all,
  so the strip has to tolerate both — hence `regexReplaceAll` rather than a
  fixed `pattern`.
- **The field names contain literal dots.** `event.name`, `user.id` and every
  `tl.*` attribute are single keys, not paths. The dotted form walks nested
  objects that do not exist and yields empty strings, so they need bracket
  notation.

```logql
# every usage event, parsed
{job="devvm-journal"} |= "TLEVENT"
  | line_format `{{ regexReplaceAll "^.*?TLEVENT " __line__ "" }}` | json

# what each of us used this week, most-used first
sum by (name, user) (
  count_over_time({job="devvm-journal"} |= "TLEVENT"
    | line_format `{{ regexReplaceAll "^.*?TLEVENT " __line__ "" }}`
    | json name="[\"event.name\"]", user="[\"user.id\"]" [7d])
)

# which tool sessions actually get started
sum by (kind) (count_over_time({job="devvm-journal"} |= "TLEVENT"
  | line_format `{{ regexReplaceAll "^.*?TLEVENT " __line__ "" }}`
  | json name="[\"event.name\"]", kind="attrs[\"tl.kind\"]"
  | name = "session.attached" [7d]))

# errors people actually saw
{job="devvm-journal"} |= "TLEVENT"
  | line_format `{{ regexReplaceAll "^.*?TLEVENT " __line__ "" }}`
  | json name="[\"event.name\"]" | name = "app.error"
```

The **Terminal Lobby Usage** dashboard in Grafana
(`infra/stacks/monitoring/modules/monitoring/dashboards/terminal-lobby-usage.json`)
renders these.

## Consequences

- Adding an event means editing **three** places in one commit: the Go catalog
  (`telemetry/events.go`), the TS union (`frontend-v2/src/telemetry/track.ts`),
  and the table above. The duplication is deliberate — it makes a typo a
  compile error on both sides.
- Analysis is limited to a rolling 30 days.
- Event volume is bounded by the intake's rate cap, not by taste. A new
  high-frequency call site should be counted client-side and reported
  periodically rather than emitted per occurrence.

## Amendment, 2026-09-15: the Prometheus half exists, and workspaces are counted

Two things above are no longer accurate, recorded here rather than edited into
the original decision. The table row for `tmux-api` IS edited, because it is an
inventory of what each event carries rather than part of the decision, and an
inventory that lists two of four attributes is simply wrong.

**The Retention constraint said long-term trends "would need counters in
Prometheus (26 weeks), which this ADR does not build".** They are built.
`tmux-api/metrics_endpoint.go` serves `/metrics`, scraped as job
`terminal-lobby`, and it exists because on 2026-09-12 the devvm stalled for
about three hours with nothing able to answer "is the lobby up". It carries
`tl_build_info`, `tl_uptime_seconds` and `tl_sessions{user}`, and since
2026-09-15 also `tl_workspaces{user}`, `tl_workspace_tiles{user}`,
`tl_workspace_max_tiles{user}` and two totals.

This does not replace the event stream and was never meant to. The division
that has settled: **Loki answers what happened** (a kill, a rename, a workspace
rearranged, with 30 days of it), **Prometheus answers what is true right now
and for how long** (a service up, a latency, how many people are holding a
workspace, with 26 weeks of it). An event fires on a CHANGE, so a thing made
once and used all week emits once; a gauge is read at scrape time, so it counts
what exists. Neither can do the other's half, which is why both are here.

**`workspace.arranged` now says how big the grouping is.** It carried
`tl.count` alone, and the note beside it — that the split tree is per-device and
never reaches the server — was read as meaning nothing about the shape could be
recorded. That is true of the TREE, which is rows, columns and fractions
(ADR-0027). It is not true of how many sessions are in a workspace: membership
is exactly what the server holds. So `tl.tiles` and `tl.max` were always
available, and without them the event could not separate somebody who tried a
pair from somebody living in a 2x3 wall.

**One trap worth writing down, because it fails silently.** These journal lines
are `<timestamp> TLEVENT {json}`, so a `| json` stage applied to the raw line
parses nothing, and an unparsed line contributes zero to an aggregation rather
than erroring. Every query above already strips the prefix with `line_format`
first, and a new panel that forgets to draws a flat line forever.

## Amendment, 2026-09-24: plan answers and mode requests

The Text view now answers Claude Code's plan-approval dialog and sets the
permission mode from a list (ADR-0010's 2026-09-24 amendment;
`docs/plans/2026-09-24-text-composer-redesign.md`). The `session-events` row
above is edited to match, as the 2026-09-15 amendment set out for inventory
rows. This section records why the new values look the way they do.

**Plan answers ride the answer events.** A plan answer goes through
`POST /answer/{session}`, the route that answers questions, so it records the
same `text.answer_sent` or `text.answer_failed`, one per request, with two new
`tl.action` values: `plan-approve` when an option is picked, and
`plan-feedback` when text goes into the dialog's feedback row, whether it is
sent back to Claude or approved with. Neither carries the feedback text or an
option's label. The labels are screen text, and ADR-0008 keeps screen text out
of telemetry. `claude.answered` counts each applied plan answer as one answer,
as it counts a question's. No new event name is involved in either.

**A mode request carries `tl.action` = `mode`.** It rides
`POST /model/{session}`, the route that sets the model, as a new `mode` field
in the body, because a new route would need a change to the infra repo's
IngressRoute, which allow-lists `session-events` paths one by one. It records
into the answer events too, `text.answer_sent` when the walk applied and
`text.answer_failed` with `tl.reason` when it was refused, because it is the
same kind of record: the Text view driving the pane for a reader, one record
per request. `tl.client` = `api-mode` keeps it apart from answers, which carry
`api-answer`, so a query over answers has to read `tl.client`. `tl.from` and
`tl.to` are the CLI's own mode identifiers and `tl.count` is the Shift+Tab
presses, none of it from the conversation. It records no `claude.answered`,
since a mode change answers no blocking prompt.

**Why not `claude.model_set`.** `Emit` drops a name the catalog does not list
and writes nothing. `claude.model_set`, which `POST /model/{session}` emits for
a model change, is one of three names that
`frontend-v2/test/docs.truth.test.ts` lists as emitted but left out of the
catalog on purpose, until someone decides on their volume; unlike `api.served`
and `api.rollup` it is not per-request. `session-events.service` wrote none in
the seven days before 2026-09-24. A mode request riding `claude.model_set`
would have been dropped with it while that test stayed green. The answer
events are already in the catalog, so the mode request needed no catalog
change, and `claude.model_set` is unchanged.

**The prompt guard records nothing.** The plan spec proposed a
`claude.prompt_refused` event for `POST /prompt/{session}` refusing while the
plan approval is drawn. It was not built: the refusal is a 409 with reason
`plan-open`, the client keeps the text in the field, and no new event name
entered the catalog. Adding one later means the three edits in one commit that
Consequences describes.

## Amendment, 2026-09-27: a permission prompt declined with words

The permission card's "Type your own answer" declines Claude Code's tool
permission prompt and tells Claude what to do instead. It goes through
`POST /answer/{session}` as a `permission` request, so it records one
`text.answer_sent` or `text.answer_failed` with a new `tl.action` value,
`permission-decline`, and one `claude.answered` when it lands, `tl.client` =
`api-text` and `tl.count` = the words' length, as plan feedback counts. The
words are not recorded. A permission row picked by its number is still one key
through `POST /keys`. No new event name is involved.

## Amendment, 2026-09-28: a permission row picked through the answer route

A permission row the card picks now goes through `POST /answer/{session}` as
a `permission` request with the row's number and label, not as a key through
`POST /keys`: with the cursor in the No row's open field a bare digit is typed
into the field, and the answer route walks the cursor off the field first. It
records one `text.answer_sent` or `text.answer_failed` with a new `tl.action`
value, `permission-pick`, and one `claude.answered` when it lands, `tl.client`
= `api` and `tl.count` = 1, as a plan approval counts. The label is not
recorded. No new event name is involved.

## Amendment, 2026-10-02: a Caller's sessions are recorded and tagged

A session a Caller made through agent-api (CONTEXT.md: Caller, Origin) used to
count as a system session, so tmux-api's drop rule kept its events out of the
usage record along with the QA fleet's. It is recorded now, and every event that
names one carries `tl.caller` with the Caller's name, for example
`tl.caller=muse`. A query extracts it the way it extracts `tl.kind`
(`| json caller="attrs[\"tl.caller\"]"`), then `| caller=""` leaves a
program's turns out of a person's usage and `| caller="muse"` selects Muse's. No
event name changed.

The tag is added by the emitter rather than at each call site
(`telemetry.Emitter.SetCallerRule`), so it needs no change to any call site.
Two services install the rule. tmux-api answers it from the session list it
already caches, beside the drop rule. session-events reads the session's
`@tl_origin` option once a minute per session (`session-events/callertag.go`),
which is what tags `claude.state_changed` for a Caller's turns. agent-api
itself emits no usage events, so a Caller's prompts appear only through the
state changes they cause. Both read the origin through `sessionio.CallerOf`, so they agree
on which sessions are a Caller's. file-api, clipboard-upload and skills-api do
not install it yet; their session-keyed events about a Caller's session are
recorded untagged.

System sessions (`test`, unstamped, reserved names) are still dropped by
tmux-api, and a Caller's sessions still raise no push.

## Amendment, 2026-11-09: person events also go to the Event pipeline

[ADR-0048](0048-usage-events-reach-the-event-pipeline.md) joins this record
to the homelab telemetry standard (infra ADR-0041). Nothing above changes:
every event is still a `TLEVENT` line in the journal, the dashboard still
reads them, and this catalog still decides which names exist. In addition,
the 78 names a person causes are sent as Product events to Rybbit, under the
caller's Authentik hashed user id. Diagnostics, sweeps, timings and errors
stay in the journal only.

Two things a reader of the journal will notice. The services' ordinary log
lines are JSON with OpenTelemetry field names now, while `TLEVENT` and
`TLDIAG` lines keep their `2006/01/02 15:04:05 TLEVENT {...}` shape, so the
queries above work unchanged. And adding an event now has a fourth step:
deciding whether it belongs in `telemetry/product.go`'s forwarded list.
