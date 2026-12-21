import { describe, it, expect, vi, afterEach } from "vitest";

/**
 * lobby.as-the-person: an admin acting as emo (`?as=emo`) reaches emo's inbox.
 * The tab's act-as travels on every inbox call exactly as on every other lobby
 * call, and tmux-api's resolveOSUser decides whether it is honoured.
 *
 * config.ts reads `?as=` once, at module load, so the module is loaded fresh
 * under a location that carries it.
 */
afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
  vi.resetModules();
});

describe("inbox calls under act-as", () => {
  // lobby.as-the-person
  it("carry ?as=<user> on the list, read, reply and handoff routes", async () => {
    window.history.replaceState(null, "", "/?as=emo");
    vi.resetModules();
    const urls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        urls.push(url);
        if (url.includes("/handoff?")) return new Response(JSON.stringify({ prompt: "p" }));
        if (url.includes("/reply"))
          return new Response(
            JSON.stringify({ conversation: 1, message: 2, hop: 1, watch: "", with_display: "V" }),
          );
        if (url.includes("/read")) return new Response(JSON.stringify({ messages: [], more: 0 }));
        if (url.includes("/handoff")) return new Response(JSON.stringify({ sent: true }));
        if (url.includes("/prompt/")) return new Response(null, { status: 204 });
        return new Response(JSON.stringify({ conversations: [], more: 0, unread: 0 }));
      }),
    );
    const { inboxApi } = await import("../src/lib/inbox-api");
    await inboxApi.unread();
    await inboxApi.list(20);
    await inboxApi.read([1]);
    await inboxApi.reply(1, "x");
    await inboxApi.handoffPrompt(1);
    await inboxApi.handoffToThread(1, "t");
    await inboxApi.promptSession("s", "p", { tool: "claude", awaitReady: false });
    expect(urls).toHaveLength(7);
    for (const u of urls) expect(u).toMatch(/[?&]as=emo(&|$)/);
  });
});
