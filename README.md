# terminal-lobby

Your tmux sessions in a browser tab. A sidebar lists every session with a dot
for what the Claude Code conversation inside it is doing, so you can see which
one is waiting on you; click one and you get the terminal, or the same session
read as a conversation. It is for people who run long agent sessions on a dev
box and want to reach them from any laptop or phone. Authentication is whatever
reverse proxy you already run.

![the lobby with a session attached](docs/screenshots/terminal.png)

## How it works

```mermaid
flowchart LR
  B[Browser<br/>lobby SPA + xterm] --> P[Reverse proxy<br/>sets the username header]
  P -->|"/ and /ws"| T[ttyd :7681]
  P -->|"/api/sessions/"| TA[tmux-api :7684]
  P -->|"/events/, /prompt/, ..."| SE[session-events :7685]
  P -->|"/clipboard/, /assets/"| CU[clipboard-upload :7683]
  P -->|"/files/"| FA[file-api :7686]
  P -->|"/skills"| SK[skills-api :7688]
  T -->|tmux-attach.sh| TM[(tmux server<br/>per OS user)]
  TA --> TM
  CM[claude-mod<br/>inside each Claude] <--> SE
  TM -. runs .-> C[Claude Code / shell]
  C -. loads .-> CM
```

*One browser page talks to ttyd for the terminal and to five small Go services
for everything around it; all of them act as the OS user the header maps to.*

