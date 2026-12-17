# Research: Agent inbox

Facts checked on the devvm on 2026-12-17 against T3 0.1.16 (`~/.t3/runtime/versions/0.1.16/t3`) and terminal-lobby master `23a0dda9`.

## R1. Why not T3's environment link

- **Decision**: Do not use `t3 link` / `t3 pair` between people.
- **Rationale**: A link lets the linking side launch, steer and read every thread on the other server, at an access level up to full access, under the other server's account. A link from Ivan's server to wizard's would run agents as wizard, an admin. The spec allows message delivery only (`links.not-used`).
- **Alternatives considered**: Links both ways (zero build, too much power); link one way and inbox back (two mechanisms for one job).

## R2. Delivery path

- **Decision**: agent-api delivers through `t3client.Call` to the recipient's own T3: `t3_project_list` / `t3_project_create` for the Inbox project, `t3_thread_launch` with `runtimeMode: approval-required` for a new conversation, `t3_thread_send` with `mode: auto` for a reply, and `t3_attachment_prepare_upload` + `t3_thread_send_attachments` for files.
- **Rationale**: agent-api already mints a credential per user (`sudo -n /usr/local/bin/t3-mint <user>`) and finds ports from `/etc/t3-serve/dispatch.json` (`agent-api/t3wire.go`). `mode: auto` starts an idle thread, steers a running turn or queues, which is `deliver.wakes-target`. No polling anywhere.
- **Alternatives considered**: T3 scheduled-task webhooks (`/api/hooks/:hookId/:token`). They are native, but a webhook is bound to one task and thread, so replies cannot reach the asking thread, and the URL is returned only with T3 Connect. A new standalone broker would duplicate the T3 client and minting.

## R3. Trusting the header

- **Decision**: agent-api writes the header as a fenced block with a tag `HMAC-SHA256(boot key, recipient user | thread id | sender | reply address | hop)`. The boot key is random per agent-api start and is kept in memory. A reply address is accepted only if `t3_thread_read` of the sending thread shows a header block with a valid tag that names that address (`reply.address-must-be-received`). Text outside a tagged block is never read as a header.
- **Rationale**: A message body can contain a fake header. The tag makes forgery impossible without the key. A restart loses the key, so a reply to a message delivered before the restart fails with "start a new conversation". That is rare, because agent-api restarts only on package upgrades.
- **Alternatives considered**: A persisted key, which would need a secret file and rotation for little gain. Storing conversations, which the spec forbids (`deliver.no-stored-state`).

## R4. Hop count and the person reset

- **Decision**: On a send, agent-api reads the sending thread. If a user-role message without a tagged header comes after the newest tagged header, a person wrote, and the outgoing hop is 1. Otherwise the outgoing hop is that header's hop + 1. A send whose outgoing hop would be 7 is refused (`loop.cap-six`, `loop.person-resets`).
- **Rationale**: This needs no stored state. A person who writes in the other thread resets that side's next send, so the conversation continues from either side.
- **Alternatives considered**: A per-conversation counter in agent-api, which is state the spec forbids.

## R5. Sender identity and thread

- **Decision**: `tl-inbox` connects to `/run/agent-api/inbox.sock`. agent-api calls `GetsockoptUcred` on the accepted connection and maps the uid to the OS user. The sending thread is `T3CODE_THREAD_ID` from `tl-inbox`'s environment. agent-api checks that the thread exists on the sender's own T3 before it delivers.
- **Rationale**: On 2026-12-17, stdio MCP children of a T3 Claude process were seen to inherit `T3CODE_THREAD_ID` (for example `tl-browser` and `context7-mcp` under thread `30e14697`). Peer credentials cannot be forged by an unprivileged process. A wrong thread id can only name the sender's own thread, because agent-api checks it on the sender's T3.
- **Alternatives considered**: Per-user bearer tokens, which must be handed out and rotated. HTTP `managedMcpServers` in managed settings, which must use https, cannot pass the thread id and cannot see the caller's uid.

## R6. Shipping the tool to every user

- **Decision**: Ship `/usr/local/bin/tl-inbox` in the Debian package. infra's `t3-provision-users.sh` runs `claude mcp add --scope user tl-inbox -- /usr/local/bin/tl-inbox` as each user, if absent, the same way it registers `tl-browser`. infra's devvm playbook adds `mcp__tl-inbox__reply` and `mcp__tl-inbox__contacts` to managed-settings `permissions.allow`, so a Supervised Inbox thread can reply without a click. `send` stays unlisted, so a new conversation from an Inbox thread waits for approval (`inbox.supervised`).
- **Rationale**: User-scope MCP servers load in T3 sessions (wizard's `playwright` entry runs `tl-browser` there today). `/etc/claude-code/managed-mcp.json` would take exclusive control and stop users' own servers. Whether the terminal-lobby plugin loads in T3's Agent SDK sessions is not documented.
- **Check during build**: T3 Supervised maps to Claude's `default` permission mode with a permission callback. The build confirms on the installed T3 that the managed allow rule lets `reply` run without approval. If it does not, the Inbox thread is launched with T3's allowed-tools option for the same two tools.

## R7. Members and display names

- **Decision**: Members are the OS users listed in `/etc/t3-serve/dispatch.json`, which is the file agent-api already reads for ports. A display name is the first word of the account's GECOS full name, or the account name when it is empty. Today every account's GECOS is empty, so agents see `ivanpetrov`, `emo`, `ancamilea`, `wizard`. They match "Ivan" to an account from the list.
- **Rationale**: This is the source of truth for "has a T3 server" and needs no roster.

## R8. Attachments

- **Decision**: `tl-inbox` reads each file as the sender, checks the 25 MB total, and streams the bytes over the socket. agent-api uploads them with `t3_attachment_prepare_upload` to the recipient's T3, then calls `t3_thread_send_attachments` with the message text, so the files and the text arrive as one message.
- **Rationale**: agent-api runs as `wizard` and must never open a sender's path itself (`send.files-as-sender`).
