# Quickstart: validate the T3 mode

Prerequisites: the lobby deb with this feature installed on the devvm; infra steps 1 and 5 applied; a scratch T3 thread for wizard.

## 1. Frame and sign-in (`mode.*`, `adapter.*`)

1. In desktop Chrome, open the lobby and select a T3 row. Expect the thread in the pane, no new tab, under 2 s once warm.
2. Revoke the browser's T3 session (`t3 auth session revoke <id>`) and select the row again. Expect re-pairing inside the pane, landing on the same thread.
3. `curl -sI https://t3.viktorbarzin.me/` with a signed-in cookie: `X-Frame-Options` absent, CSP `frame-ancestors https://terminal.viktorbarzin.me`.
4. On the real iPhone (`homelab ios shot`), select a T3 row and tap the message box. Expect T3's box above the keyboard.

## 2. List (`list.*`)

1. Launch a thread from the lobby, let it finish, then press Settle inside the pane. Expect the row to stay in its group.
2. Close it from the lobby. Expect a confirmation naming the title, the row gone, and the thread archived in T3.
3. Start a delegated child thread from a T3 thread. Expect no new row.
4. `sudo systemctl restart t3-serve@wizard` with rows on screen. Expect the rows to stay, marked stale, then refresh.

## 3. Public link (`share.*`)

1. Create a link on a T3 row. Open it in a private window. Expect the conversation, read-only.
2. Send a message in the thread. Expect it on the link page without a reload.
3. Archive the thread. Expect the link to show the conversation as it was.

## 4. Guest share (`guest.*`)

1. In the pane, open T3's guest share on a scratch thread. Open the link in a private window. Expect T3's guest page with no sign-in.
2. Send a guest message. Expect it to wait in the owner's thread until answered.
3. In the same private window, request `https://t3.viktorbarzin.me/`. Expect Authentik's sign-in.

## 5. Rollout gate (`rollout.*`)

1. Start a long turn in a scratch thread and restart `t3-serve@wizard`. Record whether the turn resumes or ends with a reason. Move Emo only if it does not vanish.
2. After the roster change for Emo, check his 10 tmux sessions still run and his New starts a T3 thread.
