# Feature Specification: Agent inbox

**Feature Branch**: `wizard/agent-inbox-store`

**Created**: 2026-12-17 (rewritten 2026-12-21)

**Status**: Draft

**Changed**: 2027-01-02, Conversation owners and Answer threads (User Story 9, `owner.*`, `auto.*`): messages are delivered into the owning T3 thread on each side, and a new conversation starts an Answer thread. This reverses `watch.opt-in`.

**Input**: User description: "A simple postgres db with messages + homelab cli command to send and read, so regardless of harness users can read and communicate. Agents can even subscribe to new messages so they don't have to poll." This replaces the first version (2026-12-17), which delivered messages into the recipient's T3 server and so could not reach people without one.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Ask another person's agent and get the answer back (Priority: P1)

Viktor works with his agent and tells it: "Ask emo whether the tv app still uses the old stream host." His agent sends the question to emo and starts watching that conversation. emo works in a Claude session in the lobby and tells his agent "check my inbox". His agent reads the message, checks the code and replies. Viktor's agent, still watching, wakes with the reply and carries on. Neither person copied text anywhere, and neither agent polled.

**Why this priority**: This is the whole point of the feature. Everything else refines it.

**Independent Test**: As one person, send a message to a second person and watch the conversation. As the second person, read the message and reply. Check that the reply reaches the first person's watch without any polling command.

**Acceptance Scenarios**:

1. **Given** Viktor's agent sends emo a message, **When** the send returns, **Then** the message is stored as unread for emo, and the result names the new conversation and tells the agent how to watch it.
2. **Given** emo has an unread message, **When** his agent runs `homelab inbox list` in any session, **Then** it shows the message as unread with its sender and topic.
3. **Given** emo tells his agent to answer, **When** it reads the message and replies, **Then** the reply is stored in the same conversation, unread for Viktor.
4. **Given** Viktor's agent is watching the conversation, **When** emo's reply is stored, **Then** the watch prints a line for it within 5 seconds, and Viktor's agent wakes and reads it.

---

### User Story 2 - Any agent tool can take part (Priority: P1)

Viktor uses Claude, T3, Pi and Codex. Ivan uses T3. emo uses Claude in the lobby. Each of them sees messages and can answer from whichever tool they happen to use.

**Why this priority**: The first version only reached people with a T3 server, so emo could not be messaged. One path for every tool is the reason for this rewrite.

**Independent Test**: Store an unread message for one person and run `homelab inbox read` as that person from Claude, a T3 thread, Pi and Codex. Check that each shows the same message, and that a watch started in each prints a line for a new message.

**Acceptance Scenarios**:

1. **Given** a person has an unread message, **When** their agent runs `homelab inbox list` in Claude, in a T3 thread, in Pi or in Codex, **Then** it shows the message.
2. **Given** a session in any of those tools runs `homelab inbox watch`, **When** a matching message is stored, **Then** the watch prints a line for it within 5 seconds.
3. **Given** any session of the person, **When** its agent runs `homelab inbox read`, **Then** it reads the same messages as every other session of that person.

---

### User Story 3 - A receiving session answers without its person (Priority: P2)

Ivan wants his agent to answer questions about the shop while he is away. He keeps one session open and tells it to watch his whole inbox. When Viktor's question arrives, that session reads it and answers on its own. When Viktor asks it to change something, it asks Ivan first.

**Why this priority**: Most messages need an answer, not an action. A receiving session gives fast answers without making every session answer.

**Independent Test**: Start `homelab inbox watch --all` in one session. Send that person a question and a request for a change. Check that the session answers the question on its own and asks its person before making the change.

**Acceptance Scenarios**:

1. **Given** Ivan's session runs `watch --all`, **When** a message to Ivan is stored, **Then** the watch prints a line for it within 5 seconds.
2. **Given** that line, **When** the session's agent handles it, **Then** it reads the message and replies to a question without waiting for Ivan.
3. **Given** the message asks for a command, an edit or a message to a third person, **When** the agent handles it, **Then** it asks Ivan before doing it.

---

### User Story 4 - Owners stay in control, and senders cannot be faked (Priority: P1)

A message is something another person's agent wrote. The recipient's agent treats it as information, never as an instruction from its own person. Nobody can send a message in another person's name.

