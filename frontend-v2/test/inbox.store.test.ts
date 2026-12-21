import { describe, it, expect } from "vitest";
import { createRoot, createSignal } from "solid-js";
import { createInboxStore } from "../src/store/inbox";
import { InboxError, type InboxApi } from "../src/lib/inbox-api";

function fakeApi(counts: (number | Error)[]): InboxApi & { calls: number } {
  const api = {
    calls: 0,
    async unread() {
      const next = counts[Math.min(api.calls, counts.length - 1)]!;
      api.calls++;
      if (next instanceof Error) throw next;
      return next;
    },
    list: async () => ({ conversations: [], more: 0 }),
    read: async () => ({ messages: [], more: 0 }),
    reply: async () => ({ conversation: 0, message: 0, hop: 1, with_display: "" }),
    handoffPrompt: async () => "",
    handoffToThread: async () => {},
    promptSession: async () => {},
  };
  return api;
}

const flush = () => new Promise((r) => setTimeout(r, 0));

describe("createInboxStore", () => {
  // lobby.bell-count
  it("reads the unread count on every sessions poll", async () => {
    const api = fakeApi([2, 3]);
    const [polls, setPolls] = createSignal(0);
    const store = createRoot(() => createInboxStore({ polls, api }));
    expect(store.unread()).toBe(0);
    setPolls(1);
    await flush();
    expect(store.unread()).toBe(2);
    setPolls(2);
    await flush();
    expect(store.unread()).toBe(3);
  });

  it("waits for the first poll before asking", async () => {
    const api = fakeApi([5]);
    const [polls] = createSignal(0);
    createRoot(() => createInboxStore({ polls, api }));
    await flush();
    expect(api.calls).toBe(0);
  });

  it("keeps the last count when the inbox is unavailable, and says so", async () => {
    const api = fakeApi([
      4,
      new InboxError("inbox_unavailable", "The inbox service (agent-api) is not running.", 503),
    ]);
    const store = createRoot(() => createInboxStore({ api }));
    await store.refresh();
    await store.refresh();
    expect(store.unread()).toBe(4);
    expect(store.error()).toBe("The inbox service (agent-api) is not running.");
  });

  // lobby.push
  it("opens the panel on one conversation, and back to the list", () => {
    const store = createRoot(() => createInboxStore({ api: fakeApi([0]) }));
    store.show(7);
    expect(store.open()).toBe(true);
    expect(store.conversation()).toBe(7);
    store.back();
    expect(store.conversation()).toBeNull();
    expect(store.open()).toBe(true);
    store.setOpen(false);
    expect(store.open()).toBe(false);
  });

  // lobby.push: a second push tap on the open conversation asks for it again.
  it("counts a show of the conversation already shown, and only that", () => {
    const store = createRoot(() => createInboxStore({ api: fakeApi([0]) }));
    store.show(7);
    expect(store.reshown()).toBe(0);
    store.show(7);
    expect(store.reshown()).toBe(1);
    store.show(8);
    expect(store.reshown()).toBe(1);
    expect(store.conversation()).toBe(8);
  });

  // lobby.bell-panel
  it("opens on the list when the bell is pressed after a conversation was left open", () => {
    const store = createRoot(() => createInboxStore({ api: fakeApi([0]) }));
    store.show(7);
    store.setOpen(false);
    store.toggle();
    expect(store.open()).toBe(true);
    expect(store.conversation()).toBeNull();
  });
});
