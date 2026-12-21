-- The agent inbox (specs/001-agent-inbox/data-model.md). agent-api applies
-- this once, recorded in inbox_migration.

CREATE TABLE inbox_conversation (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    starter    text NOT NULL,
    other      text NOT NULL,
    topic      text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (starter <> other)
);
CREATE INDEX inbox_conversation_rate ON inbox_conversation (starter, created_at);

CREATE TABLE inbox_message (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id bigint NOT NULL REFERENCES inbox_conversation (id),
    sender          text NOT NULL,
    recipient       text NOT NULL,
    body            text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 100000),
    hop             int NOT NULL CHECK (hop BETWEEN 1 AND 6),
    by_person       boolean NOT NULL,
    sender_tool     text NOT NULL,
    sender_session  text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    read_at         timestamptz,
    read_by_tool    text,
    read_by_session text
);
CREATE INDEX inbox_message_unread ON inbox_message (recipient, read_at, id);
CREATE INDEX inbox_message_conversation ON inbox_message (conversation_id, id);

CREATE TABLE inbox_file (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id bigint NOT NULL REFERENCES inbox_message (id),
    name       text NOT NULL CHECK (name <> '' AND position('/' in name) = 0),
    size       bigint NOT NULL CHECK (size > 0),
    mime       text NOT NULL,
    bytes      bytea,
    expired_at timestamptz
);
CREATE INDEX inbox_file_message ON inbox_file (message_id);
