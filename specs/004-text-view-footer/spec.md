# Feature Specification: Text view footer

**Feature Branch**: `t3/text-mode-footer`

**Created**: 2026-12-27

**Status**: Draft

**Input**: User description: "i think emo likes the footer in terminal mode. he misses it in text mode and that's why he defaults to terminal mode. let's see if we can add it." Then, on where each part goes: "we should do both but in different places. claude in the text mode and server stats on the side like in t3 code". Later, on the chips: "let's make the mode clickable and open the model selector so the user can edit model and settings".

## Context

In the Terminal, emo sees two rows at the foot of the screen. The first is his Claude statusLine: `🕐17:00 | /home/emo/projects/ha-fleet/vili-2007/cena | 🤖 opus-5.5 ↯fast | 🧠 64% | 💰 $70.60`. The second is his tmux bar, with memory (16/31 GB), CPU (26.7%), load and the clock. The Text view shows neither. In the 30 days to 2026-12-11 emo switched from the Text view to the Terminal 56 times and back 26 times.

This spec covers two additions to the Text view (CONTEXT.md terms): **Statusline chips**, which repeat Claude's statusLine row under the Composer, and the **Machine card**, which reports the box in the right margin, like the machine card in T3 Code.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - The statusLine row follows into the Text view (Priority: P1)

emo works in a Claude session in the Text view. Under the Composer he sees the same facts his statusLine shows in the Terminal: the clock, the folder, the model with fast mode, context used and what the session has cost. Each `|`-separated part is a soft chip in its own colour. He no longer switches to the Terminal to read them.

**Why this priority**: This row is what emo reads in the Terminal and does not get in the Text view.

**Independent Test**: Open a Claude session whose statusLine draws a `|`-separated row. Check that the Text view shows one chip per part, in the order and colours of the row, and that the chips change when the row changes.

**Acceptance Scenarios**:

1. **Given** a Claude session whose statusLine draws `A | B | C`, **When** the Text view is on screen, **Then** three chips A, B, C show under the Composer in that order.
2. **Given** a part drawn in a colour, **When** it shows as a chip, **Then** the chip keeps that colour, readable in both the light and the dark theme.
3. **Given** a statusLine row with no `|`, **When** the Text view is on screen, **Then** the row shows as one muted line in a monospace font.
4. **Given** the statusLine row changes on the pane, **When** the Text view next reads the pane, **Then** the chips show the new row.
5. **Given** a dialog covers the row, or the session is asleep, **When** the Text view reads the pane, **Then** the chips keep the last row they showed.
6. **Given** a Claude session that draws no statusLine, or a Codex, pi or shell session, **When** the Text view is on screen, **Then** no chips show and the Composer keeps its present height.
7. **Given** a phone-width screen, **When** the chips are wider than the screen, **Then** they stay on one line and fade out at the right edge.
8. **Given** a chip that names the model, such as `🤖 opus-5.5 ↯fast`, **When** the person clicks it, **Then** the Model sheet opens, the same as from the model button in the box.

---

### User Story 2 - The box at a glance (Priority: P2)

Viktor reads a Claude session in the Text view on a desktop. At the top of the right margin a small card says how busy the devvm is: CPU, memory used of total, disk used of total, and whether the disk is stalling. A click on the card opens Right now in Settings.

**Why this priority**: emo's tmux bar shows memory, CPU and load. The Text view shows nothing about the box until something is slow.

**Independent Test**: Open the Text view on a desktop-width screen. Check that the card shows four rows that match the box, that they update while the card is on screen, and that a click opens Right now.

**Acceptance Scenarios**:

1. **Given** a desktop-width Text view, **When** it is on screen, **Then** the Machine card shows CPU as a percentage, Memory as used and total, Disk as used and total, and Disk I/O as a word.
2. **Given** the disk is stalling enough that Right now calls the box busy on disk, **When** the card is on screen, **Then** the Disk I/O row says so in the same words and warning tone.
3. **Given** agents are running, **When** the Agent panel shows, **Then** it sits under the Machine card, not over it.
4. **Given** a phone, or a window too narrow for a right margin, **When** the Text view is on screen, **Then** no Machine card shows.
5. **Given** the card is on screen, **When** the person clicks it, **Then** Settings opens on Right now.
6. **Given** two people view the Text view at the same time, **When** both cards are on screen, **Then** both show the same figures for the whole box.

