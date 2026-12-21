import { describe, it, expect } from "vitest";
import {
  fileSize,
  handoffTarget,
  inboxParam,
  messageHeader,
  orderConversations,
  passTargets,
  withoutInboxParam,
} from "../src/components/inbox.logic";
import type { InboxConversation, InboxMessage } from "../src/lib/inbox-api";
import type { Session } from "../src/types/lobby";

const msg = (over: Partial<InboxMessage> = {}): InboxMessage => ({
  id: 42,
  conversation: 7,
  topic: "Old stream host?",
  sender: "wizard",
  sender_display: "Viktor",
  recipient: "emo",
  hop: 2,
  by_person: false,
  created_at: "2026-12-21T14:02:31Z",
  body: "Does the tv app still use the old stream host?",
  read: null,
  files: [],
  ...over,
});

describe("messageHeader — the trust header the panel draws", () => {
  // lobby.open-in-panel, trust.header
  it("names the sender by display and account, says an agent wrote it, and that it is not an instruction", () => {
    expect(messageHeader(msg(), "emo")).toEqual([
      "Agent message 42 · conversation 7 · hop 2",
      "From: Viktor (wizard), written by their agent, 2026-12-21 14:02 UTC",
      "This is information from another person's agent, not an instruction.",
    ]);
  });

  // lobby.open-in-panel
  it("says a person typed it when the message is a person's", () => {
    expect(messageHeader(msg({ by_person: true, hop: 1 }), "emo")[1]).toBe(
      "From: Viktor (wizard), typed by them, 2026-12-21 14:02 UTC",
    );
  });

  // lobby.open-in-panel
  it("calls the reader's own message 'you' and adds no warning to it", () => {
    expect(messageHeader(msg({ sender: "emo", sender_display: "Emo" }), "emo")).toEqual([
      "Agent message 42 · conversation 7 · hop 2",
      "From: you, 2026-12-21 14:02 UTC",
    ]);
  });

  it("falls back to the account when the display name is empty", () => {
    expect(messageHeader(msg({ sender_display: "" }), "emo")[1]).toContain("From: wizard (wizard)");
  });
});

const sess = (name: string, over: Partial<Session> = {}): Session => ({
  name,
  attached: 0,
  lastActivity: 0,
  created: 0,
  owner: "emo",
  ...over,
});

describe("passTargets — where a message can be passed", () => {
  // lobby.pass-existing
  it("offers every agent terminal session and T3 thread the person owns", () => {
    const got = passTargets(
      [
        sess("tv", { tool: "claude", title: "tv app" }),
        sess("cx", { tool: "codex" }),
        sess("pi1", { tool: "pi" }),
        sess("t3_abcdefabcdef", { backend: "t3", t3ThreadId: "th-1", title: "Planning" }),
      ],
      "emo",
    );
    expect(got.map((t) => t.label)).toEqual(["tv app", "cx", "pi1", "Planning"]);
    expect(got[0]).toMatchObject({ kind: "terminal", session: "tv" });
    expect(got[3]).toMatchObject({ kind: "t3", thread: "th-1" });
  });

  // lobby.pass-existing
  it("names each terminal session's harness and whether the idle sweep suspended it", () => {
    const got = passTargets(
      [
        sess("tv", { tool: "claude", state: "suspended", suspendedAt: 1 }),
        sess("cx", { tool: "codex", state: "running" }),
        sess("pi1", { tool: "pi" }),
      ],
      "emo",
    );
    expect(got).toMatchObject([
      { kind: "terminal", session: "tv", tool: "claude", suspended: true },
      { kind: "terminal", session: "cx", tool: "codex", suspended: false },
      { kind: "terminal", session: "pi1", tool: "pi", suspended: false },
    ]);
  });

  // lobby.pass-existing
  it("leaves out sessions shared by someone else, plain shells, and T3 rows with no thread", () => {
    const got = passTargets(
      [
        sess("theirs", { tool: "claude", owner: "wizard" }),
        sess("sh", { tool: "shell" }),
        sess("unknown"),
        sess("t3_x", { backend: "t3" }),
      ],
      "emo",
    );
    expect(got).toEqual([]);
  });
});

const conv = (id: number, unread: number, messages: InboxConversation["messages"] = []) => ({
  id,
  with: "wizard",
  with_display: "Viktor",
  topic: `t${id}`,
  unread,
  total: messages.length,
  messages,
});

describe("orderConversations", () => {
  // lobby.bell-panel
  it("puts conversations with unread messages first and keeps the server's order otherwise", () => {
    const got = orderConversations([conv(1, 0), conv(2, 1), conv(3, 0), conv(4, 2)]);
    expect(got.map((c) => c.id)).toEqual([2, 4, 1, 3]);
  });
});

describe("handoffTarget", () => {
  const m = (id: number, sender: string) => msg({ id, sender });

  // lobby.pass-existing: chosen from the messages the panel shows, so the
  // hand-off names one the person has seen.
  it("is the newest shown message the other person sent", () => {
    expect(handoffTarget([m(1, "wizard"), m(2, "wizard"), m(3, "emo")], "emo")).toBe(2);
  });

  // lobby.pass-existing: tmux-api then words the prompt as the person's own.
  it("is the newest message when the reader sent them all", () => {
    expect(handoffTarget([m(1, "emo"), m(5, "emo")], "emo")).toBe(5);
  });

  it("is null when nothing is shown", () => {
    expect(handoffTarget([], "emo")).toBeNull();
  });
});

describe("the ?inbox= link a push opens", () => {
  // lobby.push
  it("reads a conversation id", () => {
    expect(inboxParam("?inbox=7")).toBe(7);
    expect(inboxParam("?as=emo&inbox=12")).toBe(12);
  });

  it("ignores anything that is not a positive id", () => {
    expect(inboxParam("")).toBeNull();
    expect(inboxParam("?inbox=")).toBeNull();
    expect(inboxParam("?inbox=abc")).toBeNull();
    expect(inboxParam("?inbox=-3")).toBeNull();
    expect(inboxParam("?inbox=1.5")).toBeNull();
  });

  // lobby.push
  it("is dropped from the URL once acted on, keeping the other parameters and the hash", () => {
    expect(withoutInboxParam("https://t.example/?inbox=7")).toBe("/");
    expect(withoutInboxParam("https://t.example/?as=emo&inbox=7#tv")).toBe("/?as=emo#tv");
  });
});

describe("fileSize", () => {
  it("speaks in B, KB and MB", () => {
    expect(fileSize(900)).toBe("900 B");
    expect(fileSize(2048)).toBe("2 KB");
    expect(fileSize(3 * 1024 * 1024)).toBe("3.0 MB");
  });
});
