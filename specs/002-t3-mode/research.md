# Research: T3 mode

Facts measured on the devvm on 2026-12-21 against T3 v0.1.17-nightly.20261218.6412, plus two blind challenger reviews of the design.

## R1. Framing unmodified T3

- **Decision**: Frame the user's T3 host by its deep link `https://<t3 host>/<environmentId>/<threadId>`. At the ingress, keep the existing `contentSecurityPolicy = "frame-ancestors https://terminal.viktorbarzin.me"` (infra `stacks/t3code/main.tf:148`; Traefik's headers middleware sets the header and replaces T3's `frame-ancestors 'none'`), and add `customResponseHeaders = { "X-Frame-Options" = "" }`, which makes Traefik drop T3's `X-Frame-Options: DENY`.
- **Rationale**: A spike on 2026-12-21 framed T3 through a proxy that changed only these two headers. T3 loaded signed in, its WebSocket worked, the deep link opened the thread, and T3 kept its sidebar collapsed across reloads. T3's only CSP directive is `frame-ancestors 'none'`, so replacing the header drops no other protection. The spike also showed the Host header must pass unchanged, or T3's WebSocket fails.
- **Alternatives**: T3's internal client protocol behind a lobby sidecar (ADR-0044) broke on upstream churn. An embed patch breaks the zero-patch rule. Opening a new tab is today's behaviour, and the user asked for the pane.
- **Guard**: `stacks/t3code/probe.py` checks that T3 still sends exactly `frame-ancestors 'none'` and still serves the deep-link route, and alerts on any change. That catches a T3 release that adds CSP directives or moves its routes.

## R2. Sign-in inside the pane

- **Decision**: In infra `scripts/t3-dispatch/main.go`, treat `Sec-Fetch-Dest: iframe` like `document` when deciding to re-pair (`main.go:203-205`). After auto-pairing, redirect to the requested URI, not to `/` (`main.go:316`). The iframe carries `allow="publickey-credentials-get; clipboard-read; clipboard-write"`. The pane header always offers "Open in new tab" and "Open in T3 app".
- **Rationale**: Without the first fix, a lapsed T3 session inside the pane shows T3's pairing page, and Emo cannot get past it. Without the second, the first sign-in on a new device lands on T3's home page, not on the thread. Authentik's own pages already allow framing from `*.viktorbarzin.me`. The t3 hosts' Authentik proxy cookie is host-only, so a browser signs in inside the pane about every 28 days. A passkey needs the `allow` attribute. If a sign-in provider refuses framing, "Open in new tab" is the way out.
- **Alternatives**: Sign in top-level before framing. That adds a redirect dance to every cold start.

## R3. Lobby list membership

- **Decision**: tmux-api keeps a per-user **T3 list** document next to the layout (`layoutDir/<user>.t3list.json`). A thread joins when the lobby launches it, when it is first seen not settled and created by a person, or at cutover if it is open. It leaves only when it is closed in the lobby (tmux-api archives it in T3 first) or when T3 reports it archived or deleted. The poller asks T3 for threads with `settled` unset, and joins the answer with the T3 list.
- **Rationale**: T3 settles threads by itself: after 7 idle days (`sidebarAutoSettleAfterDays`), on merge, or when the user presses Settle in the pane. wizard's state has 451 settled user threads against 2 archived, so settle is how T3 threads end. Filtering on `settled:false` (`t3client/threads.go:50`) would drop Emo's work from his list.
- **Agent threads**: Only threads with `createdBy: user`, or launched by the lobby, join. wizard has 1,385 agent-created threads (delegated, scheduled, helper), and they would flood the list.
- **T3 down**: The poller keeps the last known T3 rows on a refused poll as well as on a timeout. Today a refusal drops them (`tmux-api/t3.go:291-293`), and the unit restarted 9 times in 14 days.

## R4. Public links on T3 threads

- **Decision**: Build them from Claude's own conversation file, as for tmux sessions. The lobby's Claude mod already runs in every Claude on the box, including the ones T3 starts (`CLAUDE_CODE_ENTRYPOINT=t3-code`). T3 sets `T3CODE_THREAD_ID` in that process's environment, and the mod's hello reports it next to the transcript path. tmux-api keeps the map from thread to transcript, and `links.go` accepts a T3 thread as a link target.
- **Rationale**: `t3_thread_read` does not expose the Claude session id. T3's internal state does (`active_provider_thread_id`), but reading it would track T3's private schema. The Claude file format is what links already depend on. One T3 thread can resume several Claude sessions over its life (`--resume=<uuid>`), so the map keeps every transcript the thread used, in order.
- **Alternatives**: Render `t3_thread_read` items. That ties the lobby to T3's item shape, which changes with every nightly.

## R5. Guest drive on T3 threads

- **Decision**: Use T3's own guest share, unchanged (Viktor, 2026-12-21). The adapter is an ingress route on each T3 host that sends `/guest`, `/api/guest/*` and `/assets/*` straight to `t3-serve-<user>` without Authentik, beside the existing native-app route.
- **Rationale**: T3 ships `thread.guest-share.open|close|redeem` and `thread.guest-message.submit|dismiss`. Its guest page is the `/guest` route, and it talks to `/api/guest/render|item|history`. Rules: one named guest per link, an expiry, guest messages wait for the owner's answer or dismissal, and archived threads cannot be shared.
- **Alternatives**: A lobby guest drive on T3's MCP. It would duplicate T3, and render its internal items.

## R6. Phone

- **Decision**: In T3 mode, the iframe's box shrinks by `--kb-offset` while the on-screen keyboard is up, so the framed page's own viewport shrinks and T3 lays out above the keyboard. Checked on the real iPhone with `homelab ios shot`.
- **Rationale**: A framed page's viewport does not move when the keyboard opens (`frontend-v2/src/mobile/viewport.ts:84-86`). The old terminal iframe needed a lobby message for that, and T3 has no listener for one.

## R7. Admin act-as

- **Decision**: Add wizard to Emo's `t3_guests` in infra `scripts/workstation/roster.yaml`, as for Ivan's host (commit 516cdc686).
- **Rationale**: Authentik admits only the owner on a T3 host (`stacks/authentik/forward-auth-apps.json`), so Viktor acting as Emo got a 403 in the pane.

## R8. Restarts

- **Decision**: Before Emo's default changes, restart wizard's T3 during a running turn and record whether it resumes (T3 has `awaitRestartContinuation`) or ends with a reason. If a turn vanishes, Emo's move waits, and the finding goes upstream as a T3 issue.
- **Rationale**: T3's Claude processes run in the `t3-serve@<user>` cgroup with `KillMode=control-group`, so a restart kills running turns. Under tmux they survive a lobby restart.

## R9. Speed

- **Decision**: One iframe per lobby tab, its address set on each row switch. Measure the switch time against `outcome.open-under-2s` in the quickstart. If it fails, keep up to three recently used threads as hidden iframes.
- **Rationale**: A cold T3 load fetched 286 files (comment in `stacks/t3code/main.tf`). The browser cache serves them after the first load, but each switch still opens a new WebSocket.
