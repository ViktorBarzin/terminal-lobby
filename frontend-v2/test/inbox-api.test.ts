import { describe, it, expect, vi, afterEach } from "vitest";
import { inboxApi, InboxError } from "../src/lib/inbox-api";

/**
 * The lobby's inbox client (lib/inbox-api.ts) against tmux-api's
 * /api/sessions/inbox/* routes (specs/001-agent-inbox contracts, "Lobby
 * routes"). The bytes on the wire are what tmux-api reads, so they are what is
 * asserted.
 */

interface Sent {
  url: string;
  method: string;
  body: unknown;
}

function stubFetch(answer: (url: string) => Response): Sent[] {
  const sent: Sent[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      sent.push({
        url,
        method: init?.method ?? "GET",
        body: typeof init?.body === "string" ? JSON.parse(init.body) : null,
      });
      return answer(url);
    }),
  );
  return sent;
}

const json = (v: unknown, status = 200) =>
  new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });

afterEach(() => vi.unstubAllGlobals());

describe("inboxApi", () => {
  // lobby.bell-count
  it("reads the unread count from GET /api/sessions/inbox/unread", async () => {
    const sent = stubFetch(() => json({ unread: 3 }));
    expect(await inboxApi.unread()).toBe(3);
    expect(sent[0]).toMatchObject({ url: "/api/sessions/inbox/unread", method: "GET" });
  });

  // lobby.bell-panel
  it("lists conversations with a limit and parses them", async () => {
    const sent = stubFetch(() =>
      json({
        conversations: [
          {
            id: 7,
            with: "wizard",
            with_display: "Viktor",
            topic: "Old stream host?",
            unread: 1,
            total: 2,
            messages: [
              {
                id: 42,
                sender: "wizard",
                created_at: "2026-12-21T14:02:00Z",
                read_at: null,
                first_line: "Old stream host?",
              },
            ],
          },
        ],
        more: 0,
      }),
    );
    const list = await inboxApi.list(50);
    expect(sent[0]!.url).toBe("/api/sessions/inbox/list?limit=50");
    expect(list.conversations[0]!.with_display).toBe("Viktor");
    expect(list.conversations[0]!.messages[0]!.read_at).toBeNull();
  });

  // lobby.open-in-panel
  it("marks messages read with POST read carrying only the ids", async () => {
    const sent = stubFetch(() =>
      json({
        messages: [
          {
            id: 42,
            conversation: 7,
            topic: "t",
            sender: "wizard",
            sender_display: "Viktor",
            recipient: "emo",
            hop: 1,
            by_person: false,
            created_at: "2026-12-21T14:02:00Z",
            body: "Does the tv app still use the old stream host?",
            read: { at: "2026-12-21T14:03:00Z", tool: "lobby", session: "", first: true },
            files: [{ name: "a.png", size: 2048, mime: "image/png", data: "AAAA" }],
          },
        ],
        more: 0,
      }),
    );
    const read = await inboxApi.read([42]);
    expect(sent[0]).toMatchObject({ url: "/api/sessions/inbox/read", method: "POST" });
    // tmux-api sets tool and session; the browser names neither.
    expect(sent[0]!.body).toEqual({ ids: [42] });
    expect(read.messages[0]!.body).toContain("old stream host");
    expect(read.messages[0]!.files[0]).toEqual({ name: "a.png", size: 2048, expired: false });
  });

  // lobby.reply-as-person
  it("replies with POST reply {message, text} and nothing that names a person or tool", async () => {
    const sent = stubFetch(() =>
      json({ conversation: 7, message: 43, hop: 1, watch: "w", with_display: "Viktor" }),
    );
    const res = await inboxApi.reply(42, "yes, still the old host");
    expect(sent[0]).toMatchObject({ url: "/api/sessions/inbox/reply", method: "POST" });
    expect(sent[0]!.body).toEqual({ message: 42, text: "yes, still the old host" });
    expect(res.hop).toBe(1);
  });

  // lobby.pass-existing
  it("fetches the hand-off prompt from GET handoff?message=", async () => {
    const sent = stubFetch(() => json({ prompt: "Viktor sent you agent message 42" }));
    expect(await inboxApi.handoffPrompt(42)).toBe("Viktor sent you agent message 42");
    expect(sent[0]!.url).toBe("/api/sessions/inbox/handoff?message=42");
  });

  // lobby.pass-existing
  it("passes a message to a T3 thread with POST handoff {message, thread}", async () => {
    const sent = stubFetch(() => json({ sent: true }));
    await inboxApi.handoffToThread(42, "thread-1");
    expect(sent[0]).toMatchObject({ url: "/api/sessions/inbox/handoff", method: "POST" });
    expect(sent[0]!.body).toEqual({ message: 42, thread: "thread-1" });
  });

  // lobby.pass-existing
  it("passes a prompt to a terminal session through session-events POST /prompt", async () => {
    const sent = stubFetch(() => new Response(null, { status: 204 }));
    await inboxApi.promptSession("tv-fix", "read message 42", {
      tool: "claude",
      awaitReady: false,
    });
    expect(sent[0]).toMatchObject({ url: "/prompt/tv-fix", method: "POST" });
    expect(sent[0]!.body).toEqual({ text: "read message 42" });
  });

  // lobby.pass-existing
  it("names the harness for a codex or pi session, which have no Claude mod", async () => {
    const sent = stubFetch(() => new Response(null, { status: 204 }));
    await inboxApi.promptSession("cx", "read message 42", { tool: "codex", awaitReady: false });
    await inboxApi.promptSession("p1", "read message 42", { tool: "pi", awaitReady: false });
    expect(sent.map((s) => s.body)).toEqual([
      { text: "read message 42", tool: "codex" },
      { text: "read message 42", tool: "pi" },
    ]);
  });

  // lobby.pass-existing
  it("holds a woken session's prompt for its input line, and tries again on 503", async () => {
    const answers = [503, 503, 204];
    const sent = stubFetch(() => new Response(null, { status: answers.shift() ?? 204 }));
    await inboxApi.promptSession("tv", "read message 42", { tool: "claude", awaitReady: true });
    expect(sent).toHaveLength(3);
    expect(sent[0]!.body).toEqual({ text: "read message 42", awaitReady: true });
  });

  // lobby.pass-existing
  it("says what the session is showing when the prompt guard refuses", async () => {
    stubFetch(() => json({ applied: false, reason: "menu-open" }, 409));
    const err = (await inboxApi
      .promptSession("cx", "x", { tool: "codex", awaitReady: false })
      .catch((e: unknown) => e)) as InboxError;
    expect(err.code).toBe("menu-open");
    expect(err.message).toMatch(/showing a menu/);
  });

  // lobby.pass-existing
  it("does not call a plain 409 a dialog", async () => {
    stubFetch(() => new Response("session tv is suspended", { status: 409 }));
    const err = (await inboxApi
      .promptSession("tv", "x", { tool: "claude", awaitReady: false })
      .catch((e: unknown) => e)) as InboxError;
    expect(err.message).toBe("That session did not take the prompt (HTTP 409).");
  });

  // lobby.open-in-panel
  it("asks for unread conversations only with &unread=1", async () => {
    const sent = stubFetch(() => json({ conversations: [], more: 0 }));
    await inboxApi.list(200, true);
    expect(sent[0]!.url).toBe("/api/sessions/inbox/list?limit=200&unread=1");
  });

  it("raises the agent-api refusal as an InboxError with its code and sentence", async () => {
    stubFetch(() =>
      json(
        { error: "inbox_unavailable", message: "The inbox service (agent-api) is not running." },
        503,
      ),
    );
    const err = await inboxApi.unread().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(InboxError);
    expect((err as InboxError).code).toBe("inbox_unavailable");
    expect((err as InboxError).status).toBe(503);
    expect((err as InboxError).message).toBe("The inbox service (agent-api) is not running.");
  });

  it("names the status when the server sent no refusal body", async () => {
    stubFetch(() => new Response("nope", { status: 502 }));
    const err = (await inboxApi.list(20).catch((e: unknown) => e)) as InboxError;
    expect(err.code).toBe("http_502");
  });
});