- **frontend-v2/** is the lobby, a SolidJS app. It mounts xterm in its own page
  and attaches to ttyd over `/token` and `/ws`.
- **ttyd** runs `devvm/tmux-attach.sh` for each connection, which maps the
  username header to an OS user and runs `tmux new-session -A` as that user.
  Each user has their own tmux socket, so isolation is the kernel's.
- **tmux-api** lists, creates, renames, kills and restores sessions, and keeps
  each user's sidebar layout server-side so it follows you between devices.
- **session-events** is the text-mode backend. The Claude Code plugin in
  **claude-mod/** streams each transcript row and the reply to it, and takes
  prompts, answers and model switches back.
- **clipboard-upload** stores pasted and dropped files per session and serves
  the app's assets; **file-api** previews and edits files in your home;
  **skills-api** manages Claude Code skills across accounts.
- The state dot comes from tmux session options (`@claude_state`, `@claude_bg`,
  `@claude_ask`) that session-events stamps from the mod's events.

```mermaid
sequenceDiagram
  participant B as Browser
  participant P as Proxy
  participant T as ttyd
  participant S as tmux-attach.sh
  participant X as tmux (as alice)
  B->>P: GET /token?arg=work, then WS /ws?arg=work
  P->>T: same, plus X-Forwarded-User: alice
  T->>S: run with TTYD_USER=alice
  S->>S: map alice to an OS user
  S->>X: tmux new-session -A -s work, as alice
  X-->>B: terminal bytes over the WebSocket
```

*Attaching a session: the proxy names the user, the attach script picks the OS
account, and tmux creates the session or reattaches it.*

The container image puts nginx in place of the external proxy and runs the five
services and ttyd on loopback behind it. [docs/architecture.md](docs/architecture.md)
has every component and route.

## Getting started

### Try it in Docker

Prerequisite: Docker on an amd64 host.

```sh
docker run -p 7681:7681 -v ~/work:/home/dev \
  -e TL_BASIC_AUTH=me:changeme \
  ghcr.io/viktorbarzin/terminal-lobby
```

Open http://localhost:7681 and sign in as `me` / `changeme`. This is
single-user mode: one account (`dev`), no sudo, your sessions only. Without
`TL_BASIC_AUTH` the container asks for no password, which is fine on a laptop
and not on anything reachable; behind your own proxy, drop it and set
`TL_TRUST_FORWARDED_USER=1`.

`TL_PORT` (or a platform's `PORT`) moves the listener. Claude Code is in the
image, so the new-session default command works and signs you in on first run.
[docs/deployment.md](docs/deployment.md) has the rest of the container's
settings.

### Install on a machine

Prerequisite: Ubuntu 24.04 or Debian 12, amd64, and a reverse proxy that
authenticates and sets a username header.

```sh
curl -fsSL -o terminal-lobby.deb \
  https://github.com/ViktorBarzin/terminal-lobby/releases/latest/download/terminal-lobby_amd64.deb
sudo dpkg -i terminal-lobby.deb
```

The package installs the services, their systemd units and
`/etc/terminal-lobby.conf`. Point `TL_AUTH_HEADER` at your proxy's header and
set `TL_PROXY_SECRET` (see below).

### Build from source

Prerequisites: Go 1.25 and Node 22.

```sh
for svc in tmux-api file-api session-events skills-api clipboard-upload; do
  (cd "$svc" && go build ./... && go test ./...)
done
cd frontend-v2 && npm ci && npm run build && npx vitest run
```

`docker build .` produces the same image as above.
[docs/development.md](docs/development.md) covers running the services against
a local tmux and the QA harness.

## Configuration

Everything lives in `/etc/terminal-lobby.conf`. Your own settings go in
`/etc/terminal-lobby.local.conf`, which the package never overwrites.

| variable | default | what it does |
|---|---|---|
| `TL_AUTH_HEADER` | `X-Forwarded-User` | the header your proxy puts the username in |
| `TL_PROXY_SECRET` | unset | a shared secret the proxy must also send, in `X-TL-Proxy-Secret`; covers the five HTTP services, not ttyd |
| `TL_MULTI_USER` | `auto` | `auto` (multi-user when `/etc/ttyd-user-map` exists), `on`, `off` |
| `TL_BIND` | `127.0.0.1` | listen address for the services and ttyd; widen to `0.0.0.0` when the proxy is on another host, and set the secret in the same change |
| `TL_T3_DOMAIN` | `viktorbarzin.me` | the parent of each user's T3 host, `t3-<user>.<domain>` |
| `TL_T3_HOSTS` | `wizard=t3.viktorbarzin.me` in the shipped conffile | users whose T3 host does not follow that pattern, as `user=host` pairs separated by commas |

Any proxy that emits a username header works. Authentik sets
`X-Authentik-Username`; oauth2-proxy, Caddy, Cloudflare Access and Tailscale
set `X-Forwarded-User`.

> [!IMPORTANT]
> With `TL_PROXY_SECRET` unset, anything that can reach the service ports can
> send `TL_AUTH_HEADER` and be treated as that user. Set the secret and have
> your proxy send it. On a multi-user box `TL_BIND=127.0.0.1` is not a
> substitute: every local account reaches loopback.
>
> The secret covers the five HTTP services (7683, 7684, 7685, 7686, 7688). It
> does not cover ttyd on 7681, which trusts `TL_AUTH_HEADER` and hands out a
> shell, so keep 7681 reachable from the proxy alone: narrow `TL_BIND`, or
> restrict 7681 at the firewall or the ingress.

Product analytics and error reports are off unless you set
`TELEMETRY_WRITE_KEY`, `TELEMETRY_HOST`, `TELEMETRY_ENVIRONMENT=production` and
`SENTRY_DSN`, described in the shipped conffile and
[ADR-0048](docs/adr/0048-usage-events-reach-the-event-pipeline.md).

Six `TL_HEALTH_*` variables set when Settings → Network calls the machine busy.
It reads stall time from `/proc/pressure` every 10 seconds, and falls back to
load per core and memory headroom where the kernel has none.

| variables | defaults | what they measure |
|---|---|---|
| `TL_HEALTH_CPU_PCT`, `TL_HEALTH_CPU_VERY_PCT` | `10`, `20` | CPU stall, time at least one task waited to run |
| `TL_HEALTH_IO_PCT`, `TL_HEALTH_IO_VERY_PCT` | `50`, `70` | IO stall, time every non-idle task waited on disk |
| `TL_HEALTH_MEM_PCT`, `TL_HEALTH_MEM_VERY_PCT` | `10`, `20` | memory stall, time every non-idle task waited on memory |

The defaults were calibrated on one machine over 696 hours;
[docs/deployment.md](docs/deployment.md) shows how to check your own.

## Single-user and multi-user

Single-user is the default: one account, no user map, no sudo. The services run
as the invoking user and serve only that user.

Multi-user turns on when `/etc/ttyd-user-map` exists. Several people then get
kernel-isolated sessions on one box and can share sessions read-only or
read-write. See [docs/multi-user.md](docs/multi-user.md).

## Features

**Projects** group sessions in the sidebar. Drag cards between them, reorder
groups, collapse them; a collapsed group keeps its session count and state
dots. The layout is stored per user on the server
([ADR-0002](docs/adr/0002-layout-store-in-tmux-api.md)).

![sidebar with projects, one expanded and the rest collapsed](docs/screenshots/lobby.png)

**Claude state dots**: pulsing accent is running, amber is waiting for your
input, green is done, no dot means no live Claude. A session that launched a
background agent, workflow or teammate stays running until that work reports
back, and the card names what it waits on. The tab title gains an `(N●)` badge
while anything is waiting. A wrong dot can be set by hand from the card's menu
([ADR-0001](docs/adr/0001-claude-state-via-hooks.md),
[ADR-0036](docs/adr/0036-claude-speaks-to-the-lobby-through-a-mod.md)).

**Text mode** reads the session as a conversation, built from the Claude Code
transcript: thinking, tool calls and results, token usage and queued prompts.
The composer matches the CLI, including permission mode and model, and answers
blocking questions. It is the default view; the terminal is one tap away
([ADR-0018](docs/adr/0018-the-transcript-is-what-people-said.md)).

![text mode, with the work log opened](docs/screenshots/text-mode.png)

**Steering an agent**: open a subagent or teammate from the agent panel and the
composer messages it instead of the main thread.

**Workspaces** tile several sessions on one screen. Splitting never moves a
running terminal, so a session keeps its socket and tmux attach while the
layout changes ([ADR-0027](docs/adr/0027-a-live-terminal-never-moves-and-a-workspace-splits-in-two.md)).

![three sessions tiled in one workspace](docs/screenshots/workspace.png)

**Undo**: `Ctrl+Z` takes back the last sidebar change, kills included. A killed
card counts down for eight seconds before anything reaches the server
([ADR-0025](docs/adr/0025-undo-takes-ctrl-z-and-a-kill-waits.md)).

**Agent spend** shows what Claude Code (dollars) and Codex (share of its 5-hour
and weekly limits) have used, per model and per session
([ADR-0023](docs/adr/0023-agent-spend-via-a-statusline-wrapper.md)).

![the agent spend page, broken down by model and by session](docs/screenshots/spend.png)

**Also**: read-only watch mode, file preview and edit, a skills manager, nine
themes, warm preloading on hover, a connection-status dot that names which link
is down, and a phone layout with a key row for Tab, Esc, arrows, Copy and Paste.

![the session list and a terminal with its key row, on a phone](docs/screenshots/mobile.png)

## T3 mode

A user who runs their own T3 Code server sees their T3 threads in the lobby
list beside their tmux sessions. Selecting one frames that user's T3 web client
in the session pane, unpatched, so each T3 release reaches the pane with no
lobby release. The T3 host must send `Content-Security-Policy: frame-ancestors
<the lobby's origin>` with no `X-Frame-Options`, sit on the same parent domain
as the lobby, and pass the `Host` header through unchanged.
[ADR-0053](docs/adr/0053-t3-mode-frames-the-owners-t3-in-the-pane.md) explains
why, and [t3parity](t3parity/README.md) checks each T3 feature in the pane
after an upgrade.

## Documentation

| | |
|---|---|
| [docs/architecture.md](docs/architecture.md) | the components and how a request flows |
| [docs/deployment.md](docs/deployment.md) | how a change reaches the box, container settings |
| [docs/multi-user.md](docs/multi-user.md) | shares, project membership, per-user setup |
| [docs/interface.md](docs/interface.md) | keyboard shortcuts, image gallery, themes, mobile |
| [docs/development.md](docs/development.md) | running and testing locally |
| [packaging/README.md](packaging/README.md) | how a merge becomes a release and an install |
| [docs/adr/](docs/adr/) | why things are the way they are |

## Licence

AGPL-3.0-or-later, with a commercial licence for cases the AGPL does not fit.
[LICENSING.md](LICENSING.md) has the details, including what the network clause
means if you modify terminal-lobby and serve it to anyone. Changes are welcome
as pull requests; [CONTRIBUTING.md](CONTRIBUTING.md) says what that involves.
