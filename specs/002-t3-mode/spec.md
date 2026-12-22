# Feature Specification: T3 mode

**Feature Branch**: `wizard/t3-mode`

**Created**: 2026-12-21

**Status**: Draft

**Input**: User description: "Can we swap the terminal lobby text mode with T3? I'm looking for a full parity ideally with 0 patches, just adapters, so that we can keep using the latest improvements from T3 Code." Then: "If we can have T3 running but preserve the session list on the left panel then it will be easier to convince him [Emo] to move."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Work in T3 without leaving the lobby (Priority: P1)

Emo opens the lobby. His sessions are on the left, grouped as he arranged them. He taps one that T3 runs. The conversation opens in the pane on the right in T3's own interface: every step the agent takes shows as it runs, and he types his next message there. He taps another session on the left and the pane follows. Nothing opens a new tab.

**Why this priority**: This is the swap Viktor asked for. The lobby keeps the list people organise their work with, and T3 draws the conversation, so each T3 release reaches the lobby with no work on our side.

**Independent Test**: Start a T3 thread from the lobby, select it in the left list, send a message in the pane, and check that the reply streams in the pane, that the lobby stays on the same page, and that the T3 build in the pane is the one the user's T3 server serves.

**Acceptance Scenarios**:

1. **Given** a user's session list holds a T3 thread, **When** the user selects it, **Then** the session pane shows that thread in T3's interface in the T3 mode, and no new tab or window opens.
2. **Given** the T3 mode shows one thread, **When** the user selects a different T3 thread in the left list, **Then** the pane shows the newly selected thread.
3. **Given** the T3 mode shows a thread, **When** the user sends a message in the pane, **Then** the thread's reply streams in the pane, and the left list shows the thread as working until the turn ends.
4. **Given** a tmux session is selected, **When** the user looks at the view switch, **Then** it offers Terminal and Text as today, and the T3 mode is not offered.
5. **Given** a user's T3 server serves a newer T3 release, **When** the user next opens a T3 thread in the lobby, **Then** the pane shows the newer release, with no lobby release in between.
6. **Given** the user's sign-in has expired, **When** the user selects a T3 thread, **Then** the sign-in happens inside the pane, and the thread opens after it.
7. **Given** any feature T3 offers at its own address (every settings page, the command palette, the terminal drawer, the preview browser, diffs, git and pull-request actions, dictation, attachments, guest share, scheduled tasks, usage, theme), **When** the user uses it in the T3 pane, **Then** it behaves as it does at T3's own address.

---

### User Story 2 - Keep the session list as the list of work (Priority: P1)

Emo starts a few sessions in the morning. Some finish while he is away. When he comes back, every one of them is still on his list, in the group he put it in, until he closes it himself, the same as his tmux sessions behave today.

**Why this priority**: Emo uses the left list as his list of things he is working on. T3's own sidebar folds working and settled threads into collapsed buckets, so without this the move takes away the thing he likes most.

**Independent Test**: Start a T3 thread, let its turn finish and let T3 settle it, and check that it stays on the lobby list in its group. Then close it from the lobby and check that it leaves the list and is archived in T3.

**Acceptance Scenarios**:

1. **Given** a T3 thread is on a user's lobby list, **When** T3 marks the thread settled, **Then** the thread stays on the lobby list, in the same group and position.
2. **Given** a T3 thread is on the lobby list, **When** the user closes it in the lobby, **Then** it leaves the lobby list and is archived in T3.
3. **Given** a T3 thread is on the lobby list, **When** the user archives it from inside T3, **Then** it leaves the lobby list.
4. **Given** the user moves a T3 thread to another group in the lobby, **When** the list reloads, **Then** the thread stays in the group it was moved to.
5. **Given** T3 mode starts for a user who already has threads, **When** the lobby first lists them, **Then** it adds only the threads that are not settled; settled threads stay in T3 and off the lobby list.
6. **Given** the user starts a new session from the lobby and the user's default is T3, **When** the thread is created, **Then** it appears on the list in the group the user started it from.

---

### User Story 3 - Share a T3 conversation by link (Priority: P2)

Viktor wants his brother to see how a conversation went. He creates a public link on a T3 thread, the same way he does for a tmux session. Anyone with the link sees the conversation read-only, and it keeps up as the thread goes on.

**Why this priority**: Share links are one of the two lobby features Viktor named for parity. Without them, a T3 thread can't be shown to someone who has no account.

