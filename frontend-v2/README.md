# frontend-v2 — terminal-lobby v2 frontend (SolidJS + TypeScript)

The from-scratch rewrite of terminal-lobby's frontend (roadmap pillars #0 + #2),
and since the 2026-08-16 cutover **the lobby**. The build is one inlined HTML
file; `scripts/deploy-v2.sh` installs it as `index.html`, which `ttyd` serves
(`-I`, port 7681) at `terminal.viktorbarzin.me`.

The vanilla `frontend/index.html` went in d728124 on 2026-08-29, so there is no
second lobby to fall back to. What is left under `frontend/` still ships:
`packaging/build-deb.sh` inlines `diag.js` into the stamped page (:74) and
copies the whole directory into the package (:157), service worker, webfonts,
icons and manifest with it. `scripts/test_frontend_compat.py` no longer compares
anything against that directory either; its subject is the built SPA. The
`terminal-dev.viktorbarzin.me` canary that carried this app before the cutover
was retired the same day.

## What this is

A lobby shell — a sidebar of sessions and projects beside the selected
session's surface — where each session has **two views** over the same
tmux/Claude session:

- **Text mode (primary)** — a MessagesTimeline-style structured render of the
  session's normalized event stream, drawn in the system font since the T3 pass
  (0.80.0): turn folding, Claude's thoughts in full with each run of tool
  calls between them as one quiet line that opens to the calls (2026-12-12), Claude's replies as
  plain **markdown with mermaid + inline images**, the user's messages as grey
  bubbles, and a composer that injects prompts and cancels the running turn.
  The running turn's calls show as they run, with no box around them, and a
  plain "Working for Ns" line ends the conversation; a settled turn folds to
  one summary line above its answer (2026-12-11). A card Claude
  is waiting on takes the composer's place.
- **Terminal mode** — a live pty attach to the *same* tmux session, drawn by
  this app: `TerminalNative.tsx` mounts xterm (a lazy import) and speaks ttyd's
  binary WebSocket protocol over `/token` and `/ws`. It was an iframe pointed at
  a separate `/term.html` page until 2026-09-05, which is why so many modules
  here carry citations into that page. The `?arg=` positional contract — name,
  command, **project dir**, owner — lives in `lib/terminal-url.ts`. xterm stays
  **external** (never bundled), per the deploy decision.

The switch is one icon in the session header's icon group, naming the view it
switches to (`>_` in the Text view, a Text icon in the Terminal view):
**full-swap XOR**, both views **permanently mounted** (CSS-hidden, never
unmounted), `Cmd/Ctrl-J` toggles, per-session/per-device `{mode}` in
localStorage, and an activity dot on the Text icon when the conversation has
moved while the Terminal view was showing.

### Reading a `term.html:NNNN` citation

`frontend/term.html` (10,441 lines) and
`frontend-v2/src/components/TerminalView.tsx` (525 lines) were both deleted in
2c64552 on 2026-09-05. A citation of either file refers to it as it stood at
that commit's **parent**, a2dbd86, which is the last commit where the line
numbers resolve:

```bash
git show a2dbd86:frontend/term.html | sed -n '8394,8420p'
git show a2dbd86:frontend-v2/src/components/TerminalView.tsx | sed -n '420,424p'
```

A bare `index.html:NNNN` in `src/keybindings/` or `ShortcutsHelp.tsx` is a third
deleted file, the vanilla lobby `frontend/index.html` (removed in d728124 on
2026-08-29). Those line numbers are older than the removal: they were written
during the keybinding port and resolve at **65893d5** (2026-07-19), not at the
removal's parent, where the file had grown by 2,000 lines.

```bash
git show 65893d5:frontend/index.html | sed -n '3303,3311p'   # tlKb
```

Two citations into that file carry their own commit inline
(`31696d9:frontend/index.html:15024`) because they were written against a later
state of it. Where a citation names a commit, that commit wins over this
section.

Most citations are the bare form `(:NNNN)` with no filename: across `src/` and
`test/` there are 668 of those against 379 that spell `term.html:NNNN` out. The
bare one takes its file from a nearby "term.html's own..." or "TerminalView's..."
in the same paragraph, so read the sentence around it rather than the parenthesis
alone.

They are kept on purpose. Every ported behaviour was justified against a
specific range of that page, and the citations are the record of why the native
code is shaped the way it is. Because both files are frozen at a2dbd86, these
line numbers cannot drift.

