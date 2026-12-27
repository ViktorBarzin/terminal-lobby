# Contract: `source` on a user event

The session-events stream (`/events/{session}`, SSE and the history it replays) adds one optional field to a `user` event:

```json
{"kind":"user","body":"fix the light rule","source":"text-view", "...": "..."}
```

- `source` is `"text-view"` or `"terminal"`, or absent.
- A client that does not know the field ignores it; nothing else on the event changes.
- A client MUST treat any other value as absent.
