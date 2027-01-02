# Feature Specification: The lobby's inbox bell

**Feature Branch**: `wizard/agent-inbox-store`

**Created**: 2026-12-17 (rewritten 2026-12-21)

**Status**: Draft

**Changed**: 2027-01-02, Conversation owners and Answer threads (User Story 9, `owner.*`, `auto.*`): messages are delivered into the owning T3 thread on each side, and a new conversation starts an Answer thread. This reverses `watch.opt-in`.

**Changed**: 2027-01-02, the inbox itself moved to viktor/agent-inbox (its `specs/001-agent-inbox`, ADR-0001 there): the store, socket, rules, delivery and the "Agents answer new conversations" switch left this repo, so removing the lobby leaves messaging working. This spec keeps only the lobby's bell, a reader of that service: User Story 8, the `lobby.*` requirements and `outcome.lobby-one-click`. User Stories 1 to 7 and 9, and every other requirement and outcome, are in agent-inbox's spec, where the Answer thread is now the **Inbox thread**.

**Input**: User description: "A simple postgres db with messages + homelab cli command to send and read, so regardless of harness users can read and communicate. Agents can even subscribe to new messages so they don't have to poll." The lobby's part: show each member their inbox and let them act on a message in one click.

## User Scenarios & Testing *(mandatory)*

User Stories 1 to 7 and 9 (asking, any tool, receiving sessions, trust, contacts, loops, files, owners and Inbox threads) moved to viktor/agent-inbox `specs/001-agent-inbox/spec.md`, with their numbers.

### User Story 8 - See the inbox in the lobby and act on it in one click (Priority: P1)

emo works in the lobby and does not know about `homelab inbox`. The bell in the lobby's sidebar shows a red 1, and his phone shows "Viktor sent you a message". He clicks the bell, and the panel lists the message. He opens it in the panel and either types "yes, still the old host" and sends it himself, or passes it to the tv session that knows the answer, or to a new session. The session reads the message and replies through the inbox.

**Why this priority**: Without it, a person learns of a message only when an agent happens to check. The lobby is where every member already works.

**Independent Test**: Store a message for a member. Open the lobby as that member, check the bell's count, open the message in the panel, send a reply typed there, and pass a second message to an existing session and to a new one. Check that each reply is stored in the conversation and that each session received the hand-off prompt.

**Acceptance Scenarios**:

1. **Given** emo has 2 unread messages, **When** the lobby is open, **Then** the sidebar bell shows 2, and the tab title and app icon count them.
2. **Given** a new message to emo is stored, **When** emo has push notifications on, **Then** his devices show "<sender> sent you a message: <topic>", and tapping it opens the lobby with that conversation in the bell's panel.
3. **Given** the bell's panel is open, **When** emo clicks a message, **Then** the panel shows the conversation with its trust header, a reply box and "Pass to session", and the message counts as read by the lobby.
4. **Given** emo types a reply in the panel and sends it, **When** it is stored, **Then** it counts as a person's message: its hop is 1, and the other side sees it as written by emo.
5. **Given** emo passes a message to an existing agent session or T3 thread, **When** he picks it, **Then** that session receives a prompt to read the message by its id and answer it with `homelab inbox reply`.
6. **Given** emo passes a message to a new session, **When** he chooses it, **Then** the lobby's new-session picker opens with the hand-off prompt filled in.
7. **Given** Viktor acts as emo in the lobby, **When** he opens the bell, **Then** he sees emo's inbox, and a reply he sends is stored as emo's.

### Edge Cases

- The agent-inbox service is not running: the bell shows no count, and the panel says "The inbox service (agent-inbox) is not running."
- The rest moved to agent-inbox's spec.

## Requirements *(mandatory)*

### Functional Requirements

Every requirement outside `lobby.*` moved to viktor/agent-inbox `specs/001-agent-inbox/spec.md`. The IDs below refer to it where they name one, such as `loop.person-is-terminal` and `trust.header`.

**The lobby**

- **lobby.bell-count**: The lobby's sidebar bell MUST show the signed-in person's unread message count, and the tab title and app icon badge MUST include it.
- **lobby.bell-panel**: Clicking the bell MUST open a panel that lists the person's conversations, unread first. The switch that turns push notifications on and off MUST move into the top of that panel.
- **lobby.open-in-panel**: Opening a message MUST show its conversation inside the panel, each message with its trust header, without leaving the session in view. Opening it MUST mark it read, with the lobby as the reading tool.
- **lobby.reply-as-person**: A reply typed and sent in the panel MUST be stored as the person's message (hop 1).
- **lobby.pass-existing**: "Pass to session" MUST offer every agent session (Claude, Codex, Pi) and T3 thread the person owns in their sidebar. Choosing one MUST send that session a prompt naming the message id, telling it to read the message with `homelab inbox read <id>` and answer with `homelab inbox reply <id>`.
- **lobby.pass-new**: "Pass to a new session" MUST open the lobby's new-session picker with the same hand-off prompt filled in.
- **lobby.push**: A new message MUST send a web push "<sender> sent you a message: <topic>" to the recipient's subscribed devices, on by default, with its own setting to turn it off. Tapping it MUST open the lobby with that conversation in the bell's panel.
- **lobby.as-the-person**: Every lobby inbox action MUST reach the inbox as the signed-in person's own account, or as the account an admin acts as, so the inbox names that account as reader and sender.
- **lobby.no-compose**: The lobby MUST NOT offer starting a new conversation; new conversations start with `homelab inbox send`.

### Key Entities

- **Inbox bell**: The sidebar bell and its panel: the lobby's view of a person's inbox in the agent-inbox service. The inbox's own entities are in agent-inbox's spec.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.lobby-one-click**: From the bell, a person can reply to a message or hand it to an existing or new session in one click after opening it.

The other outcomes moved to agent-inbox's spec.

## Assumptions

- The agent-inbox service runs on the same machine and serves `/run/agent-inbox/inbox.sock` (agent-inbox's `contracts/inbox-socket.md`).
- The people on the machine trust each other socially. The controls exist against mistakes and runaway agents, not hostile users.
- The rest moved to agent-inbox's spec.
