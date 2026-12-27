# Quickstart: check Prompt source end to end

1. Tests: `go test -race ./...` in `sessionio`; `bun run test` (Vitest), typecheck, biome and knip in `frontend-v2`.
2. On a real lobby Claude Session (made from the lobby, not a bare `tmux new-session`): send one prompt from the Text view composer, then switch to the Terminal and type one.
3. Read the stream: `curl -sN --compressed http://127.0.0.1:7685/events/<session>` with the identity header and `X-TL-Proxy-Secret`. The first user event has `"source":"text-view"`, the second `"source":"terminal"`.
4. In the Text view with the setting off: plain bubbles (`setting.off-by-default`).
5. Settings, Appearance, turn on "Show where each prompt was sent from": a blue border on the first prompt, amber on the second, with their tooltips (`border.colours`, `border.tooltip`).
6. Reload, and open the lobby in a second browser: borders still there (`source.from-history`, `setting.roams`).
7. Screenshot at 1280 and 390 px wide, light and dark themes.
