# Implementation Plan: Agent inbox

**Branch**: `wizard/agent-inbox-store` | **Date**: 2026-12-21 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/001-agent-inbox/spec.md` (rewritten 2026-12-21)

## Summary

The inbox becomes a store. agent-api keeps messages, conversations, read state and files in an `inbox` Postgres database and serves them on its existing Unix socket, `/run/agent-api/inbox.sock`, which names the caller by `SO_PEERCRED`. The `homelab inbox` CLI in the infra repo is the client: it reads files to send as the sender, saves files it reads as the reader, resolves the calling session's id, and tells agent-api whether a person typed the command. `watch` is a streamed HTTP response from agent-api, fed by an in-process broadcaster, because agent-api is the database's only writer. There are no hooks: a session that wants to wait for messages runs `homelab inbox watch` itself, under Claude's Monitor tool or as any tool's background command. Since 2027-01-02 (US9, `owner.*`, `auto.*`), tmux-api delivers each incoming message into the owning T3 thread on the recipient's side, and starts an Answer thread for a conversation the other person started, from the watch it already keeps for the bell (research R15 to R19, ADR-0056). The first version's T3 delivery, reply tokens, `tl-inbox` MCP server and attachment upload are removed (ADR-0052).

## Technical Context

**Language/Version**: Go 1.25 (agent-api), Go 1.26 (infra `cli/`).

**Primary Dependencies**: `github.com/jackc/pgx/v5` with `pgxpool` in agent-api, the first SQL driver in either repo (research R2). Existing: `inboxwire` peer credentials, `metrics`, `authuser`. The CLI uses only the Go standard library (`net` Unix dialing, `net/http`).

**Storage**: Postgres database `inbox` on the shared CNPG cluster, role `inbox`, reached at `postgresql-lb` 10.0.20.200:5432 (research R1). Schema in [data-model.md](data-model.md), applied by agent-api at start from embedded SQL migrations.

**Testing**: `go test -race`. agent-api store tests run against a real Postgres: `TL_TEST_DATABASE_URL`, given by `devpg start` locally and by a `postgres:18` service container in the release workflow's Go job. Rule tests without SQL use an in-memory store behind the same interface. CLI tests use a fake socket server. Every test names the requirement ID it covers.

**Target Platform**: The devvm (Linux): agent-api from the terminal-lobby Debian package, `homelab` built by `t3-provision-users` step 0b.

**Project Type**: Service extension (agent-api) plus a CLI verb (infra `homelab`).

**Performance Goals**: `outcome.reply-under-5s-no-poll`: a watch line within 5 s of the insert, in practice under 100 ms from the broadcaster.

**Constraints**: The sender comes only from `SO_PEERCRED`. Only agent-api connects to the database (`store.one-client`). Files cross as bytes because a recipient cannot read the sender's `0750` home, and agent-api never writes into a person's home: the CLI saves them as the reader.

**Scale/Scope**: Three members, tens of messages a day. Files up to 25 MB a message.

## Constitution Check

| Principle | Check | Result |
|---|---|---|
| Every request runs as its own OS user | The sender is the peer's uid. The CLI reads attachments as the sender and writes saved files as the reader. agent-api touches no home. | Pass |
| Runnable by anyone, not only on this box | The inbox starts only when `TL_INBOX_DATABASE_URL` is set; without it agent-api serves as before. Members come from `/etc/ttyd-user-map`, the lobby's own identity map. The socket protocol is the interface; `homelab inbox` is one client of it. | Pass |
| The box installs a versioned package | The agent-api change ships in the Debian package. The CLI ships through infra's existing `homelab` build. | Pass |
| The lobby reaches T3 only through T3's MCP endpoint | agent-api never calls T3. tmux-api's auto-answer calls `t3_thread_launch`, `t3_thread_send` and `t3_thread_wait` through `t3client`, as the hand-off does. | Pass |
| Shared rules live in one Go module | `inboxwire` keeps the peer-credential check and the wire types. The CLI is in another repo and implements [contracts/agent-api-inbox-socket.md](contracts/agent-api-inbox-socket.md). | Pass |
| Test first | Table tests per requirement ID before code; `gofmt`, `go vet`, `go test -race`. | Pass |

## Project Structure

### Documentation (this feature)

```text
specs/001-agent-inbox/
├── spec.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
└── contracts/
    ├── agent-api-inbox-socket.md
    └── homelab-inbox-cli.md
