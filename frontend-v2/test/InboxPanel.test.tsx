import { describe, it, expect, beforeEach } from "vitest";
import { createRoot } from "solid-js";
import { render, fireEvent, waitFor, screen } from "@solidjs/testing-library";
import { InboxBell } from "../src/components/InboxPanel";
import { createInboxStore, type InboxStore } from "../src/store/inbox";
import {
  InboxError,
  type InboxApi,
  type InboxConversation,
  type InboxMessage,
  type InboxReplyResult,
  type PromptSessionOptions,
} from "../src/lib/inbox-api";
import type { NotificationSystem } from "../src/notify/notifications";
import type { Session } from "../src/types/lobby";
import { loadDraft, saveDraft } from "../src/store/drafts";
import { NEW_SESSION_DRAFT_KEY } from "../src/components/NewSessionComposer";
import { createPrefsStore, type PrefsStore } from "../src/store/prefs";

/**
 * The lobby's inbox bell and its panel (specs/001-agent-inbox, User Story 8),
 * driven through what a person sees: the count on the bell, the panel it
 * opens, a conversation inside it, a reply, and passing a message on.
 */

const at = "2026-12-21T14:02:00Z";

const listMsg = (id: number, sender: string, first_line: string, read = false) => ({
  id,
  sender,
  created_at: at,
  read_at: read ? at : null,
  first_line,
});

const conversations = (): InboxConversation[] => [
  {
    id: 3,
    with: "ivanpetrov",
    with_display: "Ivan",
    topic: "Lunch?",
    unread: 0,
    total: 1,
    messages: [listMsg(30, "ivanpetrov", "Lunch?", true)],
  },
  {
    id: 7,
    with: "wizard",
    with_display: "Viktor",
    topic: "Old stream host?",
    unread: 1,
    total: 2,
    messages: [
      listMsg(41, "emo", "Quick question", true),
      listMsg(42, "wizard", "Old stream host?"),
    ],
  },
];

const full = (id: number, sender: string, display: string, body: string): InboxMessage => ({
  id,
  conversation: 7,
  topic: "Old stream host?",
  sender,
  sender_display: display,
  recipient: sender === "emo" ? "wizard" : "emo",
  hop: 1,
  by_person: false,
  created_at: at,
  body,
  read: null,
  files: id === 42 ? [{ name: "plan.png", size: 2048, expired: false }] : [],
});

interface Calls {
  read: number[][];
  reply: [number, string][];
  handoffPrompt: number[];
  thread: [number, string][];
  prompt: [string, string, PromptSessionOptions][];
  unread: number;
  /** Each list call, by whether it asked for unread conversations only. */
  lists: boolean[];
  /** Everything that happened, in order, for the wake-then-send tests. */
  log: string[];
}

/** The inbox the fake serves: its conversations, every message in full, and
 *  what `list?unread=1` answers while ids are still unread. */
interface FakeInbox {
  conversations: () => InboxConversation[];
  messages: InboxMessage[];
  unreadList?: (unreadIds: ReadonlySet<number>) => InboxConversation[];
  /** The messages still unread to the reader; by default the others' ones. */
  unreadIds?: number[];
  /** Set to make every read fail, as when agent-api goes away. */
  readFails?: boolean;
}

const defaultInbox = (): FakeInbox => ({
  conversations,
  messages: [
    full(41, "emo", "Emo", "Quick question"),
    full(42, "wizard", "Viktor", "Does the tv app still use the old stream host?"),
  ],
});

