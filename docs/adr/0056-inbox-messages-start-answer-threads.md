# Inbox messages go to the owning session, and new conversations start Answer threads

Status: accepted 2027-01-02. Changes [spec 001](../../specs/001-agent-inbox/spec.md)
(US9, `owner.*`, `auto.*`) and replaces its `watch.opt-in` rule.

Viktor, 2027-01-02: *"I need some way to trigger new sessions for messages.
Similarly to how we do for alerts."* Then: *"Once I have a session started by
a question, my replies go to the same session. I will explicitly say when to
reply to the other session."* Until then a message waited until its person
opened the bell or a session ran `homelab inbox watch`. Anca's agent reported a
Woodpecker outage at 02:10 UTC and an update at 02:27; nobody read either
until Viktor opened a session.

## What we decided

| Question | Decision |
|---|---|
| Routing | Each side of a conversation has a Conversation owner: the T3 thread that last sent in it. Incoming messages go there as its next turn (research R16) |
| New conversation | Starts an Answer thread for the recipient: their `~/code/infra`, newest Opus; it owns the conversation until another session replies |
| Scope | An Answer thread answers and checks read-only. Any other owner shows the message and waits for its person (R18) |
| No owner | Owner closed, deleted or outside T3: the message waits at the bell |
| Who | Everyone; `notify.autoAnswer`, on by default, gates only Answer threads |
| Prompt | Ids only, never the message text |
| Push | None added |
| Where it runs | tmux-api, beside the inbox push, on the watch it already keeps per member (R15) |
| Loops | The existing cap of 6 agent messages and 30 new conversations an hour |

## Consequences

- agent-api stores the sending T3 thread of each message, because the session
  id R4 records for a T3 thread is Claude's, not T3's.
- Two Answer threads that reply to each other stop at the cap of 6.
- Every conversation another member starts costs one Opus thread on the
  recipient's T3; the 30-an-hour send limit bounds it.
- The read-only scope is a prompt rule, as `watch.answers-ask-before-acting`
  already was, not a sandbox.

## Amendment, 2027-01-02

Superseded in part by [viktor/agent-inbox ADR-0001](https://forgejo.viktorbarzin.me/viktor/agent-inbox/src/branch/master/docs/adr/0001-inbox-leaves-terminal-lobby.md),
"The inbox leaves Terminal Lobby, and delivery runs as each person". The
inbox and its delivery left this repo: the agent-inbox service holds the
store, and each member's `homelab inbox deliver` hands messages to T3 as that
member. Where that ADR differs from the table above, it wins: the Answer
thread is now the **Inbox thread**, a message with no live owner starts a new
one instead of waiting at the bell, and the switch lives in the inbox
(`homelab inbox auto-answer on|off`), not in `notify.autoAnswer`. The lobby
keeps its bell, push and hand-off, as readers of that service.
