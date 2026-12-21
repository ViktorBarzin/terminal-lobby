import { isT3Session, sessionLabel, type Session } from "../types/lobby";
import type { T3Target } from "../lib/t3-open";
import { canShare } from "./links.logic";

/**
 * PURE rules for the T3 pane (specs/002-t3-mode): which thread the selection
 * shows, whether the lobby may frame it, and what a failed open is called.
 * `T3Pane.tsx` draws them.
 */

/** Each browser permission the frame passes on (`mode.frame-permissions`). */
const T3_FRAME_FEATURES = [
  "microphone",
  "camera",
  "display-capture",
  "clipboard-read",
  "clipboard-write",
  "fullscreen",
  "publickey-credentials-get",
  "publickey-credentials-create",
  "geolocation",
] as const;

/**
 * Where a lapsed T3 sign-in lands: forward-auth moves the frame to Authentik,
 * and its passkey sign-in asks for publickey-credentials-get there
 * (`mode.sign-in-in-pane`).
 */
const AUTHENTIK_ORIGIN = "https://authentik.viktorbarzin.me";

/**
 * The frame's `allow` attribute: every feature of the lobby contract
 * (`mode.frame-permissions`). A feature with no origin list is allowed only
 * for the origin of the frame's src, the T3 host; T3 can pass it on to the
 * apps it frames itself. Only passkeys also go to Authentik. No feature goes to
 * `*`: the browser keeps a grant under the lobby's origin, so a `*` would hand
 * a microphone the person allowed for T3 to any page the frame is moved to.
 */
export const T3_FRAME_ALLOW = T3_FRAME_FEATURES.map((f) =>
  f === "publickey-credentials-get" ? `${f} 'src' ${AUTHENTIK_ORIGIN}` : f,
).join("; ");

/** How long a navigation may go without the frame's `load` before the pane
 *  says T3 is not answering (`mode.unreachable`). */
export const T3_LOAD_TIMEOUT_MS = 10_000;

/** Why a T3 thread failed to open in the pane: the `tl.cause` of
 *  `t3.open_failed` (`observe.t3-open-failures`). */
export type T3OpenCause = "timeout" | "error";

/** The selected T3 thread, as the pane shows it. */
export interface T3PaneThread {
  kind: "thread";
  alias: string;
  title: string;
  /** The deep link to frame. Set only for the row's owner and only from
   *  `t3.url` (`mode.owner-only`). */
  frameUrl?: string;
  /** "Open in new tab": the deep link, or the row's web URL. */
  openUrl: string;
  /** "Open in T3 app", empty when the row has none. */
  appUrl: string;
  /** The owner's T3 missed the last poll. */
  stale: boolean;
  /** Someone else's thread: the pane names them and frames nothing. */
  owner?: string;
  /** The pane offers "Share link" (`canShare`). */
  shareable: boolean;
}

/** A selected T3 alias that is no longer on the list: closed or archived. */
export interface T3PaneGone {
  kind: "gone";
  alias: string;
  title: string;
}

export type T3PaneTarget = T3PaneThread | T3PaneGone;

export interface T3PaneInput {
  sel: { name: string; owner?: string } | null;
  sessions: readonly Session[];
  /** The OS user the lobby acts as: the lens target when acting as someone. */
  me: string;
  /** Threads the lobby created that no poll has listed yet (store/lobby.ts
   *  `pendingT3`). */
  pending: ReadonlyMap<string, T3Target>;
  /** The act-as lens target, "" outside a lens. */
  lens?: string;
}

/** The shape tmux-api gives every T3 alias (t3client/alias.go `IsAlias`).
 *  tmux-api refuses to name a tmux session this way. */
const T3_ALIAS_RE = /^t3_[a-z2-7]{12}$/;

/**
 * What the pane shows for the selection: null when it is not a T3 thread, the
 * thread when it is listed or was just created here, and `gone` for a T3 alias
 * that left the list.
 */
export function t3PaneTarget(input: T3PaneInput): T3PaneTarget | null {
  const { sel, sessions, me, pending } = input;
  if (!sel) return null;
  const row = sessions.find(
    (s) => s.name === sel.name && (sel.owner ? s.owner === sel.owner : !s.owner || s.owner === me),
  );
  if (row) {
    if (!isT3Session(row)) return null;
    const own = !row.owner || row.owner === me;
    const deep = row.t3?.url;
    return {
      kind: "thread",
      alias: row.name,
      title: sessionLabel(row),
      ...(own && deep ? { frameUrl: deep } : {}),
      openUrl: deep ?? row.url ?? "",
      appUrl: row.appUrl ?? "",
      stale: row.t3?.stale === true,
      ...(own ? {} : { owner: row.owner }),
      shareable: own && canShare(row, me, input.lens ?? ""),
    };
  }
  const made = sel.owner ? undefined : pending.get(sel.name);
  if (made) {
    return {
      kind: "thread",
      alias: sel.name,
      title: made.title || sel.name,
      ...(made.url ? { frameUrl: made.url } : {}),
      openUrl: made.url,
      appUrl: made.appUrl,
      stale: false,
      shareable: false,
    };
  }
  if (T3_ALIAS_RE.test(sel.name)) return { kind: "gone", alias: sel.name, title: sel.name };
  return null;
}

/** Is this selection a T3 thread, listed, pending or gone? Such a name must
 *  never reach a terminal mount: attaching to a name creates a tmux session. */
export function isT3Selection(input: T3PaneInput): boolean {
  return t3PaneTarget(input) !== null;
}

/**
 * The sessions the keepalive effect may mount a terminal for: the selection,
 * then a workspace's members, each only when it is not a T3 thread.
 */
export function tmuxMounts<S extends { name: string; owner?: string }>(
  sel: S | null,
  members: readonly S[],
  isT3: (s: S) => boolean,
): S[] {
  return [...(sel ? [sel] : []), ...members].filter((s) => !isT3(s));
}

/**
 * The cause of a failed open, or null while nothing has failed: the frame's own
 * timeout or error, or an own row with no deep link. A stale row only means
 * tmux-api's MCP poll failed, so it is no failed open (contracts/lobby-api.md).
 */
export function t3OpenFailure(f: {
  missingUrl: boolean;
  errored: boolean;
  timedOut: boolean;
}): T3OpenCause | null {
  if (f.missingUrl || f.errored) return "error";
  return f.timedOut ? "timeout" : null;
}