function fakeApi(unread = 1, inboxData: FakeInbox = defaultInbox()) {
  const calls: Calls = {
    read: [],
    reply: [],
    handoffPrompt: [],
    thread: [],
    prompt: [],
    unread: 0,
    lists: [],
    log: [],
  };
  let count = unread;
  const unreadIds = new Set(
    inboxData.unreadIds ??
      inboxData.messages.filter((m) => m.sender !== "emo" && m.read === null).map((m) => m.id),
  );
  const api: InboxApi = {
    async unread() {
      calls.unread++;
      return count;
    },
    async list(_limit, onlyUnread) {
      calls.lists.push(onlyUnread === true);
      if (onlyUnread && inboxData.unreadList) {
        return { conversations: inboxData.unreadList(unreadIds), more: 0 };
      }
      return { conversations: inboxData.conversations(), more: 0 };
    },
    async read(ids) {
      calls.read.push([...ids]);
      if (inboxData.readFails) throw new InboxError("inbox_unavailable", "The inbox is down.", 503);
      // tmux-api's read: the named ids, then every message still unread in
      // the same conversations (readRestOfConversations).
      const convs = new Set(
        inboxData.messages.filter((m) => ids.includes(m.id)).map((m) => m.conversation),
      );
      const rest = inboxData.messages
        .filter((m) => convs.has(m.conversation) && unreadIds.has(m.id))
        .map((m) => m.id);
      const all = new Set([...ids, ...rest]);
      for (const id of all) unreadIds.delete(id);
      count = inboxData.unreadList ? unreadIds.size : 0;
      return { messages: inboxData.messages.filter((m) => all.has(m.id)), more: 0 };
    },
    async reply(message, text): Promise<InboxReplyResult> {
      calls.reply.push([message, text]);
      return { conversation: 7, message: 43, hop: 1, with_display: "Viktor" };
    },
    async handoffPrompt(message) {
      calls.handoffPrompt.push(message);
      return `Viktor sent you agent message ${message} (conversation 7).`;
    },
    async handoffToThread(message, thread) {
      calls.thread.push([message, thread]);
    },
    async promptSession(session, text, opts) {
      calls.log.push(`prompt ${session}`);
      calls.prompt.push([session, text, opts]);
    },
  };
  /** A message arrives: the next count read says n. */
  const setUnread = (n: number) => {
    count = n;
  };
  return { api, calls, setUnread };
}

function fakeNotifications(over: Partial<NotificationSystem> = {}) {
  const state = { toggled: 0, hints: 0, on: false };
  const n = {
    bellMode: "toggle",
    bellOn: () => state.on,
    bellTitle: () => "Push notifications",
    toggleBell: async () => {
      state.toggled++;
    },
    showInstallHint: () => {
      state.hints++;
    },
    ...over,
  } as NotificationSystem;
  return { n, state };
}

const sess = (name: string, over: Partial<Session> = {}): Session => ({
  name,
  attached: 0,
  lastActivity: 0,
  created: 0,
  owner: "emo",
  ...over,
});

function mount(
  opts: {
    unread?: number;
    notifications?: NotificationSystem;
    newSession?: () => void;
    sessions?: Session[];
    inbox?: FakeInbox;
    /** What waking a suspended session answers; absent means no resume. */
    resume?: boolean;
    prefs?: PrefsStore;
  } = {},
) {
  const { api, calls, setUnread } = fakeApi(opts.unread ?? 1, opts.inbox);
  let inbox!: InboxStore;
  let prefs!: PrefsStore;
  createRoot(() => {
    inbox = createInboxStore({ api });
    prefs =
      opts.prefs ??
      createPrefsStore({ fetchImpl: async () => ({ ok: true, json: async () => ({}) }) });
  });
  const sessions = opts.sessions ?? [
    sess("tv-fix", { tool: "claude", title: "tv app" }),
    sess("t3_abcdefabcdef", { backend: "t3", t3ThreadId: "thread-9", title: "Planning" }),
    sess("bash", { tool: "shell" }),
  ];
  const resume =
    opts.resume === undefined
      ? undefined
      : async (name: string) => {
          calls.log.push(`resume ${name}`);
          return opts.resume === true;
        };
  const utils = render(() => (
    <InboxBell
      inbox={inbox}
      notifications={opts.notifications}
      sessions={() => sessions}
      me={() => "emo"}
      phone={() => false}
      onNewSession={opts.newSession}
      resume={resume}
      prefs={prefs}
    />
  ));
  return { ...utils, inbox, calls, setUnread, prefs };
}

beforeEach(() => localStorage.clear());

