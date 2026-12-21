# t3parity

Checks that T3's web client works in the lobby's T3 mode as it does at the T3
host's own address (requirement `mode.native-parity` in
[specs/002-t3-mode](../specs/002-t3-mode/spec.md)).

It does two jobs:

| command | what it does |
|---|---|
| `npm run generate` | reads the web client a T3 host serves and rewrites sections A (routes) and B (keybinding commands) of [t3-features.md](../specs/002-t3-mode/t3-features.md) between its `t3parity:generated` markers. It writes the default key bindings to `data/bindings.json`, prints the item IDs it added and removed, and stops when it finds fewer than 30 routes or 50 commands |
| `npm run run` | runs every checklist item twice in one browser context, natively and in the pane, and writes [t3-features-results.md](../specs/002-t3-mode/t3-features-results.md) |

Node 24 runs the TypeScript directly. There is no build step.

## Set up

```sh
cd t3parity
npm ci
npx playwright install chromium webkit   # once per user; skip when ~/.cache/ms-playwright has the revisions
npm test && npm run typecheck
```

## Regenerate after a T3 upgrade

```sh
npm run generate -- --t3-host http://127.0.0.1:3773
```

Use the T3 server's local port: the public host asks for a sign-in. Sections C
to G are hand-written; add new items there before the next run. An item ID is
permanent: the generator keeps a row's ID and check text when its route moves.

## Run the checklist

A run needs an Authentik sign-in for the T3 host's owner. Pipe it in; never
keep it in a file:

```sh
homelab browser as vbarzin --reason "t3 parity run" --format json \
  | node src/run.ts --storage-state - --frame synthetic \
      --thread <environmentId>/<threadId>
homelab browser as --end vbarzin
```

T3 needs no pairing step: `t3-dispatch` pairs a browser with no T3 session on
its first page load. Each run adds one T3 browser session. Revoke it after the
run: find it with `t3 auth session list --base-dir ~/.t3 --json`, then run
`t3 auth session revoke <id>`.

| option | default | meaning |
|---|---|---|
| `--t3-host` | `https://t3.viktorbarzin.me` | the T3 host to check |
| `--lobby` | `https://terminal.viktorbarzin.me` | the lobby whose origin frames T3 |
| `--frame` | `synthetic` | `synthetic`: a page at the lobby's origin that holds one iframe with the lobby's attributes, served by the harness. It proves the ingress adapters before a lobby release. `lobby`: the real lobby; finds the thread's alias in `GET /api/sessions/sessions`, clicks the row `.tl-card[data-name=<alias>]` and uses the pane's `iframe.tl-t3-frame` |
| `--thread` | none | `<environmentId>/<threadId>` of a scratch thread. Thread routes, thread commands and `--frame lobby` need it |
| `--allow-mutations` | off | runs checks that archive, settle or change the scratch thread |
| `--only` | all | comma-separated item IDs |
| `--browser` | `chromium` | `chromium` or `webkit` |
| `--shots` | `failures` | `failures` or `all`; screenshots go to `specs/002-t3-mode/t3-features-shots/` |
| `--phone-notes` | none | a file of phone results, one per line: `<id>` TAB `<verdict>` TAB `<evidence>` |
| `--out` | `specs/002-t3-mode/t3-features-results.md` | the results file |

## Verdicts

| verdict | when |
|---|---|
| pass | both runs are ok and observed the same thing |
| mismatch | both runs are ok but observed different things |
| fail | a run failed |
| frame-forbidden | only for `cap.notifications` and `cap.top-navigation`: the browser refuses it in any cross-origin frame, and the pane's "Open in new tab" works. With `--frame synthetic` there is no such button, and the evidence says `Open in new tab: unchecked` |
| manual | no automated check, a mutating check without `--allow-mutations`, or an item outside `--only` |

Section G runs on the real iPhone. Take evidence with
`homelab ios shot <png> --url <url>`, write it into a `--phone-notes` file and
pass it to the next run.

Headless Chromium has fake media devices. The microphone, camera and screen
checks prove that the frame passes the permission through, not audio or
video quality.
