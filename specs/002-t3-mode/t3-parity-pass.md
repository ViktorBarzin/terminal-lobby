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

1. "Open in T3 app" on a desktop left the lobby tab unresponsive in headless Chrome: row clicks stopped selecting, even after a reload, and only a new tab worked. Launching the app link through a hidden frame (`frontend-v2/src/lib/t3-open.ts`, `launchApp`, lobby 0.142.40) did not change that on 2026-12-22, so the likely cause is headless Chrome's external-protocol prompt, which it can never show. Not yet checked in a real desktop Chrome.
2. Notifications are refused in any cross-origin frame (`cap.notifications`).
3. Browser permissions belong to the lobby's address inside the pane, so a permission granted to T3's own address asks once more there.
4. Archiving a thread removes its lobby row; unarchiving it in T3 does not bring the row back (`list.stays-until-closed`).
5. When T3 moves to another thread by itself after Settle or Archive, the lobby header keeps the old title until a row is selected.

## Second pass, the items the first did not reach

| item | verdict |
|---|---|
| chat.plan-mode: the "Proposed plan" card and its menu (copy, download, save to workspace) | same |
| chat.subagents: a background subagent shows live, reports, opens in the right panel | same |
| preview recording (started by the agent) and its playback; "Take control" while another viewer holds it | same |
| cap.screen: the frame passes display-capture; the browser waits for a person to pick a screen | same |
| cap.top-navigation: T3 never touches the outer window; Authentik's sign-in loads inside the pane | same |
| fork, delete, snooze, handoff and transfer (cancelled: no linked machines) | same |
| route.home, threads-alt, draft (keeps its text over a reload), linked, chat, connect, connect-agent, approve-agent, welcome, pair, guest, pull-requests, issues, workflows | same |
| duplicate, export, /projects, /browser, /diffs, /worktrees, /snap-shot | not in this T3 build, at either address |

The checklist lists some items this build does not have: no Plan/Build switch (plan mode comes from the agent's plan tools), no record button in the preview (the agent records), and the routes and actions in the last row above. Still not checked: approving a plan (no control without composer plan mode), panel.device (agent device access is off), cap.passkey (needs a T3 Connect sign-in), and section G (the iPhone rig did not answer on 2026-12-21).

## First pass gaps

Not checked in the first pass: chat.plan-mode, chat.subagents, panel.device, preview recording and screen capture, cap.passkey, cap.top-navigation, delete, duplicate, fork, handoff, transfer, snooze, export, the routes outside settings, usage, scheduled-tasks and archived, and section G on the phone.
