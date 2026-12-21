# Agents of different people talk through an inbox, not a T3 link

Status: accepted 2026-12-17; delivery into T3 superseded 2026-12-21 by [ADR-0052](0052-the-agent-inbox-is-a-stored-inbox-read-through-the-homelab-cli.md), which keeps the decision not to link T3 servers. Spec: [001-agent-inbox](../../specs/001-agent-inbox/spec.md).

Viktor, 2026-12-17: *"I want to be able to pass messages to Ivan's agent and his can talk back to us. Natively."*

T3 0.1.16 already links two servers (`t3 link`, `t3 pair`). A link lets one side's agents launch, steer and read every thread on the other server, up to full access, under the other server's account. A link from Ivan's server to wizard's would run agents as wizard, an admin. We chose to deliver **agent messages** only. agent-api takes the sender from the Unix socket's peer credentials and puts each message into the recipient's own T3 through the credential it already holds for each user (ADR-0046). A new conversation opens a Supervised thread in the recipient's **Inbox**. A reply goes to the **reply address** in the message's tagged header, so agent-api keeps no record of conversations.

## Considered options

| Option | Why not |
|---|---|
| T3 environment link, both ways | Gives the other side control of every thread, under your account |
| T3 scheduled-task webhooks | One webhook is bound to one thread, so a reply cannot reach the thread that asked. The URL needs T3 Connect |
| A standalone broker service | Duplicates agent-api's T3 client and credential minting |
| One shared Inbox thread per person | One sender's conversation would sit in the context that answers the next sender |
| A queue with retries for servers that are down | Storage for a rare case. A send fails at once and the sender is told |

## Consequences

- Any person whose OS account can reach the socket and who has a T3 server can message any other. Every person on this machine is friends or family. The loop cap of 6 **hops** and 30 new conversations an hour guard against runaway agents, not hostile users.
- An agent-api restart forgets the header key. A reply to a message delivered before the restart is refused, and the agent starts a new conversation.
- The design depends on T3's `t3_thread_launch`, `t3_thread_send` with `mode: auto`, `t3_thread_read` and the attachment tools keeping their shapes. The lobby already counts its T3 calls and alerts on failures.

## Amendment 2026-12-18: any of the recipient's threads may reply

Viktor asked for the exchange to be more seamless: the thread that knows the answer should reply, not only the Inbox thread. A reply is now accepted from any T3 thread of the person the message was sent to, if it carries the message's signed reply token. The token is bound to that person's account and works for no one else. Each outgoing message's reply address is the thread that sent it, so the conversation follows whichever thread spoke last. The token key is kept in agent-api's state directory, so a restart no longer breaks open conversations, and the restart consequence above no longer applies. Moving a message from the Inbox to another thread uses T3's own `t3_thread_send`, which waits for the owner's click in a Supervised thread. The amendment "no move tool" below supersedes this: there is no move. A transcript cannot be attached, and what a person types always goes to their own agent.

| Option | Why not |
|---|---|
| Reply only from the thread the message was delivered to | Another thread that answered had to open a second conversation |
| An explicit handoff tool | A step for the agent and the person, for what a reply token does without one |

## Amendment 2026-12-18: the Inbox thread is archived after a take-over

Viktor asked that once another thread replies, the Inbox thread is archived, so only the thread where replies arrive stays open. The reply token now names the thread the message was first delivered to. When a reply comes from a different thread and that first thread is an idle Inbox thread, agent-api archives it through T3's `t3_thread_organize`. A busy Inbox thread stays open, because it may still be working or waiting for its owner.

## Amendment 2026-12-18: no move tool, no new conversations from Inbox threads, Inbox is a thread group

The first amendment said a message moves to another thread through T3's `t3_thread_send`, approved with one click. The installed T3 runs that tool with no approval and refuses targets in a broader mode, so the move cannot work as designed. Viktor dropped the move: another thread takes over by reading the Inbox thread and replying. agent-api now refuses a new conversation started from a Supervised thread, because a saved "don't ask again" would otherwise let a tricked Inbox agent message a third person. T3 allows one active project per folder, so Inbox threads live in the recipient's `~/code` project and are grouped under a T3 thread group named "Inbox". A reply from a Supervised thread attaches only files under `~/code`.
