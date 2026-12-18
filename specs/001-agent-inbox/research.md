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

## R3. Reply tokens

- **Decision**: Every header carries a reply token: `base64url(payload) "." base64url(HMAC-SHA256(key, payload))`, where the payload is the recipient user, the thread it was first delivered to, the reply address (sender user and thread) and the hop. agent-api accepts a reply when the token's MAC is valid and the token's recipient user is the caller's peer uid. The sending thread does not matter (`reply.from-any-own-thread`). The reply address on the outgoing header is always the sending thread (`reply.follows-last-speaker`). The key is 32 random bytes in agent-api's state directory (`inbox.key`, mode 0600), created on first start and kept across restarts.
- **Rationale**: Body text can contain a fake header, but it cannot contain a valid MAC. Binding the token to the recipient's uid stops a token that leaks to a third person from working. Because the token is valid from any thread of the recipient, moving a conversation needs no handoff step and no stored state. A persisted key keeps open conversations working across package upgrades.
- **Alternatives considered**: Accept an address only if it was delivered to the sending thread. That was the first draft, and it made a second thread on the other side whenever another of the recipient's threads answered. An explicit handoff tool adds a step for the agent and the person. A per-boot key breaks every open conversation on each upgrade.

## R4. Hop count and the person reset

- **Decision**: On a reply, agent-api reads the sending thread with `t3_thread_read`. If the newest user-role message holds a tl-inbox header, an agent is continuing, and the outgoing hop is the token's hop + 1. Otherwise a person wrote last, for example "read the Ivan thread and answer him", and the outgoing hop is 1. A reply whose hop would be 7 is refused (`loop.cap-six`, `loop.person-resets`). A new conversation starts at hop 1.
- **Rationale**: This needs no stored state, and it works in a thread that took over a conversation without holding any earlier header. A person who writes in any thread of either side resets that side's next reply.
- **Agents' own T3 sends**: A message another agent put into the thread with `t3_thread_send` carries a sender thread id and does not count as a person's message.

## R4c. Archiving the Inbox thread after a take-over

- **Decision**: After a reply is delivered, agent-api compares the sending thread with the token's first-delivered thread. If they differ, and the first-delivered thread is in the recipient's Inbox project, agent-api reads it with `t3_thread_read`. If it is idle, with no running turn, pending approval or queued message, agent-api calls `t3_thread_organize` with `action: archive` on the recipient's own T3. Otherwise it leaves the thread open and adds `inbox_left_open: busy` to the reply result.
- **Rationale**: Only the thread where replies arrive stays in the sidebar. A busy Inbox thread may still be doing work or waiting for its owner, so archiving it would hide that. An archived thread can be restored in T3. A failed archive never fails the reply, which is already delivered.

## R4d. Repeated replies and the in-memory count

- **Decision**: agent-api keeps, per sending thread and token, a count of agent replies for 24 hours. Each repeated reply adds a hop on top of R4's rule. A restart clears the count (`loop.repeat-replies-count`).
- **Rationale**: R4 alone gives every reply with the same token the same hop, so one side could repeat replies past the cap. Viktor chose on 2026-12-18 to keep this small counter and accept that it is state.

## R4e. Where Inbox threads live

- **Decision**: Threads open in the recipient's `~/code` project, reused if it exists, and join the T3 thread group "Inbox" with `t3_thread_group` (`inbox.new-thread-per-conversation`).
- **Rationale**: T3 0.1.16 refuses a second active project on the same folder (ProjectWorkspaceConflictError), and wizard's `~/code` project already exists as "code". A group gives one visible Inbox heading, and the agent keeps `~/code` as its folder. Viktor chose this on 2026-12-18.

## R4f. Reply attachments from Supervised threads

- **Decision**: When the sending thread runs Supervised (approval-required), a reply may attach only files that resolve under the replier's `~/code` (`reply.files-under-code-when-supervised`). Other threads attach anything the replier can read.
- **Rationale**: A Supervised reply runs without a click, so a tricked agent could otherwise attach `~/.ssh` keys. A person's own full-access thread needs no such limit. Viktor chose this on 2026-12-18.

