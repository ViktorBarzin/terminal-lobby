import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { createRoot } from "solid-js";
import { createLobbyStore, type LobbyStore } from "../src/store/lobby";
import {
  ApiError,
  type LobbyApi,
  type T3Created,
  type T3CreateRequest,
} from "../src/lib/lobby-api";
import { emptyLayout, type Layout, type Session } from "../src/types/lobby";
import { notifySnapshotOf } from "../src/components/lobby.logic";
import { composeTitle } from "../src/notify/title";
import { createRunAppCommand } from "../src/keybindings/commands";
import type { PaletteController } from "../src/keybindings/palette-controller";
import { toasts } from "../src/store/toast";

/**
 * The store's half of T3 rows (ADR-0046, specs/002-t3-mode): every way into a
 * session selects a T3 row like any other, so it shows in the lobby's T3 pane
 * and never in a new tab; every way of closing one asks first, naming the
 * thread, and archives it; New in T3 goes to POST /sessions/t3 and the new
 * thread is framed before a poll lists it.
 */

const sess = (name: string, over: Partial<Session> = {}): Session => ({
  name,
  attached: 0,
  lastActivity: 1000,
  created: 1000,
  owner: "wizard",
  origin: "user",
  tool: "claude",
  ...over,
});

const T3 = "t3_abcdefghijkl";
const t3 = (over: Partial<Session> = {}) =>
  sess(T3, {
    backend: "t3",
    title: "In T3",
    url: "https://t3.example.test/env/mcp%3A1",
    appUrl: "t3code://threads/env/mcp:1",
    t3: { url: "https://t3.example.test/env/mcp%3A1", stale: false },
    ...over,
  });

class T3Api implements LobbyApi {
  sessionsVal: Session[] = [sess("work"), t3()];
  layoutVal: Layout = emptyLayout();
  archived: string[] = [];
  killed: string[] = [];
  created: T3CreateRequest[] = [];
  refuse: ApiError | null = null;
  async whoami() {
    return { authentik: "wiz@x", osUser: "wizard", t3: true, claudeBackend: "t3" as const };
  }
  async listSessions() {
    return structuredClone(this.sessionsVal);
  }
  async getLayout() {
    return structuredClone(this.layoutVal);
  }
  async putLayout(l: Layout) {
    this.layoutVal = l;
  }
  async killSession(name: string) {
    this.killed.push(name);
  }
  async setSessionTitle() {}
  async setSessionOrigin() {}
  async restoreSessions() {}
  async listSnapshots() {
    return { snapshots: [], memAvailableMb: -1, perSessionMb: 550 };
  }
  async getSnapshot() {
    return [];
  }
  async prewarm() {}
  async releasePrewarm() {}
  async archiveT3Session(name: string) {
    if (this.refuse) throw this.refuse;
    this.archived.push(name);
    this.sessionsVal = this.sessionsVal.filter((s) => s.name !== name);
  }
  async createT3Session(body: T3CreateRequest): Promise<T3Created> {
    if (this.refuse) throw this.refuse;
    this.created.push(body);
    return { name: "t3_newnewnewnew", url: "https://x/y", appUrl: "t3code://y", threadId: "mcp:2" };
  }
}

async function withStore(api: LobbyApi, fn: (store: LobbyStore) => Promise<void>): Promise<void> {
  let dispose: () => void = () => {};
  let store: LobbyStore | undefined;
  const done = new Promise<void>((resolve, reject) => {
    createRoot((d) => {
      dispose = d;
      store = createLobbyStore({ api, autoStart: false, syncHash: false });
      fn(store).then(resolve, reject);
    });
  });
  try {
    await done;
  } finally {
    store?.dispose();
    dispose();
  }
}

let opened: unknown[][];
let asked: string[];
let answer: boolean;

