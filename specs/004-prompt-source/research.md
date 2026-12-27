# Research: Prompt source

## R1. Does Claude's log record where a prompt came from?

- **Decision**: Read `origin` on the user record.
- **Rationale**: Checked on files on this box, 2026-12-27. A lobby prompt reads `"origin":{"kind":"plugin","name":"terminal-lobby","asUser":true}`. A keyboard prompt reads `"origin":{"kind":"human"}`. `sessionio/modsource.go` already documents `composer` for keyboard prompts on Claude Code 2.1.331 and `bridge` for Remote Control. The ClickHouse index of emo's last 30 days has 938 `human` rows and 298 `plugin` rows.
- **Alternatives considered**: matching session-events' `senderRecord` log against rows by text and time, as presence attribution does. Rejected: it covers only sends since session-events last started, and it guesses where the log states the fact.

## R2. What about rows with no origin?

- **Decision**: No source, no coloured border.
- **Rationale**: Older CLIs wrote keyboard prompts with no origin. A T3 or SDK prompt and a pre-mod lobby send have none either. A wrong colour is worse than none (spec edge case).
- **Alternatives considered**: treating no origin as Terminal, as `PersonOrigin` treats it as a person. Rejected for the reason above.

## R3. A new field, or reuse `Event.Origin`?

- **Decision**: New `Event.Source`.
- **Rationale**: `Event.Origin` is set on one event only, the auto-continuation record, and the frontend draws a plan marker from it. Overloading it would change that row's meaning.

## R4. Where does the setting live?

- **Decision**: The roamed prefs document, namespace `textView`.
- **Rationale**: `setting.roams`. The store already preserves unknown keys across builds.

## R5. How does the source colour live with person colours?

- **Decision**: The source colour takes the bubble's border (a 1.5px inset ring), in place of the person ring; the person tint and name stay.
- **Rationale**: Viktor rejected the first release's 3px edge stripe on 2026-12-27 and asked for the border colour instead. Person colours use `background` (22% mix), a 1px inset ring and the sender's name, so the tint and name still say who sent it.

## R6. Can a typed mark from before the mod be trusted?

- **Decision**: No. A `human` or `composer` prompt sent before 2026-10-02 03:39:29 UTC has no source.
- **Rationale**: Until terminal-lobby 0.91.0 (installed then, per dpkg.log) the lobby typed Text view prompts into the pane, so Claude recorded them as `human`. ClickHouse shows it: emo's prompts in the week of 2026-09-21 were 104 `human` and 0 `plugin`; the week of 2026-10-05 was 1 and 81. Since 0.91.0 a Claude prompt from the lobby goes only through the mod, and a session whose mod has not said hello is refused rather than typed into (`servePromptViaMod`). Every path that carries an origin carries a send time: the transcript's `timestamp` and the mod row's `t`; the mod's own history has neither.
- **Alternatives considered**: matching the record's CLI version. Rejected: the version says which Claude wrote the row, not whether the lobby typed it.

## R7. Whose setting applies while an admin acts as someone?

- **Decision**: The admin's own, read from and written to their own prefs doc with no `?as=`.
- **Rationale**: Every lobby call built with `apiUrl` carries `?as=`, so the prefs store in a Lens loads the other person's doc. Viktor turned the colours on, opened emo's session as emo on 2026-12-27 and saw none, because emo's doc has them off; turning them on there would have changed emo's screen. The colours are about how the viewer reads, so they follow the viewer, the way Web Push and telemetry skip `?as=` already (`lib/config.ts`).