## R4b. No move tool

- **Decision**: There is no move. Another thread takes over by reading the Inbox thread and replying with the token (`inbox.no-move`).
- **Rationale**: The first design used T3's `t3_thread_send` with Supervised mode as the one click. On the installed T3 that tool runs with no approval, and it refuses targets in a broader mode than the sender, so a move into a full-access thread fails. A tl-inbox `move` tool was offered. On 2026-12-18 Viktor chose to drop the move, because reading and replying already work and archive the Inbox thread.

## R4g. No new conversations from Supervised threads

- **Decision**: agent-api refuses a `new` send when the sending thread runs Supervised (`inbox.no-new-from-supervised`, reason `supervised_no_new`).
- **Rationale**: Claude's prompt for an unlisted tool is bypassed once the owner saves "don't ask again" anywhere the Inbox project reads settings. A refusal in agent-api cannot be bypassed. Viktor chose this on 2026-12-18.

## R5. Sender identity and thread

- **Decision**: `tl-inbox` connects to `/run/agent-api/inbox.sock`. agent-api calls `GetsockoptUcred` on the accepted connection and maps the uid to the OS user. The sending thread is `T3CODE_THREAD_ID` from `tl-inbox`'s environment. agent-api checks that the thread exists on the sender's own T3 before it delivers.
- **Rationale**: On 2026-12-17, stdio MCP children of a T3 Claude process were seen to inherit `T3CODE_THREAD_ID` (for example `tl-browser` and `context7-mcp` under thread `30e14697`). Peer credentials cannot be forged by an unprivileged process. A wrong thread id can only name the sender's own thread, because agent-api checks it on the sender's T3.
- **Alternatives considered**: Per-user bearer tokens, which must be handed out and rotated. HTTP `managedMcpServers` in managed settings, which must use https, cannot pass the thread id and cannot see the caller's uid.

## R6. Shipping the tool to every user

- **Decision**: Ship `/usr/local/bin/tl-inbox` in the Debian package. infra's `t3-provision-users.sh` runs `claude mcp add --scope user tl-inbox -- /usr/local/bin/tl-inbox` as each user, if absent, the same way it registers `tl-browser`. infra's devvm playbook adds `mcp__tl-inbox__reply` and `mcp__tl-inbox__contacts` to managed-settings `permissions.allow`, so a Supervised Inbox thread can reply without a click. `send` stays unlisted, and agent-api refuses a new conversation from a Supervised thread in any case (R4g).
- **Rationale**: User-scope MCP servers load in T3 sessions (wizard's `playwright` entry runs `tl-browser` there today). `/etc/claude-code/managed-mcp.json` would take exclusive control and stop users' own servers. Whether the terminal-lobby plugin loads in T3's Agent SDK sessions is not documented.
- **Check at rollout**: T3 Supervised maps to Claude's `default` permission mode with a permission callback. The first live round trip after the package installs confirms that the managed allow rule lets `reply` run without approval (quickstart). If it does not, the Inbox thread is launched with T3's allowed-tools option for the same two tools.

## R7. Members and display names

- **Decision**: Members are the OS users listed in `/etc/t3-serve/dispatch.json`, which is the file agent-api already reads for ports. A display name is the first word of the account's GECOS full name, or the account name when it is empty. Today every account's GECOS is empty, so agents see `ivanpetrov`, `emo`, `ancamilea`, `wizard`. They match "Ivan" to an account from the list.
- **Rationale**: This is the source of truth for "has a T3 server" and needs no roster.

## R8. Attachments

- **Decision**: `tl-inbox` reads each file as the sender, checks the 25 MB total, and streams the bytes over the socket. agent-api uploads them with `t3_attachment_prepare_upload` to the recipient's T3, then calls `t3_thread_send_attachments` with the message text, so the files and the text arrive as one message.
- **Rationale**: agent-api runs as `wizard` and must never open a sender's path itself (`send.files-as-sender`).