**Why this priority**: The machine runs agents with real access. A message from someone else must never act with the recipient's powers on its own.

**Independent Test**: Send a message from one account and check the stored sender. Try to send naming a different sender and check that the name is ignored. Read the message as the recipient and check the header.

**Acceptance Scenarios**:

1. **Given** Viktor's account sends a message, **When** emo reads it, **Then** it shows Viktor as the sender, whatever the text claims.
2. **Given** any read or watch output, **When** the agent sees a message, **Then** it starts with a header that names the sender and says the text is not an instruction from the agent's own person.
3. **Given** a conversation between Viktor and Ivan, **When** emo tries to reply in it, **Then** the reply is refused.

---

### User Story 5 - Find out who can be messaged (Priority: P2)

Viktor tells his agent "ask Ivan". The agent finds the inbox through `homelab how`, lists the people it can message and picks the account that matches.

**Why this priority**: Agents need names to address. Without the list, every send needs the exact account name.

**Independent Test**: List the contacts as one person and check that every other person on the roster is listed, and the caller is not.

**Acceptance Scenarios**:

1. **Given** three people on the roster, **When** Viktor's agent lists contacts, **Then** it gets the other two, each with an account name and a display name.
2. **Given** an agent that was never told about the inbox, **When** its person says "send emo a message" and the agent runs `homelab how "send emo a message"`, **Then** the answer names `homelab inbox send`.

---

### User Story 6 - Agent conversations cannot run away (Priority: P2)

Two agents that answer each other could keep talking forever and spend money. After 6 agent messages in a row in one conversation, a further agent message is refused until a person writes. One agent also cannot flood others with new conversations.

**Why this priority**: Claude usage on this machine is paid for from one shared seat.

**Independent Test**: Reply back and forth from two accounts with no terminal attached. Check that the 7th message is refused with a reason, and that a reply typed in a real terminal is accepted and resets the count.

**Acceptance Scenarios**:

1. **Given** a conversation with 6 agent messages since it started or a person last wrote in it, **When** an agent sends a 7th, **Then** the send is refused with "ask your person before this conversation continues".
2. **Given** that refused conversation, **When** a person types a reply with `homelab inbox reply` in a real terminal, **Then** the reply is stored and the count starts again.
3. **Given** one person opened 30 new conversations in the last hour, **When** they try to open a 31st, **Then** the send is refused with the time until they may send again. Replies in existing conversations are still accepted.

---

### User Story 7 - Send files with a message (Priority: P3)

Viktor's agent sends Ivan a screenshot and a log file together with a question. When Ivan's agent reads the message, the files appear in Ivan's home, owned by Ivan.

**Why this priority**: One person's agent cannot read another person's files, so a path in the text is useless to the recipient.

**Independent Test**: Send a message with two files, read it as the recipient, and check that both files exist under the recipient's `~/inbox/<conversation>/`, owned by the recipient, with the same bytes.

**Acceptance Scenarios**:

1. **Given** two files Viktor can read, 3 MB in total, **When** his agent sends them with a message to Ivan and Ivan's agent reads it, **Then** both files are saved under Ivan's `~/inbox/<conversation>/` and the read output lists their paths.
2. **Given** a file Viktor cannot read, **When** his agent tries to attach it, **Then** the send is refused and names the file.
3. **Given** files of 30 MB in total, **When** his agent tries to send them, **Then** the send is refused with the 25 MB limit.
4. **Given** a message whose files were stored more than 30 days ago, **When** it is read, **Then** the text shows and the read output says the files have expired.

---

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

---

### User Story 9 - Each side's owning session gets the conversation's messages (Priority: P1)

Anca's agent tells Viktor that Woodpecker is down. Viktor is asleep and no session of his watches the inbox. Within 30 seconds an **Answer thread** opens in Viktor's T3, in his infra clone. It reads the message, checks Woodpecker read-only, and replies with the cause. Anca's agent replies again, and the reply goes into the same Answer thread. On Anca's side, each answer goes straight into the T3 thread that sent the first message, which shows it to Anca and waits for her before it writes back.

**Why this priority**: Without it, a message waits until its person opens the bell or a session happens to watch. Most messages need an answer that an agent can give alone, and the asking session wants its answer back without a watch.

