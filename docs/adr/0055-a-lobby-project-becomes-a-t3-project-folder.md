# A lobby Project becomes a T3 project folder

Status: accepted 2026-12-22. Applies to emo first, as the first step of
moving every lobby user to T3 Code. Builds on
[ADR-0053](0053-t3-mode-frames-the-owners-t3-in-the-pane.md).

Viktor, 2026-12-22: *"I would imagine it would make sense for him to choose a
specific project he's working on, and in there he can have custom
instructions."* Then: *"whenever he starts something and any temporary files
and such should live only in this project."*

emo's lobby **Projects** were labels he made by hand: Current_active,
Vermont, Home. All 9 of his live sessions ran in `/home/emo`, and 88% of his
prompts in 90 days were sent there. A **T3 project** is a folder, so the
literal match for his labels was a **T3 thread group**. We chose folders
instead: one folder per project, each with its own CLAUDE.md, and Claude
works and leaves its files there.

## What we decided

| Question | Decision |
|---|---|
| Grouping | One T3 project per work area: `~/projects/{general,home,vermont,ha-fleet,3d-print,emerson}` and `~/code/tv`. T3's boring sidebar shows them as folders |
| Current_active | Pinned threads, in his lobby order |
| Default folder | `~/projects/general`. `/home/emo` stops being a working folder, and its loose files moved into the project folders |
| Instructions | The global AGENTS.md keeps everything and gains a project map. A folder's CLAUDE.md holds only facts about that project that the global file lacks |
| Auto-settle | Off on emo's server, so a thread stays in its folder until he settles or archives it, as a lobby session stays until he kills it |
| Live sessions | Copied into the target folder's Claude session store and imported. Each continues the same Claude session. If he keeps writing in the lobby, a re-copy overwrites the T3 copy |
| Servers | One `t3 serve` per OS user stays. Upstream declined multi-user servers ([pingdotgg/t3code#12278](https://github.com/pingdotgg/t3code/issues/12278)) |

## Considered options

- **T3 thread groups.** These match hand-made labels. They are set once per
  user on the server and show on every device. We rejected them because a
  group has no folder: there are no per-project instructions, and files
  still land in his home.
- **His repos as the folders** (`vermont-device-configs`, `dom-skriptove`).
  We rejected this because a CLAUDE.md in a repo gets committed, and his areas
  hold non-code work: insurance, a household handover, fees.

## Consequences

- The boring sidebar and the folder order are saved per device. Each of his
  browsers and his desktop app needs them set once.
- Moving a thread to another folder later starts a new Claude session. Its
  history is text only, because Claude finds a session by its folder.
- T3's importer skips the home folder and groups sessions by the folder
  recorded inside each session file. An import from a lobby session works only
  on a copy placed in the target folder's session store, with that recorded
  folder changed to the target.
- T3 never shows the raw Claude screen. He used the lobby's terminal view 55
  times in 30 days. His own judgement in the trial decides whether that blocks
  the move.

## Amendment, 2026-12-22: settings seeded by t3-dispatch

Viktor, the same day: *"is there a way to copy all settings to his devices?
including the boring tab, chat width etc"*. He chose to have them set the
first time a browser opens T3, instead of by hand on each device.

`t3-dispatch` now adds a script to every page on emo's host. Once per browser,
the script writes the fields in infra
`scripts/t3-dispatch/browser-defaults/emo.json` into T3's localStorage: the
boring sidebar on, the Labs warning accepted, the full chat width, and the
manual folder order general, home, vermont, ha-fleet, 3d-print, emerson, tv.
Notifications stay off. The first Consequences bullet now applies only to
the T3 desktop and phone apps, which load their own UI and get no script.
A setting he changes in T3 after that first load stays changed.

## Amendment, 2026-12-23: emo starts on T3, and how we see the move

emo sent his first T3 prompts on 2026-12-23 and paired his iPhone himself
from the laptop (Settings → Sharing & access → Authorized clients → Create
link). Viktor: *"I want to know how much he uses terminal lobby and how much
t3. Ideally he should stop using the old one."*

- The move is measured on the Grafana dashboard *Claude Usage*, row *Lobby
  or T3* (infra 363633f7 and 48a188e2). It counts the prompts a person typed
  from the `user_prompt` events Claude Code already sends to Loki:
  `terminal_type` tmux is the lobby, non-interactive is T3. On 2026-12-23 emo
  sent 52 lobby prompts and 6 T3 prompts.
- emo's prompt-timestamp hook was removed. It existed to show the time in the
  lobby terminal, and T3 drew it as a "UserPromptSubmit says" row under every
  turn. T3 shows each message's time itself.
- Once emo sends prompts in T3 to a thread that was copied from the lobby, the
  two copies of that conversation have split. A backfill copies only threads
  with no T3 turns; Vili-2007 is the first one it now leaves alone.
