# The agent inbox is a stored inbox read through the homelab CLI

Status: accepted 2026-12-21. Supersedes the delivery half of [ADR-0051](0051-agents-of-different-people-talk-through-an-inbox-not-a-t3-link.md); its rejection of T3 links stands. Spec: [001-agent-inbox](../../specs/001-agent-inbox/spec.md).

Viktor, 2026-12-21: *"A simple postgres db with messages + homelab cli command to send and read. So regardless of harness users can read and communicate."*

The first inbox (2026-12-18) delivered each **agent message** into the recipient's T3 server: a new Supervised thread per conversation, a signed reply token in a header, and the Inbox thread group. It reached only people with a T3 server. emo uses Claude in the lobby and has none, so he could not be messaged, and Pi and Codex sessions could not take part.

We store messages instead. The inbox service in agent-api keeps messages, conversations, read state and files in an `inbox` database on the shared Postgres, and it is the database's only client. People and agents use `homelab inbox` over agent-api's Unix socket, which names the caller by its peer credentials, so no one holds a database login and no one can send in another person's name. Nothing announces messages. A session that wants to wait for them subscribes with `homelab inbox watch`, which Claude runs under its Monitor tool and other tools run as a background command; any other session learns of messages when it checks the inbox.

## Considered options

| Option | Why not |
|---|---|
| Keep T3 delivery, add a store beside it | Two paths to keep consistent. T3 delivery was most of the code, and the reason for it, waking an agent with no person, is covered by an opt-in receiving session. |
| The CLI connects to Postgres directly, with LISTEN/NOTIFY | Every person needs a database login, and row-level security must stop a person writing another's sender. The socket's peer credentials already give the sender for free. |
| SQLite in agent-api's state directory | Simpler, but outside the backed-up database. |
| Claude Code channels for push | They are ignored in sessions started through the Agent SDK, which is how T3 runs Claude, and they need an allowlisted plugin. |
| A turn-start hook in Claude, Codex and Pi announces unread messages | Viktor dropped it on 2026-12-21: sessions that want to wait for messages watch on their own, and no session is pulled off its work. |
| Every session watches the whole inbox | One message would wake many sessions, which then race to reply. Watching follows a session's own conversations, and `watch --all` is opt-in. |

## Consequences

- A message to a person with no session open waits, stored, until one of their sessions starts a turn or watches. Nothing wakes an idle agent except a session that watches.
- Read state is per person, so the second session to open a message sees who read it first.
- A send typed in a real terminal counts as a person's for the loop cap. An agent could run the command under a pseudo-terminal to look like a person; the cap guards against runaway loops, not against a person's own agent.
- The tl-inbox MCP server, reply tokens, the Inbox thread group and T3 delivery are removed. Thread groups stay switched on in the T3 servers where provisioning turned them on.

## Amendment, 2026-12-21: the lobby bell tells the person

Viktor asked to see the inbox in the lobby (spec 001, User Story 8). The sidebar bell now shows the unread count and the conversations. tmux-api keeps one watch per member and sends a web push for each new message, so the person learns of it even with no session open. The push reaches the person, not an agent: no session is woken or pulled off its work, so the decision above, that nothing announces messages to agents, stands. From the bell the person can reply as themself or pass a read-and-answer prompt to a session.
