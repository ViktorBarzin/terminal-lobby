# Quickstart: validate the lobby's inbox bell

The inbox's own checks are in viktor/agent-inbox `specs/001-agent-inbox/quickstart.md`.

## Prerequisites

- The agent-inbox service running: `/run/agent-inbox/inbox.sock` exists and `homelab inbox list` answers.
- Two members who agree to the test: wizard and a second member.

## Tests

```sh
(cd tmux-api && go test -race -run Inbox ./...)
(cd inboxwire && go test -race ./...)
(cd frontend-v2 && NODE_ENV=test npx vitest run test/InboxPanel.test.tsx test/inbox)
```

## Live checks

| Step | Action | Expect |
|---|---|---|
| Count | As the member, `homelab inbox send wizard "bell test"`; open the lobby as wizard | The bell, tab title and app icon show 1 (`lobby.bell-count`) |
| Push | The same send, with wizard's push on | "<member> sent you a message: bell test"; a tap opens the conversation (`lobby.push`) |
| Open | Click the bell, then the message | The conversation with its header; the count drops (`lobby.open-in-panel`) |
| Reply | Type a reply in the panel | The member's `homelab inbox read` shows it with hop 1 (`lobby.reply-as-person`) |
| Pass | "Pass to session" on an existing session, then on a new one | The session gets the hand-off prompt; the composer opens with it (`lobby.pass-existing`, `lobby.pass-new`) |
| Act as | As an admin acting as the member, open the bell | The member's inbox (`lobby.as-the-person`) |
| Service down | Stop agent-inbox briefly | The panel says "The inbox service (agent-inbox) is not running." |
