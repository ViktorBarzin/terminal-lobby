# T3 feature checklist (fixture)

Intro text that the generator must keep.

## A. Routes (every page opens and works)

| ID | Route | Check |
|---|---|---|
| route.home | `/` | sidebar, composer |
| route.thread | `/$environmentId/$threadId` | thread loads by deep link |
| route.archived | `/archived` | lists archived threads |
| route.linked | `/linked/$via/$env/$thread` | a linked thread opens |
| route.settings | `/settings`, `/general` | each opens |

## B. Commands (each keybinding command runs from the palette and from its key)

`btw`, `sidebar.toggle`, `usage.period.day|week`.

A key chord that the browser itself takes passes when both runs match.

## C. Thread actions (row menu and thread header)

archive, pin / unpin, settle / unsettle, copy-thread-id.

## D. Composer and conversation

| ID | Check |
|---|---|
| chat.send-stream | send, reply streams |

## E. Panels

| ID | Check |
|---|---|
| panel.terminal | open the terminal drawer |

## F. Browser capabilities (frame-sensitive)

| ID | What T3 calls | Pane needs |
|---|---|---|
| cap.microphone | `getUserMedia({audio})` for dictation | `allow="microphone"` |
| cap.notifications | `new Notification` | measured: browsers may refuse notifications in any cross-origin frame |

## G. Phone (real iPhone, Safari)

Pass on the phone: route.thread, chat.send-stream (desktop text), cap.microphone, `mode.phone-keyboard`.
