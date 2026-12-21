import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { mirrorBadgeCounts } from "../src/notify/appbadge";

/**
 * The page's copy of the badge halves, which sw.js reads and also writes
 * (specs/001-agent-inbox, lobby.bell-count). The page must put its number back
 * whenever the stored row disagrees with it, including a row the worker wrote
 * while the page's own number stood still.
 */

interface Req {
  result?: unknown;
  onsuccess?: () => void;
}

function fakeIndexedDB(rows: Map<string, unknown>) {
  let puts = 0;
  const idb = {
    open: () => {
      const req: Req & { onupgradeneeded?: () => void; onerror?: () => void } = {};
      const tx: { oncomplete?: () => void; onerror?: () => void; onabort?: () => void } = {};
      let pending = 0;
      const settle = () => {
        if (--pending === 0) setTimeout(() => tx.oncomplete?.(), 0);
      };
      const store = {
        get: (k: string) => {
          pending++;
          const r: Req = {};
          setTimeout(() => {
            r.result = rows.get(k);
            r.onsuccess?.();
            settle();
          }, 0);
          return r;
        },
        put: (v: unknown, k: string) => {
          puts++;
          rows.set(k, v);
        },
      };
      req.result = {
        transaction: () => Object.assign(tx, { objectStore: () => store }),
        close: () => {},
        createObjectStore: () => {},
      };
      setTimeout(() => req.onsuccess?.(), 0);
      return req;
    },
  };
  return { idb, puts: () => puts };
}

/** Run the fake database's callbacks, and whatever they schedule, to the
 *  end: the mirror's whole read-then-write has settled when this returns. */
const settled = () => vi.runAllTimersAsync();

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("mirrorBadgeCounts", () => {
  // lobby.bell-count
  it("puts its number back over a row the worker raised while the page's number stood still", async () => {
    const rows = new Map<string, unknown>();
    const f = fakeIndexedDB(rows);
    vi.stubGlobal("indexedDB", f.idb);
    mirrorBadgeCounts({ sessions: 0, inbox: 0 });
    await settled();
    expect(rows.get("counts")).toMatchObject({ sessions: 0, inbox: 0 });
    // A push landed while the window was hidden; the message was then read
    // from the CLI, so the page polls 0 again.
    rows.set("counts", { sessions: 0, inbox: 1 });
    mirrorBadgeCounts({ sessions: 0, inbox: 0 });
    await settled();
    expect(rows.get("counts")).toMatchObject({ sessions: 0, inbox: 0 });
  });

  // lobby.bell-count
  it("leaves a row that already matches alone", async () => {
    const rows = new Map<string, unknown>([["counts", { sessions: 2, inbox: 1, at: 5 }]]);
    const f = fakeIndexedDB(rows);
    vi.stubGlobal("indexedDB", f.idb);
    mirrorBadgeCounts({ sessions: 2, inbox: 1 });
    await settled();
    expect(f.puts()).toBe(0);
    mirrorBadgeCounts({ sessions: 3, inbox: 1 });
    await settled();
    expect(f.puts()).toBe(1);
    expect(rows.get("counts")).toMatchObject({ sessions: 3, inbox: 1 });
  });
});
