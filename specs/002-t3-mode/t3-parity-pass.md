# Hands-on parity pass, 2026-12-21

Lobby 0.142.38 against T3 v0.1.17-nightly.20261218.6412, headless Chrome 145, native (`t3.viktorbarzin.me`) and pane (`terminal.viktorbarzin.me`) side by side at 1340x901. One person drove each item both ways. The scripted run in `t3-features-results.md` is kept for its harness; its locators failed natively on 56 items, so its verdicts are not this record.

| item | verdict |
|---|---|
| chat.send-stream, chat.stop-undo, chat.queue (queue, edit, steer) | same |
| chat.attach (picker, drop and paste as simulated events), chat.images | same |
| chat.model-effort-mode, chat.approval (approval and question cards) | same |
| chat.links, chat.html-render, chat.mentions, chat.find | same |
| panel.terminal (run, split, switch, close), panel.preview (URL, click, type, zoom, refresh) | same |
| panel.diff, panel.files, panel.right, panel.theme-editor | same |
| route.settings (24 pages; a setting saved, survived a reload, restored) | same |
| route.scheduled-tasks (create, run now, delete) | same |
| rename, pin, settle, archive, unarchive | same |
| share-guest | same: both say "Guest links need a running T3 Connect tunnel" |
| command palette and every key tried | same |
| cap.clipboard, cap.download, cap.popup, cap.fullscreen, cap.storage | same |
| cap.microphone, cap.camera, cap.location | same error on a box with no devices; the frame passes each permission |
| cap.notifications | browser-forbidden: the pane always reads "denied"; "Open in new tab" works |

Differences found:

1. "Open in T3 app" on a desktop left the lobby tab unresponsive. Fixed: the app link now goes through a hidden frame on a desktop (`frontend-v2/src/lib/t3-open.ts`, `launchApp`).
2. Notifications are refused in any cross-origin frame (`cap.notifications`).
3. Browser permissions belong to the lobby's address inside the pane, so a permission granted to T3's own address asks once more there.
4. Archiving a thread removes its lobby row; unarchiving it in T3 does not bring the row back (`list.stays-until-closed`).
5. When T3 moves to another thread by itself after Settle or Archive, the lobby header keeps the old title until a row is selected.

Not checked in this pass: chat.plan-mode, chat.subagents, panel.device, preview recording and screen capture, cap.passkey, cap.top-navigation, delete, duplicate, fork, handoff, transfer, snooze, export, the routes outside settings, usage, scheduled-tasks and archived, and section G on the phone.
