# Research: Agent inbox (stored)

Facts gathered 2026-12-21 on the devvm. Claude Code 2.1.353, codex-cli 0.179.0, pi 1.10.0, T3 0.1.17-nightly.20261218.

## R1 Database login for agent-api

- **Decision**: A Postgres role `inbox` that owns database `inbox`, created by a `null_resource` in `stacks/dbaas/modules/dbaas/inbox_db.tf` the way `ha_london_db.tf` does it. Its password lives in Vault KV `secret/terminal-lobby` key `inbox_db_password`, with a `password_version` input that re-runs the provisioner. `playbooks/devvm.yml` renders `TL_INBOX_DATABASE_URL` into `/etc/terminal-lobby.local.conf` (root, 0640), the same task that renders `TELEMETRY_WRITE_KEY`. agent-api reads it through its existing `EnvironmentFile`. CONNECTION LIMIT 4, and the role is added to the connection budget table in infra `docs/agents/databases.md`.
- **Rationale**: agent-api holds no Vault token. No devvm daemon reads `database/static-creds` at runtime today; the only readers are interactive scripts using a person's own token.
- **Alternatives considered**: A Vault static role with a weekly rotation, read through an orphan periodic token like `claude-auth-sync@.service`: adds a Vault client and token renewal to agent-api for one password. wizard's own `~/.vault-token`: an admin token, rejected.

## R2 Go driver

- **Decision**: `github.com/jackc/pgx/v5`, `pgxpool` for the pool, `bytea` for file bytes. Check the exact API with `go doc` at build time; Context7's quota was spent on 2026-12-21.
- **Rationale**: No SQL driver exists in either repo, so there is nothing to reuse. pgx is the maintained native driver.
- **Alternatives considered**: `lib/pq`, in maintenance mode.

## R3 Watch transport

- **Decision**: `GET /inbox/watch` answers with a streamed `application/x-ndjson` body. agent-api fans out each committed insert to open watches through an in-process broadcaster. A watch first sends rows after `after` from the database, then live rows, deduplicated by id. A heartbeat line every 25 s finds dead clients.
- **Rationale**: agent-api is the database's only writer (`store.one-client`), so it knows of every insert without `LISTEN/NOTIFY`.
- **Alternatives considered**: Postgres `LISTEN/NOTIFY`: only needed when several writers exist. Long polling: the CLI would poll, which the spec forbids.

## R4 Session identity

- **Decision**: The CLI names the calling session with the first set variable of `AGENT_SESSION_ID`, `CLAUDE_CODE_SESSION_ID`, `PI_SESSION_ID`, `CODEX_THREAD_ID`, `CODEX_SESSION_ID`, plus `T3CODE_THREAD_ID` when set, and the tool (`claude`, `t3`, `pi`, `codex`, `terminal`). This follows `/usr/local/bin/presence`'s order. A shell with none of them is `terminal`.
- **Rationale**: Every harness here exposes one of these inside its shell tool. A subagent shares its parent's id, which is fine for "read by".
- **Alternatives considered**: tmux session names: a lobby Claude can sit in a prewarm slot name such as `__terminal_lobby_prewarmed_pool_slot__…`.

## R5 Person or agent

- **Decision**: The CLI sets `person: true` when stdin and stdout are both terminals. agent-api uses it only for the hop count (`loop.person-is-terminal`).
- **Rationale**: Agents' shell tools run commands without a terminal. The cap exists against runaway loops, not against a person's own agent (ADR-0052).

## R6 Turn-start notice per tool

- **Decision**: One entry in infra `scripts/workstation/agent-hooks/hooks.json` on `UserPromptSubmit` for `claude: hook` and `codex: hook`, running `homelab inbox notice`. It prints the notice to stdout, which both tools add to the agent's context, and prints nothing when there is nothing unread or agent-api does not answer within 300 ms. Pi gets new code in `pi-extension.js` on `before_agent_start`, because its `UserPromptSubmit` mapping acts only on blocks and ignores added context.
- **Rationale**: Managed hooks already run in T3-driven Claude sessions; scan-guard is one. Claude's added context is capped at 10,000 characters, and the notice is a few lines.
- **Check at build**: that Codex 0.179 adds `UserPromptSubmit` stdout to context, which its docs state; no Codex process was running to observe it.

## R7 Subscribing per tool

- **Decision**: `send` and `reply` print the watch command for their conversation, `homelab inbox watch --conversation <id> --after <message id>`. Claude runs it under its Monitor tool and re-arms it with `--after` when the 30-minute limit ends it. Pi's extension starts `homelab inbox watch --session <PI_SESSION_ID>` on `session_start`, which streams replies in conversations that session sent or replied in, and pushes each with `pi.sendMessage(…, {triggerTurn: true, deliverAs: "followUp"})`.
- **Rationale**: Claude Code channels are ignored under the Agent SDK, which T3 uses, and MCP events do not work in `bypassPermissions`. Pi documents `triggerTurn` for idle sessions (`docs/extensions.md`, example `file-trigger.ts`).

## R8 Files

- **Decision**: `send` and `reply` carry files as multipart parts read by the CLI as the sender (`send.files-as-sender`). agent-api stores bytes in `inbox_file`. `read` returns them in the JSON as base64, and the CLI writes them under `~/inbox/<conversation id>/` as the reader, adding `-1`, `-2` before the extension on a name clash. An hourly agent-api job sets `bytes = NULL, expired_at = now()` on files older than 30 days.
- **Rationale**: agent-api runs as wizard and must not write into other homes (constitution, first principle).

## R9 Members

- **Decision**: Members are the OS users in `/etc/ttyd-user-map` (world-readable, generated from the roster), re-read on each request. The display name is the first word of the account's full name, else the account name.

## R10 No permission prompts

- **Decision**: Managed settings allow `Bash(homelab inbox:*)` for Claude. Pi has no permission prompts. Codex: add a prefix allow rule through the managed requirements if its approval policy would ask; check at build.
- **Check at rollout**: that a T3 thread in Supervised mode runs `homelab inbox reply` without asking under the managed allow rule.

## R11 What goes

- terminal-lobby: `tl-inbox/`, `agent-api/inbox_deliver.go`, `t3client/upload.go` and their tests; `inboxwire` `header.go`, `token.go`, `key.go`; the `bin/tl-inbox` manifest entry and its packaging lines; the old delivery tests in `agent-api/inbox_test.go`; docs rows in `docs/architecture.md` and `docs/interface.md`.
- infra: already gone in cce4f56d9 (2026-12-19): `install_inbox`, `install_inbox_thread_groups`, their test, and the managed allow rules for `mcp__tl-inbox__*`. `mcp-policy.json` keeps `tl-inbox` as retired so leftover registrations are removed. Still to change: the `TLInboxDown` alert text and four docs.
- Kept: `inboxwire/peercred_linux.go`, the socket setup, `reserveNew` (30 an hour), `displayName`, metrics `tl_inbox_up` and `tl_inbox_sends_total`.
