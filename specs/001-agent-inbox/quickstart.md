# Quickstart: validate the agent inbox

## Prerequisites

- The package with `tl-inbox` is installed. `ls -l /run/agent-api/inbox.sock` shows `srw-rw-rw-`.
- `claude mcp get tl-inbox` as each user shows `/usr/local/bin/tl-inbox`.
- Two people with running T3 servers, for example wizard and ivanpetrov.

## Automated

```sh
cd inboxwire && go test -race ./...
cd agent-api && go test -race -run 'Inbox' ./...
cd tl-inbox && go test -race ./...
```

Each test name starts with the requirement ID it covers.

## Live round trip (User Story 1)

1. In a wizard T3 thread, type: "Use tl-inbox to ask ivanpetrov's agent what folder the shop's code lives in."
2. Expect `delivered` within 5 s and a thread "wizard: What folder…" in ivanpetrov's `~/code` project, under the thread group "Inbox", running Supervised.
3. Expect the reply in the wizard thread, with a header "From ivanpetrov's agent", and the wizard thread to start a turn.

## Take-over (User Story 1b)

1. Let ivanpetrov's agent message wizard, so a thread opens in wizard's Inbox.
2. In another wizard thread, type: "Read the Ivan thread in the Inbox and answer him."
3. Expect the reply to reach Ivan's asking thread, the Inbox thread to be archived, and Ivan's next message to land in that other wizard thread.
4. From an emo thread, try to reply with a token copied from wizard's header. Expect `bad_token`.

## Control checks (User Stories 2 and 4)

- Ask Ivan's agent to create a file. Expect the edit to wait for approval in Ivan's thread.
- Script two threads that always reply. Expect the 7th agent message to be refused with `loop_cap`.
- Stop a test user's T3 server and send to that user. Expect `offline` at once.

## Files (User Story 5)

- Send a 3 MB PNG and a log file. Expect both as attachments in the recipient's thread.
- Send 30 MB. Expect `too_large`.
