/**
 * Runtime config. Two backends sit behind the same-origin ingress in production:
 *
 *   - session-events — the normalized event stream + prompt/cancel control
 *     channel, served at the ROOT paths /events, /prompt, /cancel (see
 *     session-events/main.go). Its web-mediated PERMISSION broker was removed
 *     in 575d4f5, and the URL builder that fed it went on 2026-09-06 — the
 *     reasoning it carried now lives in PermissionPanel.tsx, which is the rest
 *     of the client half.
 *   - tmux-api — the lobby data API (sessions, layout, whoami, projects …),
 *     reached under the /api/sessions/* prefix (the PROD ingress is
 *     `PathPrefix /api/sessions/` → tmux-api, stripping the whole prefix so
 *     tmux-api sees /whoami, /sessions, /layout, … at its root; this matches the
 *     vanilla frontend/index.html verbatim). The vite dev proxy reproduces both
 *     mappings for local dev (vite.config.ts).
 *
 * `?api=<base>` overrides the origin for BOTH surfaces so a laptop can point at a
 * remote devvm; default is "" (same-origin).
 */

import { effectiveTier, openWindowTurns } from "../diagnostics/connection";
function readApiBase(): string {
  if (typeof window === "undefined") return "";
  try {
    const q = new URLSearchParams(window.location.search).get("api");
    if (q) return q.replace(/\/$/, "");
  } catch {
    /* no URL / no search */
  }
  return "";
}

export const API_BASE = readApiBase();

/**
 * `?as=<osUser>` — the admin act-as switch (docs/plans/2026-08-16-admin-act-as-
 * user-design.md). Present, a tab acts as that user throughout: sessions,
 * layout, projects, prefs, files and gallery all belong to them.
 *
 * A query parameter rather than a header because two of the surfaces it must
 * reach are not fetch() calls — file previews and gallery thumbnails are
 * <img src> — and a parameter is the only form all of them can carry. On the
 * URL rather than in memory so it survives a reload and stays visible in the
 * address bar; per tab, so one tab can be someone else while another stays you.
 *
 * The server decides whether it is allowed; this is only how the ask travels.
 * Push subscriptions deliberately do NOT carry it — pwa/push.ts spells its
 * paths out verbatim rather than going through apiUrl, which is what keeps
 * this browser from being enrolled as one of the target's devices.
 */
const ACT_AS_RE = /^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,31}$/;

/** Pure half of the reader, so it is testable without touching the location. */
export function readActAsFrom(search: string): string {
  try {
    const v = new URLSearchParams(search).get("as") ?? "";
    // Matches the server's own charset (authuser.userRe), including its refusal
    // of a leading dash. The server re-checks regardless; dropping it here just
    // keeps a hand-edited URL from putting junk on every request.
    return ACT_AS_RE.test(v) ? v : "";
  } catch {
    return "";
  }
}

function readActAs(): string {
  if (typeof window === "undefined") return "";
  return readActAsFrom(window.location.search);
}

export const ACT_AS = readActAs();

/** Append the act-as target to a backend URL. Inert when not switched. */
export function appendActAs(url: string, actAs: string): string {
  if (!actAs) return url;
  return url + (url.includes("?") ? "&" : "?") + "as=" + encodeURIComponent(actAs);
}

/**
 * Address a session someone else owns: session-events and tmux-api run every
 * route for a guest as that owner (ADR-0043). `owner` is undefined for your
 * own sessions, which leaves the URL as it was. Applied by the caller rather
 * than by each builder, since only the session's view knows whose it is.
 */
export function withOwner(url: string, owner: string | undefined): string {
  if (!owner) return url;
  return url + (url.includes("?") ? "&" : "?") + "owner=" + encodeURIComponent(owner);
}

/** Config-bound `appendActAs`, applied by every builder below. */
function withActAs(url: string): string {
  return appendActAs(url, ACT_AS);
}

/**
 * The tmux-api prefix. Every lobby data call built with `apiUrl` lives under it.
 * The PROD ingress routes `PathPrefix /api/sessions/` → tmux-api and STRIPS the
 * whole prefix, so tmux-api serves /whoami, /sessions, /layout, /prefs, … at its
 * root — exactly what the vanilla frontend/index.html calls.
 *
 * Two routes ride this prefix without going through `apiUrl`, both because they
 * must not carry `?as=`: Web Push, spelled out verbatim in pwa/push.ts, and the
 * telemetry intake, which has `telemetryUrl` below.
 */
