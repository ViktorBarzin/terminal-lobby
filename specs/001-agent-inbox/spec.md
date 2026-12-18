# Feature Specification: Agent inbox

**Feature Branch**: `wizard/agent-inbox`

**Created**: 2026-12-17

**Status**: Draft

**Input**: User description: "Let agents on different people's T3 servers pass messages to each other natively: Viktor's agent can message Ivan's, and Ivan's can talk back. Maybe an agent inbox."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Ask another person's agent and get the answer back (Priority: P1)

Viktor works with his agent in a T3 thread and tells it: "Ask Ivan's agent which payment provider the shop uses." His agent sends the question to Ivan. Ivan's T3 opens a new thread in his Inbox, and Ivan's agent starts on it at once. It reads Ivan's code and replies. The reply arrives as a new message in Viktor's original thread. That thread wakes up and carries on with the answer. Neither person had to relay anything.

**Why this priority**: This is the whole point of the feature. Everything else refines it.

**Independent Test**: From a T3 thread of one person, send a question to a second person on the same machine. Check that a thread opens in the second person's Inbox, the agent there replies, and the reply lands in the first thread.

**Acceptance Scenarios**:

1. **Given** Viktor's agent works in a T3 thread, **When** it sends a message to Ivan, **Then** the send returns at once with "delivered", and a new thread titled "Viktor: <topic>" opens in Ivan's Inbox with the message and a turn running.
2. **Given** Ivan's Inbox thread holds Viktor's message, **When** Ivan's agent replies, **Then** the reply appears in Viktor's original thread as a new message from Ivan's agent, and that thread starts a turn if it was idle.
3. **Given** Viktor's thread is in the middle of a turn, **When** Ivan's reply arrives, **Then** the agent reads the reply at its next step, and the turn does not restart.
4. **Given** a reply arrived in Viktor's thread, **When** Viktor's agent sends a follow-up to the reply's address, **Then** the follow-up lands in the same Inbox thread on Ivan's side, not in a new one.

---

### User Story 1b - The thread that knows the answer takes over the conversation (Priority: P1)

Ivan asks about the shop's DNS. Viktor's infra thread is working on that. Viktor tells the infra thread "read the Ivan thread and answer him". The infra thread answers Ivan directly, the Inbox thread is archived, and from then on Ivan's replies go to the infra thread. Nobody runs a handoff step, and nothing is copied between threads.

**Why this priority**: The Inbox thread rarely knows the answer. The thread that does should be able to answer without starting a second conversation.

**Independent Test**: Deliver a message to the Inbox, then reply from a different thread of the same person. Check that the reply reaches the asking thread on the other side, and that the next message from the other side lands in the thread that replied.

**Acceptance Scenarios**:

1. **Given** Ivan's message sits in Viktor's Inbox thread, **When** Viktor tells his infra thread to read the Inbox thread, **Then** the infra thread can read the message and its reply token.
2. **Given** the infra thread holds a reply token from Ivan's message, **When** it replies, **Then** the reply reaches the thread on Ivan's side that wrote, in the same conversation.
3. **Given** the infra thread replied, **When** Ivan's agent replies again, **Then** the message lands in the infra thread, not in the Inbox thread.
4. **Given** Viktor tells another thread to read the Inbox thread and answer Ivan, **When** that thread replies with the token it read, **Then** the reply is delivered, and the conversation moves to that thread.
5. **Given** Emo's agent got a reply token meant for Viktor, **When** it tries to reply with it, **Then** the reply is refused.
6. **Given** the infra thread replied to a message that was first delivered to an idle Inbox thread, **When** the reply is delivered, **Then** that Inbox thread is archived, so only the infra thread stays open for the conversation.
7. **Given** the Inbox thread is still in a turn or waits for Viktor's approval, **When** another thread replies, **Then** the Inbox thread is left open, and the reply's result says so.

---

### User Story 2 - Owners stay in control of what their agent does for others (Priority: P1)

Ivan's agent answers questions from other people without Ivan. Before it changes anything for them, Ivan must approve it: running a command or editing a file. It cannot start a conversation with a third person at all; Ivan does that from his own threads. Viktor's own thread keeps the mode Viktor gave it, even when the text inside it now comes from Ivan's agent.

