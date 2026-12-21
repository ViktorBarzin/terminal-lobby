# T3 feature checklist (requirement `mode.native-parity`)

Every item runs twice: at the T3 host's own address (the **native** run), and in the lobby's T3 pane (the **pane** run). An item passes when the pane run matches the native run. The list comes from T3 v0.1.17-nightly.20261218.6412's web client: its routes, its 79 keybinding commands, its thread actions, and the browser features its code calls. Regenerate it on a T3 upgrade with `scripts/t3-features.py`, and add new items before the next run.

Result columns are filled by the run, in `t3-features-results.md`.

## A. Routes (every page opens and works)

| ID | Route | Check |
|---|---|---|
| route.home | `/` | sidebar, composer, project picker |
| route.thread | `/$environmentId/$threadId` | thread loads by deep link, streams a reply |
| route.threads-alt | `/threads/$environmentId/$threadId` | same thread by the second form |
| route.draft | `/draft/$draftId`, `/new` | a draft keeps its text across a reload |
| route.linked | `/linked/$via/$env/$thread` | a linked-environment thread opens |
| route.chat | `/chat` | opens |
| route.archived | `/archived` | lists archived threads; unarchive works |
| route.projects | `/projects`, `/projects/$projectKey` | project settings save |
| route.settings | `/settings`, `/general`, `/appearance`, `/keybindings`, `/providers`, `/integrations`, `/connections`, `/devices`, `/access`, `/secrets`, `/storage`, `/source-control`, `/tools`, `/voice`, `/labs`, `/beta`, `/diagnostics`, `/maintenance`, `/about`, `/open-source-licenses` | each opens, a setting saves and survives a reload |
| route.browser | `/browser` | T3's browser page opens and shows a page |
| route.diffs | `/diffs` | diffs list |
| route.worktrees | `/worktrees` | list; open one |
| route.pull-requests | `/pull-requests`, `/issues` | lists load |
| route.scheduled-tasks | `/scheduled-tasks` | list; create, run now, delete a scratch task |
| route.workflows | `/workflows` | list loads |
| route.usage | `/usage` | charts draw; period switch |
| route.snap-shot | `/snap-shot` | opens |
| route.connect | `/connect`, `/connect-agent`, `/approve-agent` | pages open; T3 Connect sign-in starts |
| route.welcome | `/welcome` | opens |
| route.pair | `/pair` | opens (device pairing page) |
| route.guest | `/guest` | guest page (also story 4) |

## B. Commands (each keybinding command runs from the palette and from its key)

`appearance.cycle`, `btw`, `chat.find`, `chat.new`, `chat.newLocal`, `chat.newWithoutProject`, `clear`, `commandPalette.toggle`, `composer.branch`, `composer.decreaseEffort`, `composer.dictation`, `composer.effort`, `composer.host`, `composer.increaseEffort`, `composer.mode`, `composer.previousWorktree`, `composer.sendAlternate`, `composer.sendAndNewThread`, `composer.sendAndNextThread`, `composer.sendBackground`, `composer.stash`, `composer.workspace`, `diff.toggle`, `editor.openFavorite`, `eval`, `exit`, `filePicker.toggle`, `model`, `modelPicker.nextProvider`, `modelPicker.previousProvider`, `modelPicker.toggle`, `navigation.back`, `navigation.forward`, `preview.find`, `preview.focusUrl`, `preview.refresh`, `preview.resetZoom`, `preview.toggle`, `preview.zoomIn`, `preview.zoomOut`, `projectSearch.toggle`, `pullRequest.copyNumber`, `reopen`, `rightPanel.close`, `rightPanel.new`, `rightPanel.toggle`, `rightPanel.toggleMaximized`, `side`, `sidebar.toggle`, `terminal.close`, `terminal.new`, `terminal.next`, `terminal.previous`, `terminal.split`, `terminal.splitVertical`, `terminal.toggle`, `theme.select`, `themeEditor.toggle`, `thread.copyReference`, `thread.editQueuedMessage`, `thread.next`, `thread.pin`, `thread.previous`, `thread.settle`, `thread.steerQueuedMessage`, `thread.stop`, `thread.undo`, `threadPanel.toggle`, `usage.cost`, `usage.limits`, `usage.open`, `usage.period.day|week|month|quarter`, `usage.tokens`, `view.reopenClosed`, `workspace.focusNext`, `workspace.focusPrevious`.