export const TMUX_API_PREFIX = "/api/sessions";

/** Response header tmux-api stamps the caller's network id on, so "Data used"
 *  can attribute a window without a request of its own (tmux-api/netinfo.go). */
export const NET_HEADER = "X-TL-Net";

/**
 * The caller's OWN roamed prefs doc, with no `?as=` even while an admin acts as
 * someone: a setting about how the viewer reads, such as the Prompt source
 * colours (specs/004-prompt-source), is theirs and never the other account's.
 */
export const OWN_PREFS_URL = `${API_BASE}${TMUX_API_PREFIX}/prefs`;

/** SSE endpoint for a session's normalized event stream (session-events). */
export function eventsUrl(session: string, lastEventId: number, epoch = ""): string {
  const u = `${API_BASE}/events/${encodeURIComponent(session)}`;
  // The Go SSE handler reads Last-Event-ID (header) first, then ?lastEventId=.
  // EventSource's native header only survives within one instance; because we
  // recreate the source on every manual reconnect, we carry the cursor in the
  // query so a resumed connection replays only events with id > lastEventId.
  //
  // `rev=1` asks for the reverse open (2026-08-28): a state frame, then history
  // from the newest event backwards, bounded in bytes. It is explicit rather
  // than the default so that a server which has it and a browser which does not
  // — the deploy window, when session-events restarts and every client
  // reconnects on whatever bundle it still holds — keep the older contract
  // between them instead of showing an empty transcript.
  //
  // `turns=` rides along for the same reason, in the other direction: a server
  // that does not know `rev` ignores it and serves the older turn-counted
  // window, and this is where a slow tier still asks for a smaller one. A
  // server that DOES know `rev` bounds the open in bytes and has no use for it.
  //
  // `epoch=` names the log the held ids belong to. A server whose log is
  // another one (a restart rebuilt it) answers with the ready frame alone
  // instead of replaying a gap the client would render and then discard.
  const params: string[] = [];
  if (lastEventId > 0) params.push(`lastEventId=${lastEventId}`);
  if (lastEventId > 0 && epoch) params.push(`epoch=${encodeURIComponent(epoch)}`);
  params.push("rev=1");
  const turns = openWindowTurns(effectiveTier());
  if (turns !== 20) params.push(`turns=${turns}`);
  return withActAs(`${u}?${params.join("&")}`);
}

/** The presence socket for a session (session-events presence.go): who has
 *  it open and what each of them is typing. An http(s) URL; the caller turns
 *  it into ws(s). */
export function presenceUrl(session: string, owner: string | undefined): string {
  return withOwner(withActAs(`${API_BASE}/events/${encodeURIComponent(session)}/presence`), owner);
}

/** POST target to inject a prompt into the session's Claude (session-events).
 *  Body: {text}. 204 on success, 400 on an empty body, 502 if the injection
 *  failed. A mid-turn send is NOT an error — the turn gate was removed on
 *  2026-08-15 and Claude Code queues typed input itself. */
export function promptUrl(session: string): string {
  return withActAs(`${API_BASE}/prompt/${encodeURIComponent(session)}`);
}

/** POST target that hands back the prompts session-events holds behind the
 *  running turn, for Up in the Text view to edit. No body; the reply is
 *  {restored, queue}. Under /prompt/ because the proxies forward only the
 *  prefixes they name. */
export function unqueueUrl(session: string): string {
  return withActAs(`${API_BASE}/prompt/${encodeURIComponent(session)}/unqueue`);
}

/** POST {text}: drops one held prompt, cancelled from its queued bubble. */
export function cancelQueuedUrl(session: string): string {
  return withActAs(`${API_BASE}/prompt/${encodeURIComponent(session)}/cancel-queued`);
}

/**
 * POST target that puts the session on a model and an effort level
 * (session-events). Body: {tool, model, effort, awaitReady}; the reply is what
 * the session reports afterwards. Neither is a launch flag — the server drives
 * the CLI's own picker (lib/models.ts).
 */