**Independent Test**: Create a public link on a T3 thread, open it in a browser with no sign-in, and check that it shows the conversation and that a new message in the thread appears on the page.

**Acceptance Scenarios**:

1. **Given** a user owns a T3 thread on the lobby list, **When** the user creates a public link for it, **Then** the lobby returns a link like the one it makes for a tmux session.
2. **Given** a public link to a T3 thread, **When** a person without an account opens it, **Then** the person sees the thread's messages and the agent's replies, read-only.
3. **Given** a public link is open, **When** the thread gets a new message or reply, **Then** the open page shows it without a reload.
4. **Given** a public link exists, **When** the owner ends it, **Then** the link stops showing the live conversation, as links to tmux sessions do today.
5. **Given** a public link exists, **When** the thread is archived, **Then** the link shows the conversation as it was when the thread was archived.

---

### User Story 4 - Let a guest drive a T3 conversation (Priority: P2)

Viktor lets a guest ask the agent something in one of his T3 threads. He uses T3's own guest share in the pane: T3 makes a link with an expiry, and he sends it. The guest opens the link without an account, gives a name, sees the conversation and writes a message. The message waits until Viktor answers or dismisses it in T3. Nothing else of Viktor's opens to the guest.

**Why this priority**: Guest drive is the second lobby feature Viktor named for parity. T3 ships its own version, so the lobby uses it rather than building one, and it improves with each T3 release.

**Independent Test**: Open a guest share on a T3 thread, open the link in a browser with no sign-in, send a message as the guest, and check that it waits in the owner's thread until the owner answers it. Then check that the same browser cannot reach any other page of the owner's T3.

**Acceptance Scenarios**:

1. **Given** the owner opens a guest share on a T3 thread in the T3 pane, **When** a person without an account opens the link, **Then** T3's guest page loads, with no sign-in step.
2. **Given** a guest has the guest page open, **When** the guest sends a message, **Then** the message waits in the owner's thread until the owner answers or dismisses it, as T3 defines.
3. **Given** a person without an account, **When** they request any page of the owner's T3 host other than T3's guest page and what it loads, **Then** sign-in is required, as today.
4. **Given** the owner closes the guest share or it expires, **When** the guest sends another message, **Then** T3 refuses it.

---

### User Story 5 - Move Viktor first, then Emo (Priority: P3)

Viktor's new sessions run in T3 and open in the T3 mode from the start. After a week of use, Emo's T3 server is turned back on and his new sessions start in T3. His open tmux sessions keep running, and he finishes them where they are.

**Why this priority**: The move changes how Emo works every day. Viktor finds the rough edges first.

**Independent Test**: For a user whose default is T3, start a session and check that it is a T3 thread that opens in the T3 mode. For a user whose default is tmux, check that New still starts a tmux session.

**Acceptance Scenarios**:

1. **Given** a user's default is T3, **When** the user starts a new session, **Then** it is a T3 thread and it opens in the T3 mode.
2. **Given** Emo's default switches to T3, **When** the switch happens, **Then** his open tmux sessions stay on his list and keep running, with Terminal and Text as before.
3. **Given** a user's T3 server does not answer, **When** the user starts a new session with a T3 default, **Then** the lobby says the T3 server is unreachable, and the list still shows the user's tmux sessions.

---

### Edge Cases

- The user's T3 server is down or restarting: the pane says T3 is unreachable and offers a retry; the left list keeps the user's T3 rows with their last known state for up to one minute, as it does today.
- A thread was deleted or archived in T3 while the lobby showed it: the pane says the thread is gone and the row leaves the list on the next poll.
- Focus is inside the T3 pane: the lobby's keyboard shortcuts don't fire until focus returns to the lobby. Clicking the left list or the pane header returns it.
- On a phone, the pane fills the screen as the Text view does today, and the lobby's back control returns to the list.
- A T3 release changes its web routes: the pane shows T3's own "not found" page. The lobby counts how often T3 threads fail to open, and an alert fires when they keep failing.
- A guest or a public-link viewer must never reach the owner's T3 host beyond T3's guest page: only the owner's own browser frames it.
- The owner's T3 server restarts during a turn: the left list keeps the row, and the turn resumes or ends with a reason.
- The user clicks another thread in T3's own sidebar inside the pane: the lobby's selected row no longer matches the pane, and selecting any row puts the pane back on that row's thread.
- Someone else's T3 thread (a shared session) is never framed: the pane shows the owner's T3 host only to the owner.