/** A device with a mouse (true) or a touch screen (false). */
function pointer(fine: boolean): void {
  vi.stubGlobal(
    "matchMedia",
    (q: string) =>
      ({
        matches: q.includes("fine") ? fine : q.includes("coarse") ? !fine : false,
        media: q,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList,
  );
}

beforeEach(() => {
  toasts.clear();
  opened = [];
  asked = [];
  answer = true;
  vi.stubGlobal("open", (...a: unknown[]) => void opened.push(a));
  vi.stubGlobal("confirm", (msg?: string) => {
    asked.push(msg ?? "");
    return answer;
  });
  pointer(true);
});
afterEach(() => vi.unstubAllGlobals());

describe("lobby store — T3 rows", () => {
  it.each([true, false])(
    "mode.in-pane: selects a T3 row and opens no tab (fine pointer: %s)",
    async (fine) => {
      pointer(fine);
      const activated: string[] = [];
      let dispose: () => void = () => {};
      let store: LobbyStore | undefined;
      createRoot((d) => {
        dispose = d;
        store = createLobbyStore({
          api: new T3Api(),
          autoStart: false,
          syncHash: false,
          onActivate: (s) => activated.push(s.name),
        });
      });
      try {
        await store!.refresh();
        store!.select(T3);
        expect(store!.selected()?.name).toBe(T3);
        expect(opened).toEqual([]);
        expect(activated).toEqual([T3]);
        // A re-tap activates again: that is what re-opens the pane on a phone.
        store!.select(T3);
        expect(activated).toEqual([T3, T3]);
        store!.select("work");
        expect(store!.selected()?.name).toBe("work");
      } finally {
        store?.dispose();
        dispose();
      }
    },
  );

  it("outcome.no-new-tab: selecting every T3 row in turn opens zero tabs", async () => {
    const api = new T3Api();
    api.sessionsVal = [
      sess("work"),
      t3(),
      t3({ name: "t3_bbbbbbbbbbbb", title: "Second" }),
      t3({ name: "t3_cccccccccccc", title: "Third" }),
    ];
    for (const fine of [true, false]) {
      pointer(fine);
      await withStore(api, async (store) => {
        await store.refresh();
        for (const s of store.sessions.filter((x) => x.backend === "t3")) {
          store.select(s.name);
          expect(store.selected()?.name).toBe(s.name);
        }
      });
    }
    expect(opened).toEqual([]);
  });

  it("mode.row-names-thread: a kill asks first, naming the row's title", async () => {
    const api = new T3Api();
    await withStore(api, async (store) => {
      await store.refresh();
      await store.kill(T3);
      expect(asked).toHaveLength(1);
      expect(asked[0]).toContain("In T3");
    });
  });

  it("mode.row-names-thread: declining archives nothing and keeps the row", async () => {
    const api = new T3Api();
    answer = false;
    await withStore(api, async (store) => {
      await store.refresh();
      expect(await store.archive(T3)).toBe(false);
      await store.kill(T3);
      expect(api.archived).toEqual([]);
      expect(store.sessions.some((s) => s.name === T3)).toBe(true);
    });
  });

  it("mode.row-names-thread: accepting archives the thread, with nothing to undo", async () => {
    const api = new T3Api();
    await withStore(api, async (store) => {
      await store.refresh();
      await store.kill(T3);
      expect(api.archived).toEqual([T3]);
      expect(api.killed).toEqual([]);
      expect(store.killing(T3)).toBe(false);
      expect(store.sessions.map((s) => s.name)).toEqual(["work"]);
      expect(store.toast()).toContain("Archived In T3");
    });
  });

  it("mode.row-names-thread: archiving the selected row deselects it", async () => {
    const api = new T3Api();
    await withStore(api, async (store) => {
      await store.refresh();
      store.select(T3);
      expect(await store.archive(T3)).toBe(true);
      expect(store.selected()).toBeNull();
    });
  });

  it("mode.row-names-thread: killing a thread no poll has listed yet asks and archives it", async () => {
    // It lives only in the pending map until the next poll. The tmux path
    // would push an undo entry for a tmux session that never existed and
    // DELETE it after the grace window with no question asked.
    const api = new T3Api();
    await withStore(api, async (store) => {
      await store.refresh();
      const made = await store.createT3({ dir: "", prompt: "Fix login bug" });
      await store.kill(made!.name);
      expect(asked).toHaveLength(1);
      expect(asked[0]).toContain("Fix login bug");
      expect(api.archived).toEqual([made!.name]);
      expect(api.killed).toEqual([]);
      expect(store.killing(made!.name)).toBe(false);
    });
  });

  it("says why an archive failed", async () => {
    const api = new T3Api();
    api.refuse = new ApiError(502, "T3 did not answer: connection refused");
    await withStore(api, async (store) => {
      await store.refresh();
      expect(await store.archive(T3)).toBe(false);
      expect(store.toast()).toContain("connection refused");
      expect(store.sessions.some((s) => s.name === T3)).toBe(true);
    });
  });

  it("starts a thread in T3 and hands back its links", async () => {
    const api = new T3Api();
    await withStore(api, async (store) => {
      const made = await store.createT3({ dir: "/srv/a", prompt: "hi", project: "p" });
      expect(made?.url).toBe("https://x/y");
      expect(api.created).toEqual([{ dir: "/srv/a", prompt: "hi", project: "p" }]);
    });
  });

  it("mode.in-pane: a created thread is pending with its url before any poll lists it", async () => {
    const api = new T3Api();
    await withStore(api, async (store) => {
      const made = await store.createT3({ dir: "", prompt: "hi" });
      expect(store.pendingT3().get(made!.name)).toMatchObject({
        url: made!.url,
        appUrl: made!.appUrl,
      });
      // The poll that lists it retires the pending entry.
      api.sessionsVal = [...api.sessionsVal, t3({ name: made!.name })];
      await store.refresh();
      expect(store.pendingT3().has(made!.name)).toBe(false);
    });
  });

  it("a refused create toasts and answers null", async () => {
    const api = new T3Api();
    api.refuse = new ApiError(404, "no T3 server for wizard");
    await withStore(api, async (store) => {
      expect(await store.createT3({ dir: "", prompt: "hi" })).toBeNull();
      expect(store.toast()).toContain("no T3 server");
    });
  });
});

describe("T3 rows and notifications", () => {
  it("are quiet: lobby notifications are for tmux sessions", () => {
    expect(notifySnapshotOf(t3()).quiet).toBe(true);
    expect(notifySnapshotOf(sess("work")).quiet).toBe(false);
  });

  it("mode.in-pane: the tab title names a T3 thread as T3, not tmux", () => {
    const sessions = [
      notifySnapshotOf(t3({ title: "Fix login bug" })),
      notifySnapshotOf(sess("work")),
    ];
    const title = composeTitle({
      sessions,
      attentionSession: null,
      activeSession: t3().name,
      osUser: "wizard",
      baseTitle: "terminal-lobby",
    });
    expect(title).toBe("T3: Fix login bug");
    expect(
      composeTitle({
        sessions,
        attentionSession: null,
        activeSession: "work",
        osUser: "wizard",
        baseTitle: "",
      }),
    ).toBe("tmux: wizard/work");
  });
});

describe("next/previous session chords", () => {
  it("mode.in-pane: step onto T3 rows, which open in the pane", () => {
    const rows = [sess("a"), t3(), sess("b")];
    const select = vi.fn();
    let current = "a";
    const store = {
      selected: () => ({ name: current }),
      model: () => ({ groups: [{ kind: "ungrouped", name: "", sessions: rows }], foreign: [] }),
      sessions: rows,
      select: (n: string) => {
        select(n);
        current = n;
      },
    } as unknown as LobbyStore;
    const run = createRunAppCommand({
      store,
      palette: { isOpen: () => false, close: () => {} } as unknown as PaletteController,
      help: { isOpen: () => false, open: () => {}, close: () => {}, toggle: () => {} },
      toggleSidebar: () => {},
      focusNewSession: () => {},
      notify: () => {},
      openGallery: () => {},
      pasteToTerminal: () => true,
      toggleDock: () => {},
    });
    run("session.next");
    expect(select).toHaveBeenLastCalledWith(T3);
    run("session.next");
    expect(select).toHaveBeenLastCalledWith("b");
    run("session.prev");
    expect(select).toHaveBeenLastCalledWith(T3);
    expect(opened).toEqual([]);
  });
});