export function modelUrl(session: string): string {
  return withActAs(`${API_BASE}/model/${encodeURIComponent(session)}`);
}

/** POST target to cancel/interrupt the running turn (session-events). No body. */
export function cancelUrl(session: string): string {
  return withActAs(`${API_BASE}/cancel/${encodeURIComponent(session)}`);
}

/**
 * WebSocket for a session's browser (session-events, design
 * 2026-10-01-session-browser-design.md): the viewer protocol, one JSON message
 * per text frame, relayed to the browser host's socket. An http(s) path like
 * every other builder here; the stream client swaps the scheme.
 *
 * `owner` names whose session it is when that is somebody else (a share), so
 * the relay knows whose runtime directory holds the socket. Absent for your
 * own sessions, which is every session outside a share.
 */
export function browserStreamUrl(session: string, owner?: string): string {
  const path = `${API_BASE}/browser/${encodeURIComponent(session)}/stream`;
  return withActAs(owner ? `${path}?owner=${encodeURIComponent(owner)}` : path);
}

/**
 * POST target that types an answer into the session's pane (session-events).
 * Body: {keys:[…]}. The server allowlists the keys — this is how the text view
 * answers a blocking prompt (ADR-0010).
 */
export function keysUrl(session: string): string {
  return withActAs(`${API_BASE}/keys/${encodeURIComponent(session)}`);
}

/**
 * GET target for one step further back through the transcript.
 *
 * `before` is the CURSOR the server handed back, not the oldest event held: a
 * split turn's prompt rides along from below the cursor, so paging from the
 * oldest event would skip everything between the two for good. `bytes` bounds
 * the step — the server clamps it, and a request without it gets the
 * pre-2026-08-28 turn-counted response.
 */
export function earlierUrl(session: string, before: number, bytes: number): string {
  return withActAs(
    `${API_BASE}/earlier/${encodeURIComponent(session)}?before=${before}&bytes=${bytes}`,
  );
}

/** GET target for one tool result in full, after the wire capped it. */
export function resultUrl(session: string, toolId: string): string {
  return withActAs(
    `${API_BASE}/result/${encodeURIComponent(session)}/${encodeURIComponent(toolId)}`,
  );
}

/**
 * Where a transcript's pictures are read from on the public-link page
 * (docs/plans/2026-10-06-public-links-design.md, ADR-0040). The lobby's routes
 * need sign-in and name a session; an ended link's transcript is read through
 * the link's own routes instead, which the link page installs here once. Null
 * everywhere else, so the lobby is unaffected.
 */
export interface LinkTranscriptRoutes {
  toolImage(toolId: string, n: number): string;
  promptImage(record: string, n: number): string;
  picture(path: string): string;
}

let linkRoutes: LinkTranscriptRoutes | null = null;

export function useLinkTranscriptRoutes(routes: LinkTranscriptRoutes): void {
  linkRoutes = routes;
}

/** The link page's picture URL for `path`, or null outside the link page. */
export function linkPictureUrl(path: string): string | null {
  return linkRoutes ? linkRoutes.picture(path) : null;
}

/** GET target for one image block of a tool result, read back from the
 *  transcript (session-events). `n` counts the result's image blocks from 0.
 *  The route ends in the index, never in an extension: frontend/diag.js files
 *  any path ending in .png under "app", and these bytes are pictures. */
export function toolImageUrl(session: string, toolId: string, n: number): string {
  if (linkRoutes) return linkRoutes.toolImage(toolId, n);
  return withActAs(
    `${API_BASE}/result/${encodeURIComponent(session)}/${encodeURIComponent(toolId)}/image/${n}`,
  );
}

/** GET target for one image block of a user prompt, read back from the
 *  transcript (session-events): a picture pasted into the terminal, which
 *  exists nowhere but in the transcript. `record` is the user record's uuid. */
export function promptImageUrl(session: string, record: string, n: number): string {
  if (linkRoutes) return linkRoutes.promptImage(record, n);
  return withActAs(
    `${API_BASE}/result/${encodeURIComponent(session)}/user/${encodeURIComponent(record)}/image/${n}`,
  );
}

