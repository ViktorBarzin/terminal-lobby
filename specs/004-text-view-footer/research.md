# Research: Text view footer

## R1. Where Claude draws the statusLine row

- Decision: the statusLine rows are the non-blank rows between the input box's closing rule (a line starting `───` under the `❯` line) and the permission-mode line (`sessionio` `reModeLine`). Each row loses its two-space indent.
- Evidence (2026-12-27): emo's live panes `ha-updates` and a pool slot (192x40, fullscreen TUI) and two scratch Haiku panes. With a statusLine, one row sits there in every mode (manual, accept edits, plan, auto, bypass); the mode line is always present. With a statusLine command that prints nothing, nothing sits there. Fixture `sessionio/testdata/status-claude-idle.txt` shows the same shape.
- No mode line or no box (a dialog over the foot, a suspended session): the finder returns "unknown", and the client keeps its last reading (`chips.keep-last`). A box with nothing under it but the mode line returns an empty list, which clears the chips.
- Alternatives: the statusLine payload through the `tl-usage-record` recorder (ADR-0023). It is not wired, it gives the JSON and not the person's own row, and wiring it touches every user's settings. Rejected in the grilling.

## R2. Getting colours

- Decision: when the client asks `?status=1`, `/pane` runs one `capture-pane -e -p` (`sessionio.CapturePaneStyled`) and derives the plain `pane` by stripping SGR, so the poll still makes one tmux call.
- emo's row uses 256-colour SGR (`38;5;248` separators, `38;5;208` fast) and basic colours (`32`, `33`, `35`, `37`).

## R3. Colour mapping

- Decision: map ANSI 0-15 through the Text view's light or dark terminal theme, 16-255 through the standard xterm values; in the light theme a colour with contrast under 4.5:1 against the chip background is darkened until it passes. Default foreground and the separator grey become the muted text colour.
- Alternatives: raw xterm values (unreadable yellow on white), one muted tone (rejected in the grilling for mock C).

## R4. CPU busy share and disk space

- Decision: the 10 s health sampler also reads the aggregate `cpu` line of `/proc/stat` and `statfs("/")`. CPU % is `1 - Δidle+Δiowait / Δtotal` between the last two samples. Disk is `(blocks - bfree) * bsize` used of `blocks * bsize`, matching `df` (321 GB, 232 GB used on 2026-12-27).
- Memory used is `memTotalMb - memAvailableMb`, already read.
- Alternatives: Prometheus node exporter. It needs the cluster, against "Runnable by anyone".

## R5. Disk I/O word

- Decision: `ioTier` is the IO stall rate over the verdict's window against the IO thresholds the verdict uses (amber 50 %, very busy 70 %, overridable by env). Words: `Fine`, `Busy`, `Very busy`, and `Not available` when the source is not PSI or the window is under the colour minimum. Busy and very busy use the warning tone, as Right now does.
- Alternatives: the overall tier. It mixes CPU and memory into a disk row.

## R6. Where the card sits

- Decision: first child of `.tl-rail`, the Text view's right column that exists at 900 px and wider (`RAIL_MIN_PX`). Hidden when the rail is folded to 36 px. Below 900 px there is no rail and no card, which covers phones.
- Right now is the top of Settings "network" (`NetworkPage.tsx`); the card calls `openSettings("network")`, as the connection indicator does.
