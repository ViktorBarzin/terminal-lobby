# Implementation Plan: Text view footer

**Branch**: `t3/text-mode-footer` | **Date**: 2026-12-27 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/004-text-view-footer/spec.md`

## Summary

The Text view gets the two things emo reads at the foot of his Terminal. **Statusline chips**: the Text view's existing 4 s pane read asks session-events for the styled rows Claude draws between its input box and its mode line, and draws each `|` part as a coloured chip under the Composer. **Machine card**: tmux-api's existing 10 s health sampler also reads CPU busy time and root disk space, `GET /machine` returns them with a disk-stall tier, and a card at the top of the Text view's right rail polls it every 5 s while on screen.

## Technical Context

**Language/Version**: Go 1.24 (sessionio, session-events, tmux-api), TypeScript + SolidJS (frontend-v2)

**Primary Dependencies**: tmux `capture-pane -e`; Linux `/proc/stat`, `statfs(2)`, `/proc/pressure/io` (already read)

**Storage**: none; readings live in memory

**Testing**: Go table tests with `-race`; Vitest for frontend-v2

**Target Platform**: Linux devvm, Debian package; desktop and phone browsers

**Project Type**: multi-service lobby: Go services plus a SolidJS SPA

**Performance Goals**: no new request per poll. The pane read already runs; it swaps a plain capture for a styled one. The card reuses the 5 s `/machine` poll Right now uses.

**Constraints**: nothing writes to a pane (Viktor's standing rule, memory #11368); the `X-TL-Machine` header stays enum-and-number only (tmux-api/health.go wire contract), so the new figures go in the `/machine` body only

**Scale/Scope**: about 5 users, tens of sessions

## Constitution Check

| Principle | Status |
|---|---|
| Every request runs as its own OS user | Pass. `/pane` already resolves the caller's OS user; `/machine` reports one machine to every authenticated caller, as today. |
| Runnable by anyone | Pass. No new configuration. A box without PSI shows Disk I/O as not available; a Claude without a statusLine shows no chips. |
| The box installs a versioned package | Pass. Ships in the terminal-lobby package. |
| The lobby lists every session | Not affected |
| Shared rules live in one Go module | Pass. The statusLine row finder lives in sessionio beside `PaneMode` and `BoxText`. |
| Test first | Pass. Each unit starts with a failing test that names its requirement ID. |

Re-checked after design: no violations.

## Design

| Unit | Where | Requirement IDs |
|---|---|---|
| Row finder (pure): styled rows between the input box's closing rule and the mode line; `nil` when either is missing | `sessionio/statusline.go` | `chips.mirror-statusline`, `chips.keep-last` (the `nil` vs empty distinction) |
| `GET /pane/{session}?status=1`: one styled capture, plain `pane` derived from it, new `status` field | `session-events/pane.go` | `chips.follow-pane` |
| Chip model (pure): SGR parse, split at `|`, drop blanks, colour of each chip, plain fallback | `frontend-v2/src/logic/statusline.logic.ts` | `chips.split-at-bar`, `chips.plain-fallback`, `chips.keep-colour` |
| Colour map: ANSI 0-255 to a theme-readable colour, light and dark | same file, palette from the terminal's own themes | `chips.keep-colour` |
| Poll wiring and last reading kept | `TextView.tsx` `readMode`, `store/session.ts` `pane()` | `chips.keep-last`, `chips.claude-only`, `chips.follow-pane` |
| Chips row under the Composer, one line, fade on overflow | `frontend-v2/src/components/StatuslineChips.tsx`, `app.css` rail margin rule | `chips.one-line-phone`, `chips.no-setting` |
| Sampler: CPU busy % from `/proc/stat` deltas, root disk used/total from `statfs("/")` | `tmux-api/health.go` | `card.whole-box`, `card.four-rows` |
| `/machine` body gains `box` with the figures and `ioTier` from the IO stall thresholds | `tmux-api/machine.go`, `frontend-v2/src/diagnostics/status.ts` | `card.io-from-stall`, `card.four-rows` |
| Machine card at the top of `.tl-rail`, hidden when the rail is folded or absent; poll while mounted; dim on failure; click opens Settings "network" | `frontend-v2/src/components/MachineCard.tsx`, `TextView.tsx`, `App.tsx` | `card.right-margin`, `card.desktop-only`, `card.live-while-shown`, `card.opens-right-now`, `card.never-down` |

Details: [research.md](research.md), [data-model.md](data-model.md), [contracts/pane-and-machine.md](contracts/pane-and-machine.md), [quickstart.md](quickstart.md).

## Project Structure

### Documentation (this feature)

```text
specs/004-text-view-footer/
├── spec.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/pane-and-machine.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
sessionio/statusline.go, statusline_test.go     # new: row finder
sessionio/testdata/statusline-*.txt             # new: styled captures from scratch panes
session-events/pane.go, pane_test.go            # ?status=1
tmux-api/health.go, machine.go, *_test.go       # cpu %, disk, ioTier
frontend-v2/src/logic/statusline.logic.ts       # new: SGR -> chips
frontend-v2/src/components/StatuslineChips.tsx  # new
frontend-v2/src/components/MachineCard.tsx      # new
frontend-v2/src/components/TextView.tsx         # poll flag, chips, card in rail
frontend-v2/src/store/session.ts                # pane() type
frontend-v2/src/diagnostics/status.ts           # MachineReport box
frontend-v2/src/lib/lobby-api.ts                # fetchMachine parses box
frontend-v2/src/app.css
frontend-v2/test/statusline.logic.test.ts, StatuslineChips.test.tsx, MachineCard.test.tsx
```

**Structure Decision**: both parts extend readers that already run: the Text view's pane poll and tmux-api's health sampler. There is no new service, endpoint or timer on the server.

## Complexity Tracking

None.