/**
 * SSE endpoint for one agent's own transcript, `agent-<id>.jsonl`: what the
 * drill-in reads when an agent in the panel is tapped (session-events
 * drill.go). The same framing as `eventsUrl`, reverse open included, under the
 * session's own `/events/` prefix, because the production ingress routes by
 * prefix and that one is already a rule.
 *
 * Each name is encoded as one segment. A workflow member that never started is
 * named `<runId>#<index>`, and an unescaped `#` would end the path there.
 */
export function agentEventsUrl(session: string, agent: string, lastEventId: number): string {
  const params: string[] = [];
  if (lastEventId > 0) params.push(`lastEventId=${lastEventId}`);
  params.push("rev=1");
  return withActAs(
    `${API_BASE}/events/${encodeURIComponent(session)}/agents/${encodeURIComponent(agent)}?${params.join("&")}`,
  );
}

/** GET target for one step further back through an agent's transcript, in the
 *  shape `earlierUrl` has for a session. */
export function agentEarlierUrl(
  session: string,
  agent: string,
  before: number,
  bytes: number,
): string {
  return withActAs(
    `${API_BASE}/events/${encodeURIComponent(session)}/agents/${encodeURIComponent(agent)}/earlier?before=${before}&bytes=${bytes}`,
  );
}

/** POST target for a message the person sends an agent open in the drill-in
 *  (session-events steer.go), beside the drill-in's own routes. */
export function agentMessageUrl(session: string, agent: string): string {
  return withActAs(
    `${API_BASE}/events/${encodeURIComponent(session)}/agents/${encodeURIComponent(agent)}/message`,
  );
}

/** GET target for one of an agent's tool results in full, after the wire
 *  capped it. */
export function agentResultUrl(session: string, agent: string, toolId: string): string {
  return withActAs(
    `${API_BASE}/events/${encodeURIComponent(session)}/agents/${encodeURIComponent(agent)}/result/${encodeURIComponent(toolId)}`,
  );
}

/** GET target for the slash commands this session can run beyond the built-ins
 *  (its user's skills + custom commands, the project's, enabled plugins'). */
export function commandsUrl(session: string): string {
  return withActAs(`${API_BASE}/commands/${encodeURIComponent(session)}`);
}

/**
 * GET target for the slash commands a session started in `dir` WOULD have,
 * for the new-session composer's `/` menu. There is no session to name yet.
 *
 * Under /commands/ rather than at a bare /commands: the production ingress
 * matches PathPrefix(`/commands/`), trailing slash included, so a bare path
 * would miss the rule and land on ttyd. `_new` cannot be a session — a name is
 * a 12-character base32 id and that alphabet has no underscore.
 *
 * An empty dir is Ungrouped, and the server answers the user's own half.
 */
export function newSessionCommandsUrl(dir: string): string {
  const q = dir ? `?dir=${encodeURIComponent(dir)}` : "";
  return withActAs(`${API_BASE}/commands/_new${q}`);
}

/** GET target for what the session's pane currently shows, plus its state. */
export function paneUrl(session: string): string {
  return withActAs(`${API_BASE}/pane/${encodeURIComponent(session)}`);
}

/**
 * POST target that answers ONE question of a blocking dialog (session-events).
 *
 * Body and reply are `AnswerRequest` / `AnswerResponse` in `lib/answer-api.ts`,
 * mirroring `sessionio/answerapi.go`. One choice per request: the server
 * answers the question the pane is drawing and returns the next reading, so no
 * client ever plans a walk against a screen it cannot see.
 */
export function answerUrl(session: string): string {
  return withActAs(`${API_BASE}/answer/${encodeURIComponent(session)}`);
}

/**
 * GET target for finding text anywhere in the session (session-events).
 *
 * The server searches the WHOLE transcript, not the window this client holds:
 * the view opens on 20 turns and the largest transcript on this box is 28.9 MB
 * over 7,964 records, so a client-side find would quietly cover a few percent of
 * a long session. Hits carry event ids, which `earlierUrl` resolves.
 */
export function searchUrl(session: string, q: string, limit = 50): string {
  return withActAs(
    `${API_BASE}/search/${encodeURIComponent(session)}?q=${encodeURIComponent(q)}&limit=${limit}`,
  );
}

