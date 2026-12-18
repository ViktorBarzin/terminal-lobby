# Implementation Plan: Agent inbox

**Branch**: `wizard/agent-inbox` | **Date**: 2026-12-17 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/001-agent-inbox/spec.md`

## Summary

People's agents on the devvm exchange messages across their own T3 servers. A stdio MCP tool, `tl-inbox`, runs as the sender's OS user inside a T3 thread and offers `send`, `reply` and `contacts`. It talks to agent-api over a local Unix socket. agent-api takes the sender from the socket's peer credentials and delivers through the T3 client it already has: it mints a credential for the recipient's T3 and calls T3's own MCP tools to open a Supervised thread in the recipient's `~/code` project, placed in the T3 thread group "Inbox", or to send into the thread named by a reply address. The header on each message carries a signed reply token that works from any of the recipient's threads, so a conversation follows whichever thread spoke last and agent-api stores no conversations. The only state is the reply-token key file, an in-memory per-sender rate window and an in-memory repeated-reply count (24 h).

## Technical Context

**Language/Version**: Go 1.25 (agent-api module, new `tl-inbox` module)

**Primary Dependencies**: `terminal-lobby/t3client` (credential minting through `sudo -n t3-mint`, port lookup from `/etc/t3-serve/dispatch.json`, `t3client.Call`), `terminal-lobby/authuser`, Go standard library (`net`, `syscall.GetsockoptUcred`). `tl-inbox` speaks MCP over stdio with the minimal JSON-RPC subset used by `tl-browser`; no new third-party module.

**Storage**: None for conversations. `$STATE_DIRECTORY/inbox.key` (32 bytes, 0600) for reply tokens. Rate counter in memory; a restart of agent-api resets it.

**Testing**: `go test -race` table tests. A fake T3 MCP server (as in `agent-api/mcp_integration_test.go`) records the tool calls. Every test names the requirement ID it covers.

**Target Platform**: The devvm (Linux), installed from the terminal-lobby Debian package.

**Project Type**: Service extension plus a CLI-style stdio tool.

**Performance Goals**: `outcome.delivery-under-5s`: a send returns within 5 s when the recipient's T3 answers. Attachment upload is bounded by the 25 MB cap.

**Constraints**: A sender's identity comes only from `SO_PEERCRED`. The socket is world-connectable (`0666` in a `0755` runtime directory) because identity, not reachability, is the gate. A reply is trusted only through its HMAC reply token, bound to the recipient's uid; the key persists in agent-api's state directory (see research R3).

**Scale/Scope**: Five people with T3 servers, tens of messages a day.

## Constitution Check

| Principle | Check | Result |
|---|---|---|
| Every request runs as its own OS user | The sender is the peer's uid. agent-api acts on the recipient's T3 only to deliver a message, through the credential it already holds for each user (ADR-0046). It reads files only through `tl-inbox`, which runs as the sender. | Pass |
| Runnable by anyone, not only on this box | Members come from the T3 dispatch file and the user map, not from the homelab roster. With one user there is nobody to message, and nothing breaks. No Authentik dependency. | Pass |
| The box installs a versioned package | `tl-inbox` ships in the Debian package at `/usr/local/bin/tl-inbox`. Registration per user is in infra's provisioning script, as `tl-browser` is. | Pass |
| The lobby reaches T3 only through T3's MCP endpoint | Delivery uses only T3 MCP tools through `t3client`. | Pass |
| Shared rules live in one Go module | The header format and the peer-credential check live in a new shared module `inboxwire`. agent-api and `tl-inbox` both join it with a `replace` edge. | Pass |
| Test first | Table tests per requirement ID before code; `gofmt`, `go vet`, `go test -race`. | Pass |

Re-checked after Phase 1: no change.

## Project Structure

### Documentation (this feature)

```text
specs/001-agent-inbox/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── tl-inbox-mcp-tools.md
│   └── agent-api-inbox-socket.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
inboxwire/                 # shared: header encode/decode + HMAC tag, request/response types
├── header.go
└── header_test.go
agent-api/
├── inbox.go               # socket listener, peer creds, routing, loop and rate rules
├── inbox_deliver.go       # T3 calls: project ensure, thread launch/send, attachments, thread read
├── inbox_test.go
└── main.go                # starts the inbox listener next to the TCP listeners
tl-inbox/                  # stdio MCP server, runs as the sender
├── main.go
├── tools.go               # send, reply, contacts
└── tools_test.go
packaging/build-deb.sh     # adds tl-inbox to the service build loop
packaging/verify-deb.sh    # asserts /usr/local/bin/tl-inbox is in the package
devvm/agent-api.service    # RuntimeDirectory=agent-api, RuntimeDirectoryMode=0755
```

Outside this repo, in infra and in the same change set:

```text
scripts/t3-provision-users.sh   # install_inbox(): claude mcp add --scope user tl-inbox -- /usr/local/bin/tl-inbox, if absent
playbooks/devvm.yml             # managed-settings permissions.allow += mcp__tl-inbox__reply, mcp__tl-inbox__contacts
```

**Structure Decision**: Extend agent-api, which already holds a T3 credential for every user, and add one stdio tool and one shared module. No new service, unit or store.

## Complexity Tracking

No constitution violations.