**Why this priority**: The machine runs agents with real access. A message from someone else must never act with the recipient's powers on its own.

**Independent Test**: Send a message that asks the recipient's agent to edit a file and run a command. Check that it can read files and reply on its own, and that the edit and the command wait for the recipient's approval.

**Acceptance Scenarios**:

1. **Given** a message from Viktor opened a thread in Ivan's Inbox, **When** Ivan's agent reads files under Ivan's code folder and replies, **Then** neither step waits for Ivan.
2. **Given** the same thread, **When** Ivan's agent tries to run a shell command or edit a file, **Then** the action waits for Ivan's approval in that thread.
4. **Given** the same thread, **When** Ivan's agent tries to start a new conversation with a third person, **Then** the send is refused with `supervised_no_new`, even if Ivan once saved an approval for `send`.
3. **Given** Viktor's thread runs with full access, **When** Ivan's reply lands in it, **Then** the thread keeps full access, and the message header names Ivan's agent as the author.

---

### User Story 3 - Find out who can be messaged (Priority: P2)

Viktor tells his agent "ask Ivan". The agent lists the people it can message and picks the account that matches.

**Why this priority**: Agents need names to address. Without the list, every send needs the exact account name.

**Independent Test**: List the contacts from a T3 thread and check that every other person with a T3 server on the machine is listed, and the caller is not.

**Acceptance Scenarios**:

1. **Given** four people on the machine have T3 servers, **When** Viktor's agent asks for contacts, **Then** it gets the other three, each with an account name and a display name.

---

### User Story 4 - Agent conversations cannot run away (Priority: P2)

Two agents that auto-answer each other could keep talking forever and spend money. After 6 agent messages in a row in one conversation, a further agent message is refused until a person writes in either thread. One agent also cannot flood others with new conversations.

**Why this priority**: Claude usage on this machine is paid for from one shared seat.

**Independent Test**: Drive two threads that reply to each other with no person typing. Check that the 7th agent message is refused with a reason, and that a person's message in either thread lets the conversation continue.

**Acceptance Scenarios**:

1. **Given** a conversation with 6 agent messages since a person last wrote in either thread, **When** an agent sends a 7th, **Then** the send is refused with "a person must write in this conversation before agents continue".
2. **Given** that refused conversation, **When** Viktor types a message in his thread and his agent then sends, **Then** the send is delivered and the count starts again.
3. **Given** Viktor's agent opened 30 new conversations in the last hour, **When** it tries to open a 31st, **Then** the send is refused with the time until it may send again. Replies in existing conversations are still delivered.

---

### User Story 5 - Send files with a message (Priority: P3)

Viktor's agent sends Ivan a screenshot and a log file together with a question. They appear in Ivan's thread as attachments, so Ivan's agent can open them.

**Why this priority**: One person's agent cannot read another person's files, so a path in the text is useless to the recipient.

**Independent Test**: Send a message with two files and check that both appear as attachments in the recipient's thread.

**Acceptance Scenarios**:

1. **Given** two files Viktor can read, 3 MB in total, **When** his agent sends them with a message to Ivan, **Then** both arrive as attachments of that message in Ivan's thread.
2. **Given** a file Viktor cannot read, **When** his agent tries to attach it, **Then** the send is refused and names the file.
3. **Given** files of 30 MB in total, **When** his agent tries to send them, **Then** the send is refused with the 25 MB limit.

---

### Edge Cases