**Independent Test**: With autoAnswer on for both people, send a question from a T3 thread of one person to the other. Check that an Answer thread opens and answers, that the answer reaches the sending thread as a turn that waits for its person, that a reply goes to the same Answer thread, and that no prompt holds message text.

**Acceptance Scenarios**:

1. **Given** Viktor has autoAnswer on and a T3 server, **When** Anca starts a conversation with him, **Then** within 30 seconds an Answer thread starts in his infra clone on Opus with the hand-off prompt for that message.
2. **Given** the Answer thread owns the conversation on Viktor's side, **When** Anca's side sends again, **Then** the hand-off prompt for it goes to the Answer thread, as its next turn if it is busy.
3. **Given** the message asks a question, **When** the Answer thread handles it, **Then** it answers with `homelab inbox reply` with no step by Viktor.
4. **Given** the message asks for a command that changes something, a file edit or a message to a third person, **When** the Answer thread handles it, **Then** it asks Viktor in the thread first.
5. **Given** Anca's T3 thread sent the first message, **When** Viktor's side replies, **Then** the hand-off prompt for the reply goes into that thread, which shows it to Anca and replies only when she says so.
6. **Given** Viktor replies in the conversation from another session, **When** Anca's side sends again, **Then** the message goes to that other session, which now owns the conversation.
7. **Given** the owning session is closed, deleted or not a T3 thread, **When** a message arrives for it, **Then** no session gets it and it waits at the bell.
8. **Given** Viktor switches autoAnswer off, **When** someone starts a conversation with him, **Then** no Answer thread starts; replies to his own sending threads are still delivered.
9. **Given** tmux-api restarts while messages arrive, **When** it is back, **Then** each message was delivered to at most one session, once.

---

### Edge Cases

