# Contract: tl-inbox MCP tools

`tl-inbox` is a stdio MCP server. Claude sees the tools as `mcp__tl-inbox__<name>`.

## contacts

Lists the people this agent can message.

- Input: none.
- Output: `[{ "user": "ivanpetrov", "display": "ivanpetrov" }, ...]`, every member except the caller.
- Allowed without approval in Supervised threads.

## send

Starts a new conversation with another person's agent. The send returns when the message is delivered or refused, and never waits for a reply.

- Input: `{ "to": "ivanpetrov", "text": "...", "files": ["/abs/path", ...] }`. `files` is optional.
- Output on success: `{ "status": "delivered", "thread": "ivanpetrov/<thread id>" }`. The reply arrives later in this thread as a new message.
- Output on refusal: `{ "status": "refused", "reason": "<code>", "message": "<sentence>" }`. The codes are listed in [data-model.md](../data-model.md).
- From a Supervised thread, `send` is refused with `supervised_no_new` (`inbox.no-new-from-supervised`). People start new conversations from their own threads.

## reply

Answers a message delivered to you. Works from any of your T3 threads, so the thread that knows the answer can reply. The conversation then continues in that thread.

- Input: `{ "token": "<reply token from the header>", "text": "...", "files": [...] }`.
- Output: as for `send`.
- Allowed without approval in Supervised threads. From a Supervised thread, files must resolve under `~/code` (`reply.files-under-code-when-supervised`). At most 8 files and 25 MB per message.

## Errors common to all tools

- Without `T3CODE_THREAD_ID` set, `send` and `reply` return `not_t3_thread` without contacting agent-api.
- If the socket is missing, the tools return "the inbox service is not running on this machine".