/**
 * POST target that types free text into the session's pane WITHOUT submitting
 * it (session-events). Body: {text}.
 *
 * This is how the "Other" option of an AskUserQuestion is answered. `keysUrl`
 * cannot do it — its allowlist carries no letters, and that allowlist is the
 * whole security boundary of the route — and `promptUrl` would clear the line
 * first and force an Enter, which is wrong inside a dialog field and takes the
 * Enter away from the caller that needs to send it as its own verified step.
 */
export function answerTextUrl(session: string): string {
  return withActAs(`${API_BASE}/answer-text/${encodeURIComponent(session)}`);
}

/** Build a tmux-api URL under the /api/sessions prefix (e.g. apiUrl("/sessions")
 *  → "/api/sessions/sessions"; apiUrl("/whoami") → "/api/sessions/whoami"). */
export function apiUrl(path: string): string {
  const p = path.startsWith("/") ? path : `/${path}`;
  return withActAs(`${API_BASE}${TMUX_API_PREFIX}${p}`);
}

/**
 * GET target for what the caller's agents have consumed over one period
 * (tmux-api/agentspend.go). Carries `?as=` like every other lobby call, so an
 * admin acting as someone else reads that person's figures rather than their
 * own.
 *
 * `tool` narrows the answer to one section, and narrows the WORK: the Codex
 * half walks that user's rollout files and asks tmux for their panes, which a
 * caller showing a Claude figure has no use for. Omit it for the whole picture.
 */
export function agentSpendUrl(period: string, tool?: string): string {
  const q = new URLSearchParams({ period });
  if (tool) q.set("tool", tool);
  return apiUrl(`/agent-spend?${q.toString()}`);
}

/**
 * POST target for the diagnostics batch (telemetry/diag.ts, ADR-0008).
 *
 * Under the tmux-api prefix like everything else, and it picks up `?api=` so a
 * tab pointed at a canary or a remote devvm reports to THAT backend rather than
 * to whatever origin served the page. It deliberately omits `?as=`, which is
 * why it is not `apiUrl("/telemetry")`: the intake attributes a batch by the
 * forward-auth header on the request, so appending `as=` would file an admin's
 * own telemetry against the person they are watching.
 */
export function telemetryUrl(): string {
  return `${API_BASE}${TMUX_API_PREFIX}/telemetry`;
}

/**
 * The clipboard-upload service prefix. The ingress routes /clipboard/* to the
 * clipboard-upload service (stripping the prefix), so from the browser every
 * image call is /clipboard/... — POST /clipboard/upload (multipart `image` for
 * gallery pastes, `file` for ephemeral /tmp transfers), GET /clipboard/list?
 * session=, GET /clipboard/img/<session>/<name>. The vite dev proxy reproduces
 * the mapping (vite.config.ts). `?api=` overrides the origin like the others.
 */
export const CLIPBOARD_PREFIX = "/clipboard";

/** Build a clipboard-upload URL under the /clipboard prefix. */
export function clipboardUrl(path: string): string {
  const p = path.startsWith("/") ? path : `/${path}`;
  return withActAs(`${API_BASE}${CLIPBOARD_PREFIX}${p}`);
}

/** GET target listing the caller's stored images for one session (newest-first). */
export function clipboardListUrl(session: string): string {
  return clipboardUrl(`/list?session=${encodeURIComponent(session)}`);
}

/** GET target serving one stored image back (gallery thumbnail / lightbox src). */
export function clipboardImgUrl(session: string, name: string): string {
  return clipboardUrl(`/img/${encodeURIComponent(session)}/${encodeURIComponent(name)}`);
}

/**
 * GET target serving one stored DOCUMENT back — the read-back route a text-view
 * attachment chip opens, and what the file preview reads a stored document
 * through. Separate from /img because the two answer differently: /img serves
 * only image bytes, while this one disables sniffing and forces a download for
 * anything a browser could execute as markup. Both resolve inside the caller's
 * own store directory.
 */
export function clipboardFileUrl(session: string, name: string): string {
  return clipboardUrl(`/file/${encodeURIComponent(session)}/${encodeURIComponent(name)}`);
}

