# Feature Specification: Prompt source in the Text view

**Feature Branch**: `t3/log-text-vs-terminal-mode`

**Created**: 2026-12-27

**Status**: Draft

**Input**: User description: "let's add a log in the ui to show if a message is sent in text mode or terminal mode. I want to see how Emo is using the app. I told him to use the text mode, but I'm not sure if he's using it." After the first release (a 3px edge stripe), 2026-12-27: "i don't like this design. maybe we change the border color?"

## Context

Viktor asked emo to send his prompts from the **Text view** (CONTEXT.md). Claude's own conversation log already records where each prompt came from. In the week of 2026-12-21, emo's lobby conversations held 340 prompts typed in the Terminal and 55 sent from the Text view (14%). In the week of 2026-12-07, the Text view share was 47%. The lobby receives this record but drops it, so nobody can see it in the conversation.

This spec covers the **Prompt source** (CONTEXT.md) of each prompt in a Claude Session: the Text view shows it as the colour of the prompt's border when the person has turned the setting on.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - See where each prompt in a conversation came from (Priority: P1)

Viktor opens one of emo's Claude Sessions through a Lens. He has turned on "Show where each prompt was sent from". Each of emo's prompts has a coloured border: blue where emo sent it from the Text view, amber where he typed it in the Terminal. Viktor scrolls back and the older prompts have coloured borders too. He holds the pointer on an amber one and reads "Typed in the Terminal".

**Why this priority**: This is the question Viktor asked. Without it the feature delivers nothing.

**Independent Test**: In a Claude Session, send one prompt from the Text view composer and type one into the Terminal. Turn the setting on. The first prompt has a blue border with the tooltip "Sent from the Text view". The second has an amber border with the tooltip "Typed in the Terminal". Reload the page: both borders are still there.

**Acceptance Scenarios**:

1. **Given** the setting is on and a prompt was sent from a Composer, **When** it is Shown in the Text view, **Then** its bubble has a blue border with the tooltip "Sent from the Text view".
2. **Given** the setting is on and a prompt was typed into Claude's input box in the Terminal, **When** it is Shown in the Text view, **Then** its bubble has an amber border with the tooltip "Typed in the Terminal".
3. **Given** the setting is on, **When** the person opens a Session whose prompts were sent before this feature shipped but after the lobby began sending through Claude's mod, **Then** those prompts carry the border colour their source gives them, and prompts typed before then have none.
4. **Given** the setting is on, **When** a prompt reaches the conversation from another agent, Remote Control, a task notification or an automatic continuation, **Then** its bubble keeps its plain look.
5. **Given** the setting is on and a prompt is queued behind a running turn, **When** it is drawn as a ghost bubble, **Then** it has no source border until it is Shown.

---

### User Story 2 - The setting is off until a person turns it on (Priority: P1)

emo never opens the setting. His Text view looks exactly as it did before. Viktor turns the setting on on his desktop, and later opens the lobby on his phone: the coloured borders are there without turning it on again.

**Why this priority**: Viktor wants to watch emo's habits without changing emo's screen. A default that changed everyone's conversation would also change what is being measured.

**Independent Test**: As a user who never touched the setting, open a Claude Session with prompts from both sources: plain bubbles. Turn the setting on in one browser, open the lobby in a second browser as the same user: coloured borders show. Turn it off: they go.

**Acceptance Scenarios**:

1. **Given** a person has never changed the setting, **When** they open the Text view, **Then** no prompt has a source border and the conversation looks as it did before this feature.
2. **Given** a person turned the setting on in one browser, **When** they open the lobby in another browser, **Then** the setting is on there too.
3. **Given** the setting is on, **When** the person turns it off, **Then** every source border disappears without a reload.
4. **Given** Viktor turned the setting on, **When** he opens emo's session acting as emo, **Then** the colours show, and emo's own setting stays off.
5. **Given** the person reads the setting in Settings, **When** they look at its description, **Then** it says blue means sent from the Text view and amber means typed in the Terminal.

---

### User Story 3 - Shared sessions keep their person colours (Priority: P2)

Viktor and emo both send prompts in a shared Session. Their bubbles keep their person tints and names. With the setting on, each bubble's border takes its Prompt source's colour in place of the person ring. A prompt emo sent from the composer as a Guest has a blue border.

**Why this priority**: Shared sessions are less common than a person's own sessions, but the two colourings must not hide each other.

**Independent Test**: In a shared Session with prompts from two people, turn the setting on. Each bubble keeps its person tint and name, and its border shows its source.

**Acceptance Scenarios**:

1. **Given** a shared Session with person colours, **When** the setting is on, **Then** each bubble keeps its person tint and name, and its border shows its source in place of the person ring.
2. **Given** a Guest sends a prompt from the composer, **When** it is Shown, **Then** its Prompt source is Text view.

---

### Edge Cases

