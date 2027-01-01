/**
 * The tab's one "sign-in lost" state, and the gate every request loop consults.
 *
 * When Authentik is down, Traefik's forward-auth falls back to an nginx proxy
 * that answers EVERY request with 401. An open tab kept polling into that wall
 * (the lobby poll, the Text view's /pane, the SSE reconnect ladder, the
 * terminal's /token, the sockets) at 50-60 failed requests a minute, and
 * CrowdSec banned the client for it (2026-12-27, 2027-01-01).
 *
 * So the first 401 any request sees puts the whole tab into this state. While
 * in it, `gatedFetch` answers every caller with a local 401 and sends nothing,
 * which is exactly what the caller would have got from the network, so no call
 * site needs a new failure path. Streams and sockets, which are not fetches,
 * ask `isSignInLost()` before they open and `whenSignedIn()` for when to try
 * again. Connections already open are left alone: forward-auth only guards the
 * upgrade, so a live terminal keeps working through the outage.
 *
 * One request a minute (GET /whoami) asks whether sign-in is back; the first
 * OK answer clears the state and every parked loop resumes by itself.
 *
 * Only a 401 counts. A normal Authentik session expiry is a cross-origin
 * redirect that fetch reports as a network error, and keeps today's behaviour.
 */

import { createSignal, untrack } from "solid-js";
import { apiUrl } from "./config";

/** How often the tab asks whether sign-in is back. */
export const RECHECK_MS = 60_000;
/** The recheck's own deadline, well inside its minute. */
const RECHECK_TIMEOUT_MS = 8000;

const [lost, setLost] = createSignal(false);

/** True while the tab is signed out. Reactive: for the banner and effects. */
export const signInLost = lost;

/** The same, read without subscribing whatever effect happens to call it, so
 *  a loop's connect() never turns its caller into a sign-in watcher. */
export const isSignInLost = (): boolean => untrack(lost);

let recheckTimer: ReturnType<typeof setTimeout> | undefined;
let waiters: Array<() => void> = [];

/** Record what a response said about sign-in. Only 401 means anything. */
function noteStatus(status: number): void {
  if (status !== 401 || isSignInLost()) return;
  setLost(true);
  scheduleRecheck();
}

function scheduleRecheck(): void {
  clearTimeout(recheckTimer);
  recheckTimer = setTimeout(() => void recheck(), RECHECK_MS);
}

async function recheck(): Promise<void> {
  recheckTimer = undefined;
  let ok = false;
  try {
    const res = await fetch(apiUrl("/whoami"), {
      credentials: "same-origin",
      cache: "no-store",
      signal: AbortSignal.timeout(RECHECK_TIMEOUT_MS),
    });
    ok = res.ok;
  } catch {
    /* still out; the next minute asks again */
  }
  if (!isSignInLost()) return;
  if (!ok) {
    scheduleRecheck();
    return;
  }
  setLost(false);
  const resume = waiters;
  waiters = [];
  for (const fn of resume) fn();
}

/** Resolves at once when signed in, else when sign-in comes back. */
export function whenSignedIn(): Promise<void> {
  if (!isSignInLost()) return Promise.resolve();
  return new Promise((resolve) => waiters.push(resolve));
}

/**
 * fetch, unless the tab is signed out: then a local 401 and no request. A 401
 * from the network enters the state.
 */
export async function gatedFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  if (isSignInLost()) return new Response(null, { status: 401, statusText: "Sign-in lost" });
  const res = await fetch(input, init);
  noteStatus(res.status);
  return res;
}

/** Back to signed in with nothing scheduled. Tests only. */
export function resetSignIn(): void {
  clearTimeout(recheckTimer);
  recheckTimer = undefined;
  waiters = [];
  setLost(false);
}
