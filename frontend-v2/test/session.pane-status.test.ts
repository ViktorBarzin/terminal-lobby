/**
 * The store's pane read asks session-events for the statusLine rows too
 * (specs/004-text-view-footer, contracts/pane-and-machine.md): `?status=1`,
 * and a `status` that is not a list of strings reads as unknown (null), which
 * the Text view takes as "keep the last row".
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { createRoot } from "solid-js";
import { createSessionStore } from "../src/store/session";

const g = globalThis as unknown as { EventSource?: unknown };
const realES = g.EventSource;

afterEach(() => {
  g.EventSource = realES;
  vi.unstubAllGlobals();
});

function mount(paneBody: unknown) {
  g.EventSource = class {
    onopen = null;
    onerror = null;
    onmessage = null;
    close(): void {}
    addEventListener(): void {}
    removeEventListener(): void {}
  };
  vi.stubGlobal("requestAnimationFrame", () => 1);
  const urls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      urls.push(url);
      if (url.includes("/pane/")) {
        return { ok: true, status: 200, json: async () => paneBody } as unknown as Response;
      }
      return { ok: true, status: 204 } as unknown as Response;
    }),
  );
  let store!: ReturnType<typeof createSessionStore>;
  let dispose!: () => void;
  createRoot((d) => {
    dispose = d;
    store = createSessionStore("s");
  });
  return { store, dispose, paneUrls: () => urls.filter((u) => u.includes("/pane/")) };
}

describe("store.pane(): the statusLine rows", () => {
  it("chips.follow-pane: asks for status=1 and hands the rows back", async () => {
    const { store, dispose, paneUrls } = mount({ pane: "p", state: "done", status: ["a | b"] });
    expect(await store.pane()).toEqual({ pane: "p", state: "done", status: ["a | b"] });
    expect(paneUrls()).toHaveLength(1);
    expect(new URL(paneUrls()[0]!, "http://x").searchParams.get("status")).toBe("1");
    dispose();
  });

  it("chips.keep-last: a missing or malformed status reads as unknown, not as no rows", async () => {
    for (const status of [undefined, null, "a | b", [1, 2]]) {
      const { store, dispose } = mount({ pane: "p", state: "done", status });
      expect((await store.pane())?.status, JSON.stringify(status)).toBeNull();
      dispose();
    }
  });
});