- A prompt with an image or a pasted file sent from the composer is still a Text view prompt; the attachment does not change its source.
- A slash command typed in the composer (for example `/compact`) that the conversation records as a prompt has Prompt source Text view; one typed in the Terminal has Terminal.
- A Session that is not a Claude Session has no conversation in the Text view, so nothing is marked.
- A conversation log rebuilt from Claude's file (a reload, a reopened page, the history loaded with "Load earlier turns") gives each prompt the same Prompt source as the live stream did.
- A prompt sent while Claude is busy has its source too: one typed in the Terminal waits in Claude's own queue and is Terminal; one sent from the Text view is delivered by the lobby into the running turn and is Text view. Found on emo's vili-2007-optimization on 2026-12-27, where two such prompts had no colour.
- A prompt typed before 2026-10-02 03:39 UTC (emo's conversations from September, say) has no colour, while a prompt the lobby's mod sent always has its blue: in the week of 2026-09-21 Claude recorded all 104 of emo's prompts as typed, though some came from the Text view.
- A prompt the Lobby sent through a path that does not mark itself as the lobby's (for example a Claude without the lobby's mod) has no reliable source and gets no source border rather than a wrong one.

## Requirements *(mandatory)*

### Functional Requirements

- **source.text-view**: A person prompt sent through any Composer in the lobby (the person's own or a Guest's) MUST have Prompt source Text view once it is Shown.
- **source.terminal**: A person prompt typed into Claude's own input box MUST have Prompt source Terminal once it is Shown.
- **source.none-otherwise**: A prompt from another agent, Remote Control, a task notification or an automatic continuation, and any prompt whose source the conversation does not record, MUST have no Prompt source.
- **source.none-before-mod**: A prompt the conversation records as typed, but sent before the lobby began sending Claude's prompts through its mod (2026-10-02 03:39 UTC on this box), MUST have no Prompt source: until then the lobby typed Text view prompts into the terminal, so the record cannot tell the two apart.
- **source.from-history**: A prompt MUST have the same Prompt source whether it arrives on the live stream or from the conversation rebuilt from Claude's log, including conversations recorded before this feature shipped.
- **border.colours**: With the setting on, a prompt with Prompt source Text view MUST have a blue border on its bubble, and one with Prompt source Terminal an amber border. A prompt with no Prompt source MUST keep its bubble as it was.
- **border.tooltip**: A bubble with a source border MUST carry the tooltip "Sent from the Text view" or "Typed in the Terminal", and the same words MUST be available to screen readers.
- **border.keeps-person-tint**: In a shared Session the source border MUST take the person ring's place and MUST NOT change the bubble's person tint or sender name.
- **border.not-on-queued**: A queued prompt drawn as a ghost bubble MUST NOT show a source border.
- **setting.off-by-default**: The setting "Show where each prompt was sent from" MUST be off for every person until they turn it on, and while it is off the Text view MUST look as it did before this feature.
- **setting.everyone**: Every person MUST be able to turn the setting on and off for themselves in Settings.
- **setting.roams**: The setting MUST follow the person to every browser and device they sign in from.
- **setting.viewer-own**: While an admin acts as another person, the setting MUST be the admin's own: the Text view reads the admin's value and the toggle changes it, and neither reads nor writes the other person's.
- **setting.live**: Changing the setting MUST add or remove the source borders in open Text views without a reload.
- **setting.key**: The setting's description MUST say that blue means sent from the Text view and amber means typed in the Terminal.

### Key Entities

- **Prompt source**: where a Shown person prompt was sent from, Text view or Terminal, or none (CONTEXT.md).
- **Prompt source setting**: one per person, on or off, off by default, the same on every device.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **outcome.counts-match-log**: For any Claude Session, the number of blue and amber borders equals the number of lobby-sent and keyboard-typed prompts in Claude's own log for that conversation, with 0 prompts coloured wrongly.
- **outcome.no-change-when-off**: With the setting off, a Text view screenshot of a conversation is identical before and after this feature ships.
- **outcome.answer-in-one-look**: Viktor can tell, from one scroll through one of emo's Sessions, which of emo's prompts came from the Text view and which from the Terminal, without asking anyone or running a query.

## Out of scope

- T3 threads. They never open in the Text view, so their prompts are never shown there.
- A chart or count of prompts by source. Viktor chose the colours only.
- A colour for Remote Control or for other agents' prompts.
- Sessions of harnesses other than Claude, which have no conversation in the Text view.

## Assumptions

- Claude's conversation log keeps the mark that a prompt came from the lobby, both on the live stream and in the file the history is rebuilt from. In emo's last 30 days of logs, 938 prompt rows carry the keyboard mark and 298 the lobby mark.
- The lobby's existing per-person settings store, which already roams between devices, holds the new setting.
- Blue and amber are taken from the lobby's existing theme colours, readable in light and dark themes and distinct from the six person hues.
