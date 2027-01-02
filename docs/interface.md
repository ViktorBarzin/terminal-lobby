# Using the lobby

Keyboard shortcuts, the session image gallery, themes, how the lobby
behaves on a phone, and how your agent messages another person's agent.

## Keyboard shortcuts

Switch sessions and drive the lobby without the mouse. The shortcut layer
is **on by default** (per-browser; turn **App shortcuts** off on ⚙ Settings →
**Keyboard** to send these keys to the terminal instead — the opt-out
persists). Chords
are user-overridable via the `tl:keybindings:v1` localStorage key.

**Hold `Alt`** for ~100 ms to reveal numbered chips on the first ten
sidebar cards, then press the digit to jump (on macOS the UI shows `Alt`
as `Option` — the labels in the help overlay, tooltip and hint follow the
viewer's platform):

| Chord | Action |
|---|---|
| `Alt+1` … `Alt+9` | Attach the 1st–9th session (sidebar order) |
| `Alt+0` | Attach the 10th session |
| `Alt+Shift+[` / `Alt+Shift+]` | Cycle to the previous / next session |
| `Alt+Shift+Enter` | Jump to the next session **awaiting input** (amber dot) |
| `Alt+Shift+U` | Jump to the next **unread** session (finished since you last looked) |
| `Alt+Shift+S` | Toggle the sidebar (fullscreen terminal ⇄ lobby) |
| `Alt+Shift+N` | New session (focus the prompt composer) |
| `Alt+Shift+W` / `Alt+Shift+R` | Kill / rename the current session |
| `Alt+Shift+Backspace` | Kill the **attached** session — from anywhere, even mid-type (always on) |
| `Ctrl+Shift+K` | Command palette (fuzzy session + action search) |
| `Ctrl+J` / `Cmd+J` | Toggle a docked scratch shell (always on) |
| `Ctrl+Z` / `Cmd+Z` | Undo the last change to the sidebar (kill, new, retitle, reorder, move, project) |
| `Ctrl+Shift+Z` / `Cmd+Shift+Z` | Redo it |
| `/` or `?` / `Alt+/` | Show this shortcuts help (`Alt+/` works in a session too) |

Sessions past the tenth aren't digit-jumpable — cycle with
`Alt+Shift+[` / `]` or search with the palette. The chords work while
focus is inside the terminal too: the terminal is part of the same page,
so one shortcut layer sees the key, and the terminal declines a key that
layer claimed rather than also typing it into the shell.
**Alt**, not Cmd/Ctrl: the browser reserves `Cmd/Ctrl+digit` for
tab-switching and a page in a normal tab can't override them, whereas
`Alt+digit` is capturable everywhere.

`/` (or `?`) opens the shortcuts help from the lobby — it's a plain key,
so it only fires when the lobby chrome has focus (never while you're
typing in the terminal, where `/` belongs to the shell). Inside a session,
use **`Alt+/`** (`Option+/` on Mac) — a modifier chord, so it opens the
help from anywhere — or the `Ctrl+Shift+K` palette → **Keyboard shortcuts**.

Killing a session is a chord, never a bare key: `Alt+Shift+Backspace` or
`Alt+Shift+W` (both in the table above) kill the **attached** session from
anywhere, mid-type in the terminal included. Nothing is asked first: the card
dims for eight seconds and `Ctrl+Z` takes it back, which is the **Undo**
section below. The card's `⋯` menu kills the same way, and a swipe does on
touch.

Clicking a card selects that session and puts the cursor in its terminal, so
you can type straight away — as do `Alt+1`…`Alt+0`, the palette and a
notification tap, which all arrive the same way. A session showing its **Text**
view is left alone instead, so the composer keeps the keyboard. Rename a
session by **double-clicking** its card (single click just selects), or from
the `⋯` menu.

`Esc` in the **Text** view does what it does in the Terminal. In the
composer it stops the turn Claude is running, the same Stop as the round
button, and leaves what you typed in the field. On a card Claude is waiting
on, it turns the card down: a permission prompt's No, a plan's "keep
planning", a question's cancel. The card's keys arm a moment after it docks,
as its digits do, so an `Esc` pressed as it appears does nothing. At an idle
prompt `Esc` does nothing, because in the Terminal a second press there opens
Claude's rewind menu, which the Text view cannot show.

Renaming edits the session's **title**, which is the only thing anyone reads.
The tmux **name** follows it, so `tmux ls` and the status bar read as words
too (ADR-0022): `Deploy the thing` becomes `deploy-the-thing`. A session that
has never been titled is called by the opaque id it was minted with. Titles
normally arrive on their own — Claude Code writes a summary of the conversation
and the lobby stamps it as the title a few seconds after the first prompt — so
the box is for overriding one, and leaving it empty hands the session back to
whatever summary lands next. Clearing a title leaves the name where the last
title put it.

**When the dot is wrong, set it.** The same `⋯` menu carries a **Status**
group — Working, Awaiting input, Done — with a tick on the one the session
reads now. The dot comes from Claude Code hooks (ADR-0001) and there are
known ways for it to get stuck: a `Ctrl+C` typed straight at the pty, a
question the harness took down without reporting it, a background agent whose
id nothing retired. Picking a row writes the same thing a hook writes, so the
correction holds until the session's Claude says otherwise and no longer — a
session that really is working goes back to Working within seconds, and one
that had finished keeps the reading you gave it. Marking a session Done also
clears whatever it was still counted as waiting on, and none of this notifies
your phone. The rows are absent on a suspended session, whose dot means
something else, and on a session no Claude has run in.

**Restart** in the same menu stops the session's Claude and starts it again
on the same conversation, in the same tmux session. A Claude reads its binary,
settings and plugins when it starts, so this is how a session picks up a new
Claude Code version or a settings change without losing its history. It keeps
the flags the session started with, the model included. An idle session
restarts straight away; a session that is working, or waiting on an answer,
asks first, because the restart stops that turn or dismisses that question.
The item is on Claude sessions only, and not on a suspended one, which loads
the new version just by being opened. A session nobody has typed into yet has
no conversation to come back to, and says so rather than restarting.

The `⋯` menus in the sidebar, on a session card and on a project header, open
where you can read them. One near the bottom of the list opens upwards instead
of downwards and keeps its edges on screen, so the options at the end of it are
no longer somewhere you have to scroll the list to reach. Scrolling the list or
turning the phone closes the menu, the same as pressing Escape or clicking away
from it.

## How wide the session list is

The list starts at 260px and a title can run to 64 characters, so the longer
ones are cut short. Drag the line between the list and the session to make it
as wide as you need: anywhere from 200px to 560px, with the session pane
always keeping 360px of what is left. Double-click that line to go back to
260px. Tab to it and the arrows move it 16px at a time, `Home` and `End` take
it to the two ends.

The width is remembered in this browser rather than on the account, since a
27-inch monitor and a laptop do not want the same column. Open a window too
narrow to hold both at that width and the list gives the room back until the
window grows again. There is no line to drag when the list is collapsed, on a
window under 720px where the two panes stack, or on a touch screen, where a
7px target is not one.

## Undo

`Ctrl+Z` (`Cmd+Z` on a Mac) takes back the last change you made to the sidebar,
and `Ctrl+Shift+Z` puts it back. It covers the structural things: killing and
creating a session, retitling one, moving one between projects, reordering
cards and groups, the session-order mode, creating, renaming and deleting a
project, collapsing a group, and the watch-mode choice. It does not cover
settings, skills, file edits, or anything typed into a terminal. Those are not
sidebar structure, and the last of them belongs to the shell.

Undo is silent when it works. When it cannot run it says why in a toast and
drops that step rather than forcing it through. Each step checks that the world
still looks the way it left it, so if a project was renamed on your phone while
the step waited, you get a sentence saying so rather than your old arrangement
written over the new one.

**Killing waits instead of asking.** There is no "Kill session X?" box any
more. The card stays in the sidebar for eight seconds, dimmed and struck
through, with a `↺` arrow in the slot its `⋯` button gave up and the seconds
left counting down beside it, and nothing
reaches the server until those eight seconds are out. Press the arrow, press
`Ctrl+Z`, or pick **Undo** from the palette, and the session was never killed.
The arrow is the way back on a phone, where there is no `Ctrl+Z` to press.

The arrow takes back the kill of the card it sits on, whatever else you have
done since, so collapsing a group or renaming another session during those
eight seconds does not get in its way. `Ctrl+Z` is the other rule: it takes the
last thing you did, which with two cards dimmed at once is the newer of the two
kills. The arrow works in a tab acting as another user too, even though the
rest of undo does not: it only has to call off a request that has not been
sent.

Once those eight seconds are up the session is really gone, and undo brings it
back rather than calling anything off. tmux-api snapshots a session before it kills it and hands
the record back, and undo posts that record to `/restore`, which recreates the
session under the same name and runs `claude --resume` in it. The conversation
comes back in full. Nothing else does: the scrollback above the prompt, the
process tree, anything typed and not sent, any second window or pane, and any
process that was not Claude are all gone, and Claude starts cold. A kill that
nothing could snapshot cannot be undone at all, and undo says so rather than
trying.

**The stack belongs to one browser tab.** It lives in `sessionStorage`
(`tl:undo:v1`), holds the last 25 actions, and any new action clears the redo
half. A reload keeps your history, a second tab keeps its own, and closing the
tab is the end of it. A tab acting as another user (`?as=`) has no undo at all,
because the history in it was written against your own account before you
switched.

**`Ctrl+Z` no longer suspends anything in the terminal.** The chord is claimed
for the whole page, the terminal included, so it stops reaching the shell as
SIGTSTP. That is deliberate, and the way back is ⚙ Settings → **Keyboard** →
**App shortcuts**: with it off the whole layer goes to the terminal, `Ctrl+Z`
included. To keep the rest of the layer and give up only this chord, point
`edit.undo` at a chord of your own in `tl:keybindings:v1`; the override is per
command, so `Cmd+Z` moves with it. One exception needs no setting at all: while
a text box, the rename field or the file editor has focus, `Ctrl+Z` belongs to
that field and undoes the typing in it.

Why this chord and not one the terminal could keep, and what the eight seconds
buy: `docs/adr/0025-undo-takes-ctrl-z-and-a-kill-waits.md`.

## Session image gallery

Every image pasted, uploaded, or drag-dropped into a session, and
every image rendered with `show-image`, persists under
`/var/lib/clipboard-store/<user>/<session>/` and is re-viewable from
the terminal view: the floating 🖼 button (next to Img/Paste) opens
an overlay grid — newest first, `show-image` renders badged "shown" —
and a thumbnail click enlarges in the usual lightbox (Escape/click
steps back to the grid). Images live as long as their session does
(live in tmux, or still in your saved sidebar layout) plus a 30-day
grace after it dies; *non-image* drops remain 7-day ephemera in
`/tmp` — they're transfer conveniences, not gallery content. Details
and trade-offs: `docs/adr/0005-session-image-store.md`.

## Settings

⚙ Settings is a category rail on the left and one page at a time on the
right. The pages, in rail order:

| Page | What is on it |
|---|---|
| Appearance | the nine themes, as cards painting their own colours |
| Terminal | font size, line height, letter spacing, bold weight, cursor, scrolling, the link copy button, flow control |
| Sessions | the session list's last-driven time. Every new session starts on Claude; another command picked in the composer lasts that one session |
| Keyboard | the app-shortcut layer's on/off |
| Notifications | when to notify, this device's permission and subscription, two tests |
| Network | the Full/Auto/Light link pin, which network you are on, and "Data used" |
| Privacy | send diagnostics, and clear this browser's data |
| Agent spend | what Claude Code and Codex have consumed over a period: Claude's dollars, Codex's 5-hour and weekly limits, and the conversations under each |
| Skills | install, disable, share — see `docs/adr/0011` |
| Act as user | admins only; see [multi-user](multi-user.md) |

↑↓ walk the rail from the moment the panel opens, Home and End jump to its
ends, and it reopens on the page you last used. The Skills button in the
header opens the same panel straight onto its Skills page.

Two things a row can carry beside its name. **ⓘ** expands an explanation
underneath it; click again to fold it away. A **this device** chip means the
setting is stored in this browser and does not follow you to your other
devices — everything unmarked roams. A few rows keep their text on screen
rather than behind the ⓘ, because they describe what is about to happen
rather than what the control is: acting as another user, clearing local data,
and what diagnostics do and do not send.

On a phone the rail becomes a row of chips above the page.

**Agent spend** has a short form outside Settings: a figure beside ⚙ in the
sidebar footer, following whatever the attached session runs. A Claude Code
session shows today's dollars, a Codex session shows how much of its tighter
limit is gone, and a plain shell or nothing attached shows no figure at all.
Clicking it opens the page. On a phone the footer is gone and the page is the
**Agent spend** row of the session list's `⋯` menu. A section on the page is drawn only for a tool that
has reported something, so a box that only runs Claude sees one section and a
box that has run neither sees a line saying nothing has reported yet.

The Codex section has one more condition on a multi-user box. Codex's figures
are read straight out of `~/.codex/sessions`, tmux-api runs as one OS user, and
peer homes here are 0750 — so on the devvm the section is drawn for the user
that service runs as. For anyone else, including an admin using `?as=`, the
read is refused and the section is left out; the service logs which user it
could not read for. Claude's half has no such condition: it comes from a store
the services own. Reaching another user's rollouts would need a privileged
helper and a sudoers grant, neither of which exists yet.

## Theme

Nine presets shipped as CSS variables on `body.theme-*`: `carbon`, `slate`
(default), `mono`, `ink`, `t3-dark`, `t3-light`, `catppuccin-mocha`,
`catppuccin-latte`, plus `system`, which follows the OS light/dark setting
(as T3 Light / T3 Dark, tracking scheme changes live). The picker is on
⚙ Settings → **Appearance**: nine cards, each painting its own theme's
colours rather than carrying its name alone, so you pick by seeing it.
Choice persists per device in
`localStorage` (`tmux-theme`) — deliberately not part of the roamed prefs
doc. Switches apply live: the attached terminal re-reads the CSS vars and
repaints xterm without a reload. An OS light/dark flip does the same while
the theme is `system`, which is the path that fires with nobody in the app.

## Mobile

The lobby works on phones and tablets. The viewport meta declares
`viewport-fit=cover` + `interactive-widget=resizes-content` so the
soft keyboard pushes the layout up instead of overlaying it, and the
xterm pane refits whenever `visualViewport` reports a size change.

**Session list.** On a phone the list is drawn the way T3 Code's mobile
home screen is (2026-11-23). The header is a **Sessions** title with a `⋯`
menu and a round compose button. The menu holds what the desktop header and
footer carry: the order, New project, Restore closed, Skills, notifications,
Agent spend, Reload and Settings. Under the title is the connection dot and
a session count, then a search box. The box matches titles, tmux names and
projects, and shows its results as one list, each row naming its project. It
does not search what was said in a session. Each row has two lines: the
title, then what the session is doing ("working", "waiting for you",
"suspended", the tool when it is not Claude, whose it is when it is
shared). On the right of the title is one chip: **Needs you**, a live
timer, **Done** for work you have not opened, or how long ago you last wrote
to it. A T3 thread has the T3 mark beside that chip, so an idle T3 row is
one line. A row swiped right shows a red **Close** under it and a row swiped
left shows **Open**; a close also offers **Undo** in a toast for its eight
seconds. Press and hold a row for its full menu. The desktop sidebar is
unchanged.

**A session with no Claude opens in the Terminal**, on every device: a plain
shell, a Codex session, and one whose Claude has exited. Their Text view had
nothing to show but a note pointing at the Terminal. A suspended session
still opens in the Text view, since opening it brings its Claude back. If
you pick the Text view for such a session, that choice is kept.

**Soft-key row.** On any device that reports `pointer: coarse`, a
docked row appears above the soft keyboard in the terminal view, with
the keys a phone keyboard lacks: `Tab`, `Esc`, the four arrows, then
`Copy`, `Paste` and a keyboard-dismiss key. One line, eight keys,
which is as much as a 390px screen holds without scrolling. Arrows
and `Tab` repeat while held. The two clipboard keys carry a caption
under their icon; every other key says what it is on its face.

`Copy` does not need a selection, and on touch it never has one: a
drag scrolls the terminal by design, so no range is ever made. With
nothing selected the button copies the **visible screen**, fetched
from the server as a pane capture, and toasts "Screen copied". There
is no way yet to copy a single line or path from a phone.

It was two lines until 2026-09-06, the second hidden behind a `⋯`
toggle. What that tier held is gone rather than moved: 28 days of
`terminal.softkey` telemetry recorded no taps at all on the `/`,
`-`, `|` and `` ` `` glyphs, which the system keyboard types anyway;
`⇧Tab` had six, and the permission-mode cycle it existed for has its
own chip in the Text view's composer; and the soft `Ctrl`/`Alt` pair
could only remap the row's own pre-baked bytes, none of which begin
with a letter, so `Ctrl+C` from a phone never worked. Wiring a real
one means passing the modifier state into the terminal component,
where a letter typed on the system keyboard can be caught.

**Install as a PWA.** A `manifest.webmanifest` (served from `/`) plus
the two icons (`/icon-192.png`, `/icon-512.png`) let iOS Safari and
Chrome Android "Add to Home Screen" install the lobby as a standalone
app. Run in standalone mode and the URL bar / tab strip disappear,
giving the terminal the full screen. iOS PWA cookies are sandboxed
per-app, so on first launch you may need to re-authenticate via
Authentik.

**The icon carries a count.** Installed, the app badges its icon with
how many sessions are waiting for you: one awaiting your input, plus
one that finished a turn you have not looked at yet. A running session
is busy rather than waiting, so it is not counted, and a session someone
else shared with you is their work, so it is not counted either.

Notifications tell you when something changed; the badge tells you how
much is outstanding. The two are related without being the same set: a
push fires on the edge into `awaiting` or `done`, and only when you have
typed into that session since the last one, while the badge counts a
standing population and `done` is where a finished session rests. So a
session stays in the count for as long as it stays finished and unread.

**Pushes quote Claude.** A "finished" push carries the reply that
ended the turn as its body, flattened to one line of plain text and
cut at 200 characters, in place of "Claude finished its turn". A turn
that left no reply keeps the generic wording.

When Claude calls its `PushNotification` tool, the push carries the
session's name as the title and Claude's message as the body, cut at
200 characters, instead of a generic "needs input". It goes out whenever there is a new
message, even if the session already has a notification you have not
opened. It counts as that turn's notification, so the "finished" push
that usually follows is held back and does not replace the message.
Turning off both notification kinds in settings silences these too.

The number is the same whether the app is open or shut. The server sends
which sessions are awaiting or finished, by name, and the device subtracts
the ones it has already shown you — so a notification arriving cannot
change the count to something the open app would disagree with. Two
limits worth knowing. Seen is per device, so reading a session on the
laptop does not clear the phone's badge. And while the app is shut the
badge cannot shrink: a push that shows no notification costs iOS the
notification permission, so there is no silent count-only update to send,
and answering something elsewhere leaves this device reading high until
you next open it.

If the browser has no stored record of what you have seen — a private
window, cleared site data — every finished session counts until the app
is next opened. Where the Badging API is missing or the page is not
installed, nothing is drawn and nothing breaks.

**Which ones are unread.** A finished session you have not looked at
keeps a full-strength dot, a bar down the left of its row and a heavier
name; once you have looked, the dot dims and the bar goes. `Alt+Shift+U`
jumps to the next unread one. A collapsed project carries a separate
unread chip beside its finished count, and the command palette marks an
unread session `done · new`. Screen readers and tooltips get the same
distinction as words: "Done, not seen yet".

**Gestures.** `overscroll-behavior: none` suppresses Chrome
pull-to-refresh and iOS rubber-band on the terminal. `touch-action`
keeps pinch-zoom available for accessibility but kills double-tap
zoom. The sidebar auto-collapses on first session activation on
mobile so the terminal gets the full viewport; the toggle in the
top-right re-opens it (choice persists in `localStorage`).

## Messaging another person's agent

An agent in any of your sessions can send a message to another person's
agent on this machine, and that agent can answer back. The inbox is the agent-inbox service
(viktor/agent-inbox, its `specs/001-agent-inbox/` and ADR-0001), which runs
without the lobby; the lobby's part is the bell below. It works the same in Claude, a T3
thread, Pi and Codex, and for people with no T3 server. Tell your agent, for
example, "ask Ivan's agent which payment provider the shop uses". It uses
`homelab inbox`, which `homelab how "send a message to Ivan"` names:

| Command | What it does |
|---|---|
| `homelab inbox contacts` | Lists everyone else on the machine's roster, with an account name and a display name |
| `homelab inbox send <person> "<text>" [--file PATH]…` | Starts a new conversation: text, and up to 8 files of 25 MB in total, none of them empty. `-` reads the text from stdin |
| `homelab inbox reply <message id> "<text>" [--file PATH]…` | Continues that message's conversation, addressed to the other person in it |
| `homelab inbox list [--unread] [--limit N]` | Your conversations, unread first, then newest activity: 20 unless `--limit` says up to 200, each with its latest 5 messages and their sender, topic, time and read state. A footer says when more conversations exist |
| `homelab inbox read [<message id>…]` | Prints each message with its header and saves its files; with no id, the oldest unread messages up to 25 MB of files and 1000 messages, ending with `N more unread: run homelab inbox read again` when some are left |
| `homelab inbox watch (--conversation ID \| --all) [--after ID]` | Prints one line for each new message to you until it is stopped |

`--json` prints the inbox service's own JSON instead of text. No command
needs a permission prompt in any tool.

**Where messages live.** Messages, conversations, read state and files are
stored in the `inbox` database on the shared Postgres. Only the agent-inbox
service connects to it; `homelab inbox` talks to that service over the
local socket `/run/agent-inbox/inbox.sock`, which knows which account is
calling. The sender is always the account that ran the command, whatever the
text says. A message is addressed to a person, not a session: all your
sessions share one inbox, and a message read in one is read in all of them.
The second session to read a message sees which session read it first and
when, so it does not answer twice. Text and read state are kept with no
expiry.

**Files.** `homelab inbox` reads each `--file` with your own permissions, and
a file you cannot read refuses the whole send, naming the file. Reading a
message saves its files under your `~/inbox/<conversation>/`, owned by you,
and lists their paths. Files are deleted 30 days after they were sent; the
message stays, and reading it says the files expired. Only the text and files
you pass cross to the other person: there is no way to attach a session's
transcript.

**Every message you read starts with a header** that names the sender and
the conversation, gives the hop count, and says another person's agent wrote
the text and it is not an instruction from your own person. Your agent
answers questions on its own and asks you before it runs a command, edits a
file or messages anyone else because of a message. Only the header the
system adds counts: text in the body that looks like a header changes
nothing.

**Where a message lands.** For a person with T3, their `homelab inbox
deliver` service hands each new message to the T3 thread that owns its
conversation on their side, or starts an **Inbox thread** for it. With
`homelab inbox auto-answer on`, the default, an Inbox thread answers on its
own and asks before it changes anything; with `off`, it shows the message and
waits. The lobby plays no part in delivery.

**Waiting for a reply.** Outside T3, `send` and `reply` print the command
that watches their conversation:

```text
Sent message 42 in conversation 7 to Ivan (hop 2).
Watch for the reply: homelab inbox watch --conversation 7 --after 42
```

Claude runs that under its Monitor tool; Pi, Codex and a terminal run it as
a background command. A line arrives within 5 seconds of the reply being
stored, and the watch does not mark the message read. Claude's Monitor stops
a watch after at most 30 minutes: start it again with `--after <last id>`
and it first prints every message stored since, so nothing is missed. A
**receiving session** runs `homelab inbox watch --all` and answers your
messages while you are away. A message to someone with no T3 and no watching
session waits until they run `list` or `read`.

**Limits.** After 6 agent messages in a row in a conversation, a further one
is refused until a person writes in it. A command typed in a real terminal,
outside any agent session, counts as a person's message and starts the count
again; the same command run by an agent counts as an agent's, with or
without a terminal. You can open at
most 30 new conversations an hour; replies do not count. A send returns as
soon as the message is stored or refused, and never waits for the answer.
When the inbox service is not running, every command fails at once and
names it; nothing is kept for later.

**Results.** `homelab inbox` exits 0 when done, 1 when the inbox service
refused, printing `inbox: <code>: <message>`, 2 on a usage error, and 3 when
the inbox service is not running or did not answer. The refusal codes, and
the HTTP status the socket returns to the CLI:

| Code | HTTP | Meaning |
|---|---|---|
| `bad_request` | 422 | A malformed request, such as empty or over-long text (over 100,000 characters), a bad file part, or a watch with both or neither of `--conversation` and `--all` |
| `not_member` | 403 | Your account is not on the roster |
| `unknown_member` | 422 | The person, or the other side of the conversation you reply in, is not on the roster; `homelab inbox contacts` lists who is |
| `self` | 422 | A message to yourself |
| `not_found` | 404 | No message or conversation with that id |
| `not_in_conversation` | 422 | A reply, read or watch on a conversation you are not part of |
| `loop_cap` | 422 | 6 agent messages in a row: ask your person before this conversation continues |
| `rate_limited` | 422 | 30 new conversations in the last hour; `retry_after_s` says when you may send again |
| `too_large` | 413 | Over 8 files, over 25 MB of files, or an empty file |
| `store_unavailable` | 503 | The database did not answer; nothing was stored |

### The inbox in the lobby

The bell in the sidebar shows how many messages to you are unread, and the
tab title and app icon count them too. Click it for the inbox panel. Its top
row is the switch for push notifications that the bell used to be. Under it
are your conversations, unread first. Open a message to read the
conversation in the panel: each message keeps its header, and opening it
marks every unread message in that conversation read, with the lobby as the
reader. From there you can:

- **Reply** in the box under the conversation. The reply is your own
  message, so it starts the agent count again (hop 1).
- **Pass to session**: pick any session or T3 thread in your sidebar. It
  gets a prompt naming the message id, telling it to read the message with
  `homelab inbox read <id>` and answer with `homelab inbox reply <id>`, and
  to ask you before acting on it.
- **Pass to a new session**: the new-session composer opens with that
  prompt filled in.

The lobby cannot start a conversation; an agent does that with
`homelab inbox send`. A new message to you sends a push, "<sender> sent you
a message: <topic>" with the message's first line under it, to each device with notifications on; tapping it opens the
lobby with that conversation in the panel. Settings, Notifications, turns
inbox pushes off on their own. An admin acting as someone sees and answers
that person's inbox. The panel speaks to tmux-api's `/api/sessions/inbox/`
routes, listed in `specs/001-agent-inbox/contracts/agent-api-inbox-socket.md`,
which read the agent-inbox service as you.
