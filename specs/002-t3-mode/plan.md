# Implementation Plan: T3 mode

**Branch**: `wizard/t3-mode` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/002-t3-mode/spec.md`

## Summary

The lobby gains a third view mode, T3. Selecting a T3 thread frames the owner's unmodified T3 web client in the session pane by its deep link. The left list stays the organizer: a per-user T3 list record keeps every thread a person started until it is closed in the lobby or archived in T3. Everything that touches T3 is an adapter: two response headers at the ingress, a sign-in fix in `t3-dispatch`, an ingress route for T3's own guest share, and the Claude mod reporting which transcript belongs to which thread so public links work unchanged. Research: [research.md](research.md).

## Technical Context

**Language/Version**: Go 1.25 (tmux-api, t3client, session-events), TypeScript 5.7 with SolidJS 1.9 (frontend-v2), TypeScript (claude-mod), Go (infra `scripts/t3-dispatch`), HCL for OpenTofu (infra `stacks/t3code`, `stacks/authentik`)

**Primary Dependencies**: T3 Code's MCP endpoint and web routes (v0.1.17-nightly.20261218.6412 measured), Traefik headers middleware, Authentik forward-auth

**Storage**: A per-user JSON document `layoutDir/<user>.t3list.json` beside the layout ([data-model.md](data-model.md)); the thread-to-transcript map lives in tmux-api memory and is rebuilt from mod hellos

**Testing**: Go table tests with `-race`; Vitest for frontend-v2 and claude-mod; `scripts/t3-dispatch` Go tests in infra; live checks in [quickstart.md](quickstart.md), including the real iPhone

**Target Platform**: The devvm (Linux, systemd) behind Traefik; desktop Chrome and iOS Safari

**Project Type**: Web service plus SPA, shipped as the lobby's Debian package, plus infra changes

**Performance Goals**: A selected T3 thread shows its conversation in under 2 s once signed in (`outcome.open-under-2s`)

**Constraints**: Zero changes to T3 (`adapter.no-t3-changes`); T3's host pattern is configuration (constitution: runnable outside this homelab)

**Scale/Scope**: 2 users at first (wizard, then emo); about 20 open threads per user

## Constitution Check

| Principle | How the plan meets it |
|---|---|
| Every request runs as its own OS user | The T3 list, the close-archive call and link creation act as the browser's user, through the existing per-user T3 token. The frame shows only the owner's own host (`mode.owner-only`). Admin act-as reaches Emo's host only through his roster `t3_guests` entry. |
| Runnable anywhere | The T3 host comes from `TL_T3_HOSTS` / `TL_T3_DOMAIN`, as today. Without a T3 host, the T3 mode is not offered. |
| Versioned package | The lobby side ships in the deb. The infra side ships by OpenTofu apply and the `t3-dispatch` build. |
| The lobby lists every session | T3 threads stay on the list. The lobby reaches T3 only through MCP, its web routes and its response headers. |
| Shared rules in one module | Thread membership rules live in `t3client`. The thread-to-transcript map lives in `sessionio` beside the existing transcript map. |
| Test first | Each requirement ID gets a failing test before its code. |

Gate: passes. Re-checked after Phase 1: passes.

## Project Structure

### Documentation (this feature)

```text
specs/002-t3-mode/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── lobby-api.md
│   └── infra-ingress.md
└── checklists/requirements.md
```

### Source code

```text
terminal-lobby/
├── t3client/            # ListThreads without the settled filter; createdBy kept; Archive
├── tmux-api/
│   ├── t3.go            # poller joins T3 answers with the T3 list; keeps rows on refusal
│   ├── t3list.go        # NEW: per-user T3 list document (join, leave, cutover)
│   ├── t3_routes.go     # close = archive then leave; links accept T3 aliases
│   └── links.go         # a link names a T3 thread; transcripts from the thread map
├── sessionio/           # thread -> transcripts map fed by mod hellos
├── claude-mod/hooks/    # hello carries T3CODE_THREAD_ID when set
└── frontend-v2/src/
    ├── store/viewmode.ts        # ViewMode adds "t3"
    ├── components/T3Pane.tsx    # NEW: the iframe, header actions, unreachable state
    ├── components/SessionView.tsx
    ├── lib/t3-open.ts           # row click selects instead of opening a tab
    └── mobile/viewport.ts       # iframe shrinks by --kb-offset in T3 mode

infra/
├── scripts/t3-dispatch/main.go   # re-pair on Sec-Fetch-Dest iframe; redirect to requested URI
├── stacks/t3code/main.tf         # drop X-Frame-Options; guest IngressRoute; probe checks
├── stacks/t3code/probe.py        # CSP is exactly frame-ancestors 'none'; deep link answers
└── scripts/workstation/roster.yaml  # wizard in emo's t3_guests; emo t3_serve back on (step 6)
```

**Structure Decision**: Existing modules only, plus two new lobby files. No new service.

## Delivery order

| Step | Ships | Proves |
|---|---|---|
| 1 | Infra: drop `X-Frame-Options`, probe checks, `t3-dispatch` iframe fixes | wizard's T3 frames from the lobby's origin, signed in, deep link kept |
| 2 | Lobby: T3 mode in the pane, row selects, unreachable state, open-elsewhere actions, phone keyboard | Stories 1 and 5 for wizard |
| 3 | Lobby: T3 list record, agent threads left out, rows kept while T3 is down | Story 2 |
| 4 | Mod hello with thread id; links on T3 threads | Story 3 |
| 5 | Infra: guest IngressRoute | Story 4 |
| 6 | One week on wizard; restart-resume check (R8); then roster: emo `t3_serve: true`, wizard in emo's `t3_guests`, emo's default to T3 | Story 5, `rollout.*` |

## Complexity Tracking

None. Each change sits in an existing module.
