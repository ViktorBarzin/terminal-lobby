# Implementation Plan: The lobby's inbox bell

**Branch**: `wizard/agent-inbox-store` | **Date**: 2026-12-21, trimmed 2027-01-02 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/001-agent-inbox/spec.md`

## Summary

The inbox is the agent-inbox service (viktor/agent-inbox, ADR-0001 there): it keeps the store, serves `/run/agent-inbox/inbox.sock` and, through each member's `homelab inbox deliver`, puts messages into T3 threads. Its plan is that repo's `specs/001-agent-inbox/plan.md`. The lobby's part is the bell (User Story 8): tmux-api reaches the service's socket as the signed-in person, shows the unread count, lists and opens conversations in a panel, sends the person's replies, pushes new messages, and hands a message to a session (research R12 to R14, R20).

## Technical Context

**Language/Version**: Go 1.25 (tmux-api, inboxwire), TypeScript with Solid (frontend-v2).

**Primary Dependencies**: `inboxwire` for the wire types and socket path, `t3client` for the T3 hand-off. No database driver: the lobby opens no database.

**Storage**: None of its own. tmux-api keeps an unread count per member for 10 s and a watch cursor in memory ([data-model.md](data-model.md)).

**Testing**: `go test -race` in tmux-api against a fake socket (`tmux-api/inbox_fake_test.go`); vitest in frontend-v2. Every test names the `lobby.*` requirement it covers.

**Target Platform**: The devvm (Linux), from the terminal-lobby Debian package.

**Constraints**: Every bell action reaches the socket as the person (`lobby.as-the-person`), through `sudo -n -u <user> tmux-api -privop inbox-bridge`. The lobby delivers nothing into T3 and starts no thread.

## Constitution Check

| Principle | Check | Result |
|---|---|---|
| Every request runs as its own OS user | The bridge child runs as the person, so `SO_PEERCRED` names them. | Pass |
| Runnable by anyone, not only on this box | Without the socket the bell answers `503 inbox_unavailable` and the rest of the lobby is unaffected. | Pass |
| The lobby reaches T3 only through T3's MCP endpoint | The hand-off calls `t3client.Send`. | Pass |
| Test first | Tests per `lobby.*` ID before code; `gofmt`, `go vet`, `go test -race`, vitest. | Pass |

## Project Structure

### Documentation (this feature)

```text
specs/001-agent-inbox/
├── spec.md
├── plan.md
├── research.md
├── data-model.md               # pointer, plus what tmux-api holds in memory
├── quickstart.md
└── contracts/
    ├── agent-api-inbox-socket.md   # the lobby's routes; the socket contract is agent-inbox's
    └── homelab-inbox-cli.md        # pointer to agent-inbox
```

### Source Code

```text
terminal-lobby/
├── inboxwire/                     # wire types and SocketPath /run/agent-inbox/inbox.sock
├── tmux-api/inbox_bridge.go       # sudo bridge child (R12)
├── tmux-api/inbox_routes.go       # /inbox/unread, list, read, reply, handoff (R12, R14)
├── tmux-api/inbox_watch.go        # one watch?all=1 per member (R13)
├── tmux-api/inbox_push.go         # push of kind inbox (R13)
└── frontend-v2/                   # bell, panel, badge, title, favicon
```

Removed on 2027-01-02 (research R20): `agent-api/inbox*.go` and `inbox_sql/`, pgx from agent-api, `tmux-api/inbox_deliver.go`, `notify.autoAnswer` and the panel's "Agents answer new conversations" switch, the release workflow's Postgres service.

## Rollout order

agent-inbox research R25, step 2: this repo's release ships after agent-inbox serves its socket on the same database, and before infra enables each member's `agent-inbox-deliver`. Check after the release: the bell counts and opens messages; `/run/agent-api/inbox.sock` no longer exists.

## Complexity Tracking

| Item | Why needed | Simpler alternative rejected because |
|---|---|---|
| A sudo bridge child per request | The socket names its caller by `SO_PEERCRED` and takes no caller field | A trusted "act as" field on a socket every local user can open (research R12) |
