# Data model: the lobby's inbox bell

**Changed**: 2027-01-02. The inbox's tables moved to viktor/agent-inbox [`specs/001-agent-inbox/data-model.md`](https://forgejo.viktorbarzin.me/viktor/agent-inbox/src/branch/master/specs/001-agent-inbox/data-model.md) with the store (ADR-0001 there). The lobby keeps no inbox data of its own.

What tmux-api holds for the bell:

| What | Where | Rule |
|---|---|---|
| Unread count per member | Memory | Reused for 10 s; a watch line or a read from the panel drops it (`lobby.bell-count`) |
| Watch cursor per member | Memory | The last message id its `watch?all=1` saw, so a dropped stream starts again after it (`lobby.push`) |
| `notify.onInbox` | The member's lobby prefs | Default true; false turns inbox pushes off (`lobby.push`) |