describe("<InboxBell> — the count", () => {
  // lobby.bell-count
  it("shows the unread count on the bell, and none at zero", async () => {
    const { inbox, container } = mount({ unread: 2 });
    expect(container.querySelector(".tl-inbox-count")).toBeNull();
    await inbox.refresh();
    await waitFor(() => expect(container.querySelector(".tl-inbox-count")?.textContent).toBe("2"));
    expect(screen.getByRole("button", { name: /Notifications, 2 unread/ })).toBeTruthy();
  });
});

describe("<InboxBell> — the panel", () => {
  // lobby.bell-panel
  it("opens a panel whose top is the push switch the bell used to be", async () => {
    const { n, state } = fakeNotifications();
    mount({ notifications: n });
    fireEvent.click(screen.getByRole("button", { name: /Notifications/ }));
    const panel = await screen.findByRole("dialog", { name: "Messages" });
    const sw = panel.querySelector<HTMLInputElement>('input[role="switch"]')!;
    expect(sw).toBeTruthy();
    expect(sw.checked).toBe(false);
    // The switch is the panel's first control.
    expect(panel.querySelector("input, button:not(.tl-inbox-close)")).toBe(sw);
    fireEvent.change(sw, { target: { checked: true } });
    expect(state.toggled).toBe(1);
  });

  // lobby.bell-panel
  it("keeps the install hint where push needs the app installed", async () => {
    const { n, state } = fakeNotifications({ bellMode: "install-hint" });
    mount({ notifications: n });
    fireEvent.click(screen.getByRole("button", { name: /Notifications/ }));
    fireEvent.click(await screen.findByRole("button", { name: /Install to Home Screen/ }));
    expect(state.hints).toBe(1);
  });

  const autoAnswerCases: [string, NotificationSystem | undefined][] = [
    ["push switch shown", fakeNotifications().n],
    ["install hint", fakeNotifications({ bellMode: "install-hint" }).n],
    ["push row hidden", fakeNotifications({ bellMode: "hidden" }).n],
    ["no notification system", undefined],
  ];
  for (const [name, n] of autoAnswerCases) {
    it(`auto.default-on: the panel shows the Agents answer new conversations switch under the push switch, on by default, and toggling it writes notify.autoAnswer=false (${name})`, async () => {
      const { prefs } = mount({ notifications: n });
      fireEvent.click(screen.getByRole("button", { name: /Notifications/ }));
      const panel = await screen.findByRole("dialog", { name: "Messages" });
      const sw = screen.getByRole("switch", { name: "Agents answer new conversations" });
      expect((sw as HTMLInputElement).checked).toBe(true);
      expect(panel.textContent).toContain("Agents answer new conversations");
      // Directly under the push row: the push control, when drawn, comes first,
      // and nothing else sits between the two.
      const controls = [...panel.querySelectorAll("input, button:not(.tl-inbox-close)")];
      const push = panel.querySelector(".tl-inbox-push input, .tl-inbox-push button");
      expect(controls.indexOf(sw)).toBe(push ? controls.indexOf(push) + 1 : 0);
      fireEvent.change(sw, { target: { checked: false } });
      expect(prefs.prefs().notify.autoAnswer).toBe(false);
      await waitFor(() => expect((sw as HTMLInputElement).checked).toBe(false));
    });
  }

  // lobby.bell-panel
  it("lists conversations, unread first", async () => {
    mount();
    fireEvent.click(screen.getByRole("button", { name: /Notifications/ }));
    await screen.findAllByText("Old stream host?");
    const rows = [...document.querySelectorAll(".tl-inbox-row")].map((r) => r.textContent ?? "");
    expect(rows[0]).toContain("Viktor");
    expect(rows[1]).toContain("Ivan");
  });

  // lobby.no-compose
  it("offers no way to start a new conversation", async () => {
    mount();
    fireEvent.click(screen.getByRole("button", { name: /Notifications/ }));
    const panel = await screen.findByRole("dialog", { name: "Messages" });
    await screen.findAllByText("Old stream host?");
    const labels = [...panel.querySelectorAll("button")].map((b) => b.textContent ?? "");
    expect(labels.some((l) => /new message|compose|new conversation/i.test(l))).toBe(false);
    expect(panel.querySelector("textarea")).toBeNull();
  });
});

