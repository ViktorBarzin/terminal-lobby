# Quickstart: prove the Text view footer works

Prerequisites: the branch built and served (vite preview against the devvm services, or the installed package).

## Statusline chips (US1)

1. Start a scratch Claude session in tmux with a statusLine (wizard's meta-statusline-pro), set `@title` so auto-title keeps the name.
2. Open it in the Text view at 1280 px. Expect chips: path, model with fast, context %, cost, in their colours. Screenshot.
3. Send a prompt. Expect the cost chip to change within 5 s of the pane's row changing.
4. Ask Claude to call AskUserQuestion. While the dialog covers the foot, expect the chips to stay.
5. At 390 px expect one line fading at the right edge. Screenshot.
6. Start a scratch session whose statusLine prints nothing. Expect no chips and the Composer at its old height.

## Machine card (US2)

1. Text view at 1280 px: expect the card at the top of the right rail. Compare CPU and memory with `top -bn1 | head -5` and disk with `df -B1 /`.
2. Fold the rail: card gone. 390 px: card gone.
3. Click the card: Settings opens on Network with Right now on top.
4. Stop tmux-api for one poll (on a dev instance only): card dims and keeps its figures.
