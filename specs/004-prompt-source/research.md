# Research: Prompt source

## R1. Does Claude's log record where a prompt came from?

- **Decision**: Read `origin` on the user record.
- **Rationale**: Checked on files on this box, 2026-12-27. A lobby prompt reads `"origin":{"kind":"plugin","name":"terminal-lobby","asUser":true}`. A keyboard prompt reads `"origin":{"kind":"human"}`. `sessionio/modsource.go` already documents `composer` for keyboard prompts on Claude Code 2.1.331 and `bridge` for Remote Control. The ClickHouse index of emo's last 30 days has 938 `human` rows and 298 `plugin` rows.
- **Alternatives considered**: matching session-events' `senderRecord` log against rows by text and time, as presence attribution does. Rejected: it covers only sends since session-events last started, and it guesses where the log states the fact.

## R2. What about rows with no origin?

- **Decision**: No source, no stripe.
- **Rationale**: Older CLIs wrote keyboard prompts with no origin. A T3 or SDK prompt and a pre-mod lobby send have none either. A wrong colour is worse than none (spec edge case).
- **Alternatives considered**: treating no origin as Terminal, as `PersonOrigin` treats it as a person. Rejected for the reason above.

## R3. A new field, or reuse `Event.Origin`?

- **Decision**: New `Event.Source`.
- **Rationale**: `Event.Origin` is set on one event only, the auto-continuation record, and the frontend draws a plan marker from it. Overloading it would change that row's meaning.

## R4. Where does the setting live?

- **Decision**: The roamed prefs document, namespace `textView`.
- **Rationale**: `setting.roams`. The store already preserves unknown keys across builds.

## R5. How does the stripe stay clear of person colours?

- **Decision**: An inset box-shadow on the outer edge.
- **Rationale**: Person colours use `background` (22% mix) and a 1px inset ring. A second inset shadow layers with the ring and leaves the background alone.