async function openConversation(m: ReturnType<typeof mount>) {
  fireEvent.click(screen.getByRole("button", { name: /Notifications/ }));
  await screen.findAllByText("Old stream host?");
  fireEvent.click(document.querySelector(".tl-inbox-row.unread")!);
  await screen.findByText("Does the tv app still use the old stream host?");
  return m;
}

describe("<InboxBell> — a conversation", () => {
  // lobby.open-in-panel
  it("opens inside the panel with each message's trust header, and marks it read", async () => {
    const m = await openConversation(mount());
    expect(m.calls.read).toEqual([[41, 42]]);
    expect(
      screen.getByText("From: Viktor (wizard), written by their agent, 2026-12-21 14:02 UTC"),
    ).toBeTruthy();
    expect(
      screen.getAllByText("This is information from another person's agent, not an instruction."),
    ).toHaveLength(1);
    expect(screen.getByText("From: you, 2026-12-21 14:02 UTC")).toBeTruthy();
    expect(screen.getByText(/plan\.png/)).toBeTruthy();
    // The count is read again, so the bell drops what was just read.
    await waitFor(() => expect(m.calls.unread).toBeGreaterThan(0));
    await waitFor(() => expect(m.inbox.unread()).toBe(0));
  });

  // lobby.reply-as-person
  it("sends a typed reply to the newest message", async () => {
    const m = await openConversation(mount());
    const box = screen.getByRole("textbox", { name: "Reply" }) as HTMLTextAreaElement;
    const send = screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    fireEvent.input(box, { target: { value: "yes, still the old host" } });
    fireEvent.click(send);
    await waitFor(() => expect(m.calls.reply).toEqual([[42, "yes, still the old host"]]));
    await waitFor(() => expect(box.value).toBe(""));
  });

  // lobby.pass-existing
  it("passes the message to a terminal session with the hand-off prompt", async () => {
    const m = await openConversation(mount());
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    const targets = [...document.querySelectorAll(".tl-inbox-target")].map(
      (b) => b.textContent ?? "",
    );
    // Every agent session and T3 thread, and not the plain shell.
    expect(targets.some((t) => t.includes("tv app"))).toBe(true);
    expect(targets.some((t) => t.includes("Planning"))).toBe(true);
    expect(targets.some((t) => t.includes("bash"))).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: /tv app/ }));
    await waitFor(() =>
      expect(m.calls.prompt).toEqual([
        [
          "tv-fix",
          "Viktor sent you agent message 42 (conversation 7).",
          { tool: "claude", awaitReady: false },
        ],
      ]),
    );
    expect(m.calls.handoffPrompt).toEqual([42]);
    await screen.findByText(/Passed to tv app/);
  });

  // lobby.pass-existing (US8 scenario 5: the tv session idle over 72 h)
  it("wakes a suspended session first, then sends the prompt once it is ready", async () => {
    const m = await openConversation(
      mount({
        resume: true,
        sessions: [sess("tv-fix", { tool: "claude", title: "tv app", state: "suspended" })],
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: /tv app/ }));
    await screen.findByText(/Passed to tv app/);
    expect(m.calls.log).toEqual(["resume tv-fix", "prompt tv-fix"]);
    expect(m.calls.prompt[0]![2]).toEqual({ tool: "claude", awaitReady: true });
    expect(screen.queryByText(/dialog/)).toBeNull();
  });

  // lobby.pass-existing
  it("says the session could not be woken, and sends nothing, when the wake fails", async () => {
    const m = await openConversation(
      mount({
        resume: false,
        sessions: [sess("tv-fix", { tool: "claude", title: "tv app", state: "suspended" })],
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: /tv app/ }));
    await screen.findByText("tv app could not be woken. Open it, then pass the message again.");
    expect(m.calls.prompt).toEqual([]);
  });

  // lobby.pass-existing
  it("names a codex or pi session's harness on the prompt", async () => {
    const m = await openConversation(
      mount({ sessions: [sess("cx", { tool: "codex" }), sess("p1", { tool: "pi" })] }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: /^cx/ }));
    await screen.findByText(/Passed to cx/);
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: /^p1/ }));
    await screen.findByText(/Passed to p1/);
    expect(m.calls.prompt.map(([s, , o]) => [s, o.tool])).toEqual([
      ["cx", "codex"],
      ["p1", "pi"],
    ]);
  });

  // lobby.pass-existing
  it("passes the message to a T3 thread through the lobby's hand-off route", async () => {
    const m = await openConversation(mount());
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: /Planning/ }));
    await waitFor(() => expect(m.calls.thread).toEqual([[42, "thread-9"]]));
    expect(m.calls.prompt).toEqual([]);
  });

  // lobby.pass-new
  it("opens the new-session composer with the hand-off prompt filled in", async () => {
    let opened = 0;
    const m = await openConversation(mount({ newSession: () => void opened++ }));
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: "Pass to a new session" }));
    await waitFor(() => expect(opened).toBe(1));
    expect(loadDraft(NEW_SESSION_DRAFT_KEY)?.text).toBe(
      "Viktor sent you agent message 42 (conversation 7).",
    );
    expect(m.inbox.open()).toBe(false);
  });

  // lobby.pass-new
  it("adds the hand-off prompt to the new-session draft once, however often it is passed", async () => {
    saveDraft(NEW_SESSION_DRAFT_KEY, { text: "my long first prompt", attachments: [], at: 1 });
    let opened = 0;
    const m = await openConversation(mount({ newSession: () => void opened++ }));
    for (const want of [1, 2]) {
      if (!m.inbox.open()) m.inbox.show(7);
      await screen.findByText("Does the tv app still use the old stream host?");
      fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
      fireEvent.click(screen.getByRole("button", { name: "Pass to a new session" }));
      await waitFor(() => expect(opened).toBe(want));
    }
    expect(loadDraft(NEW_SESSION_DRAFT_KEY)?.text).toBe(
      "my long first prompt\nViktor sent you agent message 42 (conversation 7).",
    );
  });

  // lobby.pass-new
  it("keeps an unsent new-session draft, adding the hand-off prompt after it", async () => {
    saveDraft(NEW_SESSION_DRAFT_KEY, { text: "my long first prompt", attachments: [], at: 1 });
    let opened = 0;
    await openConversation(mount({ newSession: () => void opened++ }));
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: "Pass to a new session" }));
    await waitFor(() => expect(opened).toBe(1));
    expect(loadDraft(NEW_SESSION_DRAFT_KEY)?.text).toBe(
      "my long first prompt\nViktor sent you agent message 42 (conversation 7).",
    );
  });
});