```

### Source Code

```text
terminal-lobby/
├── agent-api/
│   ├── inbox.go              # socket, routes, members, rules (rewritten)
│   ├── inbox_store.go        # store interface, pgx implementation, migrations
│   ├── inbox_watch.go        # broadcaster and streamed watch
│   ├── inbox_sql/            # embedded migrations
│   └── inbox_*_test.go
├── inboxwire/                # peercred + wire types; header.go, token.go, key.go deleted
├── agent-api/inbox_sql/          # US9: migration adding messages.sender_t3_thread (R16)
├── agent-api/inbox*.go           # store it; owner_t3_thread on each watch line (R16)
├── inboxwire/                    # SendRequest.T3Thread, WatchLine.OwnerT3Thread
├── tmux-api/inbox_deliver.go     # US9: owner lookup, Answer thread launch, send, delivery.json (R15-R18)
├── tmux-api/inbox_deliver_test.go  # one test per owner.* and auto.* ID, fake inbox and fake T3
├── tmux-api/prefs.go             # notify.autoAnswer, default on (R19)
├── frontend-v2/                  # bell panel switch "Agents answer new conversations"
├── devvm/agent-api.service   # comments updated; EnvironmentFile already present
├── packaging/                # tl-inbox removed; postinst removes /var/lib/agent-api/inbox.key
├── release/manifest.go       # bin/tl-inbox removed
├── tl-inbox/                 # deleted
├── t3client/upload.go        # deleted with its test
└── .github/workflows/release.yml  # postgres:18 service for the Go tests

infra/
├── cli/cmd_inbox.go, inbox_client.go, inbox_*_test.go   # homelab inbox
├── cli/capabilities.go                                  # homelab how route to homelab inbox (discover.homelab-how)
├── stacks/dbaas/modules/dbaas/inbox_db.tf               # role + database (ha_london pattern)
├── playbooks/devvm.yml                                  # TL_INBOX_DATABASE_URL into /etc/terminal-lobby.local.conf
├── scripts/workstation/managed-settings.json            # allow Bash(homelab inbox:*)
└── stacks/monitoring/.../prometheus_chart_values.tpl    # TLInboxDown reworded, store alert
```

**Structure Decision**: The store and its rules live in agent-api, next to the socket that already proves identity. Everything a person or agent runs lives in the `homelab` CLI, which already reaches every user and every tool.

## Rollout order

1. infra: database role and password (Vault KV), playbook renders `TL_INBOX_DATABASE_URL` (`--check --diff` first). agent-api ignores it until step 2.
2. terminal-lobby: agent-api store and socket API, removals, release. The inbox starts on install.
3. infra: `homelab inbox`, managed allow rule, alerts, docs. Provisioning rebuilds `homelab`.
4. Lobby bell (2026-12-21 addition, US8): tmux-api inbox routes and bridge, the watch-fed badge and push, the bell panel in frontend-v2, the T3 hand-off route; infra adds tmux-api to the per-user sudo grant.
5. Live check: send, read, watch and reply between wizard and a second member, with the member's consent.
6. Conversation owners and Answer threads (2027-01-02 addition, US9): agent-api column and watch field, tmux-api `inboxDeliver`, prefs and panel switch, release. The `watch.opt-in` test in `agent-api/inbox_test.go` is renamed to `watch.resume`, whose behaviour it checks. Then infra: `homelab inbox` sends `T3CODE_THREAD_ID` and prints the T3 line (R19); agent-api ignores an unknown field until step 6's release is on the box, so the release goes first. Live check: from a T3 thread of Anca's (with her consent) send wizard a question; an Answer thread opens in wizard's T3 within 30 s and answers; the answer lands in Anca's sending thread, which waits; a second message reaches the same Answer thread.

## Complexity Tracking

| Item | Why needed | Simpler alternative rejected because |
|---|---|---|
| First SQL driver (pgx) | Viktor chose Postgres for a backed-up store (`store.database`) | SQLite is outside the backed-up database (ADR-0052) |
| Delivery state file per member | `owner.once` across restarts needs the last handled id, and an Answer thread owns its conversation before it has sent | agent-api read state cannot tell "delivered" from "read in the lobby" |
| Non-rotating database password | agent-api holds no Vault token; the `ha_london` precedent renders a KV password into a root-owned env file | A periodic Vault token for agent-api adds a Vault client and token renewal to the lobby for one password (research R1) |
