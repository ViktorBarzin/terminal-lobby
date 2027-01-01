/**
 * Settings that belong to THIS BROWSER rather than to the account.
 *
 * The roamed doc (`store/prefs.ts`, `/prefs`) is the right home for anything
 * that should follow you between devices. These two deliberately do not:
 *
 *  - **The gestures master kill** turns off every touch and wheel gesture on
 *    the device it is set on, so roaming it would carry a local rescue to
 *    every device.
 *  - **Clear local data** is an action on this browser's storage.
 *
 * The kill switch keeps the plain `tl-` key name the vanilla page used.
 *
 * TWO SETTINGS HAVE LEFT THIS FILE, and both left a stored key behind.
 * WHICH TERMINAL to render (`tl-terminal-renderer`) went on 2026-09-05 with
 * the page it selected. FLOW CONTROL (`tl-flow-control`), the kill switch for
 * the terminal's XON/XOFF back-pressure, went on 2026-09-06: the accounting
 * that would have read it stayed behind in term.html, so the toggle moved a
 * localStorage key and nothing else while looking to a person like it released
 * a stuck stream. Viktor chose removal over a disabled row, on the grounds
 * that a control which does nothing is worse than no control.
 *
 * Neither key is read now, and neither is migrated away: nothing here has a
 * migration path, and an orphan under the `tl-` prefix is already swept by
 * Clear local data below. A device that still has `tl-flow-control=off` stored
 * behaves exactly like one that never set it. Porting the accounting means
 * bringing the key and its reader back out of this file's history.
 *
 * The `term.html:NNNN` citations below index that deleted page at the commit
 * that removed it. They are provenance for the port, not claims about anything
 * running.
 */

import { PREFS_PATH } from "../lib/config";
import { apiUrl } from "../lib/config";
import { gatedFetch } from "../lib/signin";
import { PREF_DEFAULTS, composeDoc } from "./prefs";
import { closeSharedTranscriptDb } from "./transcript-cache";

/**
 * The Wave-5 gestures master kill: `"off"` in this browser turns off every
 * touch and wheel gesture built on top of it.
 *
 * The page spelled out its posture at term.html:3078-3086: a plain per-browser
 * key where anything other than `"off"`, unset included, means enabled, so it
 * can rescue a device with no redeploy and even with the prefs machinery
 * broken. That is what keeps it out of the roamed doc. The per-feature opt-outs
 * under `tl:prefs:v1` `gestures.*` are checked IN ADDITION to this one, never
 * instead of it.
 *
 * There is no setter, because nothing writes this key: it is read here and
 * nowhere else, and a person sets it by hand when a gesture is misbehaving.
 *
 * READ IT FRESH at every use, never cached. `terminal/wheel.ts` asks for its
 * `smoothOn` on every wheel, so a flip takes effect on the next wheel without a
 * reload, which is the page's own arrangement (`wheelSmoothOn` called its own
 * `gesturesEnabled` from inside the handler, :6203-6205 and :6238).
 *
 * One path deliberately does not consult it: the one-finger touch scroller
 * (`terminal/touchscroll.ts` says so at length), because a finger has no other
 * way to scroll a terminal. The page gated the desktop smooth wheel (:6204)
 * and the multi-touch registry (:6425) and nothing in that path.
 */
export const GESTURES_KILL_KEY = "tl-gestures";

export function gesturesEnabled(): boolean {
  try {
    return localStorage.getItem(GESTURES_KILL_KEY) !== "off";
  } catch {
    // A browser that refuses storage keeps its gestures rather than losing
    // them, which is the answer the page's own `catch` gave.
    return true;
  }
}

/** Every localStorage prefix this app owns. Anything else on the origin is
 *  somebody else's and is left alone. */
const OWNED_PREFIXES = ["tl:", "tl-", "tmux-"];

/**
 * Every IndexedDB database this app owns. The big one is `tl-transcripts`, up
 * to twelve sessions at two thousand events each, which the prefix sweep below
 * never touched because it only ever looked at localStorage.
 *
 * `tl-device` holds the telemetry installation id, mirrored out of localStorage
 * so the service worker can stamp the same value (telemetry/device.ts). The
 * prefix sweep already takes the localStorage copy, so leaving the mirror would
 * hand the worker an id the page had stopped using until the reload rewrote it.
 */
const OWNED_DATABASES = ["tl-transcripts", "tl-notif", "tl-badge", "tl-device"];