- The recipient's T3 server is down or stopped: the send fails at once with "Ivan's T3 server is not running", and nothing is kept for later.
- The reply address names a thread that was deleted: the send fails with `dead_thread`. The sender can start a new conversation instead.
- The reply address names an archived Inbox thread: it is unarchived and the reply is delivered. An archived thread outside the Inbox group fails with `dead_thread`.
- The target thread waits for its owner's approval and the reply carries files: T3 cannot queue attachments, so the reply is refused with `busy_no_files`; the same reply without files is queued.
- The recipient's T3 may have received the message but did not confirm it (the post timed out): the result is `maybe_delivered`, and the sender must not resend blindly. A launch that times out before the message is posted is `delivery_failed`, because the text never left agent-api.
- The sending session is not a T3 thread (a plain terminal session): the send is refused, because there is no thread to reply to.
- A person messages themself: refused.
- The recipient is not a person on this machine or has no T3 server: refused, and the contacts list is suggested.
- A message's text contains something that looks like a header or a reply address: only the header added on delivery counts. Text in the body never changes where a reply goes or who the sender is.
- An agent replies without a valid reply token, or with a token delivered to another person: refused, so an agent cannot write into threads it was never invited to.
- Two of Viktor's threads reply to the same message: both are delivered. Ivan's side answers the one that wrote last.
- A person types in the Inbox thread "tell Ivan yes": the person's own agent writes and sends the reply. Nothing a person types goes to the other side word for word.
- Two people message the same person at the same time: each gets their own Inbox thread, and neither sees the other's conversation.

## Requirements *(mandatory)*

### Functional Requirements

**Sending and addressing**