## Requirements *(mandatory)*

### Functional Requirements

- **mode.t3-view**: The session pane MUST offer a T3 mode, beside Terminal and Text, that shows a T3 thread in T3's own web interface.
- **mode.t3-for-t3-rows-only**: The T3 mode MUST be the only mode for a T3 thread, and MUST NOT be offered for a tmux session. Terminal and Text MUST stay as today for tmux sessions.
- **mode.in-pane**: Selecting a T3 thread MUST show it in the session pane. It MUST NOT open a new tab or window. "Open in T3" and "Open in the T3 app" stay in the row menu.
- **mode.deep-link**: The pane MUST open the selected thread directly by T3's thread address on the owner's T3 host.
- **mode.follows-selection**: Selecting another T3 thread MUST show that thread in the pane.
- **mode.owner-only**: The lobby MUST frame a T3 host only for its owner. Guests, public-link viewers and other users MUST NOT be shown the owner's T3 host.
- **mode.native-parity**: Every feature of T3's web client MUST work in the T3 pane as it does at the T3 host's own address. The T3 feature checklist (`specs/002-t3-mode/t3-features.md`) lists every route, command and browser capability of the T3 release in use, and each item MUST pass in the pane. An item that a browser forbids inside any frame MUST be named in the checklist with the browser's reason, and MUST be reachable through "Open in new tab".
- **mode.frame-permissions**: The pane MUST pass to T3 every browser permission T3 asks for, so that T3 and the apps it frames itself can use the microphone, camera, screen capture, clipboard, fullscreen, passkeys and location as they can at T3's own address.
- **mode.unreachable**: When the owner's T3 host does not answer, the pane MUST say so and offer a retry.
- **mode.sign-in-in-pane**: When the browser's T3 sign-in has lapsed, signing in again MUST work inside the pane and MUST land on the selected thread.
- **mode.open-elsewhere**: The T3 mode MUST always offer to open the thread in a new tab and in the T3 app.
- **mode.phone-keyboard**: On a phone, T3's message box MUST stay visible above the on-screen keyboard while the user types in the pane.
- **mode.row-names-thread**: Closing a T3 thread from the lobby MUST name the thread being closed, so a thread opened from T3's own sidebar inside the pane is never closed by mistake.
- **mode.admin-act-as**: When Viktor acts as another user, the T3 mode MUST open that user's T3 threads for him.
- **adapter.no-t3-changes**: The feature MUST NOT change, rebuild or patch T3's code. The lobby MUST reach T3 only through what T3 publishes: its web interface at its own addresses, its MCP endpoint and its response headers.
- **adapter.frame-allowed**: Each T3 host MUST allow framing by the lobby's own address and by no other site, by rewriting T3's framing headers at the ingress.
- **adapter.upgrade-free**: A new T3 release on a user's server MUST reach the T3 mode with no lobby release.
- **list.t3-grouped**: T3 threads MUST appear in the left list with the same grouping, ordering and moving as tmux sessions.
- **list.stays-until-closed**: A T3 thread on the lobby list MUST stay there whether T3 marks it settled or not, until it is closed in the lobby or archived in T3. T3 settling a thread by itself, after days idle or a merge, MUST NOT remove it.
- **list.people-threads-only**: The lobby MUST add only threads a person started, in T3 or the lobby. Threads an agent started, such as delegated, scheduled or helper threads, MUST NOT be added.
- **list.kept-while-t3-down**: When the owner's T3 server refuses or misses a poll, the lobby MUST keep the owner's T3 rows with their last known state until T3 answers again.
- **list.close-archives**: Closing a T3 thread in the lobby MUST archive it in T3.
- **list.cutover-open-only**: When a user's T3 threads are first listed under this rule, the lobby MUST add only threads that are not settled at that moment.
- **list.new-in-group**: A T3 thread started from the lobby MUST appear in the group it was started from.
- **share.t3-links**: The owner MUST be able to create, use and end a public link on a T3 thread as on a tmux session.
- **share.t3-from-agent-files**: A public link to a T3 thread MUST be built from the agent's own conversation record, as for a tmux session, and MUST NOT depend on T3's internal thread data.
- **share.t3-read-only-live**: A public link to a T3 thread MUST show the conversation read-only and keep up with new messages without a reload.
- **share.t3-archived-frozen**: A public link to an archived T3 thread MUST show the conversation as it was when it was archived.
- **guest.t3-native-share**: Guest drive on a T3 thread MUST be T3's own guest share, unchanged. The lobby MUST NOT build its own guest drive for T3 threads.
- **guest.t3-reachable**: A person without an account MUST be able to load T3's guest page and the calls it makes on the owner's T3 host, with no sign-in.
- **guest.t3-only-guest-paths**: Every other address on a T3 host MUST still require the owner's sign-in.
- **rollout.default-per-user**: Whether New starts a T3 thread or a tmux session MUST follow each user's default, with Viktor on T3 first and Emo moved by changing only his default and turning on his T3 server.
- **rollout.restart-resumes**: Before Emo's default changes, a turn that is running when the T3 server restarts MUST be shown to resume or to stop with a visible reason, never to vanish.
- **rollout.tmux-untouched**: Changing a user's default MUST NOT stop, move or change any of the user's open tmux sessions.
- **observe.t3-open-failures**: The lobby MUST count how often a T3 thread fails to open in the pane, by user and cause, and an alert MUST fire when opens keep failing.

