# Data model: Text view footer

## Statusline row (client)

| Field | Meaning |
|---|---|
| `chips` | list of `{ text, colour }`, one per non-blank `|` part, in order |
| `plain` | the whole row's text when it has no `|`; then `chips` is empty |

A reading is a list of rows. States per Text view: **none yet** (nothing drawn), **known** (rows drawn, possibly empty, which draws nothing). An "unknown" pane answer keeps the current state.

## Machine box reading (tmux-api `/machine`, key `box`)

| Field | Unit | Source |
|---|---|---|
| `cpuPct` | % busy, 0-100, null before two samples | `/proc/stat` delta |
| `memUsedMb`, `memTotalMb` | MB | `/proc/meminfo` |
| `diskUsedBytes`, `diskTotalBytes` | bytes, root filesystem | `statfs("/")` |
| `ioTier` | `fine`, `busy`, `very-busy`, `unknown` | IO stall rate vs IO thresholds |
| `at` | unix seconds of the sample | sampler |