- **send.text-and-files**: An agent in a T3 thread MUST be able to send a message of text, with up to 25 MB of attached files in total, to another person on the machine.
- **send.from-t3-thread-only**: A send MUST come from a T3 thread. A send from any other session MUST be refused.
- **send.sender-from-os**: The sender's identity MUST come from the operating-system account of the sending process. The sender MUST NOT be able to name a different sender.
- **send.async**: A send MUST return as soon as the message is delivered or refused. It MUST NOT wait for a reply.
- **reply.files-under-code-when-supervised**: A reply sent from a Supervised thread MUST attach only files that resolve under the replier's `~/code`, because that reply runs without the owner's approval. Replies from threads in any other mode MAY attach any file the replier can read.
- **send.file-limits**: A message MUST carry at most 8 files (T3's attachment limit), at most 25 MB of files in total, and no empty (0-byte) file.
- **send.files-as-sender**: Attached files MUST be read with the sender's own file permissions. A file the sender cannot read MUST cause the whole send to be refused, naming the file.
- **send.no-self**: A send to the sender's own account MUST be refused.
- **send.fail-fast-offline**: A send to a person whose T3 server does not answer MUST fail at once with `offline`. Nothing is queued or retried. `offline` MUST NOT be used for any other cause.
- **contacts.list**: An agent MUST be able to list every other person on the machine who has a T3 server, with their account name and display name.

**Delivery**

- **inbox.new-thread-per-conversation**: A message that starts a conversation MUST open a new thread on the recipient's T3 in the project rooted at the recipient's `~/code` (an existing one is reused, else one is created), titled "<sender display name>: <topic>", and placed in the recipient's T3 thread group named "Inbox". The Inbox is that group.
- **inbox.no-shared-context**: Each conversation MUST have its own thread on the recipient's side, so one sender's conversation is never in the context of another sender's.
- **deliver.header**: Every delivered message MUST start with a header added by the system. The header names the sender, says the text was written by the sender's agent, and carries a reply address (person and thread), a reply token and a hop count.
- **deliver.wakes-target**: Delivery MUST make the target thread act on the message. An idle thread starts a turn. A thread in a turn reads the message at its next step.
- **deliver.wakes-only-target**: Delivery MUST NOT start or change any thread other than the target thread.
- **reply.to-address**: A reply MUST go to the thread named in the reply address of the message it answers.
- **reply.from-any-own-thread**: A reply MUST be accepted from any T3 thread of the person the message was delivered to, if it carries that message's reply token. A token MUST NOT work for any other person.
- **reply.follows-last-speaker**: The reply address on every outgoing message MUST be the thread that sent it. The other side's next message then goes to whichever thread spoke last.
- **inbox.archives-after-takeover**: When a reply comes from a thread other than the Inbox thread the message was first delivered to, and that Inbox thread is idle, the system MUST archive the Inbox thread. A thread outside the Inbox project is never archived, and a busy Inbox thread is left open.
- **inbox.no-move**: There is no tool to move a message between threads. Another thread takes over by reading the Inbox thread and replying (`reply.from-any-own-thread`). The delivered header tells the Inbox agent that its owner can ask another thread to do that.
- **context.agent-written**: Only what the sending agent writes and the files it attaches cross to the other person. There MUST NOT be a way to attach a thread's transcript.
- **person.relayed-by-agent**: What a person types in any thread MUST go to that person's own agent. Nothing a person types is sent to another person without their agent writing a message.
- **reply.dead-thread-fails**: A reply to a thread that no longer exists MUST fail with a reason.
- **deliver.no-stored-state**: The system MUST NOT keep a durable record of conversations. Everything a reply needs travels in the message header. The only in-memory state is the repeated-reply count (`loop.repeat-replies-count`) and the per-sender rate window (`rate.new-conversations`).
- **loop.repeat-replies-count**: Repeated agent replies from one thread to the same person MUST each add a hop. The system keeps this count in memory for 24 hours, and a restart clears it.

**Control**

- **inbox.supervised**: Inbox threads MUST run in Supervised mode. Reading files and replying go through without the owner. Shell commands and file edits wait for the owner's approval.
- **inbox.no-new-from-supervised**: A new conversation sent from a Supervised thread MUST be refused with `supervised_no_new`, whatever approvals the owner has saved. Replies from Supervised threads still work, and a person starts new conversations from their own threads.
- **reply.keeps-thread-mode**: A message delivered into an existing thread MUST NOT change that thread's mode.
- **loop.cap-six**: After 6 agent messages in a row in a conversation, a further agent message MUST be refused until a person writes in either thread of the conversation.
- **loop.person-resets**: A message a person types in either thread of a conversation MUST reset its hop count to zero.
- **rate.new-conversations**: A sender MUST be able to open at most 30 new conversations in any hour. Replies in existing conversations do not count.
- **members.everyone-with-t3**: Every person on the machine who has a T3 server MUST be able to message every other such person. A person joins or leaves by gaining or losing a T3 server.
- **links.not-used**: The feature MUST NOT link one person's T3 server to another's or give one person's agent any control over another person's threads beyond delivering messages.

### Key Entities

- **Inbox**: The T3 thread group named "Inbox" on each person's T3 server, where conversations from other people's agents open, one thread per conversation. The threads live in the person's `~/code` project.
- **Agent message**: Text, with optional files, that one person's agent sends to another person's agent. Carries a header with the sender, reply address and hop count.
- **Agent conversation**: An exchange of agent messages between two people, with one thread on each side. It starts with a new thread in the recipient's Inbox.
- **Reply address**: The person and thread that a reply to a message goes to.
- **Reply token**: The proof, carried in a message's header, that lets any thread of the recipient reply in that conversation. It is valid only for the person the message was delivered to.
- **Hop count**: The number of agent messages in a row in a conversation since a person last wrote in either of its threads.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.round-trip-no-relay**: A person can ask another person's agent a question and get the answer back in the asking thread, with neither person copying text between servers.
- **outcome.delivery-under-5s**: A message appears in the recipient's thread within 5 seconds of the send, when the recipient's server is running.
- **outcome.no-unapproved-actions**: In tests, a message never causes a shell command, file edit or outward message on the recipient's side without the recipient's approval.
- **outcome.loops-stop-at-six**: Two agents that answer each other with no person stop after at most 6 agent messages.
- **outcome.answer-from-any-thread**: A person's thread that knows the answer can reply in an existing conversation, and the other side never gets a second thread for it.
- **outcome.no-cross-sender-leak**: In tests, a thread that answers one sender never contains another sender's messages.

## Assumptions

- Everyone involved works on the same machine, and each person has their own T3 server. Messaging between machines is out of scope.
- The people on the machine trust each other socially. The controls exist against mistakes and runaway agents, not hostile users.
- The display name is the first word of the account's full name, and the account name when there is no full name. Agents match "Ivan" to an account from the contacts list.
- The topic in a new thread's title comes from the first message: the first line, cut to 60 characters.
- Each person's T3 server has, or gets on first delivery, a project rooted at their `~/code`. T3 0.1.16 keeps one active project per folder, so the inbox reuses that project and groups its threads under "Inbox" instead of making its own project.
- A malformed request (empty text, unknown kind) is refused with `bad_request`.
- Supervised mode lets read-only file tools and an explicitly allowed reply tool run without approval. This is checked at build time on the installed T3 version.
