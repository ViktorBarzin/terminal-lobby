# A switch from Text to Terminal keeps a copy of both screens

Status: accepted 2026-12-14. Makes one exception to
[ADR-0006](0006-usage-telemetry.md).

Emo keeps leaving the Text view for the Terminal: 17 of his 23 view switches
in the week to 2026-12-14 went to the Terminal, about two a day, after the
reasoning-first change of 2026-12-12. The `view.switched` event said only that
he switched. Three of them, read against the events around them, showed a
message held while Claude worked, a message sent with five photos, and a
session opened with no action at all, each followed by the switch within 30
seconds. None of that says what the Text view got wrong. Viktor asked to see
what the session was doing and what the Text view showed at each switch, so
the Text view can be made good enough that nobody leaves it.

ADR-0006 keeps usage data free of content: no prompt text, no file contents,
no keystrokes. Viktor chose to make one exception, for every lobby user, with
no notice in the app, read on demand.

## What we decided

| Question | Decision |
|---|---|
| When | A switch a person makes from the Text view to the Terminal: the bar's button, the "Open the Terminal" link, the shortcut bridge. A session that opens in the Terminal by default is not a switch |
| Facts | On `view.switched`, as usage attributes like any other: `tl.record`, `tl.state` (starting, nomod, exited, blank, running, awaiting, done), `tl.dwell_ms`, `tl.turn_ms`, `tl.since_event_ms`, `tl.since_prompt_ms`, `tl.held`, `tl.card`, `tl.last_row`, `tl.rows`, `tl.at_bottom`, `tl.sse`, `tl.draft`, `tl.pending_pics` (pictures in the unsent message). Ids, kinds, counts and times only, so they reach Loki and the Event pipeline (ADR-0048) under the existing rules |
| Copy | `POST /sessions/{name}/switch-record` on tmux-api with the Text view's visible rows as text, at most 32 KB. tmux-api adds the pane's visible screen (`capture-pane -p -J`) and its running command. The copy never reaches Loki or the Event pipeline |
| The visit after | Counted in the Terminal until the person goes back to Text, leaves the session, hides the tab, or 10 minutes pass. `terminal.visit` carries the counts by kind: typed characters, Enter, arrows, Esc, Ctrl+C, other control keys, Tab, pastes, scrolls, copies. Never which keys. At the end a second record (`terminal_end`) keeps the pane again, so the record shows what was done there |
| Where | `/var/lib/tmux-api/switches/<os user>/<UTC date>/<time>-<session>-<phase>.json`. Folders 0700, files 0600, owned by the service's user, so an admin reads them and nobody else does |
| Whose | The person who pressed the switch. A guest's record goes under the guest, and an admin watching someone through `?as=` is filed under the admin, so watching emo never counts as emo switching |
| How long | 30 days. Each write removes that person's date folders older than that |
| Failure | Fire-and-forget. A record that cannot be sent or stored costs that record, never the switch |

## Reading them

```sh
# One line per switch: when, which session, Text's state, the last row, and the record.
sudo jq -r '[.ts, .session, .facts["tl.state"], .facts["tl.last_row"], .id] | @tsv' \
  /var/lib/tmux-api/switches/emo/*/*-text_to_terminal.json

# Both screens of one switch, then what the pane showed when the visit ended.
sudo jq -r '.text_view, "-----", .pane' /var/lib/tmux-api/switches/emo/2026-12-15/<file>.json
sudo sh -c 'jq -r .pane /var/lib/tmux-api/switches/emo/*/*-<session>-terminal_end.json'
```

`tl.record` in Loki joins a record to its `view.switched` and `terminal.visit`
events.

## Consequences

- The copies hold whatever was on screen, Cyrillic conversations and command
  output included, so the folder is treated as personal data: admin only, 30
  days, and no copy goes into an issue, a page or a commit.
- Removing this is deleting the route, the client module
  (`frontend-v2/src/telemetry/switchrecord.ts`) and the folder. The facts on
  `view.switched` can stay, since they follow ADR-0006.