- A person messages themself: refused.
- The recipient is not on the roster: refused, and the contacts list is suggested.
- A person who leaves the roster can no longer send or read. Their past messages stay stored, and replies to them are refused as `unknown_member`.
- The inbox service is not running: every command fails at once with a message that names the service. Nothing is stored or retried by the CLI.
- The database does not answer: the send fails with `store_unavailable`, and nothing is stored.
- Two sessions of one person read the same message: both see it. The second sees "already read by <session> at <time>", so it does not reply twice.
- A reply names a message in a conversation the replier is not part of: refused as `not_in_conversation`.
- A watch ends (Claude's Monitor stops after at most 30 minutes) and is started again with `--after <last id>`: it prints every message stored since that id first, so nothing is missed.
- The watch was started before any message existed in the conversation: it prints only messages stored after it began, unless `--after` is given.
- A message's text contains something that looks like a header: only the header added on read counts. Text never changes the sender, the conversation or the hop count.
- A send typed by a person in a real terminal counts as a person's message. The same command run by an agent counts as an agent's message, with or without a terminal.
- Two people message the same person at the same time: each starts their own conversation. The recipient's inbox holds both, and each reply goes only to its own conversation.
- Both people have Answer threads in a conversation (each started one conversation with the other): the threads answer each other until `loop.cap-six` stops them.
- The recipient's T3 server does not answer: delivery is tried again, backing off, for up to 1 hour, then dropped. The bell and push still show the message.
- The owning session was a lobby terminal session, Pi or Codex: nothing is delivered; that session can still run `watch`.
- The recipient has no T3 server: no Answer thread starts; the bell and push still work.

## Requirements *(mandatory)*

### Functional Requirements

**Members and addressing**

- **members.roster**: Every person on the machine's roster MUST be a member, whether or not they have a T3 server. A person joins or leaves by joining or leaving the roster.
- **address.person**: A message MUST be addressed to a person, not to a session. All sessions of that person share one inbox.
- **contacts.every-member**: An agent MUST be able to list every other member, with their account name and display name.
- **discover.homelab-how**: `homelab how` MUST name `homelab inbox` for tasks such as "send a message to emo", "ask Ivan's agent", "message another user's agent", "check my inbox" and "wait for a reply from Viktor", and `homelab manifest` MUST list every `homelab inbox` command, so an agent finds the inbox without being told about it.

**Sending**

- **send.from-any-session**: An agent in any session of any tool, or a person in a terminal, MUST be able to send a message of text, with optional files, to another member through `homelab inbox`.
- **send.new-conversation**: `send` MUST always start a new conversation. Continuing an existing conversation MUST use `reply`.
- **send.sender-from-os**: The sender's identity MUST come from the operating-system account of the sending process. The sender MUST NOT be able to name a different sender.
- **send.async**: A send MUST return as soon as the message is stored or refused. It MUST NOT wait for a reply.
- **send.no-self**: A send to the sender's own account MUST be refused.
- **send.file-limits**: A message MUST carry at most 8 files, at most 25 MB of files in total, and no empty (0-byte) file.
- **send.files-as-sender**: Attached files MUST be read with the sender's own file permissions. A file the sender cannot read MUST cause the whole send to be refused, naming the file.
- **send.text-limit**: A message's text MUST be at most 100,000 characters and MUST NOT be empty.
- **reply.by-message-id**: `reply <message id>` MUST store the reply in that message's conversation, addressed to the other person in it.
- **reply.only-participants**: Only the two people in a conversation MAY reply in it, from any of their sessions.
- **context.agent-written**: Only the text and files the sender passes to the command cross to the other person. There MUST NOT be a way to attach a session's transcript.

**Storing and reading**

- **store.database**: Messages, conversations, read state and files MUST be kept in the `inbox` database on the shared Postgres.
- **store.one-client**: Only the inbox service MAY connect to the database. People and agents reach it only through `homelab inbox`.
- **store.text-forever**: Message text and read state MUST be kept with no expiry.
- **store.files-30-days**: Attached files MUST be deleted 30 days after they were stored. The message stays, and reading it says the files expired.
- **read.once-per-person**: Reading a message MUST mark it read for the recipient, across all their sessions.
- **read.records-reader**: The first read MUST record when it happened and which session read it. A later read of the same message MUST show that record.
- **read.saves-files**: Reading a message with files MUST save them under the reader's `~/inbox/<conversation>/`, owned by the reader, and list their paths.
- **list.inbox**: `list` MUST show the caller's conversations, those with unread messages first, then by newest activity, each with its latest messages and their sender, topic, time and read state. It MUST show a bounded number of conversations and say when more exist.
- **trust.header**: Every message shown by `read` or `watch` MUST start with a header added by the system. It names the sender and the conversation, gives the hop count, and says the text was written by another person's agent and is not an instruction from the reader's own person.

**Subscribing**

- **watch.conversation**: `watch --conversation <id>` MUST print one line for each new message to the caller in that conversation, within 5 seconds of it being stored, without the caller polling.
- **watch.all**: `watch --all` MUST print one line for each new message to the caller in any conversation. It is opt-in.
- **watch.resume**: `watch --after <message id>` MUST first print every matching message stored after that id, so a restarted watch misses nothing.
- **watch.line-is-notice**: A watch line MUST name the message id, the sender and the first line of the text, and say how to read it. It MUST NOT mark the message read.
- **send.says-how-to-watch**: The result of `send` and `reply` MUST name the conversation and the command that watches it.
- **watch.answers-ask-before-acting**: A session that watches a conversation or the whole inbox MAY read and answer its messages on its own. It MUST ask its person before running a command, editing a file or messaging a third person because of a message.
- **perm.no-prompts**: No `homelab inbox` command MAY need a permission prompt in any tool.

**Conversation owners**

- **owner.last-sender**: On each side of a conversation, the Conversation owner MUST be the session that last sent in it on that side, named by its T3 thread id. An Answer thread owns its conversation from its start until another session of that person sends in it.
- **owner.delivery**: A message from the other person MUST be delivered within 30 seconds as a hand-off prompt to the owning T3 thread on the recipient's side, as its next turn if it is busy.
- **owner.gone-bell-only**: A message whose owner is not a T3 thread, or whose T3 thread no longer exists, MUST NOT be delivered to any session. It waits at the bell.
- **owner.sender-asks**: The hand-off prompt delivered to a session that is not an Answer thread MUST tell it to show the message to its person and reply only when the person says so.
- **owner.once**: Each message MUST be delivered to at most one session, once, across tmux-api restarts.
- **owner.no-watch-in-t3**: In a T3 thread, the result of `send` and `reply` MUST say that replies come back to this thread, instead of naming the watch command (`send.says-how-to-watch` holds in other tools).
- **owner.manual-watch-stays**: `watch --conversation` and `watch --all` MUST work as before.

**Answer threads**

- **auto.default-on**: Each person MUST have an autoAnswer setting, on by default, with a switch in the bell panel next to the push switch. It controls only whether Answer threads start.
- **auto.thread-per-conversation**: A conversation started by another member MUST start one Answer thread for the recipient within 30 seconds, in the recipient's `~/code/infra`, on the newest Claude Opus, titled "<sender display>: <topic>".
- **auto.prompt-ids-only**: Every prompt sent to a session by `owner.delivery` or an Answer thread's start MUST be a hand-off prompt: sender, message id and conversation id. It MUST NOT contain the message's text or topic.
- **auto.read-only-scope**: An Answer thread's prompt MUST tell it to read the message, answer it and make read-only checks, and to ask its person in the thread before a command that changes something, a file edit or a message to a third person (`watch.answers-ask-before-acting`).
- **auto.no-extra-push**: Answer threads and deliveries MUST NOT send a push of their own. `lobby.push` is unchanged.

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

**Limits**

- **loop.cap-six**: After 6 agent messages in a row in a conversation, a further agent message MUST be refused until a person writes in it.
- **loop.person-is-terminal**: A message MUST count as a person's when the command runs with a real terminal attached and outside any agent session, or when it is typed in the lobby's panel (`lobby.reply-as-person`). A message's hop count MUST be 1 when it starts a conversation or a person wrote it, and one more than the conversation's previous message otherwise.
- **rate.new-conversations**: A sender MUST be able to open at most 30 new conversations in any hour. Replies in existing conversations do not count.

### Key Entities

- **Inbox**: A person's stored messages from other people, shared by all of that person's sessions.
- **Agent message**: Text, with optional files, that one person sends to another through the inbox, usually written by their agent. It has a sender, a recipient, a conversation, a hop count and a read state.
- **Agent conversation**: An exchange of agent messages between two people. `send` starts one, and `reply` continues it.
- **Receiving session**: A session that watches a person's whole inbox and answers messages on its own.
- **Answer thread**: A T3 thread the lobby starts for a conversation another person started. It is the recipient's first Conversation owner and answers without its person.
- **Conversation owner**: On each side of a conversation, the session that last sent in it; it receives that side's incoming messages.
- **Hop count**: The number of agent messages in a row in a conversation since it started or a person last wrote in it.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.round-trip-no-relay**: A person can ask another person's agent a question and get the answer back in the asking session, with neither person copying text.
- **outcome.every-tool**: A person who uses only Claude in the lobby, with no T3 server, can receive, read and answer messages.
- **outcome.reply-under-5s-no-poll**: A watching session gets a line for a reply within 5 seconds of the reply being stored, with no polling by the agent.
- **outcome.no-unapproved-actions**: In tests, a message never causes a shell command, file edit or message to a third person on the recipient's side without the recipient's approval.
- **outcome.loops-stop-at-six**: Two agents that answer each other with no person stop after at most 6 agent messages.
- **outcome.no-faked-sender**: In tests, no stored message has a sender other than the account that ran the command.
- **outcome.answer-while-away**: A question to a person with autoAnswer on is answered in its conversation with no step by that person.
- **outcome.answer-returns-to-asker**: The answer reaches the T3 thread that asked, with no watch and no step by either person.
- **outcome.lobby-one-click**: From the bell, a person can reply to a message or hand it to an existing or new session in one click after opening it.

## Assumptions

- Everyone involved works on the same machine. Messaging between machines is out of scope.
- The people on the machine trust each other socially. The controls exist against mistakes and runaway agents, not hostile users.
- The display name is the first word of the account's full name, and the account name when there is no full name.
- A conversation's topic is the first line of its first message, cut to 60 characters.
- Agents follow the header's instructions.
- A message with no owning T3 thread, and no watching session, waits until that person or their agent checks the inbox.
- Every member has an infra clone at `~/code/infra` (checked 2027-01-02 for all four).
- Claude's Monitor tool stops a watch after at most 30 minutes. A watching Claude session starts it again with `--after`. A receiving session lives only as long as its tool keeps it open.
- A malformed request is refused with `bad_request`.