/** How long one deleteDatabase gets before the wipe gives up on it. */
const IDB_DELETE_TIMEOUT_MS = 1_500;

/**
 * Delete one database, and come back either way.
 *
 * `deleteDatabase` does not fail when something else holds the database open.
 * It fires `blocked` and then waits, indefinitely, for the last connection to
 * close. `tl-transcripts` IS held open, by the module singleton in
 * transcript-cache.ts, so the wipe closes that handle first and the delete then
 * runs for real — that is the database the confirm text names, and the one
 * worth up to twelve sessions of events.
 *
 * `tl-notif` is held by the service worker, which is another execution context
 * this page cannot close, so its delete can still block. Waiting on it would
 * strand the reload the user is waiting on, so a blocked delete degrades to a
 * no-op: the request stays outstanding and, in practice, completes once the
 * page goes away. Nothing here verifies that last part.
 *
 * `abort` is listened for as well as `error`, because a transaction can abort
 * without ever firing an error, and a promise with no abort path stays pending
 * forever. The timeout is the backstop for whatever neither covers.
 */
function deleteDatabase(name: string, timeoutMs: number): Promise<void> {
  return new Promise<void>((resolve) => {
    let req: IDBOpenDBRequest;
    try {
      req = indexedDB.deleteDatabase(name);
    } catch {
      resolve();
      return;
    }
    const timer = setTimeout(resolve, timeoutMs);
    const done = (): void => {
      clearTimeout(timer);
      resolve();
    };
    for (const event of ["success", "error", "blocked", "abort"]) {
      req.addEventListener(event, done);
    }
  });
}

export interface ClearLocalDataOptions {
  /** Also PUT the default doc to /prefs, resetting the account's roamed
   *  settings on every other device too. */
  alsoRoamed: boolean;
  /** Injected in tests; defaults to a real reload. */
  reload?: () => void;
  /** Injected in tests; defaults to global fetch. */
  fetchImpl?: (input: string, init?: RequestInit) => Promise<{ ok: boolean }>;
  /** Called when the roamed reset fails; the local wipe still proceeds. */
  onError?: (message: string) => void;
  /** Injected in tests; defaults to IDB_DELETE_TIMEOUT_MS. */
  idbTimeoutMs?: number;
}

/**
 * Wipe this browser's terminal-lobby storage and reload.
 *
 * The roamed half is attempted FIRST and its failure is non-fatal: the local
 * wipe is the part the user asked for and the part we can guarantee, so a
 * server that is down must not leave them with neither.
 *
 * tmux sessions are untouched — this is browser storage only.
 */
export async function clearLocalData(opts: ClearLocalDataOptions): Promise<void> {
  const reload = opts.reload ?? (() => window.location.replace(window.location.pathname));

  if (opts.alsoRoamed) {
    const doFetch = opts.fetchImpl ?? ((u: string, i?: RequestInit) => gatedFetch(u, i));
    try {
      // The DEFAULTS, not {}. An empty document would leave the account with no
      // stored settings at all, and the next device to adopt it would get
      // whatever its own local doc happened to hold rather than a clean slate.
      const resp = await doFetch(apiUrl(PREFS_PATH), {
        method: "PUT",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(composeDoc({}, PREF_DEFAULTS)),
      });
      if (!resp.ok) throw new Error("HTTP error");
    } catch (e) {
      opts.onError?.(
        `Could not reset roamed settings (${
          e instanceof Error ? e.message : "failed"
        }) — clearing this browser only`,
      );
    }
  }

  try {
    const doomed: string[] = [];
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i);
      if (k && OWNED_PREFIXES.some((p) => k.startsWith(p))) doomed.push(k);
    }
    for (const k of doomed) {
      try {
        localStorage.removeItem(k);
      } catch {
        /* keep going: one failed key must not strand the rest */
      }
    }
  } catch {
    /* storage unavailable */
  }
  try {
    sessionStorage.clear();
  } catch {
    /* ditto */
  }
  if (typeof indexedDB !== "undefined") {
    // Let go of the transcript handle first, or its delete only fires `blocked`
    // and the transcripts the confirm text promised to clear survive the reload.
    await closeSharedTranscriptDb();
    const timeout = opts.idbTimeoutMs ?? IDB_DELETE_TIMEOUT_MS;
    await Promise.all(OWNED_DATABASES.map((name) => deleteDatabase(name, timeout)));
  }
  reload();
}
