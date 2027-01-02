# Terminal Lobby

Web tmux sessions behind a reverse proxy, isolated per OS user, at
`terminal.viktorbarzin.me`. This context covers the lobby UI, the
tmux-api, and the devvm-side session plumbing.

Authentik gates this deployment, but nothing requires it: since 2026-08-29 the
identity header's name is configuration (`TL_AUTH_HEADER`), so any proxy that
authenticates and names the user works.

## Language

**Session**:
One tmux session belonging to one OS user, listed in the sidebar and
rendered in the terminal pane. Usually runs a **harness**, most often Claude
Code, but may be a plain shell. Carries a **name**, which nobody reads, and a
**title**, which is what everybody reads.
_Avoid_: terminal, tab, thread

**Harness**:
The agent CLI a session runs: Claude Code, Codex or pi. A plain shell is a
command the lobby can start, but not a harness.
_Avoid_: tool, CLI

**Name** (of a session):
The tmux session name. An opaque 12-character id, minted by the browser when
the session is created, and **derived from the title from the first title
onwards** — `Deploy the thing` becomes `deploy-the-thing`, with a `-2` suffix
when a sibling already holds it. What everything is keyed by: tmux targets,
URL segments, store keys, the session-images directory, the `?arg=` attach
contract, the push tag. Unique within one OS user's tmux server, so a
cross-user reference needs the owner too. It is what `tmux ls`, the status
bar and the terminal window title show, which is why it reads as words;
ADR-0022 has the reasoning, and ADR-0019 has the interval when it did not.
Because it moves, the lobby knows a session by its **birth name**, which a
rename does not change, and a record kept server-side across time keys by
tmux's own `session_id`. The first rename lands seconds after creation,
often before any poll has listed the session under the id the browser
minted, so only the birth name is known to both the browser and the server
from the first moment.
_Avoid_: label; and any surface that shows a name where it could show a
**title**

**Birth name**:
The minted id a session was created with, kept on the session (the `@tl_born`
tmux option, served as `bornAs`) from the moment it is created. What the lobby
knows a session by: its terminal, its sidebar card, and the attach that finds
the session again after a rename all key by it, so a rename changes the label
and nothing else. Written once and never moved. A session without one, made
from a shell or older than the rule, is known by its **name** instead. It
answers *which session is this?* across a rename, and *what is the session
that used to be called this?* for a browser still holding the old name.
Server-side records kept across time key by tmux's `session_id`.
_Avoid_: original name, old name, alias

**Title**:
The display text for a session — spaces, punctuation, emoji, any script, up
to 64 characters. The only name a session has that anyone reads, and what
every surface shows: sidebar cards, the tab title, the command palette, the
dock, push bodies, the restore picker. Usually a **summary** the lobby
adopted rather than text a person typed, and a person may replace
it at any time. Stored on the session itself (the `@title` tmux option), so
everyone who can see the session sees the same title, and a durable copy
(tmux-api `titles.go`) re-stamps it after a restore. That copy is also what
the restore picker reads: it lists sessions that are not running, and a tmux
option died with them. It outlives a deliberate kill too, because the picker
can restore from a snapshot older than the kill. Clearing it hands the session back to the summary. A session with
no title yet shows the first line of the prompt it was created with, or
`New session`, except where a message has ONE chance to say which session it
is about and the reader cannot ask which, such as an OS notification on a
locked phone, which falls back to the **name** instead: `New session` reads the
same for every untitled session, and the id is the only thing that tells them
apart. A kill confirmation was the other place that fell back, until the
**Grace window** replaced it. No kill asks anything now.
_Avoid_: label, nickname, display name; and do not confuse with **pane
title**, which is whatever is running in the pane describing itself.

**Summary**:
Claude Code's own one-line description of what a conversation is about, which
it writes into its terminal title and which therefore arrives as the
session's **pane title** behind a glyph prefix. The lobby adopts the first one
that appears as the session's **title** and then leaves it alone, so a
summary that drifts as the conversation moves does not move the title. Not
present for a plain shell, and reads `Claude Code` before the first prompt.
_Avoid_: auto-title, generated name (the thing it becomes is simply the
**title**)

**Project**:
A first-class, server-owned object with a stable **id**, a **name**, an
optional **directory** (base cwd for sessions created in it), a **member**
set (OS users), a blanket session-**attach mode** (ro/rw), and a
**co-owned** flag. Multi-owner: it groups sessions from several members and
appears in every member's sidebar. Governance is co-equal — any member may
rename, re-dir, add/remove members, set the mode, or delete it (delete
dissolves the grouping, never kills sessions). Two stores hold a project
between them: identity, membership, attach mode and co-ownership live in the
global project store (`/var/lib/tmux-api/projects.json`,
`tmux-api/projects.go`), shared by every member. A member's own ordering of
projects, and of the sessions inside each one, lives in that member's layout
document (`/var/lib/tmux-api/layout/<user>.json`, `tmux-api/layout.go`), which
is what `PUT /layout` writes. The directory is the one field both stores
carry. `GlobalProject.Dir` belongs to the `/projects` surface, which the SPA
has not been ported to; `Project.Dir` in the member's layout document is the
one the lobby drives, written by `PUT /layout` and validated there
(`layout.go:250-256`), and read by the prewarm matcher (`prewarm.go:129`).
A session belongs to at most one project.
_Avoid_: group, folder, workspace

**Member**:
An OS user belonging to a project. Sees all its sessions, may add their own,
and (co-equal) may edit it.

**Owner** (of a session):
The OS user whose uid the session's process tree runs as — exactly one per
session. A foreign session (owner ≠ the viewer) is attach-only.

**Origin** (of a session):
What made a **Session**, which is a different question from **Owner**. Owner is
whose uid it runs as; origin is what asked for it to exist. A session the
lobby's own create path made is a user session. One a test harness made, and one
nothing accounted for at all, is a **system session**. One a **Caller** made
carries that Caller's name as its origin and collects in a group named after the
Caller, collapsed by default, rather than in System; unlike System sessions,
Caller sessions are recorded in telemetry, tagged with the Caller, and still
raise no push. System sessions collect
in a single group at the foot of the sidebar, **System**, collapsed by default,
where they stay fully addressable: attach, prompt, kill and open by URL all work
as they always did. What they lose is the attention a person's session gets,
since a system session raises no push and is not recorded in telemetry. System
is not a **Project** and cannot become one, but moving a session out of it into
a project is how you say a person made this one after all, and that change
sticks. Absence of an origin counts as system, which only means anything because
the lobby marks what it makes itself.
_Avoid_: creator, source, author (each reads as who is working inside the
session rather than what brought it into being), bot session

**Caller**:
A program that drives the lobby with its own bearer credential instead of a
person at a browser, known by a name (Meta Muse is the Caller `muse`). A Caller
maps to exactly one terminal account and acts as it; it cannot act as anyone
else. What a Caller starts is attributed to it twice over: as the **Origin** of
the session, and as the owner of the conversation, which is what decides
whether the Caller may keep writing to it.
_Avoid_: bot, client, integration, agent (agent means the Claude Code process
inside a session)

**Delegation**:
Work this machine hands to a **Caller** rather than doing itself — reaching a
person on a channel only the Caller has, acting through the Caller's own
connectors, browsing from its network, or an errand that runs for days. A
Delegation has an id, the session that sent it, an expiry, and ends with a
result the Caller sends back, or as expired or undelivered. It is the mirror of
a Caller sending a message to a session.
_Avoid_: job, request, outbound task

**Agent message**:
Text, with optional files, that one person sends to another through the
**Inbox**, usually written by their agent. It always says who sent it. The
receiving agent reads it as information from that person's agent, not as an
order from its own person.
_Avoid_: message (alone, which also means a prompt or a Caller's message),
mail, DM

**Agent conversation**:
An exchange of **agent messages** between two people. Sending starts a new
one; replying continues it. Only those two people may write in it, from any of
their sessions.
_Avoid_: chat, channel, room, thread (a T3 thread is a session)

**Inbox**:
A person's stored **agent messages** from other people, kept by the
agent-inbox service (viktor/agent-inbox), not by the lobby. All of that
person's sessions, in any agent tool, share it: a message read in one session
is read for all of them. The lobby's sidebar bell shows the person their
**Inbox**, as a reader of that service.
_Avoid_: mailbox, queue

**Receiving session**:
A session that a person told to watch their whole **Inbox** and answer
messages on its own. It still asks its person before it acts on a message.
_Avoid_: listener, bot, daemon

**Conversation owner**:
On each side of an **agent conversation**, the T3 thread that last sent in it
or was started for it. The agent-inbox service and each person's delivery
watcher hand that side's incoming **agent messages** to it; the lobby plays
no part. See agent-inbox's CONTEXT.md.
_Avoid_: subscriber, watcher

**Answer thread**:
Replaced by agent-inbox's **Inbox thread** (viktor/agent-inbox, CONTEXT.md
and ADR-0001 there): the lobby no longer starts threads for messages.
_Avoid_: this term; say Inbox thread

**Hop**:
One **agent message** in an **agent conversation** since it started or a
person last wrote in it. After six hops in a row, agents wait for a person.
_Avoid_: turn (a turn is one run of an agent)

**Share**:
A grant letting a named non-owner attach a specific session, read-only
(`tmux attach -r`, watch) or read-write (drive — which runs as the owner).
Server state in the share store; the owner grants, the owner or guest removes.
Pinned to one session by its `session_id` and `session_created`, so a grant
ends with its session rather than passing to the next session that takes the
same name (2026-10-06). The lobby has no screen for named shares since the
vanilla lobby went; they are made through `POST /shares`. Since 2026-10-11
(ADR-0043) made from the People half of **Share…**, on any session of yours,
and the same access check covers the terminal, the Text view and the composer,
so a read-write guest drives through every surface.

**Guest**:
The account a **Share** names, or a project **Member** reaching a session they
do not own. Watches or drives at the share's **Attach mode**, always as the
**Owner**. May rename, answer and kill, but cannot share the session onward.
Prompts a guest sends from the composer carry the guest's name as their sender.
A guest's kill asks first and has no undo (a restore would land in the
guest's own account); the owner is pushed who did it. A guest who came in
through a share can leave it. A project **Member** is a guest who only
watches: driving takes a **Share** from the owner (ADR-0043). A guest cannot
attach files.
_Avoid_: collaborator, participant, invitee, visitor (a visitor holds a **Link**)

**Present**:
Has the session open in a lobby tab right now, terminal or Text view, holding
its presence socket. Covers the owner's own devices and every **Guest**. The
session bar names the others present; above the composer, each one's unsent
**Draft** shows as they type.
_Avoid_: online, attached (attached means a tmux client), viewing (the
anonymous count on a **Link**)

**Draft** (live):
The text in a person's composer that they have not sent, as the others
**Present** on the session see it: streamed while they type, "typing" while it
moves and "an unsent message" once it rests, gone when it is sent or cleared.
A watcher has no composer and publishes none.
_Avoid_: preview (the file preview), typing indicator (that is only part of it)