### Key Entities

- **T3 thread**: a conversation that a user's own T3 server runs. Has a thread id, the T3 environment it belongs to, a title, a status, whether T3 marks it settled, and whether it is archived.
- **Lobby list entry**: a T3 thread's place on a user's lobby list. It exists from when the lobby first lists the thread until the thread is closed in the lobby or archived in T3. Holds the group and position.
- **T3 host**: the address of one user's T3 server. Only its owner's browser frames it.
- **Public link**: today's lobby object, extended so that it can name a T3 thread as well as a tmux session.
- **Guest share**: T3's own object on a thread: a link with an expiry, one named guest, and the guest's waiting messages.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.no-new-tab**: Selecting a T3 thread in the lobby opens it in the pane every time, on desktop and phone, with zero new tabs.
- **outcome.open-under-2s**: A T3 thread selected in the left list shows its conversation in under 2 seconds, once the user is signed in.
- **outcome.zero-t3-patches**: The lobby ships no copy, fork or patch of T3. A T3 upgrade on the box needs zero lobby changes to reach the T3 mode, checked on the first upgrade after release.
- **outcome.list-kept**: In the week after Emo moves, none of his T3 threads leave his lobby list unless he closed or archived them.
- **outcome.emo-stays**: In Emo's first two weeks on T3, at least 80% of the sessions he starts are T3 threads, which shows he stays with it.
- **outcome.native-parity-matrix**: Every item on the T3 feature checklist passes in the pane on desktop Chrome, and the items a phone offers pass on the real iPhone, at release and again on the first T3 upgrade after it.
- **outcome.parity-share-guest**: Public links pass the same acceptance checks on a T3 thread as on a tmux session, and a guest drives a T3 thread through T3's own guest share with no sign-in.

## Assumptions

- T3 keeps serving each thread at `/<environmentId>/<threadId>` on the host that runs it, as v0.1.17-nightly.20261218.6412 does. A change there is caught by **observe.t3-open-failures**, not prevented.
- T3's own sidebar shows inside the pane. Users can collapse it, and T3 remembers that per browser (localStorage `chat_thread_sidebar_open`, checked on v0.1.17-nightly.20261218). The pane and T3 at its own address share that storage, because both are on viktorbarzin.me, so folding it in one folds it in the other. Hiding it for them would need a T3 patch, which **adapter.no-t3-changes** rules out.
- The lobby's address and every T3 host share the same parent domain, so the browser sends T3's sign-in cookies inside the pane. A single-user install outside this homelab sets the T3 host address in configuration.
- Notifications for T3 threads are out of scope. T3 notifies through its own app for users who sign in to T3 Connect.
- Lobby keyboard shortcuts don't reach the lobby while focus is inside the T3 pane. Forwarding keys would need a T3 patch.
- Browsers refuse notifications in a cross-origin frame, so T3's own notifications work only through "Open in new tab" or the T3 app. A browser permission T3 asks for inside the pane belongs to the lobby's address, so it is asked once more there (hands-on pass, `t3-parity-pass.md`).
- When T3 moves to another thread by itself, after Settle or Archive, the lobby header keeps the old title until a row is selected: the lobby cannot read a cross-origin frame's address.
- Unarchiving a thread in T3 does not put it back on the lobby list.
- Suspend, restart, the spend panel and the Terminal view stay tmux-only. T3 frees an idle agent process by itself.
- Emo's ten open tmux sessions on 2026-12-21 finish in tmux. Nothing converts them.
