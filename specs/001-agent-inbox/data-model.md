# Data model: Agent inbox (stored)

Database `inbox`, owner role `inbox`. agent-api applies embedded migrations at start, recorded in `inbox_migration(version int primary key, applied_at timestamptz)`.

## inbox_conversation

| Column | Type | Rule |
|---|---|---|
| id | bigint identity, PK | Shown to agents as the conversation id |
| starter | text not null | OS user who ran `send` |
| other | text not null | The recipient of the first message; `starter <> other` (`send.no-self`) |
| topic | text not null | First line of the first message, cut to 60 characters |
| created_at | timestamptz not null default now() | Counts toward the starter's 30 an hour (`rate.new-conversations`) |

Index on `(starter, created_at)` for the rate window.

## inbox_message

| Column | Type | Rule |
|---|---|---|
| id | bigint identity, PK | Message id used by `reply`, `read`, `--after` |
| conversation_id | bigint not null FK | |
| sender | text not null | From `SO_PEERCRED`, never from the request (`send.sender-from-os`) |
| recipient | text not null | The other participant (`reply.by-message-id`) |
| body | text not null | 1 to 100,000 characters (`send.text-limit`) |
| hop | int not null | 1 for a new conversation or a person's message, else previous hop + 1; insert refused above 6 (`loop.cap-six`) |
| by_person | boolean not null | The CLI's terminal check (`loop.person-is-terminal`) |
| sender_tool | text not null | `claude`, `t3`, `pi`, `codex` or `terminal` |
| sender_session | text | Session id of the sender, used by `watch --session` |
| created_at | timestamptz not null default now() | |
| read_at | timestamptz | Set once (`read.once-per-person`) |
| read_by_tool | text | Set with `read_at` |
| read_by_session | text | Set with `read_at` (`read.records-reader`) |

Indexes on `(recipient, read_at, id)` for unread lookups and `(conversation_id, id)`.

## inbox_file

| Column | Type | Rule |
|---|---|---|
| id | bigint identity, PK | |
| message_id | bigint not null FK | At most 8 per message (`send.file-limits`) |
| name | text not null | Base name only, no `/` |
| size | bigint not null | Greater than 0; sum per message at most 25 MB |
| mime | text not null | Detected from the bytes |
| bytes | bytea | NULL once expired |
| expired_at | timestamptz | Set by the hourly cleanup after 30 days (`store.files-30-days`) |

## State transitions

- **Message**: unread → read. The first `read` by the recipient sets `read_at`, `read_by_tool` and `read_by_session` in one `UPDATE … WHERE read_at IS NULL`. Later reads return the existing values.
- **File**: stored → expired, 30 days after `created_at` of its message.

## Hop rule

For a new message in conversation C: if `by_person` or C is new, `hop = 1`. Otherwise `hop = (hop of C's latest message) + 1`, computed and inserted in one transaction that locks C's row, and the insert is refused with `loop_cap` when the result is above 6.