### Edge Cases

- The box reading fails or times out: the card keeps its last figures and dims them; it never shows "down".
- The kernel reports no stall times: the Disk I/O row says the reading is not available.
- The statusLine row is wider than the pane and Claude cuts it: the chips show what the pane shows.
- The statusLine draws two or more rows: each row becomes its own line of chips.
- A row wider than a desktop Composer: its chips wrap onto a second line; only a phone keeps one line with a fade.
- A part of the row is only whitespace (two `|` in a row): it makes no chip.
- A part holds only an emoji or a symbol: it is still a chip.
- The session is renamed or restarted: the chips show the new pane's row once it draws one.

## Requirements *(mandatory)*

### Functional Requirements

- **chips.mirror-statusline**: The Text view of a Claude session MUST show, under the Composer, the statusLine rows Claude draws at the foot of its pane.
- **chips.split-at-bar**: Each row MUST show as one chip per `|`-separated part, in the row's order, with the separators removed and blank parts dropped.
- **chips.keep-colour**: A chip MUST keep the colour its part is drawn in, mapped to a colour that is readable in the current theme.
- **chips.plain-fallback**: A row with no `|` MUST show as one muted monospace line.
- **chips.claude-only**: Chips MUST show only for Claude sessions; Codex, pi and shell sessions MUST show none.
- **chips.keep-last**: When the pane stops showing the row, the chips MUST keep the last row read; before the first reading, nothing shows.
- **chips.follow-pane**: The chips MUST follow changes to the row at the rate the Text view already reads the pane while it is on screen, without new writes to the pane.
- **chips.one-line-phone**: On a narrow screen each row MUST stay on one line and fade out at the right edge.
- **chips.no-setting**: The chips MUST show for every person, with no setting to turn them on.
- **chips.model-opens-sheet**: The chip whose text names a Claude model (opus, sonnet, haiku or fable, at the start of a word or after `claude-`, in a part with no `/`) MUST open the Model sheet when clicked, and toggle it closed when clicked again. It is a button only while the box has a Model sheet to open.
- **card.whole-box**: The Machine card MUST report the whole box, the same for every viewer.
- **card.four-rows**: The card MUST show CPU as a percentage, Memory as used and total, Disk as used and total for the root filesystem, and Disk I/O as a word.
- **card.io-from-stall**: The Disk I/O word and tone MUST come from the same disk stall reading and tiers that Right now uses.
- **card.right-margin**: The card MUST sit at the top of the Text view's right margin, with the Agent panel under it.
- **card.desktop-only**: The card MUST NOT show on a phone or where the Text view has no right margin.
- **card.live-while-shown**: The card MUST refresh while it is on screen and stop asking when it is not.
- **card.opens-right-now**: A click on the card MUST open Settings on Right now.
- **card.never-down**: When the reading fails, the card MUST keep its last figures dimmed and MUST NOT say the box is down.

### Key Entities

- **Statusline row**: one line of Claude's statusLine as the pane draws it, with its text and the colour of each part.
- **Machine reading**: the box's CPU busy share, memory used and total, root disk used and total, and the disk stall tier, all for the whole box at one moment.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.facts-without-switching**: Every fact in a Claude session's statusLine row is readable in the Text view, so reading it needs no switch to the Terminal.
- **outcome.chips-within-a-read**: A change in the statusLine row shows in the chips within 5 seconds while the Text view is on screen.
- **outcome.card-matches-box**: The card's CPU and memory figures are within 5 percentage points of the box's own readings taken at the same time, and disk figures within 1 GB.
- **outcome.fewer-switches**: In the 30 days after release, emo's switches from the Text view to the Terminal fall below the 56 of the 30 days to 2026-12-11.
- **outcome.no-composer-shift**: A session with no statusLine row shows a Composer the same height as before this change.

## Assumptions

- Claude draws its statusLine row in the pane on the devvm in both the default and the fullscreen terminal UI; the row is the pane's last lines below the input box.
- The Text view already reads each Claude pane every 4 seconds while on screen, and that read can carry the row with its colours.
- The box reading already exists for Right now; CPU and disk space are added to it.
- The tmux bar's other fields (session, uptime, window, clock, date, user, host) are out of scope, as are Codex and pi footers, a setting to hide either part, and a per-person share of the box.
