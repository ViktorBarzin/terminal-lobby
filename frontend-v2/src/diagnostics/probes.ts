/**
 * The six probes Run check actually runs.
 *
 * EVERY ONE OF THEM READS. None opens, closes, reconnects or repairs anything,
 * so the broken state a person came to look at is still there after they press
 * the button — and a check cannot become the thing that fixed the bug it was
 * measuring.
 *
 * Three of them ask the server, all read-only:
 *  - `/health`, which separates "the API is down" from "this tab's poll is
 *    stuck", and is the only way to tell those apart from inside the browser.
 *  - `GET /push-subscriptions`, which answers the question no local flag can:
 *    the browser still holds a subscription, everything reads healthy, and the
 *    server dropped the endpoint after a 410 so nothing has been delivered
 *    since. Notifications deliberately SEND nothing — /push/test fans out to
 *    every device a person owns, and a diagnostic that buzzes the phone in
 *    someone's pocket is one they stop running.
 *  - `GET /machine`, the cheapest of the six: the service reads a ring buffer
 *    it is filling anyway. The reading arrives on the session poll's header
 *    without anyone asking, so this probe exists for the panel rather than for
 *    the data — a row sitting still while five others refresh reads as broken.
 */

import { fetchMachine } from "../lib/lobby-api";
import { apiUrl } from "../lib/config";
import { gatedFetch } from "../lib/signin";
import { PUSH_SUBS_API, deviceSubscriptionState } from "../pwa/push";
import type { CheckProbe } from "./check";
import {
  machineChannel,
  notificationsChannel,
  sessionsChannel,
  terminalChannel,
  transcriptChannel,
  type Channel,
  type SseStatus,
  type TerminalReport,
} from "./status";

export interface ProbeDeps {
  /** Ask the terminal frame to re-report; resolves with what it says, or null
   *  if it does not answer in time. */
  askTerminal(signal: AbortSignal): Promise<TerminalReport | null>;
  /** The transcript stream's status as the session view currently sees it. */
  transcriptStatus(): SseStatus | null;
  /** How the lobby poll is doing, from the lobby store. */
  sessionsReport(): Parameters<typeof sessionsChannel>[0];
  /** Whether an update is waiting (the deploy healer deferred a reload). */
  updateReady(): boolean;
  fetch?: typeof fetch;
}

/**
 * Read-only liveness of the API this tab talks to.
 *
 * Through `apiUrl`, like every other call in the app. API_BASE alone is EMPTY
 * unless a `?api=` override is present — the service prefix lives in apiUrl —
 * so building the URL by hand requested `/health` at the site root, got a 404,
 * and made this probe report "the API is not answering" on a perfectly healthy
 * box. Caught end to end against the deployed package.
 */
async function apiReachable(f: typeof fetch, signal: AbortSignal): Promise<boolean> {
  const res = await f(apiUrl("/health"), {
    credentials: "same-origin",
    cache: "no-store",
    signal,
  });
  return res.ok;
}

/** Does the SERVER still hold this device's push endpoint? */
async function serverHoldsThisDevice(
  f: typeof fetch,
  signal: AbortSignal,
): Promise<"holds" | "missing" | "unknown"> {
  let endpoint: string | null = null;
  try {
    const reg = await navigator.serviceWorker?.getRegistration();
    const sub = await reg?.pushManager.getSubscription();
    endpoint = sub?.endpoint ?? null;
  } catch {
    return "unknown"; // no service worker, or storage refused — not an answer
  }
  if (!endpoint) return "unknown"; // nothing to look for; the device row says so
  const res = await f(PUSH_SUBS_API, { credentials: "same-origin", cache: "no-store", signal });
  if (!res.ok) return "unknown";
  const body: unknown = await res.json();
  const rows = Array.isArray(body)
    ? body
    : Array.isArray((body as { subscriptions?: unknown })?.subscriptions)
      ? (body as { subscriptions: unknown[] }).subscriptions
      : null;
  if (!rows) return "unknown";
  const held = rows.some(
    (r) =>
      typeof r === "object" && r !== null && (r as { endpoint?: unknown }).endpoint === endpoint,
  );
  return held ? "holds" : "missing";
}

function permission(): NotificationPermission | "unsupported" {
  try {
    return typeof Notification === "undefined" ? "unsupported" : Notification.permission;
  } catch {
    return "unsupported";
  }
}

export function buildProbes(deps: ProbeDeps): CheckProbe[] {
  const f = deps.fetch ?? gatedFetch;
  return [
    {
      id: "terminal",
      // Silence here means the terminal is not reporting — one still booting,
      // or none on screen at all, since `askTerminalConn` is a no-op until a
      // TerminalNative replaces it. Neither is a dead socket, and calling them
      // one would be the panel's first lie.
      timeoutState: "unknown",
      timeoutDetail: "not reporting",
      run: async (signal) => terminalChannel(await deps.askTerminal(signal)),
    },
    {
      id: "transcript",
      run: async () => transcriptChannel(deps.transcriptStatus()),
    },
    {
      id: "sessions",
      run: async (signal): Promise<Channel> => {
        const live = sessionsChannel(deps.sessionsReport());
        // The poll's own history says whether THIS TAB is getting answers;
        // /health says whether anyone is. A failing poll against a healthy API
        // is a different problem from an API that is down, and the row should
        // not report both as the same thing.
        const up = await apiReachable(f, signal);
        if (up && live.state === "down") {
          return { ...live, detail: `${live.detail}, but the API is answering` };
        }
        if (!up) return { id: "sessions", state: "down", detail: "the API is not answering" };
        return live;
      },
    },
    {
      id: "notifications",
      run: async (signal): Promise<Channel> =>
        notificationsChannel({
          permission: permission(),
          device: await deviceSubscriptionState(),
          server: await serverHoldsThisDevice(f, signal),
        }),
    },
    {
      id: "build",
      run: async (): Promise<Channel> => {
        const ready = deps.updateReady();
        return ready
          ? { id: "build", state: "degraded", detail: "update ready" }
          : { id: "build", state: "working", detail: "up to date" };
      },
    },
    {
      id: "machine",
      // NOT `down`, which is this row's whole subtlety. Silence is a fault for
      // the five channels that answer over a connection, and red means "you are
      // disconnected" throughout the UI; a box that did not answer a direct
      // read is a row that is not reporting, and this channel is not allowed to
      // be red at all (ADR-0028). If the API really is unreachable, the
      // session-list row above is already saying so on its own line.
      //
      // `fetchMachine` holds up the other half of that: it answers null rather
      // than throwing, because runCheck turns a thrown probe into a `down` row.
      timeoutState: "unknown",
      timeoutDetail: "not reporting",
      run: async (signal): Promise<Channel> => machineChannel(await fetchMachine(f, signal)),
    },
  ];
}
