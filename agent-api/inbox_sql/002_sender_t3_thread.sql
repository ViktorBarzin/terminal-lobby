-- owner.last-sender (specs/001-agent-inbox User Story 9, ADR-0056): the T3
-- thread each message was sent from. NULL when it was sent outside T3 or
-- before this column existed.
ALTER TABLE inbox_message ADD COLUMN sender_t3_thread text;