/**
 * The file-api service prefix (roadmap pillar #6). The ingress routes /files/*
 * to the file-api service WITHOUT stripping the prefix (the service's own routes
 * are /files/list, /files/read, /files/write — see file-api/main.go), so from
 * the browser every call is /files/... verbatim, mirroring session-events'
 * root-path mapping (NOT tmux-api's strip-the-prefix mapping). The vite dev
 * proxy reproduces it (vite.config.ts). `?api=` overrides the origin like the
 * others so a laptop can point at a remote devvm.
 */
export const FILE_API_PREFIX = "/files";

/** GET target reading one file's bytes (path is absolute, within the caller's
 *  home; the server enforces the boundary + a 10MB cap). Doubles as an <img>
 *  src for image previews. */
export function fileReadUrl(path: string): string {
  return withActAs(`${API_BASE}${FILE_API_PREFIX}/read?path=${encodeURIComponent(path)}`);
}

/** GET target for one picture on disk, from any path the caller's OS user can
 *  read, /tmp included (file-api's picture-only route, GET /files/image). It
 *  answers png, jpeg, gif and webp by their bytes and svg by its name, and
 *  anything else is a 415 the <img> shows as its fallback. Kept apart from
 *  fileReadUrl, which stays confined to the home and is what the file preview
 *  reads through, so `file.previewed` still counts only previews people open. */
export function pictureUrl(path: string): string {
  return withActAs(`${API_BASE}${FILE_API_PREFIX}/image?path=${encodeURIComponent(path)}`);
}

/** GET target listing a directory's entries (dirs first). `all` includes
 *  dotfiles. */
export function fileListUrl(dir: string, all = false): string {
  const a = all ? "&all=1" : "";
  return withActAs(`${API_BASE}${FILE_API_PREFIX}/list?dir=${encodeURIComponent(dir)}${a}`);
}

/** POST target writing one file (roadmap pillar #6 editor). Body: JSON
 *  {path, content}; the server confines the path to the caller's home, caps the
 *  content at 10MB, and replies 204. The /files prefix is verbatim (the ingress
 *  does not strip it), mirroring fileReadUrl / fileListUrl. */
export function fileWriteUrl(): string {
  return withActAs(`${API_BASE}${FILE_API_PREFIX}/write`);
}

/**
 * The skills-api service prefix. Like /files, the ingress routes /skills/* to the
 * service WITHOUT stripping it (its own routes carry the prefix — see
 * skills-api/main.go), so every call from the browser is /skills/... verbatim.
 * The vite dev proxy reproduces it.
 */
export const SKILLS_API_PREFIX = "/skills";

/** GET the whole panel: the caller's skills and plugins, plus every other
 *  terminal account's skills with a verdict against the caller's own. */
export function skillsUrl(): string {
  return withActAs(`${API_BASE}${SKILLS_API_PREFIX}`);
}

/** GET one skill's SKILL.md, file list and stat. owner "" means the caller. */
export function skillViewUrl(owner: string, name: string): string {
  return withActAs(
    `${API_BASE}${SKILLS_API_PREFIX}/view?owner=${encodeURIComponent(owner)}` +
      `&name=${encodeURIComponent(name)}`,
  );
}

/** GET the SKILL.md diff between a peer's copy and the caller's own. */
export function skillDiffUrl(owner: string, name: string): string {
  return withActAs(
    `${API_BASE}${SKILLS_API_PREFIX}/diff?owner=${encodeURIComponent(owner)}` +
      `&name=${encodeURIComponent(name)}`,
  );
}

/** POST target for one of the manager's actions: install | toggle | remove |
 *  plugin-update | restart. */
export function skillActionUrl(
  action:
    | "install"
    | "toggle"
    | "remove"
    | "delete"
    | "plugin-update"
    | "plugin-uninstall"
    | "restart"
    | "edit"
    | "source/inspect"
    | "source/install",
): string {
  return withActAs(`${API_BASE}${SKILLS_API_PREFIX}/${action}`);
}

/** The tmux-api prefs endpoint (roamed settings). Whole-doc GET/PUT. */
export const PREFS_PATH = "/prefs";

export const BUILD_ID: string = typeof __TL_BUILD__ !== "undefined" ? __TL_BUILD__ : "dev";
