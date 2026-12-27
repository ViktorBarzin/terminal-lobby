# Contracts: pane and machine

## session-events `GET /pane/{session}?status=1`

Adds one field to the existing body. Without `status=1` the body is unchanged.

```json
{ "pane": "<plain text>", "state": "done", "status": ["\u001b[37m🕐 16:18 \u001b[38;5;248m| ..."] }
```

- `status` absent or `null`: the foot of the pane could not be read (no input box or no mode line). Keep the last reading.
- `status: []`: the box and mode line are there with nothing between. No chips.
- Each entry is one row, SGR codes kept, other escapes removed, leading two-space indent removed.

## tmux-api `GET /machine`

Adds `box` beside `verdict` and `series`. The `X-TL-Machine` header does not change.

```json
{ "verdict": {"...": "..."}, "series": [], "box": { "at": 1798380000, "cpuPct": 19.2, "memUsedMb": 16900, "memTotalMb": 32050, "diskUsedBytes": 249108103168, "diskTotalBytes": 344671125504, "ioTier": "busy" } }
```