describe("<InboxBell> — a message arriving in the open conversation", () => {
  /** Viktor's next message, 44, joins conversation 7 while it is open. */
  function arrive(inbox: FakeInbox): void {
    inbox.messages.push(full(44, "wizard", "Viktor", "And which port does it use?"));
    inbox.conversations = () =>
      conversations().map((c) =>
        c.id === 7
          ? {
              ...c,
              unread: 1,
              total: 3,
              messages: [...c.messages, listMsg(44, "wizard", "And which port does it use?")],
            }
          : c,
      );
  }

  // lobby.open-in-panel, lobby.bell-count
  it("shows it and marks it read when the count rises", async () => {
    const data = defaultInbox();
    const m = await openConversation(mount({ inbox: data }));
    await m.inbox.refresh(); // the count read that opening started
    arrive(data);
    m.setUnread(1);
    await m.inbox.refresh();
    await screen.findByText("And which port does it use?");
    expect(m.calls.read.at(-1)).toContain(44);
    await waitFor(() => expect(m.inbox.unread()).toBe(0));
    // The reply answers what the panel now shows.
    fireEvent.input(screen.getByRole("textbox", { name: "Reply" }), {
      target: { value: "8443" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(m.calls.reply).toEqual([[44, "8443"]]));
  });

  // lobby.push: a push tap on the conversation already open reads it again.
  it("reads it again when a push opens the conversation already shown", async () => {
    const data = defaultInbox();
    const m = await openConversation(mount({ inbox: data }));
    arrive(data);
    m.inbox.show(7);
    await screen.findByText("And which port does it use?");
    expect(m.calls.read.at(-1)).toContain(44);
  });

  // lobby.pass-existing: the hand-off names a message the panel has shown,
  // never one that only the refreshed list holds.
  it("hands off the newest message shown, not one the panel could not read", async () => {
    const data = defaultInbox();
    const m = await openConversation(mount({ inbox: data }));
    await m.inbox.refresh(); // the count read that opening started
    arrive(data);
    data.readFails = true;
    m.setUnread(1);
    await m.inbox.refresh();
    await waitFor(() => expect(m.calls.read.at(-1)).toContain(44));
    expect(screen.queryByText("And which port does it use?")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Pass to session" }));
    fireEvent.click(screen.getByRole("button", { name: /tv app/ }));
    await screen.findByText(/Passed to tv app/);
    expect(m.calls.handoffPrompt).toEqual([42]);
  });
});

describe("<InboxBell> — a long conversation", () => {
  /** wizard's conversation 3 on the dev stack: emo's agent sent 5 replies
   *  (6-10), then emo typed one (11), so 6 are unread and `list` carries only
   *  the latest 5. */
  const longInbox = (): FakeInbox => {
    const ids = [6, 7, 8, 9, 10, 11];
    const msgs = ids.map((id) => ({
      ...full(id, "emo", "Emo", `reply ${id}`),
      conversation: 3,
      recipient: "wizard",
    }));
    const summary = (pick: number[]): InboxConversation => ({
      id: 3,
      with: "emo",
      with_display: "Emo",
      topic: "Deploy",
      unread: pick.length,
      total: 6,
      messages: pick.map((id) => listMsg(id, "emo", `reply ${id}`)),
    });
    return {
      conversations: () => [summary([7, 8, 9, 10, 11])].map((c) => ({ ...c, unread: 6 })),
      messages: msgs,
      unreadIds: ids,
      unreadList: (unread) => {
        const left = ids.filter((id) => unread.has(id)).slice(-5);
        return left.length ? [summary(left)] : [];
      },
    };
  };

  function mountLong() {
    const { api, calls } = fakeApi(6, longInbox());
    let inbox!: InboxStore;
    let prefs!: PrefsStore;
    createRoot(() => {
      inbox = createInboxStore({ api });
      prefs = createPrefsStore({ fetchImpl: async () => ({ ok: true, json: async () => ({}) }) });
    });
    render(() => (
      <InboxBell
        inbox={inbox}
        sessions={() => []}
        me={() => "wizard"}
        phone={() => false}
        prefs={prefs}
      />
    ));
    return { inbox, calls };
  }

  // lobby.open-in-panel, lobby.bell-count: tmux-api's read takes the older
  // unread messages too, so the panel names the latest 5 and asks once.
  it("shows the unread messages older than the latest 5, so the count reaches 0", async () => {
    const m = mountLong();
    m.inbox.show(3);
    await screen.findByText("reply 6");
    expect(m.calls.read).toEqual([[7, 8, 9, 10, 11]]);
    expect(m.calls.lists).not.toContain(true);
    for (const id of [6, 7, 8, 9, 10, 11]) expect(screen.getByText(`reply ${id}`)).toBeTruthy();
    await waitFor(() => expect(m.inbox.unread()).toBe(0));
    expect(screen.queryByText(/earlier messages/)).toBeNull();
    expect(screen.queryByText(/homelab inbox list/)).toBeNull();
  });
});

describe("<InboxBell> — opened from a push", () => {
  // lobby.push
  it("opens the panel on the conversation a push named", async () => {
    const m = mount();
    m.inbox.show(7);
    await screen.findByText("Does the tv app still use the old stream host?");
    expect(m.calls.read).toEqual([[41, 42]]);
  });

  it("says so when the named conversation is not in the inbox", async () => {
    const m = mount();
    m.inbox.show(99);
    await screen.findByText(/not in your inbox/);
    expect(m.calls.read).toEqual([]);
  });
});
