# T3 mode frames the owner's T3 in the session pane

Status: accepted 2026-12-21. Extends
[ADR-0046](0046-t3-hosts-claude-for-each-user.md): T3 threads open in the
pane again, and gain public links and T3's guest share. The framed view that
ADR-0046 retired returns in a new form: it frames the owner's own T3, not the
`tl-t3-view` sidecar of
[ADR-0044](0044-t3-code-renders-a-session-through-its-own-protocol.md).

Viktor, 2026-12-21: *"Can we swap the terminal lobby text mode with T3? I'm
looking for a full parity ideally with 0 patches, just adapters, so that we
can keep using the latest improvements from T3 Code."* Then: *"If we can have
T3 running but preserve the session list on the left panel then it will be
easier to convince him [Emo] to move."*

ADR-0046 made each user's `t3 serve` the host for T3 threads, and the lobby
listed them. Opening a thread left the lobby for a T3 tab. This record keeps
T3 as the host and brings its unchanged web client into the session pane. The
lobby keeps the left list. Every T3 release reaches the pane with no lobby
release, because the pane shows what the user's T3 server serves.

Requirements and plan: [specs/002-t3-mode](../../specs/002-t3-mode/spec.md).

## What we decided

| Question | Decision |
|---|---|
| View | A T3 thread opens in the **T3 mode**: the session pane frames the owner's unmodified T3 web client at the thread's deep link `/<environmentId>/<threadId>` (`mode.in-pane`, `mode.deep-link`). The mode is offered only for T3 threads, and only when a T3 host is configured |
| T3 changes | None (`adapter.no-t3-changes`). Adapters only: the ingress replaces T3's `frame-ancestors 'none'` with the lobby's origin and removes `X-Frame-Options`; `t3-dispatch` re-pairs an iframe load as it does a page load and redirects back to the requested address; a guest IngressRoute passes T3's own `/guest`, `/api/guest/` and `/assets/` without sign-in |
| Frame | The iframe allows microphone, camera, display capture, clipboard, fullscreen, passkeys and geolocation, has no `sandbox`, and keeps the default referrer policy (`mode.frame-permissions`). Only the owner's browser frames a T3 host (`mode.owner-only`) |
| List | A per-user **T3 list** record, `<user>.t3list.json` beside the layout, keeps each thread a person started until it is closed in the lobby or archived in T3. T3 settling a thread does not remove it (`list.stays-until-closed`). Closing in the lobby archives in T3 (`list.close-archives`) |
| Public links | Built from the Claude conversation file, as for tmux sessions. The lobby's Claude mod reports `t3Thread` in its hello, from `T3CODE_THREAD_ID`, so the lobby knows which file belongs to which thread (`share.t3-from-agent-files`) |
| Guest drive | T3's own guest share, unchanged (`guest.t3-native-share`). The lobby builds no guest drive for T3 threads |
| Failures | The pane counts open failures by user and cause (`timeout`, `error`); a stale row, where only the MCP poll failed, is a note above a working frame and counts nothing as `tl_t3_open_failures_total`, and an alert fires when opens keep failing (`observe.t3-open-failures`) |
| Parity | The **parity checklist**, `specs/002-t3-mode/t3-features.md`, lists every T3 route, keybinding command, thread action and browser capability. The `t3parity` harness regenerates its routes and commands from T3's bundle and runs every item natively and in the pane (`mode.native-parity`) |

## Consequences

- Lobby keyboard shortcuts do not reach a focused pane. Key presses go to
  the focused frame, so T3's own bindings win while the pane has focus.
- T3's own sidebar shows inside the pane, beside the lobby list. T3 keeps
  its collapsed state per browser.
- The pane asks for the T3 sign-in again about every 28 days, when T3's
  browser session lapses. The sign-in happens inside the pane
  (`mode.sign-in-in-pane`).
- Notifications and sign-in flows that move the top window may not work in
  any cross-origin frame. The pane always offers "Open in new tab" and
  "Open in T3 app" (`mode.open-elsewhere`).
- The lobby depends on T3's route `/<environmentId>/<threadId>` and on its
  response headers. These are T3 web behaviour, not a published API. The
  infra probe checks both, and the open-failure counter catches a change
  that reaches users.
- The `t3parity` generator reads two build-tool conventions, TanStack
  Router's route tree and Vite's chunk list. It stops when it finds fewer
  than 30 routes or 50 commands, so a changed bundle shape fails loudly.
