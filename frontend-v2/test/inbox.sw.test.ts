import { describe, it, expect, vi } from "vitest";
import { readFileSync } from "node:fs";
import { resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { registerServiceWorker } from "../src/pwa/register";

/**
 * The inbox push end to end through the real worker source (public/sw.js) and
 * the page's half of the tap (pwa/register.ts): specs/001-agent-inbox
 * lobby.push and lobby.bell-count.
 */

const SRC = readFileSync(
  resolve(dirname(fileURLToPath(import.meta.url)), "../public/sw.js"),
  "utf8",
);

interface Client {
  url: string;
  focused: boolean;
  got: unknown[];
  focus: () => Promise<void>;
  postMessage: (msg: unknown, transfer?: unknown[]) => void;
}

function lobby(ack = true): Client {
  const got: unknown[] = [];
  return {
    url: "http://x/",
    focused: true,
    got,
    focus: vi.fn(async () => {}),
    postMessage: (msg, transfer) => {
      got.push(msg);
      const port = transfer?.[0] as MessagePort | undefined;
      if (ack && port) port.postMessage({ type: "tl-activate-ack" });
    },
  };
}

/** tl-badge/seen with a live `counts` row; every other database is empty. */
function fakeIndexedDB(rows: Map<string, unknown>) {
  return {
    open: (name: string) => {
      const req: Record<string, unknown> = {};
      const store = {
        get: (k: string) => ({ result: name === "tl-badge" ? rows.get(k) : undefined }),
        put: (v: unknown, k: string) => {
          if (name === "tl-badge") rows.set(k, v);
        },
        delete: () => {},
      };
      const tx: Record<string, unknown> = { objectStore: () => store };
      req.result = { transaction: () => tx, close: () => {}, createObjectStore: () => {} };
      setTimeout(() => {
        (req.onsuccess as (() => void) | undefined)?.();
        setTimeout(() => (tx.oncomplete as (() => void) | undefined)?.(), 0);
      }, 0);
      return req;
    },
  };
}

function loadWorker(clients: Client[], rows = new Map<string, unknown>()) {
  const listeners = new Map<string, (e: unknown) => void>();
  const navigator = { setAppBadge: vi.fn(async () => {}), clearAppBadge: vi.fn(async () => {}) };
  const openWindow = vi.fn(async () => null);
  const self = {
    addEventListener: (t: string, fn: (e: unknown) => void) => listeners.set(t, fn),
    skipWaiting: vi.fn(),
    navigator,
    location: { origin: "https://t.example", protocol: "https:" },
    registration: { showNotification: vi.fn(async () => {}) },
    clients: { matchAll: vi.fn(async () => clients), openWindow },
  };
  const fetch = vi.fn(async () => ({ ok: true, status: 200, text: async () => "" }));
  new Function("self", "indexedDB", "MessageChannel", "setTimeout", "URL", "atob", "fetch", SRC)(
    self,
    fakeIndexedDB(rows),
    MessageChannel,
    setTimeout,
    URL,
    (s: string) => s,
    fetch,
  );
  return { listeners, self, navigator, openWindow, rows };
}

async function push(listeners: Map<string, (e: unknown) => void>, data: Record<string, unknown>) {
  const waits: Promise<unknown>[] = [];
  listeners.get("push")!({
    data: { json: () => data },
    waitUntil: (p: Promise<unknown>) => waits.push(p),
  });
  await Promise.all(waits);
}

async function tap(listeners: Map<string, (e: unknown) => void>, data: Record<string, unknown>) {
  const waits: Promise<unknown>[] = [];
  listeners.get("notificationclick")!({
    notification: { close: vi.fn(), data },
    waitUntil: (p: Promise<unknown>) => waits.push(p),
  });
  await Promise.all(waits);
}

/** The payload tmux-api builds for an inbox push, as Chrome hands it over. */
/** tmux-api's inbox push without its `unread`, as when it could not read the
 *  list (inbox_push.go; TestInboxPushPayloadMatchesServiceWorker pins the
 *  flat keys). */
const inboxPayload = {
  kind: "inbox",
  title: "Viktor sent you a message",
  body: "Does the tv app still use the old stream host?",
  tag: "tl-inbox-7",
  session: "",
  url: "/?inbox=7",
  inbox: 7,
  web_push: 8030,
  notification: {
    title: "Viktor sent you a message",
    body: "Does the tv app still use the old stream host?",
    navigate: "https://t.example/?inbox=7",
    tag: "tl-inbox-7",
    data: { session: "", inbox: 7 },
  },
};

describe("an inbox push in the worker", () => {
  // lobby.push
  it("shows the notification and carries the conversation for the tap", async () => {
    const { listeners, self } = loadWorker([]);
    await push(listeners, inboxPayload);
    expect(self.registration.showNotification).toHaveBeenCalledWith(
      "Viktor sent you a message",
      expect.objectContaining({ data: { session: null, inbox: 7 } }),
    );
  });

  // lobby.push
  it("reads a flat inbox id too", async () => {
    const { listeners, self } = loadWorker([]);
    await push(listeners, { title: "t", body: "b", tag: "x", session: "", inbox: 12 });
    expect(self.registration.showNotification).toHaveBeenCalledWith(
      "t",
      expect.objectContaining({ data: { session: null, inbox: 12 } }),
    );
  });

  // lobby.push
  it("opens the lobby at /?inbox=<conversation> when no lobby is open", async () => {
    const { listeners, openWindow } = loadWorker([]);
    await tap(listeners, { session: null, inbox: 7 });
    expect(openWindow).toHaveBeenCalledWith("/?inbox=7");
  });

  // lobby.push
  it("asks an open lobby to open the panel on the conversation", async () => {
    const app = lobby();
    const { listeners, openWindow } = loadWorker([app]);
    await tap(listeners, { session: null, inbox: 7 });
    expect(app.got).toEqual([{ type: "tl-open-inbox", conversation: 7 }]);
    expect(app.focus).toHaveBeenCalled();
    expect(openWindow).not.toHaveBeenCalled();
  });

  // lobby.bell-count
  it("adds the new message to the badge the page last painted, and remembers it", async () => {
    const rows = new Map<string, unknown>([["counts", { sessions: 2, inbox: 1 }]]);
    const { listeners, navigator } = loadWorker([], rows);
    await push(listeners, inboxPayload);
    expect(navigator.setAppBadge).toHaveBeenLastCalledWith(4);
    await push(listeners, inboxPayload);
    expect(navigator.setAppBadge).toHaveBeenLastCalledWith(5);
    expect(rows.get("counts")).toMatchObject({ sessions: 2, inbox: 3 });
  });

  // lobby.bell-count
  it("paints the exact unread total an inbox push carries, not the stale count plus one", async () => {
    // The page last stored 2 unread; both were then read from the CLI. The
    // third message's push says 1 is unread, and that is what the icon shows.
    const rows = new Map<string, unknown>([["counts", { sessions: 0, inbox: 2 }]]);
    const { listeners, navigator } = loadWorker([], rows);
    await push(listeners, { ...inboxPayload, unread: 1 });
    expect(navigator.setAppBadge).toHaveBeenLastCalledWith(1);
    expect(rows.get("counts")).toMatchObject({ sessions: 0, inbox: 1 });
  });

  // lobby.bell-count
  it("reads the unread total from a declarative push's notification data", async () => {
    const rows = new Map<string, unknown>([["counts", { sessions: 1, inbox: 4 }]]);
    const { listeners, navigator } = loadWorker([], rows);
    const waits: Promise<unknown>[] = [];
    listeners.get("push")!({
      data: null,
      notification: {
        title: "Viktor sent you a message",
        body: "b",
        tag: "tl-inbox-7",
        data: { session: "", inbox: 7, unread: 2 },
      },
      waitUntil: (p: Promise<unknown>) => waits.push(p),
    });
    await Promise.all(waits);
    expect(navigator.setAppBadge).toHaveBeenLastCalledWith(3);
    expect(rows.get("counts")).toMatchObject({ sessions: 1, inbox: 2 });
  });

  // lobby.bell-count
  it("takes the inbox half from a session push that carries the unread total", async () => {
    const rows = new Map<string, unknown>([["counts", { sessions: 0, inbox: 3 }]]);
    const { listeners, navigator } = loadWorker([], rows);
    await push(listeners, { title: "t", body: "b", tag: "tl-a", session: "a", badge: 1, unread: 0 });
    expect(navigator.setAppBadge).toHaveBeenLastCalledWith(1);
    expect(rows.get("counts")).toMatchObject({ inbox: 0 });
  });

  // lobby.bell-count
  it("keeps unread messages in the badge when a session push repaints it", async () => {
    const rows = new Map<string, unknown>([["counts", { sessions: 0, inbox: 2 }]]);
    const { listeners, navigator } = loadWorker([], rows);
    await push(listeners, { title: "t", body: "b", tag: "tl-a", session: "a", badge: 1 });
    expect(navigator.setAppBadge).toHaveBeenLastCalledWith(3);
  });
});

describe("the page's half of an inbox tap", () => {
  function stubServiceWorker() {
    const target = new EventTarget();
    Object.defineProperty(navigator, "serviceWorker", {
      value: {
        register: async () => ({}),
        addEventListener: target.addEventListener.bind(target),
        removeEventListener: target.removeEventListener.bind(target),
      },
      configurable: true,
      writable: true,
    });
    return (data: unknown) => {
      const ch = new MessageChannel();
      const acks: unknown[] = [];
      ch.port1.onmessage = (e) => acks.push(e.data);
      target.dispatchEvent(new MessageEvent("message", { data, ports: [ch.port2] }));
      return { acks, close: () => ch.port1.close() };
    };
  }

  // lobby.push
  it("opens the panel on the conversation and acknowledges the worker", async () => {
    const post = stubServiceWorker();
    const opened: number[] = [];
    const h = registerServiceWorker({
      onActivateSession: () => true,
      onOpenInbox: (c) => {
        opened.push(c);
        return true;
      },
    });
    const m = post({ type: "tl-open-inbox", conversation: 7 });
    await new Promise((r) => setTimeout(r, 10));
    expect(opened).toEqual([7]);
    expect(m.acks).toEqual([{ type: "tl-activate-ack" }]);
    m.close();
    h.dispose();
  });

  it("ignores a malformed conversation and stays silent when declined", async () => {
    const post = stubServiceWorker();
    const opened: number[] = [];
    const h = registerServiceWorker({
      onActivateSession: () => true,
      onOpenInbox: (c) => {
        opened.push(c);
        return false;
      },
    });
    const bad = post({ type: "tl-open-inbox", conversation: "7" });
    const declined = post({ type: "tl-open-inbox", conversation: 8 });
    await new Promise((r) => setTimeout(r, 10));
    expect(opened).toEqual([8]);
    expect(bad.acks).toEqual([]);
    expect(declined.acks).toEqual([]);
    bad.close();
    declined.close();
    h.dispose();
  });
});
