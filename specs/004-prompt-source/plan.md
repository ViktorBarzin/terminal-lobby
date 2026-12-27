# Implementation Plan: Prompt source in the Text view

**Branch**: `t3/log-text-vs-terminal-mode` | **Date**: 2026-12-27 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/004-prompt-source/spec.md`

## Summary

Claude's conversation log already marks each prompt with an `origin`: `{kind:"plugin", name:"terminal-lobby"}` when the lobby's mod submitted it, `{kind:"human"}` (or `composer` on newer CLIs) when it was typed into Claude's input box. The normalizer in `sessionio` reads this field and drops it except for auto-continuation. This plan carries it to the browser as a new `source` on the user event (`text-view` | `terminal`). The Text view then draws a stripe on the user bubble when a new roamed preference is on.

## Technical Context

**Language/Version**: Go 1.24 (sessionio, session-events); TypeScript + SolidJS (frontend-v2)

**Primary Dependencies**: none new

**Storage**: the roamed prefs document (`/prefs` on tmux-api, opaque to the server); no server change

**Testing**: `go test -race ./...` in `sessionio`; Vitest in `frontend-v2`

**Target Platform**: the lobby SPA on desktop and phone browsers

**Project Type**: web application (Go services + SPA)

**Performance Goals**: no measurable change; one short string per prompt event

**Constraints**: off by default; nothing on screen changes while off (`setting.off-by-default`)

**Scale/Scope**: one Go field and its mapping, one event field, one pref, one toggle, one CSS rule

## Constitution Check

| Principle | Status |
|---|---|
| Every request runs as its own OS user | Unchanged. The source rides on events the user can already read. |
| Runnable by anyone | Unchanged. No homelab dependency. |
| The box installs a versioned package | Ships in the normal release. |
| The lobby lists every session | Unchanged. T3 threads are out of scope (spec). |
| Shared rules live in one Go module | The mapping lives in `sessionio`, next to `fromLobby` and `PersonOrigin`. |
| Test first, against the suites CI runs | Go table test in `sessionio`, Vitest for the row and the pref. |

Gate passes before and after design.

## Project Structure

### Documentation (this feature)

```text
specs/004-prompt-source/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   └── event-source.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
sessionio/
├── modsource.go       # PromptSource(origin) beside fromLobby / PersonOrigin
├── normalize.go       # sets Event.Source on a prompt's user event
└── event.go           # Event.Source + the two constants
frontend-v2/src/
├── types/events.ts                    # parse `source`
├── components/timeline.logic.ts       # UserRow.source
├── components/MessagesTimeline.tsx    # data-source, tooltip, sr-only text
├── store/prefs.ts                     # textView.showPromptSource (default false)
├── components/settings/pages/AppearancePage.tsx  # the toggle and its key
└── app.css                            # the 3px stripe, two theme colours
```

**Structure Decision**: the existing web-application layout; no new module.

## Design

1. `sessionio.PromptSource(origin json.RawMessage) string` returns `text-view` for the lobby plugin, `terminal` for `kind` `human` or `composer`, and `""` for anything else, including no origin (`source.none-otherwise`: an origin-less row may be an old keyboard prompt, a pre-mod lobby send or a T3/SDK prompt, so it gets no stripe).
2. `normalize.go` sets `e.Source = PromptSource(rec.Origin)` on the user event when `isPrompt` holds and the event is the record's text event. Both the file tail and the mod feed reach this code with the record's origin (`modsource.go` copies it into the `Record`), which gives `source.from-history`.
3. `Event.Source string \`json:"source,omitempty"\``. Old clients ignore it.
4. Frontend: `events.ts` accepts `source` only when it is one of the two values. `UserRow.source` copies it. Queued ghost bubbles and optimistic `sending` rows never carry it (`stripe.not-on-queued`).
5. `MessagesTimeline` `UserRowView` gets a `showSource` prop. When it is on and the row has a source, the bubble gets `data-source`, a `title` and a visually hidden span with the same words (`stripe.tooltip`).
6. CSS: `.tl-bubble-user[data-source]` draws a 3px `box-shadow` inset on the outer (right) edge in the theme's blue or amber. The person tint and ring come from `data-who` and stay (`stripe.keeps-person-colour`). An inset shadow layered with the existing ring keeps both.
7. Prefs: new namespace `textView: { showPromptSource: boolean }`, validate-or-default to `false`, preserved by `composeDoc` like the others (`setting.roams`, `setting.off-by-default`).
8. Appearance page: a `Toggle` row "Show where each prompt was sent from", hint "Blue: sent from the Text view. Amber: typed in the Terminal." (`setting.key`, `setting.everyone`). Signals make it live (`setting.live`).

## Complexity Tracking

No violations.