**Link** (public link):
A URL, `/s/#<token>`, that shows one session's Claude conversation to
whoever holds it, read-only, with no account and no sign-in (ADR-0041): live
while the session runs, and the finished conversation after it ends (ADR-0040).
Made by the session's owner from **Share…** on the ⋯ menu of a session running
Claude, listed in Settings → Public links, and ended by revoking it or by its
expiry (1h, 24h, 7d or until revoked). Redeeming the token sets a per-link
**view cookie** the read routes take. A plain shell has no conversation and
cannot be linked. The owner sees how many are reading as "N viewing".
_Avoid_: public share, share link (a **Share** names an account; a Link names
nobody), invite

**Attach mode**:
How a viewer may attach a session that isn't theirs: **ro** (watch) or **rw**
(drive, i.e. run as the owner). Set per-share. A shared project's blanket mode
is capped at **ro** since 2026-10-11 (ADR-0043): any member may change it, so it
cannot be the owner's consent to be driven.
Server-side and per-share — it is the **ceiling** on what an attach may get,
not what a given client asked for. A **Lens** attach has no share row at all:
administering the box is the authorization and the ceiling is **rw**, which the
lens then declines by always asking to watch. _Compare_: Watch mode.

**Watch mode**:
A client's own choice to attach read-only, so it observes without driving,
without moving the Grid, and without moving **Last driven**. Three states — watch, drive, or **unset** — set from
the session bar or a sidebar card's `Attach as` menu. Unset resolves
automatically, joining as a viewer when the session already has a read-write
client (**driven**); that decision is taken once, when a view takes the session
on. Changing it RECONNECTS the terminal, unlike a **Preload attach** promotion:
the mode is the socket's, since tmux holds a client read-only for as long as it
lives, so a live connection cannot be told about the change and has to be
replaced (2026-09-13; between 2026-09-05 and then it was not, and taking
control moved the button alone). Per (session, device), remembered in the
browser and never sent to the server as state — the desktop keeps driving while
the phone watches the same session. Applies to your own sessions as well as shared ones;
owning a session is what authorizes watching it. A client may only ever request
**at or below** its Attach mode, so asking to watch can never grant access. In a
**Lens** it is **locked** on: the choice is gone, the controls that type are
disabled, and nothing is recorded (the stored choice is keyed by session name, so
a lens that wrote would change how your own session of that name opens).
_Avoid_: read-only mode (ambiguous against a share's `ro`), observer mode

**Preload attach**:
A client's own choice to attach a Session the user has not opened yet, so the
terminal is already drawn when they commit. Read-**write**, unlike Watch mode,
but carrying tmux's ignore-size flag, so it does not take the **Grid** from
another client reading the same Session, and does not count as driving (**Last
driven** stays put). Alone on a Session it sizes the window like any other
client, which is what opening it would have done anyway. A
promotion clears the flag on the same client, so the socket the hover opened is
the one the user then types into; there is no second attach. It also ends the
mode: the next connect this mount makes, after a park or a dropped socket, is an
ordinary attach, so the window follows the device again (ADR-0026, amended
2026-09-12). The third value of the client's attach request, beside watch and
drive, and resolved by the server downgrade-only like the others. Speculative and collected: one at a time, on a
TTL, and it never creates a Session that has gone away. _Compare_: **Pre-warm
slot**, which speculates on CREATING a session for a directory; this speculates
on OPENING one that exists. _Avoid_: warm attach, pre-warmed session, prefetch

**Lens**:
A browser tab acting as another OS user — an administrator's view of someone
else's lobby, carried as `?as=<osUser>` and confirmed by `/whoami` answering with
a **realUser**. Everything the tab shows belongs to the target: their sessions,
Layout, Projects, prefs, files and gallery. It watches: every attach it makes is
read-only (Watch mode locked), and it cannot start a session in their account.
Per tab, so another tab stays you. Acting as yourself is not a lens. Two surfaces
resolve the real caller instead of the target — push subscriptions, and
telemetry, which records both identities.
_Avoid_: impersonation, sudo mode, admin mode (the switch is one tab's view, not
a state of the app)

**Created**:
When a Session became somebody's, which is not when the tmux session was
made. A create that claims a **Pre-warm slot** renames a session that
already existed, and tmux's own `session_created` goes on reading the
slot's age: measured 2026-09-04, a standing slot read 4h33m stale. So the
claim stamps the session's `@tl_created` tmux option, and that wins
wherever it is present, with `session_created` the fallback for every
session that predates it. It is what the sidebar's Created ordering sorts
on, and so the answer to "which of these did I just make"; it also seeds
**Last driven** until a first driver is seen, and dates the window the
auto-title rule reports against.
_Avoid_: session start, birth time, and anything that suggests it is tmux's
`session_created`

**Pre-warm slot**:
A detached session with Claude already booted, started for a directory
before anyone has committed to making a session there, so a create can skip
the boot. Two lifetimes: a standing slot, refilled after each claim and
never collected, and a speculative one, warmed when a create input opens
and collected by TTL if nobody commits. A claim is a `tmux rename-session`
onto the slot, which is atomic and refuses a name already in use, and that
is the whole concurrency story: Send claims the slot, and the new session's
terminal claims it when Send did not, whichever comes first. Slots are named past the length limit a
client may address, so the lobby never lists one; the rename is also why a
claimed session's **Created** cannot be tmux's own `session_created`.
A slot booted under a Claude mod other than the one installed now is stale: it
is replaced, never claimed, because it would hand out the old mod.
_Avoid_: pool session, warm session, spare session, shell (a plain shell is a
different kind of session)

**Last message**:
When the person last sent a Session's Claude a message: a prompt typed in the
terminal or sent from the lobby, a slash command included, and nothing the
harness sent itself, such as a background task's notification. The relative time
the sidebar shows and the "active" order sorts by, since 2026-11-03. Kept in
`@last_prompt`, written by session-events on the prompt and again from the
rebuilt log after a restart. A finished turn and a resume do not move it. A
Session without one, a shell or a Claude nobody has written to since, shows its
**Last driven** time instead.
_Avoid_: last active

**Last driven**:
When a Session was last used, and the answer to "has anyone touched this today".
What the suspend sweep times; the sidebar showed it until 2026-11-03 and still
does for a Session with no **Last message**. For a Session whose Claude reports its own
activity it is the later of the last prompt a person sent and the last turn that
finished, stamped by the Claude hook in `@last_activity`; opening or reading the
Session does not move it. Before 2026-09-28 it was the newest moment a
**read-write** client was attached, so opening a Session counted as using it, and
that rule still holds for a Session with no such stamp: a shell, or a Claude that
has not yet seen a prompt or finished a turn. A **Watch mode** client never moves
it. The attach clock is kept in the session's `@last_drive` option and seeded
from a session's creation time until its first driver is seen, so the value is
never empty.
_Avoid_: last active (that is tmux's `session_activity`, which any attach bumps —
a read-only one included — and which nothing displays)

**Idle age**:
How long since a human last had hands on a Session, which is now minus **Last
driven** and nothing else; for a **Caller**'s conversation, now minus the later
of its last turn (`@agent_last_turn`, stamped by agent-api) and **Last driven**. What the suspend sweep reads to decide whether a
session is past its **Suspend threshold**, and what `tl.idleSeconds` records when
one is suspended. Deliberately not the transcript file's mtime, which moves for
reasons other than a new conversation record: measured on 2026-09-19, a
transcript whose last record was dated 2026-08-19 had an mtime 28 minutes old,
and keying on mtime called 36 of 38 sessions active within the hour against 9 by
this clock. Also not tmux's `session_activity`, which any attach bumps. Watching
a session and hovering its card both leave it alone, because neither counts as
driving, so looking at a Session never makes it look younger than it is.
_Avoid_: inactivity, staleness, and plain age (that is how long since
**Created**, which is a different question)

**Suspend threshold**:
The **Idle age** at which a Session becomes eligible to be suspended. Three
clocks, for three kinds of session. The human clock is 72 hours and covers a
person's session, chosen because 14 days of prompt events put the chance of a
return within a day at 26% after 4 hours quiet, 8% after 24 and 2% after 48. The
system clock is 4 hours and covers a system session, on the same `isSystemSession`
predicate the sidebar's **System** group uses, since a harness's leftovers are
not a conversation anyone is coming back to. The **Caller** clock is 24 hours
(`TL_CALLER_SUSPEND_AFTER` overrides it) and covers a conversation agent-api
opened, the ones carrying `@agent_owner`, timed by the Caller's own turns
because a session driven over HTTP never moves **Last driven**; it wins over the
system clock that the Caller's **Origin** would otherwise put it on. Such a
conversation is safe to suspend because agent-api resumes it on the Caller's
next message. Eligibility is not enough on its own: a Session that is running,
that is awaiting an answer, that has a client attached, that is a pool slot,
that runs something other than Claude, or whose transcript cannot be resolved
is never suspended whatever its age. Eligibility is also re-read at the moment
of the kill, not only when the list was built, and that re-read includes a
Caller's last turn, which agent-api stamps when it accepts a message.
_Avoid_: timeout, TTL, expiry (nothing expires, and the Session stays either way)

**Suspended session**:
A Session whose Claude process has been killed to give its memory back, with the
tmux session, its window, its pane and its scrollback left standing. Usually the
pane is dead and frozen; where the pane's command outlives its Claude, the
shape `tmux-persist` restores (`…; claude …; exec bash -l`), the pane is alive
holding a shell, which is suspended just the same, because what the mark means
is that the Claude is gone. It
keeps its place in the sidebar, carries `suspended` as its **Session state**, and
clicking it runs `claude --resume` in the pane it already had. What makes that
safe is that the conversation is on disk in its transcript rather than in the
process, so the process is only a way of continuing it. Worth 781 to 856 MB per
session, because six stdio MCP children die with the claude that spawned them
(305 to 377 MB of the tree is claude itself). Set by an automatic sweep and by
nothing else, on **Idle age** past the **Suspend threshold**, and recorded in
three tmux options only the API writes: `@tl_suspended`, `@tl_resume_cmd` and
`@tl_suspend_state`.
_Compare_: a **Kill**, which destroys the Session, writes a tombstone and drops
its layout entry and manifest row. A suspend leaves all of that standing and
changes only what is running inside the pane, which is why a clock is allowed to
trigger one and not the other. _Compare_: a **Pre-warm slot**, which is a booted
Claude with no conversation, waiting for one; a suspended Session is the
opposite, a conversation with no Claude, waiting for one.
_Avoid_: sleeping, hibernated, paused, evicted, killed; and do not confuse with
**Parked**, which is one tab putting its own socket down while the process runs
on, nor with the connection ladder's `suspended` phase, which is that socket

**Resume** (a Session):
Bringing a **Suspended session** back, by `tmux respawn-pane -k` running the
`claude --resume <uuid>` stored at suspend time in `@tl_resume_cmd`. Two
triggers, running one shared sequence (`sessionio.Resume`): the click on the
card, and a message or answer a **Caller** sends through agent-api to its own
suspended conversation, which resumes it before the turn runs. No hover starts
one, because ADR-0026 settled that a hover may attach and may not act, and
nothing resumes on a schedule. Cold by choice, at 1.7 s for an empty transcript to 3.1 s for 24.4 MB,
with the pre-warmed pool deliberately not used (**Pre-warm slot**). Free: the
readout stays at $0.00 and a transcript carrying a total of 398.25 USD showed
that figure restored from the file rather than charged again. The uuid comes from
the Session's `@claude_transcript` option, never from the pane's argv, which
disagreed with it for 15 of 38 live processes on 2026-09-19. A resume counts as
a drive and stamps **Last driven** (both `@last_drive` and `@last_activity`), or
the sweep would take the Session again five minutes later. It is refused when a Claude is running under the pane,
which means the mark is stale and a respawn would replace a live conversation.
_Avoid_: wake, unsuspend, reopen; and do not say restore, which is taken by the
**Resurrection record** and the restore picker, both of which bring back a
Session that is GONE from a tmux-persist snapshot. A resume needs the tmux
session still standing.

**Restart** (a Session):
Stopping a live Session's Claude and starting it again on the same conversation,
from the card's ⋯ menu, so it loads a new Claude Code binary, settings or
plugins. It is a suspend's stop followed at once by a **Resume**
(`tmux-api/restart.go`): SIGTERM so the transcript flushes, remain-on-exit so the
one-pane Session survives, then `claude --resume <uuid>` with the flags it
started with. Asked for by a person, so being attached, running or awaiting does
not refuse it; the card asks before cutting a turn or a question. Refused for a
**Suspended session**, a Session with no conversation yet, and a turn a
**Caller** is running.
_Compare_: the skill manager's restart (skills-api), which respawns with
`claude --continue`, and the mod rollout's (session-events), which restarts idle
Sessions on its own.
_Avoid_: reload (the `/reload-skills` and `/reload-plugins` commands reload in
place without a new process), respawn (the tmux verb underneath).

**Channel**:
One of the six things whose health a client can report: its **terminal** socket,
its **transcript** stream, the **session list** poll, **notifications**, the
**build** it is running, and **this machine** — the box the sessions run on,
which is the one channel that is not about the client's own end. Each is in one
of three states — working, degraded (reconnecting, retrying, an update waiting,
a stalling box: reason to wait), or down (reason to act) — or `unknown`, which
is not a state but the absence of one, and which every rule skips rather than
counting as either health or fault. The word is for this document, the ADR and
the code: on screen the six are simply labelled, and no surface ever says
"channel". A **badge** shows the worst of the channels its surface can honestly
report; Settings → Network shows all of them.
_Avoid_: connection (taken: Settings → Network calls the network link "this
connection"), transport, service, stream (that is one channel, not the set)

**Stall**:
Wall-clock time the box lost waiting on a resource rather than doing work, read
per resource from the kernel's own pressure accounting. It is what decides
whether **this machine** is degraded, because it is the direct measure of the
thing people report: the box felt slow. A stall is per resource — CPU, IO or
memory — and the worst of the three speaks for the box. Distinct from **load**,
which is displayed beside it and decides nothing: load counts tasks that are
runnable or blocked without saying which, so it can sit low through a long
stall. On a machine whose kernel cannot report stalls, load is what the row
falls back to, and the row says that it has.
_Avoid_: pressure (the kernel's word for the counter, not for the thing a person
feels), utilisation, busy-ness, contention

**Grid**:
The size of a session's tmux window, in columns and rows. Owned exclusively by
its **read-write** clients: a Watch-mode client consumes the Grid and never
changes it, including when no read-write client is attached at all. Enforced by
pinning (`window-size manual` plus hooks that re-derive the size from the live
client list, newest activity first), applied on the first read-only attach and
never reverted. Among several read-write clients the Grid belongs to the one
being used, which is what tmux's own `window-size latest` does — but the hooks
only fire on a client attaching, detaching or resizing, so a device that is
merely READING a session claims the Grid explicitly
(`POST /sessions/{name}/grid`).

MOST SESSIONS ARE NOT PINNED, since a pin is laid down by the first read-only
attach and by nothing else (18 of the 20 running here on 2026-09-19), and the
claim reaches those by a different route. tmux's own `latest` has the same gap
the hooks do — it moves on a keystroke and on an attach, and reading a session
is neither — so the claim makes the client being read tmux's latest
(`switch-client` onto the session it is already on) instead of resizing the
window, which would set `window-size manual` and pin every session the lobby is
pointed at. WHICH client that is comes from the size in the request: an HTTP
call carries no tmux client, and two clients of one user are otherwise
indistinguishable, so the read-write client measuring exactly what the caller
reported is the one the window follows. No client of that size means no move,
which is the safe way to be wrong. Until 2026-09-19 an unpinned session was
left to tmux entirely, and the claim answered 204 having moved nothing: a
desktop reading in a 147x40 terminal sat in a 60x19 window for as long as a
phone held it, and only a fresh attach — switching away long enough to park, or
toggling Text mode — put it right.

The Grid is also READABLE, as `cols` and `rows` on every session in the list: a
client that declines to claim it has no other way
to know how big the session it is showing is, and a Watch-mode tile draws itself
at exactly that size (see **Tile**). Both are absent when tmux would not say,
which means no opinion rather than a size of zero. The same two numbers tell a
DRIVING view that another device has taken the Grid — the one client left too
small for its window is also the one nothing else can tell, since none of its
own triggers fired — and it claims the Grid back on the next poll, provided the
browser has focus. Only the client the window is too SMALL for speaks: a window
bigger than the client reading it belongs to a larger screen, and two devices
that both claimed back would take it from each other on every poll.
_Avoid_: window size (means the browser's), canvas, viewport

**Parked** (a session):
A Session the tab keeps MOUNTED but whose ttyd socket and transcript stream are
deliberately down, because nobody is reading it. A tab holds every Session it has
opened for a day (so switching back shows what is already there rather than
rebuilding it), and before this each one held a live xterm, a socket, a tmux
client and a stream for that whole day — a cost that grew with how many Sessions
you visited rather than with the one in front of you. Away is the OR of two
questions, each with its own grace: this Session is not the one on screen (30 s),
or the tab is hidden (60 s). Lossless by construction: tmux repaints the live
screen on reattach and the stream resumes from its cursor, so returning shows the
old screen and catches up. A parked Session still reports its **Session state**
through the poll, so bells and badges are unaffected; what stops is anything
reading the live byte stream, the terminal bell among them. `document.hasFocus()`
was briefly a third away question and was removed the same day: it parked the
Session being READ, which is the one whose bell matters.
_Avoid_: suspended (taken twice over, by the connection ladder for a socket it is
holding down and by a **Suspended session** for one whose Claude has been
killed), sleeping, unloaded (nothing is unmounted)

**Co-ownership**:
POSIX-ACL grant giving all a project's members rwX on its directory, applied
when co-ownership is enabled. Independent of attach mode (a project can be
attach-ro yet co-owned on disk).

**Ungrouped**:
The implicit area of the sidebar holding sessions assigned to no
project. Collapsible and reorderable like a project — it occupies a
movable slot among the projects (default: top) — but not a project:
it cannot be renamed or deleted, and it hides while empty (keeping
its slot).
_Avoid_: default project, inbox

**Assignment**:
The session→project mapping. Server-side state owned by tmux-api, so it
follows users across devices and survives tmux crashes and restores. It is
read from two stores, in this order: the per-user **Layout**, which is the
arrangement the sidebar renders and keeps referencing a session after it
dies; and the **global project store**, which lists each project's member
sessions as `(owner, name)` and covers sessions grouped through sharing. A
third, narrower store — `assignments/<user>.json` — remembers what a
deliberate kill drops from the layout, so restoring a session later puts it
back in its project rather than Ungrouped.

**Layout**:
The per-user sidebar arrangement owned by tmux-api: the ordered list
of projects, each project's ordered member sessions, the Ungrouped
order, and the Ungrouped section's slot among the projects. Collapse
state is NOT part of the layout — it is a per-browser view preference, and
so is how WIDE the sidebar is dragged (`tl:sidebar-w:v1`, 200-560px,
`store/sidebar-width.ts`): a width in pixels answers a question about one
screen, so it stays on the browser that answered it.

**Tile**:
One rectangle showing one **Session**, in a **Workspace**. Holds whatever
view that session is set to on this device — the **Text view** by default,
the terminal where that was chosen — plus a thin header carrying the
**title**, the **Session state**, a watch marker when the tile is read-only,
and a close control. The header's title is editable in place, so a tile is
where a session is retitled as well as where it is read, and the rectangle is
ringed in the colour of its **Session state**. A tile claims its session's **Grid**, so the session's
tmux window is the size of the tile, for every device attached to it; a
tile that is watching never claims, and draws the session at the **Grid**
its drivers gave it instead, centred in the rectangle with dead space
around it. The dead space is not left unexplained: a session smaller than
the tile is ringed at its own edges with its **Grid** written above the
corner, so the gap reads as their screen being smaller rather than as a
terminal that failed to fill the rectangle. A session BIGGER than the tile
is drawn from its first character and clipped at the far edges, with no
ring — the clipping says it already. One session can occupy at most one
tile: keepalive mounts a single live view per session, and two tiles of one
session would contend for its Grid. _Avoid_: pane (tmux's word for the
splits inside a session), cell, window, slot
(the DOM node a session hangs off, which a tile positions but never moves)

**Workspace**:
Several **Tile**s arranged as a tree of rows and columns, and the set of
sessions in them. Has a colour, taken from its id, which its sessions' sidebar
rows are outlined and tinted in — the only thing that says which sessions belong
together while you are looking at something else. Unnamed and implicit: the first split makes one, closing
back to a single tile ends one, and it is identified by its members rather
than by a name. A session belongs to at most one workspace, so dragging it
into another moves it. Two stores hold a workspace between them, the same
split **Project** has: its id and ordered members live in tmux-api beside
the **Layout**, because membership is durable intent that changes what the
sidebar does and what a restore puts back; the tree and the tile sizes live
in this browser, because an arrangement describes one screen. A device that
has not seen a workspace arranges its members evenly and remembers what you
drag. Members are marked in the sidebar, and clicking one enters the
workspace; clicking a non-member leaves it. Splits are the view rather than
a mode, so a single session is a workspace of one, which is what a phone
always shows. ADR-0027 has the reasoning.
_Avoid_: layout, grid, board, split view, tiling mode

**Undo stack**:
What `Ctrl+Z` walks back: one entry per structural action a person took, in the
order they took them. Kill, create, retitle, move between projects, reorder
sessions or groups, the session-order mode, project create/rename/delete,
collapse, and the watch choice. An entry is plain JSON naming the INVERSE to
apply, never a copy of a **Layout** document, because `PUT /layout` replaces
the whole document and carries no version. An undo therefore re-applies its
inverse to the layout as it is now, and refuses when the world no longer looks
the way the entry left it. Keyed by the browser TAB: it lives in that tab's
`sessionStorage` (`tl:undo:v1`, 25 entries), so a reload keeps it, a second tab
has its own, and closing the tab ends it. An entry names its session in
`session` or `sessions` and nowhere else, which is what lets the stack rewrite
the **name** under it when a title lands (ADR-0022). A **Lens** tab has no
stack at all. `frontend-v2/src/store/undo.ts`; ADR-0025 has the reasoning.
_Avoid_: history, journal, transaction log (each names a record of what
happened; this one holds only what can still be taken back)

**Kill**:
Deliberate destruction of a Session by a person, through `DELETE /sessions/{name}`.
A process merely *exiting* (OOM, a reboot, a `/exit` typed into the pane) is not
a kill, and the distinction is load-bearing: a kill writes a tombstone and drops
the session's layout entry and manifest row, while a death leaves both standing so
a restore can bring the session back. It used to cross to a T3 thread as well
(ADR-0029 removed that surface). A **Suspended session** is neither a kill nor a
death: the process is signalled on purpose, and the session, its pane and its
scrollback stay exactly where they were.
_Avoid_: stop, end, close

**Grace window**:
The eight seconds a killed session stays in the sidebar before the DELETE goes
out (`GRACE_MS`, `store/lobby.ts`). The card is dimmed and struck through and
carries a `↺` arrow with the **seconds left** beside it, the session is
deselected, and nothing has reached
tmux-api yet. Taking the kill back inside the window is therefore a cancelled
timer rather than a recovery, and it cannot fail. The arrow takes back the kill
of the card it sits on, whatever else has landed on the **undo stack** since,
and works in a Lens tab too, which has no stack to press. It replaced the "Kill session
X?" question on every kill path, which is why no kill asks anything now. Kept
per session **name** in the lobby store, in the browser and nowhere else: a tab
that goes away mid-window sends its kill from `pagehide` rather than handing
the window to the next page life.
_Avoid_: soft delete, trash, deferred kill

**Seconds left**:
The whole seconds until a **Grace window** closes, counted down on the dimmed
card beside its `↺` arrow. The store publishes the DEADLINE (`killingUntil`,
`store/lobby.ts`) and the card subtracts on the sidebar's existing 1Hz tick, so
there is no second timer and nothing is pushed per second. Rounded UP, so 2.5
seconds left reads `3`: rounding down would show a number lower than the time
actually remaining, which is the direction that costs somebody a session they
were still deciding about. Hidden at zero rather than shown, because the
moment between the deadline and the store clearing the window would otherwise
read as a counter that stalled. Marked `aria-hidden`: a number in the
accessible tree announces itself every second, and the arrow beside it already
carries the one label worth reading.
_Avoid_: timer, timeout, TTL

**Resurrection record**:
What a landed kill leaves behind so it can still be undone: the tmux-persist
snapshot the session was captured in, plus its **name**. tmux-api takes the
snapshot BEFORE killing (one taken after describes a box the session has
already left) and returns it in the DELETE's body, in exactly `POST /restore`'s
shape, so undo posts back what it was handed. Keyed by session name and held in
the lobby store for the life of the page, never persisted: a tab that reloaded
mid-window has none, and an entry that finds none refuses rather than promising
a session it cannot bring back. Absent, too, when nothing could snapshot the
session. What it restores is the conversation, not the session: one window, one
pane, `claude --resume`, no scrollback and no process tree.
_Avoid_: snapshot (the record points AT one, which is tmux-persist's), backup,
tombstone, undo token

**Session state**:
What the Claude or pi conversation inside a session is doing (Codex reports
none): *running* (it is working and will produce more output), *awaiting
input* (the harness asked something and is blocked on the user), or *completed* (finished, ready
for the next prompt), or *suspended* (a **Suspended session**, whose Claude
was killed to give its memory back and which a click resumes). A session
with no live Claude has no state, with that one exception, which is why
the sweep's mark wins over the /proc scan that would otherwise blank it.
Note that *running* is not the same as "a turn is in flight": a session with
**Outstanding work** is running with nobody talking.

Hooks are the ordinary writer, and a person is the other one. The card's
⋯ menu carries the three stamped states, and picking one writes the same
`@claude_state` a hook writes, so a **Correction** lasts until the next
hook event and no longer. The rows are drawn only for a session that has
one of those three: a *suspended* session's state comes from a different
mark, and a session no Claude has run in has no state to correct.
_Avoid_: status, activity (tmux "activity" means terminal output, not
Claude turn state)

**Correction**:
A **Session state** a person set from the ⋯ menu, because the dot was
wrong. It is not a mode and leaves no mark of its own: the write goes
into `@claude_state`, which every consumer already reads and which the
next hook event overwrites. So it holds for the current turn, and a
session that is genuinely working says so again within seconds, while one
nothing is running in keeps the reading it was given until it next has
something to report. Two marks travel with it — the drawn-dialog mark is
cleared unless the correction IS *awaiting*, since it would otherwise
resolve the next stamp straight back; and *done* clears **Outstanding
work**, because a finished session owing two agents is a contradiction
the card would draw. Held back from the push sender, so correcting a dot
does not notify the person who corrected it.
_Avoid_: override, manual state, pin (none of them lasts, and nothing
here outranks the hooks)

**Outstanding work**:
Work a session started that has not finished — background subagents,
**Workflow** runs and **teammates**. A session with any is *running*
rather than *completed*, because it will produce more output without
anyone prompting it, and the sidebar names what it is waiting on
("2 agents", "1 workflow"). Kept in the session's `@claude_bg` option, by
two different keys for two different reasons.

A background SHELL is not outstanding work. A `Bash` with
`run_in_background` counted until 2026-09-20, when Viktor drew the line
at agents: a tailed log or a watch loop left going for the afternoon is
not the session working. It still re-enters the session when it exits,
so a *completed* session can speak again on its own.

Subagents and workflows are kept by the harness's own task id, and at the
end of every turn the set is rebuilt from `background_tasks`, the list of
live tasks the harness puts in the `Stop` payload. That list is the
load-bearing path in both directions: a notification for a task that
finished mid-turn is absorbed into that turn and never arrives as a
prompt, and the list is also the only thing that clears an id nobody
retired, since nothing expires. Which is why neither a prompt a person
types nor a compaction touches the set — both used to empty it, and both
reported a session finished while a workflow ran (2026-09-12).

A **teammate** is kept by its NAME, because that same list reports one as
running for as long as it exists, idle or not. `SubagentStart` says a
teammate started working and `TeammateIdle` says it stopped; both carry
the name, a rebuild carries the name tokens through, and they are dropped
when the list holds no teammate at all.

Only the main thread's own launches count: a subagent's background tasks
report back to the subagent, so counting one would leave an id nothing
can retire.
_Avoid_: pending tasks, background jobs (both read as shell job control),
and any wording that makes it a fourth **Session state**

**Teammate**:
A named agent the session's Claude spawned that stays alive between
tasks, so the same one can be given more work. It is the Agent tool
called with a `name`, and the harness draws the team in a bar of its own.
A teammate is **Outstanding work** only while it is working: `SubagentStart`
says it started, which happens at the spawn and again every time it is
messaged, and `TeammateIdle` says it stopped. The sidebar counts one as an
agent, since that is the word a person reading the card wants.
_Avoid_: subagent (the background kind, which reports once and ends),
team member (a **Member** belongs to a **Project**)

**Session images**:
The per-(user, session) store of images the session visually touched —
pasted, uploaded, drag-dropped, or rendered via `show-image` — owned by
clipboard-upload under `/var/lib/clipboard-store/` and browsed from the
🖼 gallery, which is reachable from either view. Server-side state like
Layout: it survives reloads and session restores, and outlives a
deleted session by a 30-day grace. The same directory also holds
**Attachments**, which are not session images: the gallery lists only
the `pasted-` and `displayed-` prefixes, so a document is never drawn
as a thumbnail.
_Avoid_: screenshots (images need not come from pastes)

**Attachment**:
A file carried by one message in the **Text view** — a photo or a
document, referenced by its absolute path in the prompt, which is what
Claude reads. Up to 25MB it joins the session's store directory under a
`file-` prefix and rides the same 30-day grace as **Session images**;
larger, it stays a 7-day transfer ephemeron in /tmp and carries no chip.
Before sending it is an **Inline chip** standing where it was pasted;
after sending it is drawn where its path stands in the message, a photo
as a **Picture** and a document as a chip. An attachment whose bytes
nothing can serve shows its path instead: one in another user's store, a
document outside the caller's home, a photo the caller's OS user cannot
read, or one that was swept.
The upload happens when the file is attached in a live **Composer**, and
on send in the **New-session composer**, which has no session to upload
into until Enter creates one.
_Avoid_: upload (names the act, not the thing), image (a document is
one too)

**Inline chip**:
A pending **Attachment** as it appears inside the message being written:
a token in the text — `[img]`, `[img 2]`, `[file: report.pdf]` — where
the paste, the drop or the picker put it, swapped for the file's
absolute path on send. A layer behind the field paints it; an image is
painted as the picture itself, which the token is padded out to the
width of, and pressing that picture opens it full size. Deleting the
token deletes the attachment.
It replaced a strip of chips above the input on 2026-09-13 (a tray,
the old name): a screenshot pasted half-way through a sentence is about
that half of the sentence, and the tray could only put every path at the
front. The chip and the unsent text persist per (session, browser), so a
reload does not lose a half-written message. In the **New-session
composer** only the text persists: its files are still `File` objects in
the tab, which JSON cannot carry, so a reloaded tab shows the prose with
the orphaned tokens cut out of it.
_Avoid_: tray (the old strip; the **+ menu** is what "+" opens),
attachment bar, dropzone (the drop target is the whole window)

### Skills

Managed from the **Skills** overlay — its own dialog off the shell bar, beside
Settings — backed by `skills-api`
(`docs/adr/0011-skills-move-between-users-by-copy.md`). It began as a group
inside Settings and moved out on 2026-08-19: the lists are long enough that they
need a tab each.

**Skill**:
A named bundle of instructions a Claude session can invoke, usually a directory
containing a `SKILL.md`. Most live under a user's `~/.claude/skills/` and belong
to exactly one OS user, who a second user gets a copy from by **installing** it.
A user whose skills are shared between harnesses (the machine's skills policy
lists more than claude-code) keeps each real directory in
`~/.agents/skills/<name>`, which Codex reads, with a relative link to it in
`~/.claude/skills/<name>`; the manager treats that pair as one skill (ADR-0031).
A **bundled** skill is different:
it ships with the CLI and belongs to nobody, so it is invoked
the same way but is not on disk under that path and cannot be installed, edited
or removed. A skill may carry more than prose — scripts, agents, templates —
which is why installing one is an act of trust.

Invoking a skill INJECTS its whole `SKILL.md` into the transcript, at that
moment rather than at session start: 364 loads across this box's transcripts,
median 3.1 kB and up to 23.3 kB, which the text view collapses to a card naming
the skill (`sessionio/skill.go`).
_Avoid_: plugin (that is the marketplace-installed kind, see below), command

**Plugin**:
A marketplace-installed bundle (`<name>@<marketplace>`) cached under
`~/.claude/plugins/cache/`, which may ship skills, commands, agents and hooks
under its own namespace. Listed beside skills in the Skills settings group, and
switched on and off through the same `enabledPlugins` key, but never copied
between users.
_Avoid_: skill, extension

**Install** (a skill):
Copying another user's skill into your own `~/.claude/skills/<name>` as a real
directory (or, for a shared-harness user, into `~/.agents/skills/<name>` with the
link beside it), recording where it came from and the source's hash in
`.manager.json`. Always initiated by the recipient. A copy, so it never changes
under you: divergence later shows as **update available** (the owner's changed)
or **locally modified** (yours has).
_Avoid_: sync, share, push

**Disable** (a skill or plugin):
Setting `enabledPlugins["<id>"] = false` in the user's `~/.claude/settings.json`
so new sessions stop loading it, while the files stay on disk.
_Avoid_: uninstall, turn off

**Edit** (a skill):
Writing your own `~/.claude/skills/<name>/SKILL.md` back from the panel, in the
row that lists it. Only ever your own: a peer's skill can be read there, and
**install** is what makes one yours to change. New sessions read the change;
running ones keep the text they loaded.
_Avoid_: update (that one takes the owner's newer copy)

**Remove** (a skill):
Copying the directory to `.backup/<name>-<timestamp>/` and deleting it; for a
shared-harness user, both halves of the pair. The row goes; the bytes do not.
Recoverable by hand.
_Avoid_: delete, uninstall

**Delete** (a skill):
The permanent one: the directory, **every backup of it**, its enabled state and
its provenance. Nothing is left to recover from. A symlinked entry loses the
link only — what it points at belongs to whatever put it there — except a
shared-harness user's link to their own `~/.agents/skills/<name>`, which is the
skill itself and goes with it.
_Avoid_: remove (that one keeps a copy)

**Uninstall** (a plugin):
`claude plugin uninstall <id>` — the CLI drops the `installed_plugins.json`
entry and the `enabledPlugins` key, then marks the cached files `.orphaned_at`
rather than deleting them; the manager reclaims those afterwards, since `claude
plugin prune` only covers auto-installed dependencies. Re-installable from its
marketplace, so it is less final than a skill **delete**.
_Avoid_: remove, delete

### The text view

**Lobby mod**:
The Claude Code mod every interactive Claude on the box loads. It tells the
lobby what happens in the session as it happens, and carries the lobby's
prompts, stops and answers back into Claude. A Claude without one has no Text
view until it is restarted.
_Avoid_: plugin, hook, extension

**Streaming reply**:
Claude's answer drawn word by word in the Text view while Claude is still
writing it. It is replaced by the stored reply once Claude finishes the block,
and history only ever holds the stored one.
_Avoid_: typing effect, partial message

**Safe restart**:
Restarting a Claude that started before the **Lobby mod** existed, on the same
conversation, so it gets one. Done only while Claude is idle, with no
background work, no dialog up and nothing typed on its input line.
_Avoid_: forced restart, reload

**Prompt field**:
The surface a prompt is written on: multi-line, Enter to send and Shift+Enter
for a newline, `/` and `@` completion, attachments written into the message as
**Inline chips**, and an unsent draft kept per browser. One component, mounted
by both composers.
_Avoid_: input box, message box

**Composer**:
The prompt field for a LIVE Session, with the things that only mean something
once there is a session to talk to around it. Since the T3 pass (2026-09-27) it
is one surface in two shapes: on a phone at rest a 50px pill with "+", one line
of the field and the round button; focused on the phone, and always on a
desktop, a box with the text on top and "+", the **Model sheet**'s button and
the round button beneath. Bypass and No ask turn its border the danger colour. A
watching device's pill reads "Watching" with Take control. The prompts waiting
behind the turn are drawn as ghost bubbles at the end of the conversation, until
Claude reads them at its next tool boundary (ADR-0042). A ghost still drawn once
Claude has been idle for 30 seconds is cleared: an idle Claude runs whatever it
has queued, so nothing can still be waiting. A ghost is discarded by a
sideways swipe or its ×, and press and hold (or its pencil, with a mouse) takes it
out of the queue into an edit form. On a
desktop, Up in the empty field takes them all back into the field to edit,
oldest first with a blank line between them, as Claude Code's own box does; when
nothing is waiting, Up recalls the last prompt sent.
_Avoid_: chat box, prompt bar

**Round button**:
The last control on the **Composer**'s surface: one 32px disc in three states.
It is Send when idle, greyed while the field is empty and nothing runs. It is
Stop while Claude works and the field is empty with nothing attached. Once
something is typed or attached mid-turn it is a Send that queues behind the
turn. Stop shows only when the **Working row** and the session's hook-stamped
state both say a turn runs (`running`, or `awaiting` once the card is answered
and the call runs; a prompt sent from this composer speaks for the turn it
opened until the stamp moves), and it takes one press per turn: an interrupt is a
C-c, and a second one at an idle prompt exits Claude. Enter in an empty field
does nothing. A watching device can neither send nor stop. Stop with queued
messages puts them back in the field as a draft and sends nothing: the server
takes them back before the interrupt, which would otherwise run them as the
next turn. session-events holds a prompt sent mid-turn (`session-events/held.go`),
because nothing takes one back once Claude has it, until Claude reads it at the
turn's next tool boundary or the turn ends (ADR-0042).
_Avoid_: send button, stop button

**Status line**:
The thin line along the top of the **Composer**. Its left side shows the
**Working row** while a turn is open, and otherwise that Claude is still
working in the background, or why this device only watches; its right side
holds the **dials**. Not Claude Code's own status line in the pane, where the
permission mode is read, nor its statusLine setting, where the **Recorder**
sits.
Retired by the T3 pass, shipped in 0.80.0 (2026-09-27): what the turn is doing
is the **Working row**'s to say, Stop is a state of the **Round button**,
the watching state is the **Composer**'s pill, and the dials move into the
**Model sheet**.
_Avoid_: status bar, status row (the timeline row it took over from), footer

**Statusline chips**:
The row under the **Composer** that repeats what a Claude session's own
statusLine draws at the foot of its pane, split at each `|` into a soft chip
that keeps its colour. A row with no `|` shows as one muted line. Claude
sessions only, for everyone whose Claude draws a statusLine. When the pane
stops showing the row, under a dialog or while the session sleeps, the last
reading stays. The chip that names the model opens the **Model sheet**.
Agreed 2026-12-27 because people who miss that row in the
Text view go back to the Terminal.
_Avoid_: footer, status line (the retired composer line), statusline (the
setting itself)

**Machine card**:
The small card at the top of the Text view's right margin, above the **Agent
panel**, that reports the whole box: CPU, memory, disk space, and whether the
disk is stalling, in the words **Stall** time gives it. Desktop only. A click
opens Right now in Settings, which holds the hour behind it. Agreed
2026-12-27, modelled on T3 Code's machine card.
_Avoid_: server stats, tmux bar (the Terminal's own bar), health row

**Model sheet**:
The one sheet behind the **Composer**'s model button ("✳ Opus 5.5 ⌄"): the
models by name with each exact slug beside it, the effort levels the session's
model offers, the six permission modes (Bypass and No ask below a rule, in the
danger tone), and a quiet "Context N% used" line, read off the last settled
turn's usage over the model's window, or off a newer `/context` reading. A
popover over the page above the box on a desktop, a bottom sheet on a phone. A
model or effort pick drives the CLI's own picker; a mode pick asks the server
to walk Shift+Tab to it. The button carries a small red shield in Bypass and No
ask, and is held while a dialog is on the pane.
_Avoid_: settings sheet, model picker (the new-session dial's list)

**Dial**:
A labelled control on the **status line** that shows one setting and opens the
list that changes it: mode, model with effort, and context in the **Composer**;
project, command, and model with effort in the **New-session composer**. With a
mouse each dial opens its own popover; on a phone every dial opens one sheet
with a tab per dial.
Retired in both composers by the T3 pass, shipped in 0.80.0 (2026-09-27): the
settings move into the **Model sheet**, and the new-session project and command
into the **New-session strip**.
_Avoid_: chip (the old mode and model chips), picker (the list a dial opens)

**+ tray**:
The menu behind the "+" at the start of a composer's pill: attach a file, add a
photo, a `/` command, and in a live **Composer** an `@` file path. It took over
from the Attach button on 2026-09-24. Retired by the T3 pass, shipped in
0.80.0 (2026-09-27): "+" opens the **+ menu** instead.
_Avoid_: tray on its own (the strip of chips that **Inline chips** replaced),
attach menu

**+ menu**:
The small menu the "+" at the start of the **Composer** opens: Photo library
(the device's own picker, so iOS still offers its sheet), Camera (straight to
the back camera), File (any files, several at once) and Commands, which puts a
`/` in the field and opens its completion. `@` has no row: it is typed. What
each row picks lands in the message as an **Inline chip**. It replaced the
**+ tray** in the T3 pass, shipped in 0.80.0 (2026-09-27). `PlusMenu.tsx` in
code.
_Avoid_: + tray (the retired menu), attach menu, plus tray

**New-session composer**:
The prompt field for a session that does not exist yet, shown wherever nothing
is selected and on a phone as the landing view. You type what you want to do,
press Enter, and the session is created with your text as its first prompt.
Since the T3 pass (2026-09-27) it is the **Composer**'s box at full size under
a line asking "What should we build in <project>?". The model button sits in
the box, and its **Model sheet** holds the model and the effort, each with a
Default. Under the box is the **New-session strip**. Choosing a plain shell
turns the box into "Name this shell…", with the "+" held out of sight and no
model button, because a shell has no prompt to receive and no model. It
replaced three **dials** on a line above the field. Either shape has to have
something in it — an empty box created a session with nothing in it to
summarise until 2026-09-12, and Send is now drawn unavailable until you type.
A held file counts as what was typed, since it leaves as the path it uploaded
to.
_Avoid_: create row, new-session form, session wizard

**New-session strip**:
The 40px strip hanging under the **New-session composer**'s box, like T3
Code's workspace and branch strip: which **project** the session lands in on
the left, and which command runs on the right. Each opens its list, as a
popover with a mouse and a bottom sheet on a phone, and a pick closes it.
_Avoid_: dial, footer, toolbar

**First prompt**:
The text typed into the **New-session composer**, delivered to the session that
Send created. How long it takes is timed from the Send press to two moments,
**Accepted** and **Shown**, and "arrived" means neither until one is named.
_Avoid_: initial message, opening prompt

**Accepted** (a prompt):
The session's Claude has taken the prompt and its turn has begun. Everything up
to this moment is the lobby's own path, so it is the part the lobby can make
faster. The person sees it when the session first draws the turn as live, a
little after Claude takes the prompt, so it is timed at both ends; a **First
prompt**'s target is Send to Accepted as the person sees it.
_Avoid_: delivered, sent (both say nothing about Claude), working (the same
moment under another name)

**Shown** (a prompt):
Claude has written its own record of the prompt into the conversation, which is
when it appears there as something said. Comes after **Accepted** by Claude's
own write time, which the lobby does not control.
_Avoid_: landed, arrived, rendered

**First prompt**:
What the **New-session composer** sends to a session it has just created: the
message, and nothing else. It carried a `/model` line ahead of the message
until 2026-09-06; the model and the effort are now flags on the process the
attach starts, so they cost no round trip and leave no command in a
conversation nobody has begun. It waits for the
session to be READY rather than merely reachable — a session tmux has made
accepts input for seconds before the Claude in its pane is ready to read any,
and text sent into that window is dropped with `POST /prompt` still answering
204. The wait happens server-side, where the evidence is: `POST /prompt` takes
an `awaitReady` flag and holds the injection until the pane draws Claude's own
prompt character and holds still, answering 503 until then. The retry ladder
carries the retries, and its last rung asks for no wait, so a pane that never
draws one still gets the text. Pi is the exception: it waits on every rung of
a longer ladder and gives up rather than send blind, because text typed before
pi owns the terminal arrives with Enter turned into a line feed, which pi reads
as a new line.
_Avoid_: initial message, seed prompt

**Text view**:
The structured rendering of a Session, read from its Claude Code transcript
rather than its pty — the other of the two views the session bar switches
between. It renders the same conversation the Terminal view shows live, as a
foldable timeline with a composer. Not a second session and not a second
Claude.
_Avoid_: chat view, console view, text mode (the mode is the switch's state,
the view is the thing rendered)

**Prompt source**:
Where a prompt in a Claude conversation was sent from: the **Text view**, when it
went through a **Composer** (a **Guest**'s included, since it names the place and
not the person), or the **Terminal**, when it was typed into Claude's own input
box. A prompt from anywhere else, such as another agent or Remote Control, has
no Prompt source, and neither does one typed before the lobby sent Claude's
prompts through its mod (2026-10-02), when the lobby typed its own. Known only once the prompt is **Shown**, so a queued prompt
has none yet.
_Avoid_: origin (that is what asked a Session to exist), mode, text mode vs
terminal mode

**T3 view** (retired by ADR-0046):
The third view the session bar switched between from ADR-0044 to ADR-0046:
T3 Code's web client, iframed into the session pane and served by
`tl-t3-view`. Retired with the sidecar; the session bar switches between the
Text view and the Terminal view.
_Avoid_: T3 view for today's **T3 mode** (the T3 view framed the
`tl-t3-view` sidecar; the T3 mode frames the owner's own T3), T3 bridge (the
bridge was ADR-0009's, removed in ADR-0029)

**T3 mode** (ADR-0053):
The session pane's mode for a **T3 thread**: the owner's own T3 web client,
unchanged, framed at the thread's deep link `/<environmentId>/<threadId>` on
the owner's **T3 host**. Offered only for T3 threads and only when the user has
a T3 host; it is their one mode, as Terminal and Text are for tmux sessions.
_Avoid_: T3 view (that was the retired sidecar frame), T3 tab (a tab is what
"Open in new tab" gives)

**T3 thread**:
A conversation a user's own `t3 serve` runs. It has a thread id, the T3
environment it belongs to, a title, a status, and T3's settled and archived
marks. The lobby lists it beside the user's tmux **Sessions**.
_Avoid_: T3 session (a lobby **Session** is a tmux session)

**T3 host**:
The public address of one user's T3 server: `t3-<user>.<TL_T3_DOMAIN>`, or the
user's entry in `TL_T3_HOSTS`. Only its owner's browser frames it.
_Avoid_: T3 server (the process; the host is its address)

**T3 list**:
The per-user record `<user>.t3list.json`, beside the layout, of the **T3
threads** on that user's lobby list. A thread stays on it until it is closed in
the lobby or archived in T3; T3 settling a thread does not remove it.
_Avoid_: T3 sidebar (T3's own list, which folds settled threads away)

**T3 guest share**:
T3's own guest link on a **T3 thread**: one named guest, an expiry, and the
guest's waiting messages, served by T3 at `/guest`. It is how a guest drives a
T3 thread. Distinct from the lobby's **Guest**, which drives a tmux session.
_Avoid_: guest link (ambiguous with the lobby's own), share link (a public
link is read-only)

**T3 project**:
A folder registered with a user's T3 server. Each **T3 thread** works in one,
and the agent reads that folder's instructions file. One folder makes one T3
project. Not a lobby **Project**: a lobby Project is a group a person makes by
hand and needs no folder, so every session in it may run in the same one.
_Avoid_: project, unqualified, when the lobby's own could be meant

**T3 thread group**:
A named group of **T3 threads** that a person makes by hand, with an icon and
a colour, independent of folders. T3 shows each group as a heading in its
sidebar. The T3 feature closest to a lobby **Project**.
_Avoid_: T3 project (that is a folder), workspace

**Parity checklist**:
`specs/002-t3-mode/t3-features.md`, the list of every T3 route, keybinding
command, thread action and browser capability, with its results file
`t3-features-results.md`. The `t3parity` harness regenerates the routes and
commands from T3's bundle and runs each item natively and in the **T3 mode**.
_Avoid_: feature matrix, test plan

**T3 client**:
Any of T3 Code's own apps: web, desktop or phone. Since ADR-0046 each connects
to its user's own `t3 serve`, which hosts the Claude sessions started in T3.
From ADR-0045 to ADR-0046 they connected to `tl-t3-view` and drove lobby
**Sessions** instead. Since ADR-0053 the web client also shows inside the lobby,
in the **T3 mode**.

**Paired device** (retired by ADR-0046):
A **T3 client** that signed in with a pairing code the lobby showed (Settings →
T3 apps) and held a bearer token tmux-api issued for it. The page, the tokens
and tmux-api's `/devices` routes were retired with `tl-t3-view`.

**Blank** (Text view):
A **Text view** that has been on screen for two seconds with no rows drawn. It
says nothing about why: a conversation with no messages yet is blank, and so is
one whose stream never connected. A blank ends when rows appear, the person
leaves, or the stream closes.
_Avoid_: empty (a conversation is empty, a view is blank), white screen

**Switch record**:
What the lobby keeps when a person switches a **Session** from the **Text
view** to the Terminal (ADR-0050): facts about what the Text view showed on the
`view.switched` event, a copy of the Text view's visible rows and of the pane's
screen in an admin-only file, and the Terminal visit that follows, counted by
kind of key, with the pane copied again when it ends. Kept 30 days.
_Avoid_: switch log, screen capture (a capture is the Copy key's)

**Terminal draft**:
Words typed on Claude's input line in the Terminal and not yet sent. The
**Text view** reads them (GET /pane?draft=1, the dim suggestion and a prompt
recalled from history left out) each
time it comes on screen and puts them in its own box while that box is empty,
a stored file's path as a chip. It offers the same words once: cleared from
the box, they stay out, remembered per session in the browser. A send from
Text names them, even when the reader replaced them, and session-events
empties the line once the prompt is in, only while it still holds just them.
_Avoid_: queued message (Claude's queue holds sent prompts), input box text

**Starting** (Claude):
A **Session** whose pane is running Claude before Claude has told the lobby it
is there. A new session spends its first several seconds here. The Text view
waits through it instead of reporting that the session has no conversation.
_Avoid_: booting, loading, warming (a **Pre-warm slot** is a different thing)

**Item type**:
What a tool call *did*, independent of which tool did it: `file_read`,
`file_change`, `command_execution`, `web_search`, `image_view`,
`mcp_tool_call`, `skill`, `dynamic_tool_call`. Every tool is classified into one
on the way to the renderer, so the view never branches on a tool's name.
_Avoid_: tool kind, category

**Work log**:
The stream of things a turn *did* — tool calls, approvals, thinking, errors —
kept separate from the turn's message text and merged with it only at render.
Each entry carries a **tone** (`info` / `tool` / `approval` / `error`).
_Avoid_: activity feed, events (Event is the wire type)

**Work group**:
A run of **Work log** entries between two replies, read reasoning first since
2026-12-12 (Viktor: Emo reads the reasoning, not the commands). Claude's
thoughts show whole, as prose in a reply's colour and size, with nothing to
press; thoughts, run lines and replies share one left edge. Each run of calls between two thoughts is one quiet line that says what
it did ("Ran 2 commands, read 1 file"), with a spinner while a call is out and
the failure or stop in words; it opens to the calls, drawn as T3 Code draws a
step (T3's Lucide icon, the command or the file, a chevron on hover), and each
call opens to its output. It has no box and no head of its own (2026-12-11).
The pictures its calls returned show under it. When the turn settles it folds
with the rest of the turn to one plain summary line ("Read 1 file, ran 3
commands · 13s"), even when the turn held a single group; opening it shows the
group again. Claude Code writes a thought's text
only with `showThinkingSummaries` on, which infra's
`scripts/workstation/managed-settings.json` sets for every user. A thought
appears as "Thinking" the moment Claude starts it, seconds before its words
arrive: the mod reads the terminal spinner turning to thinking. A
**Narration** is not a thought: it shows as a reply and ends the group.
_Avoid_: tool group, fold (the summary line folds a whole turn)

**Narration**:
A short note Opus 5.5 writes to the reader between its calls, in the reader's
language ("The converter is found; checking its path next."). The transcript
stores it as a thinking block whose signature names the kind `narration`.
Claude's Terminal draws it as Claude's words with "· summary" after it, and
the Text view shows it as a reply between work groups, not as a thought
(2026-12-20, emo read these in the Terminal while Text buried them among the
English reasoning).
_Avoid_: summary

**Working row**:
The live row standing for a turn in flight: the tool currently running, an
elapsed timer, and the step count so far. It exists only while a turn is
unsettled, and is what the view shows in place of streaming text. It was the
timeline's last row until 2026-09-24, then the left side of the **status line**.
Since the T3 pass, shipped in 0.80.0 (2026-09-27), the session's conversation
drew it as the head of the live **Work group** at its end. Since that group lost
its box (2026-12-11) it is a plain line after the last row, "Working for 8s"
with a spinner, "Waiting for you" while Claude waits on the reader, or the
clearing words while a plan answer clears the context. It hides while text or a
thought streams at the end. An agent's drill-in, whose transcript has no work
groups, still draws the Working row as its last row.

**Picture**:
An image the **Text view** draws in the conversation, whichever way it
arrived: a file named by its absolute path in a prompt, in Claude's reply
or in a screenshot tool's result, or an **Image block** inside the
transcript. It stands where it was named in a bubble, under the block that
named it in Claude's reply, and as a thumbnail in a tool row, and pressing
it opens it full size. One that cannot be read shows as the text it stood
for, never as a broken image.
_Avoid_: image (the word also names **Session images** and image blocks),
thumbnail (the size a tool row draws a picture at, not a different thing),
attachment (a person attaches a file; a picture can come from anywhere)

**Image block**:
A picture carried inside the transcript itself rather than as a file: what
a paste into the terminal leaves in the prompt, where the text reads
`[Image #1]`, and what Claude's Read returns for an image. It has no path,
so the lobby names it by its place in the record and reads it back from
the transcript.
_Avoid_: embedded image, inline image, pasted image (a Read result is one
too)

**Agent panel**:
The surface in the text view that names a session's concurrent work and says
what each piece is doing now: the `Agent` subagents and teammates the session
spawned and the `Workflow` runs it started, read from the session directory
rather than the transcript. It sits in the right margin of the reading column,
or as a strip above the transcript when the view is too narrow for a margin.
It is there only while something in it is running and something says the
session still owes that work: an open turn, counted **Outstanding work**, or
an agent whose own transcript says it is waiting on background work it
started. It goes once the session's claude process has gone, so an agent
whose session was killed mid-run does not show as running. An agent that ends
its turn to wait on its own background work is still running. It shows
elapsed time and last activity, and never says an agent is stuck. Background
`Bash` commands and the session's own schedules are not in it. When nothing is
in it, a view wide enough for the margin keeps the margin empty, so agents
starting and ending do not move the conversation sideways. The margin opens
by default and its control folds it to a narrow column and back; each device
remembers the choice.
_Avoid_: task list, agent tree, activity panel

**Steer**:
To message a running subagent from the Text view: with an agent open in the
drill-in, the composer sends to that agent instead of the main thread, and the
message waits as a dimmed bubble in the agent's transcript until the agent
reads it, at its next tool boundary, or when an idle teammate next runs.
Finished agents and workflow members are read-only. Distinct from a
**First prompt** or any prompt, which only ever goes to the main thread. A prompt
sent to the main thread mid-turn reaches Claude at the same kind of boundary
(ADR-0042), through the mod's `tool.call` hook rather than `$.session.send`.
_Avoid_: chat with the agent, inject, interrupt (it neither stops the agent's
current step nor reaches it before that step ends)

**Live activity**:
The one-line answer to "what is this agent doing right now", read from the
last `tool_use` block in the agent's own **agent transcript**, or from the
call it is waiting on while it waits on its own background work. Distinct from
**Outstanding work**, which is the count-only signal the state dot uses.
_Avoid_: status, progress (nothing here has a denominator)

**Agent transcript**:
The per-agent JSONL under a session's `subagents/` directory, holding
everything one subagent said and did. A session has one conversation and any
number of agent transcripts beside it. Tapping an agent in the **Agent panel**
shows its agent transcript in the conversation's place, read only, until Back.
_Avoid_: sidechain (that names a record flag that never appears here),
subsession

**Blocking prompt**:
Something the CLI is waiting on a human for, which the transcript does not
report while it is pending: a permission prompt, an `AskUserQuestion` menu, or
a **plan approval**. The text view mirrors it as a card. An `AskUserQuestion`
is answered through its **held question** (ADR-0034); a plan approval and a
permission prompt are answered by injecting keys into the pty (ADR-0010).
Distinct from **Session
state** *awaiting input*, which is the sidebar's coarser signal that some prompt
exists. The two kinds the hooks can see as they are drawn, an `AskUserQuestion`
and an `ExitPlanMode`, hold the session at *awaiting input* for as long as the
menu stands, rather than for the instant the notification about it arrives
(ADR-0001).

**Held question**:
An `AskUserQuestion` call that the lobby's question hook has handed to
`session-events` and is waiting on. The CLI draws its own menu at the same
time, so a held question has two answerers, the **question card** and the pane,
and the first answer settles it. A question with no hold behind it cannot be
answered from the card.
_Avoid_: pending question (any unanswered `AskUserQuestion` in the transcript,
held or not), parked question

**Question card**:
The text view's mirror of an `AskUserQuestion`. It takes the **Composer**'s
place while Claude waits, as the plan card and the permission card do: the
composer stays mounted but hidden, so its draft survives and never becomes an
answer. It shows the call's questions one at a time and sends every answer
together once each question has one. Its last row, "Type your own answer",
opens into a field with its own Send; those words are the question's answer,
and "Chat about this" hands them to Claude instead.
_Avoid_: answer card, dialog (the CLI's own, in the pane)

**Plan approval**:
The **blocking prompt** Claude Code draws when an `ExitPlanMode` call presents
a plan: the plan, a numbered list of ways to approve it, and the **feedback
row**. The approve options differ between sessions (one may clear context
first, auto mode may not be offered, the context figure moves), so they are
read off the pane as drawn. Approving with a clear starts a new conversation
whose first message carries the plan. The text view shows it as the plan card,
in the composer's place.
_Avoid_: plan on its own (a **Plan** is a vendor account tier, under Agent
spend), plan mode (the permission mode a plan is written in)

**Feedback row**:
The last numbered row of a **plan approval**, reading `Tell Claude what to
change` until something is typed into it. It is an inline field: `Enter` sends
its text back to Claude as feedback and the planning goes on, shift+tab
approves the plan with the text, and `Enter` on the empty row rejects the plan.
The plan card's own "Tell Claude what to change" field fills this row; the
composer is hidden while the card is up.
_Avoid_: reject row, row 4 (its number follows the options above it)

**Plan card**:
The text view's mirror of a **plan approval**, in the **Composer**'s place
while Claude waits, as the question card is: "Plan ready", the plan from the
transcript, and the approve rows with the numbers and labels the pane draws.
Its last row, "Tell Claude what to change", opens into a field with its own
Send, which fills the **feedback row** and keeps Claude planning; "Approve
with this feedback" beside it approves carrying those words. The composer
stays mounted but hidden, and its text never rides along with an approval.
Once the card says the plan has gone, the composer comes back under it,
holding any words the card could not send. The **Model sheet**'s button is held while it is up. It has no Reject
button and no digit shortcuts, since option 1 can clear context.
_Avoid_: plan dialog (the CLI's own, in the pane), approval card

**Plan outcome**:
What became of a plan put up for a **plan approval**, as the transcript
records it: approved (with the permission mode the approval chose, once the
next mode record names it), sent back with feedback, rejected, or not answered,
when the turn settled or a newer plan arrived without a result. A plan carried
into a fresh context after a clear has its own outcome, since the old
transcript records that approval as a rejection. The timeline's plan row wears
it as its header. An answer this device sent that the transcript has not
recorded yet shows as a transient outcome ("Approving…", "Sending back…",
"Clearing context…") on that device only, for up to 20 s.
_Avoid_: plan status, plan result (the `tool_result` is one input to it, not
the outcome itself)

**Continuation marker**:
The first record of a conversation that a **plan approval** started by
clearing the context: the CLI writes it as a user message, "Implement the
following plan: …", which the reader never typed. The transcript tags it with
the origin `auto-continuation`, and the text view draws it as a rule reading
"Context cleared · carrying out the plan", the approved plan, and any feedback
the approval carried, in place of that message.
_Avoid_: continuation message, auto prompt (it is not a prompt anyone sent)

**Compaction marker**:
The rule the text view draws where a conversation was compacted, in place of
the summary record Claude writes there. The record is user-role and flagged
`isCompactSummary`; drawn as a message it read as an enormous prompt nobody
typed and opened a turn around it. On the mod path, Claude Code 2.1.296 does
not send that record, so session-events reads it from the transcript once the
mod reports the compaction over; 2.1.333 sends it by the door `compaction`,
without the flag, and session-events marks the door's user row that is not a
harness row (ADR-0036).
_Avoid_: compaction message, summary bubble

**Cold return**:
A message sent to a Session after its harness's prompt cache has expired, so
the whole conversation goes to the model again at the price of writing it to
the cache. The cache clock starts at the session's last model request, which
is usually the end of its last turn; a person only watching the session does
not reset it. On 2026-12-21, cold returns made up 11% of emo's spend: 97
rewrites in 30 days, median context 124k tokens.
_Avoid_: cold resume (resuming is `claude --resume` after a **Suspended
session**, which a cold return need not involve)

**Idle compaction**:
Compacting a Session's conversation after it has sat idle with a large context,
before the person comes back to a cold prompt cache. A later **Cold return** then sends a
short summary instead of the whole conversation. It differs from the
harness's own auto-compaction, which fires when the context window fills,
whether the session is idle or not. It leaves a **Compaction marker** like
any other compaction.
_Avoid_: auto-compact, cache compaction, resume compaction

**Command receipt**:
The `<local-command-stdout>` record Claude writes when a slash command it
answers itself (`/compact`, `/model`, `/effort`, `/clear`) has finished: the
command's printed output, drawn as a muted status line. It is also what
settles the turn the command's own record opened, since the model is never
called and no reply ends it. Claude writes it as a user row or as a system row
with the subtype `local_command`, depending on the command. Both settle; only
the user row is drawn, since a system row's reading arrives as its own record.
_Avoid_: command output, stdout row

### Data used

**Data used**:
What Terminal Lobby cost a **device** in **wire bytes** over a period — today,
the last 7 days, this calendar month, last calendar month, and **Since** —
split into five feature **buckets** and across the **networks** the bytes
crossed. Per browser profile,
never per account: every tab on a device adds into one figure. Read in Settings; the counter runs whether or not
diagnostics are being sent, because it never leaves the browser.
_Avoid_: bandwidth, traffic, network usage (each ambiguous between what
travelled and what the app received)

**Network**:
One operator's network as the server names it from the address a request
arrived over: `lan` for anything that reached the internal ingress without
crossing the public internet, `as8374` for a resolved operator, an opaque digest
when the lookup fails. Keyed by ASN, so two hotels on the same operator are one
row. Carries a **label** and a registered country — registration, not location:
it says where the AS is registered, not where the device is. Named, never
categorised: whether an operator is WiFi or cellular is not knowable from its
name, so the panel shows the name and the reader supplies the rest.
_Avoid_: ISP, carrier (either may be both), connection type, SSID (never visible
to the browser)

**Unknown network**:
**Wire bytes** counted while no fresh answer was available — a backgrounded tab,
mostly, since the poll that carries the answer is parked while a tab is hidden
and the counter deliberately is not. Stops growing the moment someone looks at
the tab again. In the totals and in no named network.
_Avoid_: unattributed (that reads as a mistake rather than a bounded gap)

**Earlier**:
**Wire bytes** counted before any of this was measured, lifted from an older
schema. Never grows, and ages out with everything else.
_Avoid_: legacy, historic

**Since**:
The one period whose start a person sets, by resetting it. Sits alongside today,
the last 7 days and the two calendar months, and carries the same **network**
rows as any of them. Resetting it leaves every other figure standing; **Reset
counters** is the separate control that discards all history.
_Avoid_: trip, session

**Wire bytes**:
Bytes that actually crossed the link, after compression. Distinct from what the
browser hands the application, which for the two compressed streams — the
terminal WebSocket and the Text view's SSE — is the inflated form and can be
more than an order of magnitude larger. A **measured** figure comes from
`transferSize`; a **modelled** one comes from the mirror and is marked as such
wherever it is shown.
_Avoid_: raw bytes, actual bytes

**Bucket**:
One of the five parts Data used is split into — Terminal, App code, Text view,
Files & images, API. Named after a feature someone could change rather than
after an endpoint, because the breakdown exists to be acted on. Every request
lands in exactly one, decided from its path.
_Avoid_: category, class

**Mirror**:
The estimator behind a **modelled** figure: the same bytes fed through the same
compression the server used, in parallel with the application, so a stream the
browser inflates before anything can measure it still has a **wire bytes**
number. An estimate by construction — it reproduces the server's algorithm, not
its exact state.
_Avoid_: shadow, proxy

### Agent spend

What the agents inside the sessions cost, read in Settings and in one figure
beside the gear
(`docs/adr/0023-agent-spend-via-a-statusline-wrapper.md`, design in
`docs/plans/2026-09-06-agent-spend-panel-design.md`). The words below are close
enough to **Data used** to be worth keeping apart deliberately, so each entry
says which side it is on.

**Agent spend**:
What one OS user's Claude Code, Codex and pi conversations have consumed over a
period, kept server-side in `/var/lib/tmux-api/spend/<user>.json` and served by
`GET /agent-spend`. Distinct from **Data used** in every respect worth naming:
that is **wire bytes** a browser moved, counted per browser profile and never
leaving the device; this is what the agents themselves cost, counted per OS
user, and it follows the person to any browser they sign in from. The harnesses
are kept apart all the way down, because Claude Code and pi report dollars and a
ChatGPT plan reports none.
_Avoid_: usage (taken: **Data used** owns it, and Codex's rollout spends the
same word on tokens alone, in `total_token_usage`), cost tracking, billing
(nothing here bills anyone). The ban is on what a person reads and on new
names. The recording path was built under the vendor's own word for the slot it
sits in and keeps it, so `devvm/tl-usage-record`, `POST /hooks/usage`,
`TL_USAGE_ENDPOINT` and `@tl_usage_cost` all say "usage" and all mean spend.
Renaming them would mean changing the managed-settings entry in the infra repo
in the same breath, so they stand — grep for `usage` and expect both meanings.

**Spend**:
Dollars, and only from a harness that computes them itself: Claude Code, which
hands `total_cost_usd` to the **Recorder** on every render, and pi, which writes
a cost into every message of its session file. Never derived here: pricing
tokens ourselves would mean a rate table with no signal when it went stale.
A Codex session has no spend figure at all, so its rows carry tokens and stop
there.
_Avoid_: cost (fine in prose, but the field a person reads is spend), price

**Limit window**:
One rate-limit window a vendor reports: how much of it is gone as a percentage,
and when it resets. Codex reports up to two on every turn and labels each from
the length it declares, which is where **5-hour limit** and **weekly limit**
come from; a rollout may carry only one. Claude Code reports `five_hour`,
`seven_day` and `spend_limit` only for a Claude.ai seat or a gateway carrying a
spend limit, so an enterprise seat shows spend and no windows. A window whose
reset has already passed describes a window that no longer exists, so it is
dropped rather than shown as current. Each vendor's own words are the labels,
because the person reading them will meet the same words in the CLI.
_Avoid_: quota, allowance, subscription (taken: a **subscription** in this repo
is the Web Push registration on the Notifications page, which has nothing to do
with a vendor's limits)

**Plan**:
The vendor account tier a tool reports for itself, such as ChatGPT `plus` from
a Codex rollout. Shown as a fact beside the limits, next to the **credit
balance** when the account has one, and read from nowhere but the tool's own
output.
_Avoid_: subscription (see **Limit window**), tier, seat (Claude's word for it,
which the panel never has to print)

**Recorder**:
`devvm/tl-usage-record`, which sits in Claude Code's statusLine slot, posts the
payload to `POST /hooks/usage` and then runs whatever statusLine the user
already had with the same JSON on stdin. It is the only place the CLI hands out
its own cost arithmetic. Everything it does on the recording side is a silent
no-op on failure and runs in a background subshell, because a statusline that
breaks somebody's prompt is worse than no feature. Codex has no counterpart and
needs none: its rollout files already carry what the panel reads. Pi's
counterpart is the lobby's pi extension, which posts each session's running
totals to `POST /hooks/pi-usage` when a turn settles.
_Avoid_: hook (no hook payload carries cost, which is the whole reason this
exists), agent, collector

**Reading**:
One statusLine payload as recorded: the conversation's RUNNING TOTAL, not a
turn's delta. So a write REPLACES that session's row and moves the day's total
by the difference, and a dropped post costs nothing as long as a later one
lands.
_Avoid_: sample, event, tick

**Day rollup**:
The per-day total a **reading** rolls its difference into. The rollups are the
complete record, which is what lets **All time** be answered from the days
alone; the session rows are the detail view of the last 30 days.
_Avoid_: aggregate, bucket (taken: a **bucket** is one of Data used's five
features)

**Retired row**:
A session row past the 30-day window. It keeps the conversation's id and its
running totals and loses its name and model, and the page stops listing it. The
totals are why it stays: the next **reading** from that conversation is
differenced against them, and a row that had been deleted outright would make a
resumed conversation contribute its whole history to the day it came back. The
row cap (2,000, retired rows included) is the one place a baseline is dropped
for good.
_Avoid_: expired, archived, tombstone (nothing here marks a deletion)

### Release

How a commit becomes the code running on the devvm
(`docs/adr/0013-the-box-installs-the-lobby-nobody-ships-it.md`, design in
`docs/plans/2026-08-29-iac-native-deployment-design.md`). Designed 2026-08-29;
the vocabulary below describes the target, and the three deploy scripts hold the
ground until it lands.

**Package**:
The unit of release: a Debian package built by GitHub Actions and installed by
`apt` on the devvm. `terminal-lobby` carries the whole application — the Go
services, the SPA, the helper scripts and the units — at one
**version**, which is what makes frontend/backend skew unreachable. It
deliberately carries NO identity data: the sudo grant, the user map and the
admin list belong to whoever owns the accounts on that box. `ttyd-devvm` and `viu` are separate packages because they are slow
to build and rarely change.
_Avoid_: build, artefact, release bundle

**Version**:
The semver a release is known by, cut automatically by `svu` from conventional
commits and pushed back to Forgejo as a `vX.Y.Z` tag. Monotonic by construction,
which is what lets the box track latest with no pin. Distinct from a **stamp**,
which identifies an artefact's content rather than a release.
_Avoid_: build id (that is `__TL_BUILD__`), tag (ambiguous against a push tag)

**Stamp**:
An artefact's own identity, independent of its **version**: `__TL_BUILD__` (the
git SHA, provenance) and `__TL_ASSET__` (a fingerprint of the artefact's
unstamped content plus `frontend/diag.js`, which decides whether an open tab
self-updates — ADR-0007, ADR-0008). One per surface. Computed at build time
rather than deploy time.
_Avoid_: hash, fingerprint on its own (say which one)

**Trigger**:
The push that tells the box a new **version** exists — GitHub Actions to the
Woodpecker API to one SSH forced command. It carries no bytes; the package
itself still arrives over `apt`. A dropped trigger leaves the box stale, which
is what the divergence alert watches for.
_Avoid_: deploy, webhook

**Reconcile**:
What the box does when triggered: install changed files, restart only the units
whose bytes actually moved, then verify. The only writer of application state on
the box, which is what serialises releases without anyone coordinating.
_Avoid_: deploy, sync

**Verify**:
The smoke tests `postinst` runs after installing — `/health` per service, an
unauthenticated request to each authed surface that must answer `401`,
`/whoami`, the public assets. Its result is exported to Prometheus. A failure
triggers the **hold**.
_Avoid_: healthcheck (that is the per-service endpoint), test

**Hold**:
The automatic brake: on a failed **verify**, the box reinstalls the previous
package from apt's cache and marks it held, so the next **trigger** cannot
re-break it. An emergency mechanism, not a workflow — the normal way back is
fix-forward, because the box tracks latest and a hand-run downgrade is undone by
the next push.
_Avoid_: rollback (that names the outcome, and the normal rollback is a new
version), pin

**Identity header**:
The request header carrying the authenticated username, named by
`TL_AUTH_HEADER` and set by whatever reverse proxy sits in front. Its NAME is
configuration; its presence is what proves a request came through that proxy.
The services never trust one a client supplies directly — in the container,
nginx sets it and discards any that arrives.
_Avoid_: the Authentik header (Authentik is one proxy among several since
2026-08-29), auth header (it carries identity, not authorisation)

**Proxy secret**:
The optional shared secret in `X-TL-Proxy-Secret`, compared in constant time.
When set, a request without it is refused BEFORE the identity header is read, so
an unauthenticated caller never reaches identity resolution. Unset — the default
— means the check is off and anything that can reach the ports may assert any
identity.
_Avoid_: API key, token (it authenticates the proxy, not a user or a client)

**Single-user mode**:
One account, and it is whoever the services run as. No user map, no sudo, no
ACLs: the same-user fast path applies to every request, so the privilege layer
is never entered. The default for a fresh install and the only mode the
container runs. **Share**, **member** and the act-as switch are absent rather
than empty, because there is nobody else to be.
_Avoid_: solo mode, personal mode

**Multi-user mode**:
Several people, kernel-isolated per Unix user, reached by `sudo -u`. Turned on
by `TL_MULTI_USER`, whose `auto` default means "a user map exists". This is what
**share**, **project** membership and **lens** are for.
_Avoid_: shared mode (that names sharing a session, which is a **share**),
team mode

**Session browser**:
The web browser a **Session**'s agent drives. Each session has its own, so
what one agent opens is never another session's page, and the lobby always
knows which session a browser belongs to. It exists only from the agent's
first browser action until the agent closes it, it has sat **Frozen** for two
hours, or the session ends; a session that never browses has none. Closing it
is how an agent gives its memory back. Only the browser the agent's built-in
browser tool drives counts; a cluster browser borrowed through `homelab
browser` is not a session browser.
_Avoid_: the browser (ambiguous against the viewer's own browser tab),
headless browser, Playwright (names the tool, not the thing)

**Browsing run**:
One stretch of a **Session browser** in use: it starts at the agent's first
browser action and ends when the browser closes or the agent's turn ends,
whichever comes first. Each run gets one **Browser card** in the conversation.
_Avoid_: browser session (collides with **Session**)

**Browser card**:
The entry in the Text view that records one **Browsing run**: what the browser
is doing and a picture of its page, live while the run lasts and fixed on the
last frame once it ends. Stays in the conversation as a record; the picture
does not outlive the page being reloaded.
_Avoid_: browser message, thumbnail

**Browser panel**:
The live view of a **Session browser**, opened beside that session's chat or
terminal, within the session's own pane. It shows the page the agent last
acted on and lets the viewer look at its other tabs. Opened by the viewer,
never by itself; says the browser closed once it has.
_Avoid_: side panel, browser window, viewer

**Control** (of a session browser):
Who is driving a **Session browser**: the agent, or one person. Taking control
locks the agent out (its browser actions are refused, and it is told to wait)
until the person hands back or leaves it untouched for ten minutes. Exactly one
person holds it at a time; anyone else allowed to take it may take it over.
Who is allowed follows the session's **Attach mode**: rw may take control, ro
and a **Lens** only watch. Handing back tells the agent nothing.
_Avoid_: takeover, remote control, drive (that word belongs to the terminal's
**Watch mode**)

**Browser cursor**:
The one pointer a **Browser panel** draws over a **Session browser**'s page:
where the mouse is in the tab it shows, with a ripple where a click lands. The
agent and a person in **Control** move the same cursor; there is never one per
person.
_Avoid_: pointer (the viewer's own), agent cursor, mouse

**Hub** (of a user's logins):
The cluster Chrome that holds one user's logins. Every browser of that user
starts from its cookies, and a **Session browser** sends back the logins it
picks up, so a login made in one browser reaches the others. A user without a
hub has browsers that only start from the cookies they were given (ADR-0047).
_Avoid_: master (the older name for Viktor's), cookie store, profile

**Frozen** (session browser):
A **Session browser** the agent left open but has not used for ten minutes,
paused so it costs no processor time. Its pages are kept; the next agent
action, or someone opening the **Browser panel**, wakes it. A browser left
frozen for two hours is closed, because freezing alone gives no memory back.
_Avoid_: suspended, sleeping, closed (a closed browser has lost its pages)