A key chord that the browser itself takes before any page sees it (for example Ctrl+W, Ctrl+T, Ctrl+N in Chrome) fails the same way natively and in the pane; such a chord passes when both runs match.

## C. Thread actions (row menu and thread header)

archive, delete, duplicate, export, fork, handoff, transfer, mark-unread, new-thread-on-branch, pin / unpin, popout, project-settings, rename, settle / unsettle, snooze, share-guest, copy, copy-branch, copy-path, copy-thread, copy-thread-id.

## D. Composer and conversation

| ID | Check |
|---|---|
| chat.send-stream | send, reply streams, work group shows each tool call live |
| chat.stop-undo | stop a running turn; undo the last turn |
| chat.queue | queue a message during a turn; edit it; steer with it |
| chat.attach | attach a file by picker, by drag and drop, and by paste of an image |
| chat.mentions | `@` file mention, `$` skill, `/` command menus |
| chat.model-effort-mode | change model, effort and runtime mode from the composer |
| chat.approval | answer a permission request and a question card |
| chat.plan-mode | plan mode, approve a plan |
| chat.links | a file link opens T3's file viewer; an http link opens a new tab |
| chat.html-render | an `html_render` page draws, and its scripts run |
| chat.images | an inline image draws; opening it zooms |
| chat.find | find in thread |
| chat.subagents | a background subagent shows, opens and reports |

## E. Panels

| ID | Check |
|---|---|
| panel.terminal | open the terminal drawer, run a command, split, switch, close |
| panel.preview | T3's preview browser: open a URL, click, type, zoom, find, refresh, record a clip |
| panel.diff | the diff panel shows changes; open a file |
| panel.files | file picker and project search open files |
| panel.right | right panel new, toggle, maximise, close |
| panel.theme-editor | theme editor changes colours live |
| panel.device | the Device panel (when Device access is on) lists and opens a simulator |

## F. Browser capabilities (frame-sensitive)

| ID | What T3 calls | Pane needs |
|---|---|---|
| cap.microphone | `getUserMedia({audio})` for dictation | `allow="microphone"` |
| cap.camera | MCP app frames ask for `camera` | `allow="camera"` |
| cap.screen | `getDisplayMedia` for recordings | `allow="display-capture"` |
| cap.clipboard | copy buttons, paste shortcut with `clipboard-read` | `allow="clipboard-read; clipboard-write"` |
| cap.fullscreen | fullscreen of previews and media | `allow="fullscreen"` |
| cap.passkey | `PublicKeyCredential` in T3 Connect sign-in | `allow="publickey-credentials-get; publickey-credentials-create"` |
| cap.location | MCP app frames ask for `geolocation` | `allow="geolocation"` |
| cap.notifications | `new Notification` on turn completion while the tab is hidden | measured: browsers may refuse notifications in any cross-origin frame |
| cap.popup | `window.open` for popout and external links | no sandbox on the frame |
| cap.download | `a.download` for exports | no sandbox on the frame |
| cap.storage | `localStorage`, `IndexedDB`, `BroadcastChannel` across tabs | same-site frame, not partitioned |
| cap.websocket | `/ws` live updates | ingress passes upgrades |
| cap.top-navigation | sign-in flows that redirect `window.top` | measured |

## G. Phone (real iPhone, Safari)

Pass on the phone: route.thread, chat.send-stream, chat.attach (picker and photo), chat.approval, chat.model-effort-mode, panel.terminal, panel.preview, cap.microphone, `mode.phone-keyboard`.