Citations into files that are still live in this tree are a different case: a
line number there goes stale the next time someone edits above it, silently.
Prefer naming the symbol (`bindings.logic.ts`'s `normalizeKeybindings`) over a
line range when you add one, and treat a live-file line number you find as a
hint to grep with rather than an address to trust.

## Commands

```bash
npm install
npm run dev          # vite dev server
npm run build        # → dist/ (see "Build output")
npm run typecheck    # tsc --noEmit
npm test             # vitest run
```

`?session=<id>` selects the session; `?api=<base>` points the SSE/control calls
at a remote devvm for local dev (default is same-origin).

### Local dev against real backends

The Vite dev server (and `vite preview`, so a built artifact can be exercised
the same way) reproduces the prod ingress's routing, so the SPA runs end-to-end
without CORS (`vite.config.ts`):

| Prefix | Target | Mapping |
|---|---|---|
| `/events`, `/prompt`, `/cancel`, `/earlier`, `/result`, `/pane`, `/keys`, `/commands`, `/search`, `/answer-text`, `/answer`, `/model`, `/browser` | **session-events** (`TL_SESSION_EVENTS`, default `http://127.0.0.1:7685`) | verbatim — the service serves these at its root. The list is the prod IngressRoute's, prefix for prefix; a prefix missing here reaches ttyd's `location /` and answers 200 with the SPA's own index.html, so `res.json()` throws and the caller's catch returns an empty fallback with nothing logged. `/browser` also forwards WebSocket upgrades: it carries the session browser's viewer stream |
| `/api/sessions` | **tmux-api** (`TL_TMUX_API`, default `:7684`) | strips the whole prefix |
| `/clipboard` | **clipboard-upload** (`TL_CLIPBOARD_UPLOAD`, default `:7683`) | strips the prefix |
| `/files` | **file-api** (`TL_FILE_API`, default `:7686`) | verbatim — its own routes carry `/files` |
| `/skills` | **skills-api** (`TL_SKILLS_API`, default `:7688`) | verbatim — its own routes carry `/skills` |
| `/ws`, `/token` | **ttyd** (`TL_TTYD`, default `:7681`) | the terminal attach + its token fetch |
| `/fonts` | **clipboard-upload** | the webfonts `src/theme/theme.css` sources |

Every backend resolves the OS user from the `X-Authentik-Username` header the
ingress injects in prod; set `TL_DEV_AUTH=<authentik-name>` and the proxy stands
in for the ingress so the dev server authenticates (injected on `proxyReq` *and*
`proxyReqWs` — the ttyd WebSocket upgrade fires only the latter). `TL_AUTH_HEADER`
names that header, which the box configures (`/etc/terminal-lobby.conf`).

A box that also sets `TL_PROXY_SECRET` checks the secret **before** it reads the
identity (`authuser/resolve.go`), so pass the same value through
`TL_PROXY_SECRET=…` when you start the dev server. Without it every call answers
401 whatever the username is: the sidebar reads "Access denied (HTTP 401)" and
the terminal cannot attach.

## Build output

`npm run build` emits two kinds of file into `dist/`:

- **`index.html`** — the whole SPA. `vite-plugin-singlefile` inlines **all** JS +
  CSS into it, so there are no `.js`/`.css`/`.wasm`/worker sidecars and ttyd can
  serve it from a single `-I <file>`, exactly as it serves the vanilla page (the
  point of the single-file build). The build id is
  injected via Vite `define` (`__TL_BUILD__`) as a literal placeholder that
  `deploy-v2.sh` substitutes, so the artifact is a pure function of the source
  (ADR-0007).
- **`public/` verbatim** — `sw.js`, `manifest.webmanifest` and the three icons,
  which Vite copies as static assets. In production these are served by
  clipboard-upload from its exact-path whitelist, and the Debian package installs
  them **from `frontend/`, not from here** (`release/manifest.go`). The two copies
  of each are byte-identical and `test/pwa.tap.test.ts` pins `sw.js` that way:
  this directory is the one Vite serves and the tests drive, so it is the natural
  place to edit and the one that does not ship. An edit to it alone passes the
  whole suite and changes nothing in production.

## Layout

```
src/
  index.tsx              App entry: mounts <App>, installs slow-request tracking
  global.d.ts            Vite `define` + theme-boot-script global declarations
  app.css                App chrome + timeline styles (theme tokens only)
  sidebar.css            Lobby shell grid + sidebar styles
  tiles.css              Workspace tile headers + the divider skeleton over them
  types/events.ts        Wire contract — mirrors sessionio/event.go EXACTLY
  types/lobby.ts         tmux-api shapes (Session/Layout/Project/Whoami)
  lib/
    config.ts            Endpoints: /events,/prompt,/cancel (session-events),
                         apiUrl() for /api/sessions, clipboardUrl(),
                         file read/list/write, the picture routes (a file
                         through /files/image, a transcript's image block
                         under /result/), TERMINAL_BASE + build id;
                         also ACT_AS (?as=) and the appendActAs() every
                         builder applies — push is deliberately excluded
    lobby-api.ts         tmux-api client (sessions/layout/whoami/kill/
                         retitle/title/…)
    answer-api.ts        POST /answer: one choice, one request. The shapes a
                         request and a reading may carry, mirroring
                         sessionio/answerapi.go, plus the client that sends
                         one. Nothing here predicts a screen — every reply is
                         a reading of the pane taken after the keys went in.
                         One DialogView covers both dialogs: a plan reading
                         has `kind: "plan"`, the approve rows as drawn, the
                         feedback row's number and the plan file, and no
                         questions. A PlanAnswer is an approve row by number
                         AND label, or one line of feedback that either sends
                         the plan back or approves with it
    steer-api.ts         POST a message to an agent open in the drill-in
                         (session-events steer.go): sent, unconfirmed (504,
                         may still arrive, so the words are not handed back)
                         or refused, final when it is the agent's own state
    http.ts              The transport: a deadline on every request and
                         same-origin credentials. Without a deadline a fetch on
                         a half-open connection never settles, which is what a
                         phone hands us when the radio drops a socket
    signin.ts            The tab's "sign-in lost" state: the first 401 parks
                         every poll, stream and reconnect (requests answer a
                         local 401), shows the banner, and one GET /whoami a
                         minute resumes them all when sign-in is back
    leaving.ts           Prompt requests the page left behind: one that fails
                         after beforeunload or pagehide while in flight most
                         likely landed, so the composer does not put its words
                         back (a reload during a wake-send duplicated them)
    unanswered.ts        Prompt requests that got no answer (offline, past the
                         deadline): the words go back in the field, and leave
                         again if the session store sees the prompt landed
    storage.ts           MinStorage plus localStorageOrNull(). Four modules
                         each carried the same two lines, and reading the
                         localStorage property is itself what throws when a
                         browser has partitioned or blocked it, so it must be
                         caught rather than tested for
    focus-trap.ts        The modal dialog contract — Tab wraps at both ends,
                         focus lands on the dialog and returns to its opener.
                         Shared by Settings, Skills and the file preview
    back-closes.ts       The phone's Back closes the overlay on top (the
                         picture lightbox, the model sheet): each open overlay
                         pushes one history entry that says how deep it is
    phone-back.ts        The phone's Back goes from a session to the list: the
                         screen past the list gets a history entry of its own,
                         over the list's, and popstate shows the screen the
                         entry it landed on stands for
    ownwhile.ts          Hold a window.__tl* handle only while a view is the one
                         on screen. With several sessions mounted, mount order
                         stopped meaning anything; handover is order-independent
    baseline-polyfills.ts  AbortSignal.timeout (Safari 16) and URL.canParse
                         (Safari 17), filled in for the oldest engine we serve.
                         Installed from index.tsx before anything else runs,
                         because the first is read on the way into EVERY lobby
                         request — its absence threw before fetch, so no request
                         left the device and the sidebar read "Failed to load"
    markdown-plugins.ts  Which remark plugins THIS ENGINE can run. remark-gfm's
                         autolink extension builds an email pattern with a
                         lookbehind on every render, and lookbehind is Safari
                         16.4 — so on iPadOS 15.8 it is dropped and the message
                         still renders, minus tables/task lists/strikethrough
    title.ts             Normalizes a display TITLE: control characters to a
                         space, whitespace runs collapsed, capped at 64 code
                         points. Mirrors Go's slug.CleanTitle, which tmux-api
                         runs on every title it stores. The session NAME is
                         derived from the title too (ADR-0022), but server-side
                         in Go, where the collision check can see every session
    session-id.ts        Mints a session's NAME: 12 characters of lowercase
                         Crockford base32 from crypto.getRandomValues, and the
                         test that says a name is one of ours. A session is
                         minted with an id here because creating one reaches no
                         server; its first title renames it (ADR-0022). Mirrored
                         by tmux-api/sessionid.go, which the one-time migration
                         reads to tell a migrated session from a named one
    t3-open.ts           The ways out of the lobby to a T3 thread: a new
                         tab with no opener, and the T3 app's link. A
                         selected T3 row shows in T3Pane (specs/002-t3-mode)
    term-size.ts         The terminal size this device last drew, kept in
                         localStorage. The New-session composer's slot claim
                         carries it, so the session is sized before its
                         terminal attaches (ADR-0038)
    browser-stream.ts    The lobby's end of a Session browser's viewer stream:
                         a WebSocket to session-events' /browser/<session>/
                         stream that connects only while somebody can see the
                         picture, never wakes a Frozen browser for a card, and
                         keeps each card's last frame in memory (2026-10-01)
    file-api.ts          file-api client (list/read/write; maps 404/413/400).
                         contentUrl() re-exports the resolver below, so a read
                         of a clipboard-store path goes to clipboard-upload
                         instead of the home-confined file-api
    terminal-draft.ts    PURE: what the Text box does with words left unsent
                         on Claude's input line in the Terminal
    attachments.ts       PURE text-view attachments: which paths in a message are
                         files worth drawing (store paths always; images and
                         document formats anywhere — never source paths), and
                         which of the two backends serves each one
    skills-api.ts        skills-api client (inventory/view/diff/install/toggle/
                         remove/delete/plugin-update/plugin-uninstall/restart,
                         plus source inspect + install from a GitHub repo). Maps each status the
                         panel says something different about: 409 is a name
                         collision with a diff to show, 404 a list drawn before
                         someone else removed that skill
    agent-spend.ts       GET /agent-spend client and the wording around it:
                         Claude's window keys in words, dollars that never
                         round a real cost to $0.00, compact token counts, and
                         the filter that drops a window whose reset has passed
    act-as.ts            Admin act-as switch: the URL to navigate to in order
                         to act as a user (or return) — switching is a load —
                         plus lensTarget(), the one answer for "whose account
                         is this tab looking at": it makes a session open
                         WATCHING and namespaces the Watch choice per target
    models.ts            The model and effort catalogue, per harness: Claude,
                         codex and pi share no vocabulary, and their effort
                         ladders differ at the ends (ultracode / ultra at the
                         top, pi's off / minimal at the bottom). Pi's models
                         are not written down: they come from pi-models.ts and
                         are checked by the shape of a `provider/id` reference.
                         Neither setting is a launch flag — a per-model command
                         key would miss the pre-warm pool and give up Claude's
                         ~2.4s boot on every model but the default.
                         `effortsForModel` narrows a live session's levels to
                         what its model offers, read from the CLI's own
                         catalogue: five rungs, none on Haiku 4.5
    model-api.ts         Applying one of those choices to a session:
                         POST /model, which drives the CLI's own picker. The
                         reply is what the session reports afterwards rather
                         than an echo, because an effort change can be refused
                         without anything failing
    links-api.ts         tmux-api's public-links routes: list, create (the
                         token comes back once), revoke one, and the session
                         bar's Stop, which revokes every link on a session
    inbox-api.ts         tmux-api's /inbox routes (specs/001-agent-inbox): the
                         unread count, list, read, reply and hand-off, reached
                         as the signed-in person; a refusal is agent-api's own
                         {error, message}
    shares-api.ts        tmux-api's named-share routes for the People half of
                         the Share dialog (list, invite, change, remove), the
                         lobby URL that opens a session for its guests, and a
                         driving guest's kill and retitle with ?owner=
    foreign-hash.ts      The #name@owner!id hash a shared session's link
                         carries; the id finds it after a rename (ADR-0043)
    session-owner.ts     The context naming a session's owner when it is not
                         yours, read by the parts of the Text view that build
                         their own session-events URLs (ADR-0043)
    mode-api.ts          Putting a session in a permission mode from the model
                         sheet: the same POST /model route with a `mode` in the
                         body, since a new prefix would need the IngressRoute
                         changed. The server walks Shift+Tab one stop at a time
                         and replies with the mode the pane shows at the end;
                         one request and no retry, because a walk that timed
                         out may still have run
    pi-models.ts         The models a pi session can start on, per OS user:
                         GET /pi-models is `pi --list-models` run as the user,
                         filtered by their enabledModels (ADR-0032). One copy
                         per page, read again when the composer opens with pi
                         chosen; callers asking at once share one read, and a
                         failed read keeps the last answer
    at-path.ts           Where an `@` completion lists from: the session's
                         own working directory, then its project's
    first-prompt.ts      Delivering the FIRST prompt of a session created a
                         moment ago. A session tmux has made is reachable
                         seconds before the Claude in it is ready to read
                         anything, and POST /prompt answers 204 either way — so
                         each attempt asks session-events to HOLD until the pane
                         can take it (503 while it cannot), on top of the
                         700/1600/3000/6000 ladder, resuming at the line that
                         did not land. The last rung asks for no hold, so a pane
                         that never draws a prompt still gets the text, except
                         for pi, which holds on every rung of a longer ladder
                         (PI_FIRST_PROMPT_LADDER) and never sends blind. Claude
                         and pi ask for the hold; pi's prompt also says "tool":
                         "pi", because the server waits for pi's `π - ` title
    new-commands.ts      Which new-session commands this box can actually run:
                         GET /new-commands is tmux-user-attach --probe run in
                         the session's own login shell, so a key with nothing
                         installed behind it is greyed out rather than offered
                         and handing back a session that dies on open. A key
                         the server said nothing about stays enabled
    mode.ts              Which features this box has: multiUser() reads the
                         /whoami flag (an older server sends none, which reads
                         as multi-user), canActAs() requires admin AND
                         multi-user — single-user has nobody to act as
    terminal-url.ts      ttyd `?arg=` POSITIONAL contract (incl. the foreign-
                         owner 4th arg, which the act-as target defaults into)
                         — red-line-class, unit-tested
    prefetch.ts          Warms the lazily-imported xterm chunk (329,698 B raw,
                         82,870 B gzipped) at idle after first paint, so the
                         first terminal open of a page load does not wait for
                         it. Not a modulepreload: on a 400 kbps link 82 KB
                         would sit in front of the session list
  diagnostics/
    usage.ts             Data used: what the lobby cost THIS device in wire
                         bytes, so the question the 1.83 GB/24h measurement
                         answered offline can be asked on the device itself.
                         Three buckets measured from Navigation/Resource Timing;
                         the WebSocket and SSE streams are modelled, and labelled
                         as modelled wherever they are shown. The arithmetic
                         half only, since the split
    usage-store.ts       The half of Data used that touches localStorage: read,
                         write, reset, and the Web-Locked read-modify-write the
                         shared key needs. Coerces rather than trusts, so a
                         hand-edited or half-written payload becomes zeroes
                         instead of a NaN in every total, and lifts schema 1
                         and 2 into the `earlier` row rather than dropping them
    network.ts           Which network this device is on, so Data used can say
                         where a month went. The browser cannot say (Safari ships
                         no Network Information API, where it exists a wired
                         desktop reports "4g", and WebRTC host candidates are
                         mDNS-obfuscated), so the server names it from the address
                         a request arrives from — stamped on the /sessions poll
                         the app already makes. Past the staleness bound a window
                         folds as Unknown rather than as the network last seen
    connection.ts        Measures the link (Navigation Timing bytes/time + an
                         optional tiny RTT probe — navigator.connection does not
                         exist on iOS), classifies full/slow, remembers the
                         verdict per device for the NEXT load, and answers what
                         each lever should do. A pin always wins
    usage.ts             What the lobby cost this device, in wire bytes: three
                         buckets measured from Navigation/Resource Timing, two
                         (ttyd WS, SSE) modelled by diag.js and labelled as such
    status.ts            Connection status, PURE (ADR-0016, ADR-0028): six
                         channels (terminal, transcript, session list,
                         notifications, build, this machine) in three states,
                         plus `unknown` — which every rule skips rather than
                         counting as health or as fault. Five are about the
                         client; `this machine` is the box, and it reaches
                         `degraded` and never `down`.
                         Owns worst-of, the badge's word, the panel's verdict,
                         the per-channel mappings and `readConn`, the parser for
                         the terminal frame's `tl-conn` message
    status-store.ts      The live wiring: providers push in, transitions are
                         logged in memory for the life of the page (and into
                         diag.js's flight recorder, so an incident carries the
                         connection history behind it), and `check()` drives the
                         probes. Also `ConnectionControl`, what the panel is handed
    check.ts             Run check: every probe at once, each capped at 5s,
                         each row reported the moment it lands. A probe that
                         hangs is aborted and reported, never left running
    probes.ts            The five probes themselves. All read-only — /health and
                         GET /push-subscriptions are the only server calls, and
                         nothing is ever sent to a device
  link/                  The public-link visitor page (link.html, built by
                         vite.link.config.ts with base /s/), served by
                         clipboard-upload to people who are not signed in
    main.tsx             Entry: redeems the link, a title, a Live/Ended badge,
                         the conversation. No terminal (ADR-0041)
    link.logic.ts        PURE token-from-fragment, what a redeem answer means,
                         the read routes, folding a live read into what is held
    link.css             The page's own styles (theme tokens only)
    Transcript.tsx       The shared conversation, read-only: the lobby's own
                         timeline, re-read every few seconds while it is live
  terminal/              The terminal's own logic, lifted out of the
                         frontend/term.html page the iframe used to frame. Every
                         module here is PURE — no DOM, no xterm import, no fetch,
                         no timers it owns — so the rules can be tested without a
                         socket or a browser, which is the whole reason they were
                         extracted rather than moved. The page was deleted on
                         2026-09-05, so its citations are provenance rather than
                         a second implementation; where a module knowingly
                         differs from it, the divergence is argued in a comment
                         at the site
    keepfocus.ts         Whether a tap's compat mousedown may move focus. A tap
                         focuses the compose mirror at touchend; the mousedown
                         follows 10-44ms later and is hit-tested where the finger
                         was, against a layout the keyboard reserve has since
                         shrunk. Off the grid it lands on something focusable=false
                         and blurs the mirror, taking the keyboard with it. Inside
                         the grid dragselect already prevents it, which is why the
                         top of a phone screen always worked
    links.ts             PURE: which OSC 8 URL may be opened, and whether the
                         pointer is on a link. Claude Code prints real OSC 8
                         hyperlinks, so nothing pattern-matches the scrollback.
                         xterm's fallback asked confirm() over a keyboard the
                         same tap had just raised; `overLink()` is what lets
                         tapFocus leave the keyboard down, and is the only way to
                         ask the question, since the public buffer API exposes no
                         URL for a cell
    reconnect.ts         The backoff ladder as a reducer: attempts, generations
                         (so a late /token or session answer cannot install a
                         socket nobody is waiting for), the 30s proof that only
                         resets the ladder once a connection has held, and the
                         manual Reconnect tap, which fires from ANY phase
    liveness.ts          The half-open-socket watchdog. A black-holed socket
                         stays readyState OPEN forever, so this probes on two
                         independent signals rather than waiting for a close that
                         never comes — and a settling probe consumes any pending
                         request, or a tab-return fires a second probe on top of
                         the first
    battery.ts           Hidden-tab suspend and resume: when to take the socket
                         down on purpose, and the guard that a VISIBLE tab is
                         never suspended by a timer queued before it was shown
    keys.ts              The keyboard: which keys the terminal never sees, and
                         what an armed soft modifier does to the ones it does.
                         Ctrl+C is gated on the selection RANGE, not on the text
                         it yields, because xterm right-trims rows (ADR-0003)
    mirror.ts            The compose mirror. A visible textarea kept as a
                         transparent mirror of the pty's input line, so a phone
                         keyboard's autocorrect, dictation and swipe typing can
                         reach a terminal. PASSIVE by construction: it forwards a
                         delta and never clears its own value, because clearing
                         is what kills predictive text
    touchscroll.ts       One finger's drag turned into discrete LINE wheels, and
                         the lift-off momentum. The only way to scroll a terminal
                         with a finger: a pixel delta does not make tmux enter
                         copy-mode, and a line wheel does
    wheel.ts             The desktop counterpart: a trackpad's pixel-delta stream
                         de-damped into paced one-row line wheels, with the pref
                         that detaches it
    emit.ts              The one synthetic-wheel primitive both scrollers share
                         (term.html:6105-6113), the clientY they both carry
                         (scrollLastEmitY, :6087, seeded 100 and written only by
                         the touch path), the per-frame cap at :6082 that
                         touchscroll.ts and wheel.ts each declared a copy of,
                         and the lazy-per-field .xterm-screen read that lets one
                         measurement serve both worlds without measuring a field
                         nobody read. Takes a MeasureScreen callback rather than
                         querying the DOM, so the block's PURE claim above still
                         holds and the querySelector stays in TerminalNative
    viewport.ts          How much of the terminal's box a soft keyboard covers,
                         and therefore what height the host should have. NOT
                         src/mobile/viewport.ts, which is the lobby's own; this
                         one's header says which owns what
    attention.ts         Bell and output-while-hidden: what deserves the lobby's
                         notice, and the one-shot per hidden period that stops
                         ten frames behind a hidden view becoming ten signals.
                         NOT src/notify/attention.ts, which consumes the signal
    held.ts              Offline typing — what happens to a keystroke while the
                         socket is down, as a reducer over the verdicts term.html
                         names (held, popped, closed, reopened). Rendering the
                         glyphs stays with the component; only the decisions live
                         here
    wire.ts              The ttyd frame format, bytes in and bytes out, with the
                         input choke point that drops a watcher's keystrokes
                         before they reach the pty. Red-line class: its tests
                         assert actual byte layouts
    font.ts              Font-step arithmetic and pinch-scale classification, DOM
                         free
    fit.ts               Whether xterm may be re-fitted to its host right now.
                         A CSS-hidden session's host measures 0x0, and fitting
                         into that drags the real tmux window down to 13
                         columns, so a zero-size fit is skipped and recorded as
                         OWED, then replayed when the view comes back
    selection.ts         What copy does with a selection, and why Ctrl+C must be
                         gated on the selection RANGE rather than on the text it
                         yields — xterm right-trims rows, so a drag into trailing
                         whitespace otherwise sends SIGINT with a highlight on
                         screen (ADR-0003)
    dragselect.ts        Plain-drag text selection inside a pane that is
                         reporting mouse events. Wiring `term.onBinary` is what
                         turns reporting on, and xterm then selects only when
                         Shift, or Option on a Mac, is held; so a plain left
                         press over `.xterm-screen` is swallowed at document
                         capture and re-dispatched as a clone carrying that
                         modifier. Pure: pointer facts in, actions out
    attach.ts            The one IMPURE module here: it owns the socket, the
                         timers and nothing else. Every edge decision it takes it
                         asks reconnect.ts for — an event goes into reduce(), and
                         this carries out the actions that come back. The
                         generation check on each socket handler is what stops an
                         abandoned attempt's close from knocking its replacement
                         off the ladder
    modes.ts             The modes a departed program leaves set, which a
                         reattach clears: mouse tracking and focus reporting are
                         the only two things xterm puts on the wire unprompted,
                         and the pty spends its first ~500 ms echoing whatever
                         reaches it, so a terminal still tracking the pointer
                         paints its own reports across the grid until tmux
                         redraws. Encodings and bracketed paste stay, since one
                         sends nothing on its own and the other carries intent
    theme.ts             The app's CSS custom properties mapped to an xterm
                         ITheme, plus the two re-read triggers a component owes
                         it (an explicit pick, and an OS light/dark flip while the
                         stored theme is "system")
  sse/client.ts          Resumable SSE client (Last-Event-ID, backoff+jitter,
                         instant-retry on visible/online) — DOM-free, testable.
                         Resyncs when `ready` names a log it was not reading:
                         ids are per-transcript, so a session whose transcript
                         was replaced would otherwise resume above the new log
                         and freeze on the old conversation
  logic/                 PURE rules with no framework in them, read by the
                         stores and by the components, so the stores no longer
                         import up into components for these. lobby.logic.ts
                         has not moved yet, so order.logic.ts still takes one
                         type from it and store/lobby.ts still reads it from
                         components/
    compose.logic.ts     PURE `/` and `@` completion + reading the mode off
                         the pane's status line
    modes.ts             PURE the model sheet's mode list: six modes with one
                         line each on what they do, in the sheet's order, the
                         CLI's own titles, and which two ask nothing first
    statusline.logic.ts  PURE statusLine rows (SGR kept) to chips: split at
                         `|`, colours resolved for light and dark themes at
                         4.5:1 on the chip, plain-line fallback
    order.logic.ts       PURE session ordering: newest-first by created or by
                         last DRIVEN time (never session_activity, which a
                         read-only attach bumps), and the capture that freezes
                         the visible order into the layout when a drag hands the
                         list back to manual
  store/
    session.ts           SSE → Solid store of events + prompt/cancel control.
                         A send the prompt guard refuses (409, reason
                         `plan-open`: the plan approval is on the pane, where
                         a paste and Enter would pick a menu row) resolves
                         false, so the text stays in the field, and says the
                         message box answers the plan now
    stream.ts            The reply Claude is still writing, from the mod's
                         `delta` frames (ADR-0036): held per content block,
                         dropped when the stored row, a tool call or the turn
                         end supersedes it, and when the connection is lost.
                         Pure; the session store folds and publishes it
    agent-stream.ts      One agent's own transcript for the drill-in: the
                         session store's read path over that agent's stream
                         (history behind a cursor, live after it, paging
                         back, full results), read only and never cached
    catalogue.ts         Reads GET /commands into {commands, ok}. `ok` exists
                         because an empty list means two different things — a
                         user with no skills, or a route that answered with
                         index.html — and the `/` menu has to say which it got
    lobby.ts             Lobby store: poll + optimistic layout PUT + session CRUD
    inbox.ts             The agent inbox's unread count, read on every sessions
                         poll, and whether the bell's panel is open and on which
                         conversation (a push tap opens it from outside)
    transcript-cache.ts  Client-side transcript store (IndexedDB): seeds the
                         timeline from what this device already holds and resumes
                         the stream from that cursor, so re-opening a session you
                         have read costs the difference rather than the whole
                         window. Keyed on the server's ready.epoch, so a rewritten
                         log takes the existing resync path. Policy is pure and
                         tested; the backend is injected
    viewmode.ts          Per-session/per-device {mode} persistence. The default
                         is TERMINAL on every device (2026-08-19); storage holds
                         only the sessions that chose text
    keepalive.ts         PURE rules for which sessions stay MOUNTED behind the
                         one on screen (every session visited, one-day TTL).
                         Appends only and hands back stable entries: moving or
                         replacing a slot would rebuild its terminal, which is the
                         1,797 ms cover this exists to remove
    preload.ts           PURE rules for the ONE session a hover has already
                         attached, 250 ms before the click. keepalive fired
                         earlier: same cost minus the transcript, one slot, a
                         60 s TTL, desktop and own-sessions only. The attach
                         carries tmux's ignore-size flag so it cannot move the
                         window, and a click promotes it (ADR-0026)
    share-dialog.ts      Which session the Share dialog is open for. Held
                         outside the card, which remounts on a rename and would
                         take a once-only link URL with it
    presence.ts          The presence socket for an open session: who else has
                         it open, each person's live draft, and who sent each
                         prompt, plus the context the Text view reads it from
                         (ADR-0043)
    watchmode.ts         Per-session/per-device Watch mode (attach read-only).
                         A lens (acting as another user) defaults to watching
                         and keeps its choices under the target's own keys, so
                         driving THEIR `code` decides nothing about yours.
                         Toggling it RECONNECTS the terminal, because the mode
                         is the socket's: tmux holds a client read-only for as
                         long as it lives (TerminalNative.tsx, "taking control
                         means a new socket")
    workspace-tree.ts    PURE geometry for a Workspace: the n-ary tree of rows
                         and columns, and toRects(), which turns it into one
                         rectangle per tile. Splitting, moving, closing and
                         resizing are arithmetic here, over slots that never
                         move in the DOM (ADR-0027). It has not heard of corvu,
                         which is what keeps that dependency replaceable
    workspaces.ts        Per-BROWSER workspace geometry (tl:workspaces:v1):
                         workspace id → its split tree, and the session→workspace
                         index DERIVED from that one document rather than kept
                         beside it, since two keys can disagree. No membership —
                         that is the server's, because a kill must not drop it
                         and two tabs on one machine have to agree (ADR-0027)
    dock.logic.ts        PURE Ctrl+J dock decisions (shell naming, create→hide→
                         show, sidebar hiding, split clamp)
    dock.ts              Ctrl+J scratch-shell dock state (roamed via layout.dock)
    sidebar-width.logic.ts
                         PURE session-list width: the stops (200-560px), the
                         360px the session pane keeps, and the clamp both the
                         drag and the read go through
    sidebar-width.ts     Per-browser session-list width (tl:sidebar-w:v1), read
                         back capped to the window so a narrow one borrows the
                         width and a wide one gives it back
    text-column.logic.ts PURE Text view column width: 760px default, the
                         Settings presets, the 560px floor, and a drag that
                         reaches the room's edge meaning "full"
    text-column.ts       Per-browser Text view column width (tl:text-col-w:v1),
                         published by App.tsx as --tl-col-w
    collapse.ts          Per-browser group-collapse (tmux-collapsed-<user>)
    visits.ts            Per-browser seen/visit tracking (tl:session-visits:v1)
                         → the unseen-done predicate behind the tab-title (N✓)
                         badge and the favicon's green tick
    drafts.ts            Per-browser composer drafts (tl:session-drafts:v1): the
                         unsent text AND the attachments anchored in it,
                         pruned to the live session list the way visits.ts prunes
    sentPictures.ts      Per-browser messages with a picture sent from here
                         (tl:sent-pictures:v1), so Up gives back the picture
                         the transcript records as [Image #N]
    wake-send.ts         The composer's send at a session the idle sweep
                         suspended: resume it, then post with awaitReady so
                         the prompt waits for the resumed Claude's input line
    prompt-line.ts       Per-browser first-lines (tl:session-prompt-line:v1):
                         what a card reads between being created and Claude's
                         summary landing. Deliberately not stamped as @title —
                         the auto-title rule only fires while @title is unset,
                         so stamping it would freeze the placeholder in place
    prefs.ts             Roamed prefs (whole-doc GET/PUT /prefs, last-writer-wins)
    device-prefs.ts      Per-BROWSER state the roamed doc must not carry: the
                         gestures master kill (tl-gestures, read fresh on every
                         gesture) and the Clear-local-data wipe. It also names
                         the two keys nothing reads any more, and why they are
                         left in place rather than migrated: tl-terminal-
                         renderer (2026-09-05) and tl-flow-control
                         (2026-09-06)
    toast.ts             Toast stack + the slow-request health coordinator
    undo.ts              Per-TAB undo/redo stack for the structural actions
                         (tl:undo:v1 in sessionStorage, 25 deep). An entry is
                         plain JSON and its behaviour lives in a handler the
                         store that owns the action registers, so the stack
                         survives the reload a new build triggers and this file
                         imports nothing from lobby.ts. An entry is an inverse
                         OPERATION rather than a captured document: PUT /layout
                         carries no version, so re-PUTting a copy would erase
                         what another device did meanwhile. A refusal drops its
                         entry and hands back a sentence for the caller to toast
    undo.kill.ts         The inverses of a KILL and a CREATE, which are one
                         pair of operations read in both directions. A kill is
                         held for 8s (lobby.ts GRACE_MS) with the card dimmed in
                         place and nothing sent, so an undo inside the window
                         retracts the whole thing; past it the session comes back
                         from the record the DELETE answered with, without its
                         scrollback. That record lives in the store rather than
                         on the entry, because an entry is immutable JSON the
                         moment it is pushed, and a reloaded tab therefore has
                         none and refuses instead
    undo.layout.ts       The inverses of the LAYOUT actions, one per kind: a
                         session moved, the group sequence reordered, a project
                         created / renamed / deleted, and the session-order
                         mode. Each folds its inverse into the document as it is
                         NOW through the same pure transform the forward action
                         used, and each `check` is tolerant of the rest of the
                         document changing and strict about the slice its entry
                         touched. Registered from lobby.ts, which owns the
                         actions
    undo.titles.ts       The inverse of a RETITLE, including the clear that
                         hands a session back to its bare name. The one entry
                         that cannot promise an exact reversal: the tmux name
                         follows the title (ADR-0022) and a collision suffixes
                         it, so the title comes back exactly and the name is
                         the server's to decide. Finds its session by tmux id,
                         then by name, then by birth name, and refuses when the
                         title has moved under it
    undo.local.ts        The inverses of the two per-browser toggles a person
                         changes on purpose: a group collapsed, and watch mode
                         switched. Both carry BOTH ends of their switch, since
                         watch mode has three states and "nobody has said" does
                         not derive from the other two. Not mark-seen, which
                         nothing chooses, and there is no pin feature to cover
    undo.workspace.ts    The inverse of every structural change to a Workspace
                         — a tile added, closed, dragged elsewhere, a divider
                         moved — as ONE kind, because all four write to both of
                         a workspace's stores in the same breath. The stored
                         tree holds INDICES and the names sit flat in `sessions`,
                         the only place carry() can rewrite them when a first
                         title renames a session (ADR-0022). Resizes coalesce
                         for 400 ms, or one divider drag fills all 25 slots
    gallery.logic.ts     PURE gallery sort / badge / step-back rules
    gallery.ts           Gallery store (re-fetches /clipboard/list on open)
    picture.ts           The Text view's one open picture, a module signal the
                         lightbox draws. Opening puts a phone's keyboard away by
                         blurring the field that had it, and closing gives that
                         field back and focuses nothing else
    preview.logic.ts     PURE file-type → renderer + transcript → file-path
    preview.ts           File-preview store (open file, raw|rendered, browse)
    skills.logic.ts      PURE skill-row rules: what a row says about itself
                         (own / from X / update / edited), what a peer's skill
                         offers (install / replace / nothing), and which sessions
                         may be restarted
    skills.tabs.ts       PURE Skills-panel shape: the tab strip (own, one per
                         other account, plugins, sessions), which tab survives an
                         inventory that no longer has it, the name/description
                         filter, and which empty state a list has earned
    skills.ts            Skill-manager store (lazy: the group asks on first
                         render, and every action reloads rather than patching
                         the list, so the verdicts stay the server's to compute)
    editor.logic.ts      PURE edit mode: ext → CodeMirror language, dirty/save
  components/
    App.tsx              Lobby shell (sidebar + selected SessionView + overlays)
    Sidebar.tsx          Identity, new-session row, groups, Shared-with-me
    ProjectGroup.tsx     One project group header + its cards (DnD, menu)
    SessionCard.tsx      One session row: dot, tool mark, timer, inline rename
    SessionsByIdentity.tsx  The card list, one card per session birth name, so
                         a rename relabels a card instead of rebuilding it
    StateDot.tsx         Claude state dot (running / awaiting / done)
    TerminalNative.tsx   THE terminal, and the only one since the iframe was
                         deleted (2026-09-05). Mounts xterm (a lazy import, so
                         it lands in its own immutable chunk), wires
                         terminal/attach.ts to it, and reports the ladder's phase
                         into the connection badge. Attaches, reconnects, types,
                         pastes through `term.paste`, reports the mouse, fits
                         through the guard, says why a keystroke was refused,
                         copies for the soft-key row, and takes the forwarded
                         soft-keyboard height off its own host
                         (`__tlKeyboardOffset`). WHAT WENT WITH THE PAGE and has
                         not been picked up: clickable web links, the held-input
                         decoration overlay, flow-control accounting, OSC 52
                         clipboard, live A−/A+ font resizing (the
                         `__tlPrefsLive` receiver — a change writes the pref and
                         the terminal keeps its size until it remounts), and the
                         lazy attach, which used to keep a hidden session from
                         resizing the real tmux window (terminal/fit.ts still
                         stops a 0x0 host from RESIZING it; nothing stops the
                         attach itself). Sixel is not on that list: it was
                         deprecated in the same change (ADR-0004), so it is
                         nobody's to port
    StatusDot.tsx        The connection badge (ADR-0016). Dot always, a word
                         only when something is wrong. One component in two
                         places, each SCOPED to the channels its surface can
                         honestly report — the session bar has all six, the
                         sidebar header the four a list screen can answer for.
                         Tapping it opens Settings → Network
    StatuslineChips.tsx  A Claude session's statusLine rows under the Text
                         view's box (spec 004): one soft chip per `|` part in
                         its own colour, a row with no `|` as one muted line
    MachineCard.tsx      The whole box at the top of the Text view's right
                         margin (spec 004): CPU, memory, disk and Disk I/O from
                         tmux-api /machine every 5 s while shown; dims on a
                         failed read; a click opens Settings → Network
    ToolIcon.tsx         Which command the session runs (tmux-api `tool`)
    SpendFigure.tsx      What the ATTACHED session has consumed, in the desktop
                         sidebar's footer: today's dollars for Claude
                         Code, the tighter of the two limits for Codex, nothing
                         for a shell. Follows the same `tool` the card's mark
                         does, reads GET /agent-spend on the sidebar's own
                         session-poll tick with a 30s floor between reads, and
                         opens Settings → Agent spend when tapped
    NewSessionComposer.tsx
                         The new-session composer: a hero line, the live
                         composer's box at full size with the model button
                         in it (Model and Effort, each with a Default), and a
                         strip under the box with the project on the left and
                         the command on the right, each opening its list as a
                         popover or a bottom sheet. What you type becomes the
                         session's first prompt; the name is a minted id and
                         the title is Claude's own summary of the conversation.
                         Choosing `shell` turns the box into "Name this
                         shell…", hides the + and drops the model button,
                         since a shell has no prompt
    OrderMenu.tsx        The header's ordering picker (manual / created / active)
    menu.ts              The ⋯ popup: poll hold + Escape/outside-press dismiss
    menu.logic.ts        PURE placement for a fixed ⋯ popup: which side of the
                         row it opens on, where its left edge lands, how tall it
                         may grow. jsdom does no layout, so this is the only
                         place the decision can be tested
    overlay.ts           A backdrop's press-to-dismiss, on the node rather than
                         as a handler, since the surface is not a control; a
                         float's close on a press outside it or on Escape
                         (`dismissFloat`); the arrow keys through a float's rows
    lobby.logic.ts       PURE sidebar derivation + layout transforms (unit-tested)
    inbox.logic.ts       PURE inbox panel words: a message's trust header, the
                         sessions a message can be passed to, the ?inbox= link
    phone-row.logic.ts   PURE words of the phone's two-line session row: the
                         right-hand chip, the second line, and what the list's
                         search box matches (titles, tmux names, projects)
    WorkspaceCanvas.tsx  The dividers of a Workspace and nothing else: nested
                         @corvu/resizable nodes with no session content in them,
                         transparent, stacked above the terminals, handing the
                         caller one rect per tile. Corvu is used off-label
                         because every split-pane library wants to own the panes
                         and reparenting one costs a 779 ms terminal rebuild
    TileHeader.tsx       The ~24px a tile wears: title, state dot, watch marker,
                         close. Four things, and no fifth — a workspace pays for
                         this strip once per tile, in rows taken off four live
                         terminals, so the context meter and the spend figure
                         stay on the session bar, which follows focus
    SessionView.tsx      The per-session two-view surface (text | terminal),
                         and the T3 header over both: title, "project · state"
                         subtitle, one group with the view icon and "…"
    header.logic.ts      PURE header subtitle: the state word and dot, the
                         project and any background work
    TextView.tsx         Text mode in one centred 760px column: the
                         timeline, the Latest band above the bottom slot,
                         and the slot itself, which holds the composer or,
                         while Claude waits, the question, permission or
                         plan card in its place. It holds each answer in
                         flight and, for a plan, the
                         20 s the row reads "Approving…" or "Clearing
                         context…" before the transcript records the result
    AgentPanel.tsx       The agent panel beside the timeline: the session's
                         agents and workflow runs, what each is doing now, in
                         the reading column's right margin, or a strip above
                         the timeline when the view is narrow. Elapsed and fade
                         tick by direct DOM write
    agents.logic.ts      PURE panel derivation: when it shows, row order and
                         nesting, workflow phases, the tally, the formatting
    AgentTranscript.tsx  The drill-in: one agent's own transcript in the
                         session timeline's place, with a header naming the
                         agent and a way back to the session. The composer
                         messages the agent while it is open, and a sent
                         message waits here dimmed until the agent reads it
    steer.logic.ts       PURE steering: the read-only note for an agent the
                         composer cannot message, and the waiting bubbles a
                         sent message draws until the agent's transcript
                         shows it
    canonicalize.ts      Tool call → canonical item (ported from T3, MIT)
    rows.tsx             One view per canonical item (diff, output, todo, …).
                         A plan row's header is its outcome; once answered its
                         body folds to the first line behind "Show plan", and
                         while the plan card is docked a pending row shrinks
                         to one line pointing at it. WorkingRowView draws the
                         open turn's live row for the drill-in only, whose
                         transcript has no work groups. WorkGroupRowView draws
                         a run of tool calls as one bordered row with its
                         pictures under it. ContinuationRowView draws
                         the "Context cleared" rule, the approved plan and any
                         feedback in place of the message the CLI wrote
    timeline.logic.ts    PURE transcript→rows derivation (unit-tested, no DOM).
                         Gives each ExitPlanMode row its outcome: approved
                         (with the mode the next mode record names), sent back
                         with feedback, rejected, or not answered once the turn
                         settles or a newer plan arrives. A Write or Edit of
                         the plan file landing after the call is replayed onto
                         the row, and an Edit it cannot replay marks it stale.
                         The user event sessionio tags `auto-continuation`
                         becomes a ContinuationRow in the user row's slot.
                         shownPlanOutcome lays this client's answer in flight
                         over the transcript's, and planFromPane is the checked
                         read of a plan reading, refused whole if malformed
    plan.logic.ts        PURE when the plan-approval card docks: the pane's
                         plan reading against the newest ExitPlanMode call.
                         Also what the card says after a reply, and the
                         card's words as one line of feedback
    MessagesTimeline.tsx Rows-as-data renderer (fold / tool / question / …),
                         with Claude's queued prompts drawn after the last row
                         as dashed ghost bubbles. What the open turn is doing
                         shows on the live work group at the end, not on a
                         row of its own
    message-time.logic.ts
                         PURE: when a message was sent, as a chat app says it
                         under the bubble ("14:05", "Yesterday 14:05", "Mon
                         14:05", "12 Oct 14:05")
    QueuedGhost.tsx      One queued prompt's ghost row, and cancelling it: a
                         sideways swipe, a press and hold that offers Cancel,
                         or a × with a mouse. session-events drops the prompt
                         it holds behind the turn
    Markdown.tsx         solid-markdown + remark-gfm + rehype-sanitize, plus a
                         rehype pass that draws a picture Claude names by its
                         absolute path (plain, in backticks, or as a link's
                         target) under the block naming it, and links a document
                         it names. Fenced code is skipped
    Attachment.tsx       One attachment as the chat draws it: a picture that
                         opens the lightbox, a document chip, or the path when
                         nothing can serve it. Picture, the button every picture
                         in the view is drawn as, bubble-size or a tool row's
                         thumbnail. MessageSegments substitutes in place,
                         terminal pastes included
    PictureLightbox.tsx  The Text view's lightbox, mounted once in App: every
                         picture in a bubble, in Claude's prose or on a tool row
                         opens it full size, stepping through the pictures of
                         its timeline. Escape closes it and goes no further
    LightboxNav.tsx      Both lightboxes' arrows, the ← and → keys (stepKey)
                         and the "2/5" count. Stops at either end
    ZoomImage.tsx        Every full-size picture (both lightboxes, the
                         composer's, the file preview): pinch, wheel and double
                         tap zoom the picture through @panzoom/panzoom, never
                         the page. A single tap closes, after the double-tap
                         window and only at fit
    zoom.logic.ts        PURE tap / double tap / neither, from pointer presses
    Mermaid.tsx          Lazy mermaid render (dynamic import; folds into 1 file)
    Composer.tsx         The LIVE session's composer, after the T3 pass: a
                         50px pill on a phone at rest, a box when focused and
                         always on a desktop, with +, the one model button and
                         the round button (Send, Stop, or a Send that queues).
                         A danger border in Bypass or No ask, and background
                         work as a quiet note beside the model button.
                         While a card is up the composer is hidden but stays
                         mounted, so its draft and attachments come back, and
                         the model button is held; the text view refuses a send
                         that still reaches it (TextView `send`)
    ModelSheet.tsx       The live composer's one model button ("✳ Opus 5.5 ⌄",
                         a red shield in Bypass and No ask) and the sheet it
                         opens: a 360px popover on a desktop, a bottom sheet
                         with a coarse pointer. Model rows with their slugs,
                         Effort with the levels this model offers, the six
                         modes (the danger two under a rule, No ask held
                         unless the session is in it), and a quiet "Context N%
                         used" line. Every row is held while a dialog is on
                         the pane or another device drives. The new-session
                         box carries it too (`offerDefault`): Model and Effort
                         only, Default first in both, and a phone's sheet stays
                         up after a pick. Its BottomSheet also holds the
                         new-session strip's project and command lists
    PlusMenu.tsx         What the composer's + opens: Photo library, Camera,
                         File, Commands (/). `@` is typed only. The rows only
                         report the press; the inputs and the caret stay in
                         PromptField
    PromptField.tsx      The writing surface both composers share, as a pill:
                         + first, Send last. Multi-line with Enter to send and
                         Shift+Enter for a newline, `/` and `@` completion,
                         attachments as inline chips (an image is drawn as the
                         picture, and opens full size when pressed), the unsent
                         draft, ↑ history, and the mobile input attributes that
                         restore QuickType and swipe typing
    context.logic.ts     PURE reading of the context line: the last settled
                         turn's usage over the model's measured window (the
                         CLI status line's own sum), or a newer `/context`
                         reading, with its staleness in settled turns and the
                         line's hover words. Nothing runs the command, and a
                         model with no known window and no reading has no line
    reveal.logic.ts      PURE: how far a card's scroll box moves to show its
                         own field row whole, Send included, when the phone's
                         keyboard shrinks it
    QuestionCard.tsx     The question card, in the composer's place while
                         Claude waits, after T3 Code's question panel
                         (ADR-0034): one question at a time with an i/N
                         counter, a single-select pick that moves on by
                         itself, a multi-select that toggles, keys 1-9 from
                         inside the Text view, a head that folds the card,
                         option previews, and a last row, "Type your own
                         answer", that opens into a field with its own Send
                         (Chat about this hands Claude its words). The whole
                         call goes out in one
                         request once every question has an answer, to the
                         hook holding it; with no hold it points at the
                         Terminal
    OwnAnswer.tsx        A card's "Type your own answer" row: muted, a pen in
                         the keycap, and a tap turns it into a field with its
                         own round Send
    CardHead.tsx         The head row the three cards share: the awaiting dot,
                         what Claude waits on, quiet links on the right, and
                         Take control on a watching device
    question.logic.ts    PURE drafts for the question card (T3's rules) and the
                         held question read off the stream (`held` meta)
    PlanCard.tsx         The card for Claude Code's plan approval, in the
                         composer's place: the plan from the transcript as
                         markdown, clamped behind "Read the full plan", and
                         the approve rows as the pane draws them. It renders
                         the answer in flight and the last reply's notice,
                         which its caller holds. Its last row, "Tell Claude
                         what to change", is the card's own field for the
                         feedback row, with "Approve with this feedback"
                         beside it while it holds text. No digit shortcuts,
                         no raw keypad and no Reject button, since a stray 1
                         would clear context
    PermissionCard.tsx   The card for Claude Code's tool permission prompt,
                         in the composer's place, read off the pane: what the
                         tool will do and its rows as drawn. A tap, or the
                         row's digit from inside the Text view, presses the
                         row's number, once per prompt
    permission.logic.ts  PURE what the permission card's well shows: the
                         waiting call the prompt names, read from the
                         transcript (an Edit's changed lines, a Bash command
                         and its description), or null for the pane's lines
    find.logic.ts        PURE hit labelling + how far back a jump may reach
    FindInSession.tsx    Find-in-session overlay. The search runs on the SERVER
                         over the whole transcript — the window here is 20 turns
                         — and a hit jumps by loading earlier turns until its
                         row exists (Alt+Shift+F, or the bar menu on a phone)
    PermissionPanel.tsx  INERT. Approve/Deny UI kept for a future gated
                         re-enable; its server side was removed in 575d4f5, so
                         Composer still mounts it but it always renders nothing
                         — no `permission_request` can arrive (header comment)
    Gallery.tsx          Session image-gallery overlay + shared lightbox
    FilePreview.tsx      File-preview overlay (markdown/HTML/image/code/binary)
    BrowserCard.tsx      The Browser card: one per Browsing run in the Text
                         view, live while the run is current, then the last
                         frame it held, and "Open browser"
    BrowserPopups.tsx    What a headless frame leaves out, drawn by the panel:
                         a select's option list, a page dialog, and the
                         file-chooser notice
    BrowserPanel.tsx     The Browser panel: the session's browser beside its
                         chat or terminal (full screen on a phone), with tabs,
                         an address bar, Stop, and Take control / Hand back
    browser.logic.ts     PURE Browsing runs off the derived rows, where each
                         card sits, what its header says, a press on the scaled
                         page in page pixels, and when frames may flow
    CodeView.tsx         Read-only highlighted code (lazy highlight.js)
    CodeEditor.tsx       CodeMirror 6 host (uncontrolled; onChange/onSave)
    codemirror-view.ts   The lazy-imported EditorView factory
    CommandPalette.tsx   Command-palette overlay (view over PaletteController)
    ShortcutsHelp.tsx    Keyboard-shortcuts help overlay
    RestorePicker.tsx    Restore overlay: pick a session snapshot, see what it
                         would recreate, choose which rows to bring back
    T3Pane.tsx           The T3 mode: one iframe for the tab on the selected
                         T3 thread's deep link, its bar (Open in new tab,
                         Open in T3 app, Share link), and "T3 is not
                         answering" with Retry while the frame did not load
                         or the lobby's poll of T3 is stale (specs/002-t3-mode)
    t3pane.logic.ts      PURE T3 pane rules: which thread the selection
                         shows, whether the lobby may frame it (owner only),
                         the frame's permissions, and a failed open's cause
    ShareDialog.tsx      Share… on your own session's ⋯ menu: its public links
                         (mode, expiry, note, live visitors, Revoke) and a form
                         for a new one, whose URL is shown once. Its link rows
                         and poll are shared with Settings → Public links
    links.logic.ts       PURE public-link rules: who is offered Share…, which
                         lifetimes a mode allows, expiry and visitor wording,
                         the /s/#token URL
    SharePeople.tsx      The Share dialog's People half: who may open this
                         session, Watch or Drive, invite, remove, and the link
                         that opens it for them (ADR-0043)
    copy-text.ts         Copy to the clipboard, falling back to selecting the
                         field, for the Share dialog's two URLs
    presence.logic.ts    PURE presence rules: the others present, the bar's
                         "emo here", typing versus a resting draft, and which
                         message each sender record labels
    DraftPeeks.tsx       What the others on a shared session are typing, live,
                         above the composer
    SettingsPanel.tsx    Settings overlay: the shell only — the category
                         rail, which page is showing, and the dialog contract
                         (aria-modal, a wrapping Tab trap, Escape, focus back
                         to the opener). Every page is a file under settings/
    settings/
      rail.ts            The rail's model: which pages exist, in what order,
                         which of them start a group, and which page a
                         remembered id resolves to (an admin-only entry read
                         back by a non-admin falls to the first)
      stepper.ts         − / value / + arithmetic for the three text controls:
                         step-index maths so 0.05 steps do not drift, and an
                         off-grid value moves to the next grid point
      RightNow.tsx       The connection panel (ADR-0016), rendered as the
                         Network page's first group: a verdict sentence, one row
                         per channel with its state, what it dropped since this
                         page loaded and the last check's timing, Run check, and
                         a repair on any row that has one. Nothing here
                         reconnects anything on its own
      controls.tsx       The row grammar every page is built from — Row (label
                         left, control right, ⓘ that expands in place, a
                         "this device" chip on what does not roam), Toggle,
                         Stepper, Segmented, Readout, Group
      pages/
        AppearancePage.tsx    The nine themes as swatch cards painting their own
                              colours; "System" follows the OS live
        TerminalPage.tsx      Font size, line height, letter spacing, bold
                              weight, cursor, scrolling, link copy chip. Every
                              row roams, so nothing here wears the "this
                              device" chip: the Flow control row went on
                              2026-09-06 with the group that held it
        SessionsPage.tsx      New-session command, session-list last-active time
        KeyboardPage.tsx      The app-shortcut layer's opt-out, and the four
                              chords that outlive it
        NotificationsPage.tsx The two roamed toggles, this device's permission /
                              subscription / bell readouts, and the two tests
        NetworkPage.tsx       The Full/Auto/Light link pin and which network you
                              are on, then "Data used" — this device's wire
                              bytes by period, by named network, by feature
        PrivacyPage.tsx       Send diagnostics, and Clear local data with the
                              roamed-settings opt-in
        AgentSpendPage.tsx    What Claude Code and Codex have consumed over a
                              period: Claude's spend, its windows when the seat
                              reports any, Codex's 5-hour and weekly limits,
                              plan and credits, and the session rows under each.
                              A section is drawn only when the server sent it
        ActAsPage.tsx         The admin act-as picker; renders for an admin only
        LinksPage.tsx         Every live public link you own across sessions,
                              with expiry, visitor count and Revoke. Absent in a
                              lens tab
        SkillsPage.tsx        The Skills surface (docs/adr/0011), a rail page
                              since 2026-08-30: a tab per list — this account's
                              skills, each other account's with a same/differs
                              verdict, the marketplace plugins, the live
                              sessions — a name/description filter, and the
                              install / replace-with-backup / disable / remove /
                              update / restart actions, plus the two permanent
                              ones — Delete (the skill and every backup of it)
                              and Uninstall (a plugin and its files). Every
                              action is ON the row for both lists; expanding one
                              shows that skill's SKILL.md — your own in an
                              editor that writes it back, a peer's read-only.
                              Also the owner/repo field: one read-only look
                              decides whether a repo offers skills, a plugin
                              marketplace or both, then the ecosystem's own
                              installer runs as you (docs/adr/0012). It was a
                              group inside the old 420px Settings column,
                              outgrew it into its own overlay in August 2026,
                              and came back as a rail page with the room that
                              overlay was for
    SoftKeys.tsx         Mobile soft-key toolbar (coarse-pointer only). ONE
                         row since 2026-09-06: Tab, Esc, the four arrows, Copy,
                         Paste, and a pinned keyboard-dismiss. The ⋯ overflow
                         tier, ⇧Tab and the soft Ctrl/Alt went with it, on 28
                         days of terminal.softkey telemetry — the glyph keys had
                         no taps at all and Ctrl could not reach a letter
    Dock.tsx             The Ctrl+J scratch shell in a resizable bottom panel
    SidebarGrip.tsx      The seam between the list and the session, dragged with
                         a pointer or the arrow keys; double-click resets
    ColumnGrip.tsx       Either edge of the live composer: drags the Text view's
                         column wider or narrower; double-click resets to 760px
    BellIcon.tsx         Header notification-bell glyph (on/off)
    InboxPanel.tsx       The sidebar's bell with the unread message count, and
                         the panel it opens: the push switch, conversations
                         unread first, one conversation with its trust headers,
                         a reply box and "Pass to session"
    stream-body.ts       The context a streaming row reads its words through,
                         so a growing reply re-renders its own row and never
                         re-derives the timeline
    Sparkline.tsx        One polyline over a series of numbers, drawn as inline
                         SVG because this project carries no charting library.
                         Draws the hour of machine stall under Settings →
                         Network → Right now (ADR-0028), and survives the short
                         series a service restart leaves behind. Also carries
                         the words around the chart — the two ends of the time
                         axis and a swatch naming the threshold rule — as HTML
                         rather than svg text, because preserveAspectRatio
                         "none" would smear anything inside the viewBox
    Icons.tsx            Chrome icons as inline Lucide SVG (image, camera,
                         clipboard, file-text, rotate-cw) and the composer's
                         own small glyphs (+, the send arrow, the shield, the
                         context ring). Never emoji
    Toaster.tsx          Top-right toast stack
  keybindings/
    chords.logic.ts      PURE layout-proof chord parse/match
    bindings.logic.ts    PURE binding table + resolve/normalize
    engine.ts            One capture-phase keydown + Alt-hold tracker + storage
    commands.ts          The lobby command dispatcher — the palette, the
                         Shortcuts sheet and the engine's own keydown all land
                         here
    navigation.logic.ts  PURE Alt+1..9/0 attach-Nth + next/prev/next-awaiting
    palette.logic.ts     PURE palette ranking / filtering / recents-first
    palette-controller.ts Reactive palette state (open, query, selection)
    refocus.ts           Hand the keyboard back to the terminal when a lobby
                         overlay closes (window.__tlFocusTerminal)
    editing.ts           Is the keyboard inside something that types? The one
                         chord that has to yield to a field is Cmd+Z
  notify/
    transitions.ts       PURE poll→poll state edges that deserve a notification
    fire.ts              Show ONE foreground OS notification per session edge
    title.ts             Tab-title state badge
    favicon.ts           Canvas-rendered favicon badge
    appbadge.ts          PWA icon badge — how many sessions are waiting, plus
                         unread agent messages
    attention.ts         Bell / output-while-hidden latches from the terminal
    focus.ts             PURE: which session THIS device is showing, and when to
                         say so again — the report that lets the server withhold
                         a push about the session already on your screen
    opt-in.ts            Per-browser notification opt-in flag
    notifications.ts     Wires the above + push into the running app
  pwa/
    register.ts          Registers /sw.js + the notification-tap handoff
    tap.ts               PURE: which pending notification a launch belongs to,
                         and the reason the journal is told
    last-session.ts      PURE: the session an installed-app launch reopens on,
                         and the device-local marker that remembers it
    push.ts              Web Push subscribe/heal (best-effort)
    vapid.ts             VAPID base64url → Uint8Array
  dnd/
    sidebar.ts           Drag and drop for the sidebar, over
                         @formkit/drag-and-drop: each group's card list and the
                         sequence of groups are registered as sortables, a mouse
                         gets native drag events and a finger a synthetic
                         pointer drag, and the store is written once when the
                         pointer comes up. Also the reason clipboard/attach.ts
                         asks before claiming a dragover — its window-level
                         `dropEffect = "copy"` was refusing every card drop
    anchor.ts            PURE: the neighbour a dropped card is placed against,
                         and where a dragged group lands in the raw sequence
    tiles.ts             Dropping a session INTO a tile, and dragging one back
                         out. @formkit/drag-and-drop has no positional API — a
                         parent is an Array<T> through getValues/setValues — so
                         it contributes the pointer, the long press and the
                         touch path, and the third/middle/outside hit test and
                         the drop preview are here. previewBox is pinned to
                         toRects by test: a shadow that is not where the tile
                         lands is a promise the drop breaks
  mobile/
    pointer.ts           Coarse-pointer gate for every mobile affordance
    keybytes.ts          Pre-baked terminal byte sequences for the soft keys
    softmods.ts          PURE one-shot/latched soft Ctrl+Alt machine. No live
                         caller since the key row dropped Ctrl/Alt; terminal/
                         keys.ts reduces through it and is where wiring it to
                         the system keyboard would land
    compose.ts           PURE bracketed-paste + trailing-submit split
    softkeys-reserve.ts  body.has-soft-keys, the height both views reserve for
                         the toolbar and the keyboard. Installed once per APP:
                         SessionView is mounted once per kept session, so a
                         writer there let the first session closed take the
                         reservation from every other one
    viewport.ts          visualViewport → CSS var so the keyboard can't cover
    reveal.ts            Re-scrolls the focused field into view once the
                         keyboard STOPS moving. The browser's own attempt runs
                         against the geometry from before it opened, which is
                         how a project's new-session box ended up under it
    textzoom.ts          Pinch to size the TEXT view, the way it sizes the
                         terminal. Both recognizers ported from the page —
                         Chromium measures the two-finger span itself, WebKit
                         gets the ratio from GestureEvent — so one gesture, the
                         same 7%-per-step arithmetic, in both views. It scales
                         FONT SIZES: every font-size in app.css multiplies by
                         --tl-text-scale, set on .tl-textview, so transcript,
                         answer card and composer move together. Also holds the
                         one device-local text size every text view reads,
                         which the session bar's A−/A+ step on a desktop
    swipe.ts             PURE swipe classification + the session-switch gesture
  clipboard/
    paste-into-terminal.ts  Clipboard -> terminal, READ IN THE LOBBY (the frame
                         has no focus, so it cannot read it) — text via tl-paste,
                         images via the shared upload intake
    paste.ts             PURE paste image-vs-text discrimination
    drop.ts              PURE drag-payload detection
    upload.ts            clipboard-upload client + field routing
    attach.ts            The DOM glue (window listeners + drop overlay)
    attach-files.ts      Upload files into a session's store and hand back the
                         chips. Shared by the two composers, which do it at
                         different moments: the live one when a file is picked,
                         the new-session one after the create, because until
                         then there is no session to own the file
    browser-clipboard.ts The session browser's copy and paste: a copy's write
                         starts inside the gesture with a ClipboardItem whose
                         text the host has yet to send, then writeText
  deploy/
    healer.logic.ts      PURE self-update kernel (ADR-0007)
    healer.ts            Its controller: poll own served bytes, TOP-owned reload
    intake.ts            Holds a reload off while a file is dragged in or uploads
  telemetry/track.ts     Batched usage events → tmux-api /telemetry (ADR-0006)
  telemetry/blank.ts     Reports a Text view left on screen with no rows (text.blank)
  telemetry/stale.ts     Reports a Text view whose stream stopped delivering (text.stale)
  telemetry/switchrecord.ts  What Text showed at a switch to Terminal, then the visit (ADR-0050)
  telemetry/device.ts    Per-installation id stamped on every event, mirrored to IndexedDB for sw.js
  telemetry/diag.ts      Typed seam onto the shared frontend/diag.js core (ADR-0008)
  telemetry/analytics.ts Rybbit pageviews and replay on the production host, Person from /whoami (ADR-0048)
  theme/theme.css        The 9-theme CSS-var token layer (ported verbatim)
  theme/theme.ts         Live theme switch + xterm ITheme derivation
public/                  sw.js (push-only — a fetch listener is FORBIDDEN),
                         manifest.webmanifest, three icons
test/                    logic, store, sidebar render, SSE client, event-parse,
  integration/             + a REAL session-events SSE integration test
```

The T3 pass (0.80.0, `docs/plans/2026-09-27-text-view-t3-pass.md`) retired
the Quiet line's composer pieces, and their jobs moved:

| Retired | Where its job went |
|---|---|
| `StatusLine.tsx`, `statusline.logic.ts` | What the turn is doing: the live work group at the end of the timeline (`WorkGroupRowView` in `rows.tsx`, `liveGroupState` in `timeline.logic.ts`). Stop: the composer's round button. Watching: the composer's pill. |
| `Dial.tsx`, `ModePanel.tsx`, `ModelPanel.tsx`, `ContextPanel.tsx` | `ModelSheet.tsx`, and in the new-session composer its strip. |
| `PlusTray.tsx` | `PlusMenu.tsx`. |
| `ViewSwitch.tsx` | One view icon in the header's icon group (`SessionView.tsx`). |

## Wire contract

`src/types/events.ts` mirrors the Go `Event` struct in
`sessionio/event.go` field-for-field (`id, kind, session, turnId, body,
tool, toolId, reqId, isError, at`) and the 11 `kind` discriminators. The renderer
only ever sees this normalized shape, never raw transcript JSONL.

## Lobby sidebar (pillar #2)

The sidebar is a pure view over the lobby store (`store/lobby.ts`), which polls
`/api/sessions` + `/api/layout` (5s), derives the render model (`lobby.logic.ts`),
and pushes every mutation back as a whole-document `PUT /api/layout` (optimistic,
with a 4s grace window so a stale poll can't revert an in-flight change):

- session list with Claude **state dots** (running pulses / awaiting glows / done
  dims-or-rings-while-unseen), a live working timer for running sessions;
- **project grouping + Ungrouped** at its movable slot (hides while empty);
- **session CRUD** — create (optimistic + dup guard), rename (inline, POST
  `/api/sessions/{n}/rename`, 409/404 handled), kill (DELETE, held `GRACE_MS`
  behind a dimmed card and nothing asked), move-to (menu);
- **drag-reorder** session cards (across groups) and group headers (HTML5 DnD),
  plus menu move-up/down; per-browser **collapse**; **Restore** (POST `/restore`);
- read-only **Shared-with-me** section for foreign sessions.

## Beyond the two views

All of the following ship in the deployed build:

- **Keyboard** — a layout-proof chord engine with one capture-phase listener:
  Alt-hold paints numbered chips, `Alt+1…9/0` attaches the Nth session,
  `Alt+Shift+]`/`[` step forward/back, `Alt+Shift+Enter` jumps to the next
  awaiting one, `Alt+Shift+S` collapses the sidebar, `Cmd/Ctrl-J` swaps view,
  `Cmd/Ctrl+Z` and its shifted form undo and redo (which is why the terminal no
  longer sees `Ctrl+Z`, ADR-0025).
  The shortcuts help opens on a bare `/` in the lobby, or `Alt+/` from anywhere
  including inside the terminal, which is in this document and so its keydowns
  reach the one window listener. Bindings are user-overridable and persisted
  per-browser (`tl:keybindings:v1`).
- **Command palette** — `Ctrl+Shift+K`; type to filter sessions, `>` switches to
  action mode. The action list is selection-dependent.
- **Undo** — one stack per browser tab (`tl:undo:v1` in `sessionStorage`, 25
  deep) over the structural actions: kill, create, retitle, move, reorder, the
  three project verbs, the order mode, collapse and the watch choice. Each entry
  is an inverse OPERATION rather than a saved document, because `PUT /layout`
  has no version to check, and an entry whose precondition no longer holds
  refuses with a toast instead of overwriting. A kill is held for `GRACE_MS`
  behind a dimmed card carrying a `↺`; past that window undo resurrects from the
  snapshot the DELETE handed back. Off in a lens tab.
  See `docs/adr/0025-undo-takes-ctrl-z-and-a-kill-waits.md`.
- **Gallery** — the 🖼 overlay lists the session's stored images from
  `/clipboard/list` (newest-first, `show-image` badged), with a shared lightbox;
  Escape steps lightbox → grid → closed.
- **Images in** — paste, drag-and-drop and upload to clipboard-upload, which
  hands back the server path typed into the pty.
- **Pictures in the Text view** — a picture Claude names by its absolute path
  (plain, in backticks, `![](…)` or `[x](…)`) is drawn under the text naming it,
  a picture pasted into the terminal is drawn where its `[Image #N]` stood, and
  a Read of an image or a browser screenshot shows a 76px thumbnail under its
  work group, folded or open. Every one opens one shared lightbox, and one that cannot be read stays
  text. Files come from file-api's picture route, which reads any path the user
  can read; a transcript's own image blocks come back from session-events by
  index.
- **File preview + editor** (pillar #6) — an overlay over file-api: browse a
  directory, open a file by path or from the transcript-derived recents, render
  markdown (Markdown+Mermaid), HTML (sandboxed `srcdoc`), images, or
  syntax-highlighted code, and edit-and-save in CodeMirror 6.
- **Notifications** — tab-title, favicon and **app-icon** badges, attention
  latches from the terminal, foreground OS notifications on state edges,
  and background **Web Push** via `/sw.js` + `/api/sessions/push/*` when the
  browser and the server's VAPID key allow it. A tap routes to the session that
  called (ADR-0014).
- **Mobile** — a coarse-pointer soft-key row (raw byte sequences a phone
  keyboard cannot produce: Tab, Esc, the arrows) with Copy, Paste and a
  keyboard-dismiss, and visualViewport plumbing so the soft keyboard cannot
  cover the composer.
- **Settings** — one overlay, navigated by a category rail with a single page
  showing: Appearance, Terminal, Sessions, Keyboard, Notifications, Network,
  Privacy, then Skills and Public links (not in a lens tab), then Act as user
  for an admin. ↑↓ walk the rail, Enter
  steps into the page, and it reopens where you left it (`tl:settings:page`,
  per device). Each row is label-left/control-right; explanations sit behind a
  ⓘ that expands in place, except the three that describe a consequence
  (acting as another user, clearing local data, what diagnostics send). A
  `this device` chip marks what does not roam — everything unmarked rides
  `/prefs`. Notable rows: the nine themes as swatch cards painting their own
  colours (per-device), terminal font size (roamed + dual-written for the ttyd
  page), the session-list last-active time (`sidebar.showLastActive`, roamed,
  **off by default** — it hides the relative "5m ago", never a running
  session's live working timer), and the new-session command. **Network**
  carries **Data used** — what the lobby cost THIS browser profile in bytes
  that crossed the link, for today, the last 7 days and the last two calendar
  months, split into five feature buckets and by named network, with the
  Full/Auto/Light experience pin for this device. Counting continues while
  "Send diagnostics" is off: that toggle governs sending, and the counter never
  leaves the browser (docs/adr/0008).
- **Skills** (docs/adr/0011) — a page on that rail, reachable in one click from
  its own header button, which opens Settings straight onto it. A tab per list
  with a count — this account's skills, each other account's with a
  same/differs verdict, the marketplace plugins, the live sessions — a
  name/description filter, and install / replace-with-backup / disable /
  remove / update / restart on the row itself.
- **Self-update** (ADR-0007) — the page polls its own served bytes and reloads
  itself when the asset id changes, deferring while a terminal is attached until
  the next resume. ONE document, ONE id: the terminal used to be a second page
  with a stamp of its own, and checked itself on every reconnect.
- **Telemetry** (ADR-0006) — batched usage events POSTed to tmux-api's
  `/telemetry` intake, which owns attribution; the browser never says who it is.

## Not built yet

- **Virtualization** of the timeline, and the auto-fallback engine that would
  switch views on its own when the transcript stream is unavailable.
- **Global projects / sharing (Category 3 advanced):** grouping here is driven by
  the per-user `/api/layout` (create/move at the layout level). The multi-user
  global project store (member management, attach-mode, co-ownership, minting a
  global project on create) and the dir-picker create-project modal are not yet
  wired — a follow-up on top of this sidebar.
- Roadmap pillars **#3** (app shell) and **#5** (cluster-native deploy).
