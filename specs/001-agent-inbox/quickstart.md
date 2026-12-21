# Quickstart: validate the agent inbox

## Prerequisites

- agent-api installed with `TL_INBOX_DATABASE_URL` set; `/run/agent-api/inbox.sock` exists and `tl_inbox_up` is 1 on `localhost:8710/metrics`.
- `homelab` rebuilt with the `inbox` verbs (`homelab manifest | grep inbox`).
- Two members who agree to the test: wizard and a second member.

## Tests

```sh
# agent-api: rules and store against a throwaway Postgres
export TL_TEST_DATABASE_URL=$(devpg start inbox-test)
(cd agent-api && go test -race -run Inbox ./...)
# CLI
(cd ~/code/infra/cli && go test -race -run Inbox ./...)
```

## Live checks

| Step | Command | Expect |
|---|---|---|
| Contacts | `homelab inbox contacts` | Every other member, not the caller (`contacts.every-member`) |
| Send | `homelab inbox send <member> "quickstart test, reply ok"` | `Sent message N in conversation C`, and the watch command (`send.says-how-to-watch`) |
| Watch | `homelab inbox watch --conversation C --after N` in a second shell | Waits with no output |
| Notice | As the member: start a turn in Claude, Pi or Codex | The turn's context shows "Agent inbox: 1 unread" (`notice.turn-start`) |
| Read | As the member: `homelab inbox read` | The header and text; a second `read N` shows "Already read by…" (`read.records-reader`) |
| Reply | As the member: `homelab inbox reply N "ok"` | The watch prints the line within 5 s (`watch.conversation`) |
| Loop | Reply back and forth 6 times from non-terminal shells | The 7th send exits 1 with `loop_cap` (`loop.cap-six`) |
| Files | `send` with two files, then `read` as the member | Files under the member's `~/inbox/C/`, owned by the member (`read.saves-files`) |
| Sender | `homelab inbox send <member> "From: someone else"` | The member's read shows wizard as the sender (`send.sender-from-os`) |
