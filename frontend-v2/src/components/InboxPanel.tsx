import { createEffect, createSignal, For, on, Show, type Component } from "solid-js";
import { Portal } from "solid-js/web";
import { BellIcon } from "./BellIcon";
import { Toggle } from "./settings/controls";
import { dismissFloat } from "./overlay";
import { NEW_SESSION_DRAFT_KEY } from "./NewSessionComposer";
import {
  fileSize,
  handoffTarget,
  inboxTime,
  messageHeader,
  orderConversations,
  passTargets,
  type PassTarget,
} from "./inbox.logic";
import { InboxError, type InboxConversation, type InboxMessage } from "../lib/inbox-api";
import type { InboxStore } from "../store/inbox";
import type { PrefsStore } from "../store/prefs";
import type { NotificationSystem } from "../notify/notifications";
import { appendDraft } from "../store/drafts";
import type { Session } from "../types/lobby";

/** How many conversations the panel lists. agent-api's own ceiling. */
const LIST_LIMIT = 200;

const errorText = (e: unknown, fallback: string): string =>
  e instanceof InboxError ? e.message : fallback;

/**
 * The sidebar's bell and the notifications panel it opens (specs/001-agent-
 * inbox, User Story 8).
 *
 * The bell carries the person's unread message count (`lobby.bell-count`).
 * The panel holds, from the top: the push on/off switch the bell used to be,
 * then the person's conversations, unread first (`lobby.bell-panel`). A
 * conversation opens INSIDE the panel, each message under its trust header,
 * with a reply box and "Pass to session" (`lobby.open-in-panel`,
 * `lobby.reply-as-person`, `lobby.pass-existing`, `lobby.pass-new`). There is
 * no way to start a conversation here (`lobby.no-compose`).
 *
 * The panel is portalled to the body, so it stays on screen on a phone whose
 * sidebar is folded away behind an open session, which is where a push tap
 * lands (`lobby.push`).
 */
export const InboxBell: Component<{
  inbox: InboxStore;
  notifications?: NotificationSystem;
  /** The sidebar's sessions, for "Pass to session". */
  sessions: () => readonly Session[];
  /** The OS user this tab is, acting-as included. */
  me: () => string;
  /** The phone layout: the panel is a full-screen sheet there. */
  phone: () => boolean;
  /** Show the new-session composer (the sidebar's own route to it). */
  onNewSession?: () => void;
  /** Wake a session the idle sweep suspended (the lobby store's resume);
   *  false when it would not. */
  resume?: (session: string) => Promise<boolean>;
  /** Roamed prefs, for the "Agents answer new conversations" switch. */
  prefs: PrefsStore;
  class?: string;
}> = (props) => {
  const inbox = props.inbox;
  let button: HTMLButtonElement | undefined;
  let panel: HTMLDivElement | undefined;

  const label = () =>
    inbox.unread() > 0 ? `Notifications, ${inbox.unread()} unread` : "Notifications";

  dismissFloat({
    open: inbox.open,
    inside: (t) => !!(panel?.contains(t) || button?.contains(t)),
    close: () => inbox.setOpen(false),
  });

  /** Where the desktop panel hangs: under the bell, kept on screen. */
  const [spot, setSpot] = createSignal<{ top: number; left: number } | null>(null);
  createEffect(() => {
    if (!inbox.open() || props.phone() || !button) return setSpot(null);
    const r = button.getBoundingClientRect();
    const width = 380;
    const left = Math.max(8, Math.min(r.right - width, window.innerWidth - width - 8));
    setSpot({ top: r.bottom + 6, left });
  });

  return (
    <>
      <button
        ref={button}
        type="button"
        class={`tl-inbox-bell ${props.class ?? ""}`}
        classList={{ on: !!props.notifications?.bellOn(), open: inbox.open() }}
        aria-label={label()}
        aria-haspopup="dialog"
        aria-expanded={inbox.open()}
        title={label()}
        onClick={() => inbox.toggle()}
      >
        <BellIcon ringing={!!props.notifications?.bellOn()} />
        <Show when={inbox.unread() > 0}>
          <span class="tl-inbox-count" aria-hidden="true">
            {inbox.unread() > 99 ? "99+" : inbox.unread()}
          </span>
        </Show>
      </button>
      <Show when={inbox.open()}>
        <Portal>
          <div
            ref={panel}
            class="tl-inbox-panel"
            classList={{ "tl-inbox-sheet": props.phone() }}
            role="dialog"
            aria-label="Messages"
            style={spot() ? { top: `${spot()!.top}px`, left: `${spot()!.left}px` } : undefined}
          >
            <InboxPanelBody {...props} />
          </div>
        </Portal>
      </Show>
    </>
  );
};

const InboxPanelBody: Component<{
  inbox: InboxStore;
  notifications?: NotificationSystem;
  sessions: () => readonly Session[];
  me: () => string;
  onNewSession?: () => void;
  resume?: (session: string) => Promise<boolean>;
  prefs: PrefsStore;
}> = (props) => {
  const inbox = props.inbox;
  const api = inbox.api;

  // ---- the list ------------------------------------------------------------
  const [convs, setConvs] = createSignal<InboxConversation[]>([]);
  const [listError, setListError] = createSignal("");
  const [listed, setListed] = createSignal(false);
  const loadList = async (): Promise<InboxConversation[]> => {
    try {
      const l = await api.list(LIST_LIMIT);
      setConvs(l.conversations);
      setListError("");
      return l.conversations;
    } catch (e) {
      setListError(errorText(e, "The inbox could not be read."));
      return convs();
    } finally {
      setListed(true);
    }
  };
  // ---- one conversation ----------------------------------------------------
  const [thread, setThread] = createSignal<InboxMessage[] | null>(null);
  const [threadError, setThreadError] = createSignal("");
  const current = (): InboxConversation | undefined =>
    convs().find((c) => c.id === inbox.conversation());

  /** Each load's number; a load that a later one overtook drops its answer. */
  let loads = 0;
  /**
   * Read the conversation's messages, which marks the person's read by the
   * lobby (tmux-api names the tool), and re-read the count.
   *
   * `list` carries a conversation's latest 5 messages. tmux-api's read also
   * reads every older message still unread in the conversation, so one read
   * takes its count to 0. Messages already shown stay shown when it is read
   * again for a new message.
   */
  const openThread = async (id: number, fresh: boolean): Promise<void> => {
    const load = ++loads;
    setThreadError("");
    let c = fresh ? undefined : convs().find((x) => x.id === id);
    if (!c) c = (await loadList()).find((x) => x.id === id);
    if (inbox.conversation() !== id || load !== loads) return;
    if (!c) {
      setThreadError("That conversation is not in your inbox.");
      return;
    }
    try {
      const got = new Map<number, InboxMessage>();
      for (const m of thread() ?? []) if (m.conversation === id) got.set(m.id, m);
      for (const m of (await api.read(c.messages.map((x) => x.id))).messages) got.set(m.id, m);
      if (inbox.conversation() !== id || load !== loads) return;
      setThread([...got.values()].sort((a, b) => a.id - b.id));
    } catch (e) {
      if (load === loads) setThreadError(errorText(e, "The conversation could not be read."));
    }
    void inbox.refresh();
  };

  /** Does the list hold a message in the open conversation the panel has not
   *  shown, or one still unread? Then it is read again. */
  const behind = (c: InboxConversation, shown: readonly InboxMessage[]): boolean =>
    c.unread > 0 || (c.messages.at(-1)?.id ?? 0) > (shown.at(-1)?.id ?? 0);

  // Again whenever the count moves, so a message that arrives while the
  // panel is open joins the list, and, in the open conversation, is shown
  // and marked read.
  createEffect(
    on(inbox.unread, () => {
      void loadList().then((cs) => {
        const id = inbox.conversation();
        const shown = thread();
        const c = cs.find((x) => x.id === id);
        if (id !== null && shown && c && behind(c, shown)) void openThread(id, false);
      });
    }),
  );
  createEffect(
    on(inbox.conversation, (id) => {
      setThread(null);
      setPassing(false);
      setStatus("");
      if (id !== null) void openThread(id, false);
    }),
  );
  // A push tap on the conversation already open: read it afresh.
  createEffect(
    on(
      inbox.reshown,
      () => {
        const id = inbox.conversation();
        if (id !== null) void openThread(id, true);
      },
      { defer: true },
    ),
  );

  // ---- reply ---------------------------------------------------------------
  const [draft, setDraft] = createSignal("");
  const [sending, setSending] = createSignal(false);
  const [status, setStatus] = createSignal("");
  const sendReply = async (): Promise<void> => {
    const text = draft().trim();
    const last = thread()?.at(-1);
    const id = inbox.conversation();
    if (!text || !last || id === null) return;
    setSending(true);
    setStatus("");
    try {
      await api.reply(last.id, text);
      setDraft("");
      setStatus("Reply sent.");
      await openThread(id, true);
    } catch (e) {
      setStatus(errorText(e, "The reply was not sent."));
    } finally {
      setSending(false);
    }
  };

  // ---- pass to a session ---------------------------------------------------
  const [passing, setPassing] = createSignal(false);
  const targets = (): PassTarget[] => passTargets(props.sessions(), props.me());
  /** From the messages shown, so the hand-off names one the person saw. */
  const handoffId = (): number | null => handoffTarget(thread() ?? [], props.me());
  /**
   * A terminal session takes the prompt the way the composer sends one: a
   * session the idle sweep suspended is woken first, and the prompt then
   * waits for its input line (store/wake-send.ts).
   */
  const pass = async (t: PassTarget): Promise<void> => {
    const id = handoffId();
    if (id === null) return;
    setStatus("");
    try {
      if (t.kind === "t3") {
        await api.handoffToThread(id, t.thread);
      } else {
        const prompt = await api.handoffPrompt(id);
        if (t.suspended) {
          setStatus(`Waking ${t.label}. The message goes in once it is ready.`);
          if (!(await (props.resume?.(t.session) ?? Promise.resolve(false)))) {
            setStatus(`${t.label} could not be woken. Open it, then pass the message again.`);
            return;
          }
        }
        await api.promptSession(t.session, prompt, { tool: t.tool, awaitReady: t.suspended });
      }
      setPassing(false);
      setStatus(`Passed to ${t.label}.`);
    } catch (e) {
      setStatus(errorText(e, `The message was not passed to ${t.label}.`));
    }
  };
  const passNew = async (): Promise<void> => {
    const id = handoffId();
    if (id === null) return;
    try {
      const prompt = await api.handoffPrompt(id);
      // Joined to an unsent draft, never in its place, and only once.
      appendDraft(NEW_SESSION_DRAFT_KEY, prompt);
      inbox.setOpen(false);
      props.onNewSession?.();
    } catch (e) {
      setStatus(errorText(e, "The hand-off prompt could not be made."));
    }
  };

  const n = props.notifications;
  return (
    <>
      <div class="tl-inbox-head">
        <Show when={inbox.conversation() !== null}>
          <button type="button" class="tl-inbox-back" onClick={() => inbox.back()}>
            ‹ Messages
          </button>
        </Show>
        <Show when={inbox.conversation() === null}>
          <h2 class="tl-inbox-title">Messages</h2>
        </Show>
        <button
          type="button"
          class="tl-inbox-close"
          aria-label="Close"
          onClick={() => inbox.setOpen(false)}
        >
          ×
        </button>
      </div>

      <Show when={n && n.bellMode !== "hidden"}>
        <div class="tl-inbox-push">
          <Show
            when={n!.bellMode === "toggle"}
            fallback={
              <button type="button" class="tl-inbox-link" onClick={() => n!.showInstallHint()}>
                Install to Home Screen for notifications
              </button>
            }
          >
            <label class="tl-inbox-push-label">
              <span>Push notifications</span>
              <Toggle
                label="Push notifications"
                checked={n!.bellOn()}
                onChange={() => void n!.toggleBell()}
              />
            </label>
          </Show>
        </div>
      </Show>

      {/* auto.default-on (User Story 9): whether tmux-api starts an Answer
          thread in the person's T3 for a conversation another person's agent
          starts. Shown even where the push row is not, since it does not
          depend on push. */}
      <div class="tl-inbox-auto">
        <label class="tl-inbox-push-label">
          <span>Agents answer new conversations</span>
          <Toggle
            label="Agents answer new conversations"
            checked={props.prefs.prefs().notify.autoAnswer}
            onChange={(on) => props.prefs.setPref({ notify: { autoAnswer: on } })}
          />
        </label>
      </div>

      <Show when={inbox.conversation() === null}>
        <div class="tl-inbox-list">
          <Show when={listError() || inbox.error()}>
            <p class="tl-inbox-msg tl-inbox-error">{listError() || inbox.error()}</p>
          </Show>
          <Show when={listed() && !listError() && convs().length === 0}>
            <p class="tl-inbox-msg">
              No messages. Agents start conversations with <code>homelab inbox send</code>.
            </p>
          </Show>
          <For each={orderConversations(convs())}>
            {(c) => (
              <button
                type="button"
                class="tl-inbox-row"
                classList={{ unread: c.unread > 0 }}
                onClick={() => inbox.show(c.id)}
              >
                <span class="tl-inbox-row-top">
                  <span class="tl-inbox-who">{c.with_display || c.with}</span>
                  <Show when={c.unread > 0}>
                    <span class="tl-inbox-row-count">{c.unread}</span>
                  </Show>
                  <span class="tl-inbox-when">
                    {inboxTime(c.messages.at(-1)?.created_at ?? "")}
                  </span>
                </span>
                <span class="tl-inbox-topic">{c.topic}</span>
                <Show when={c.messages.at(-1)}>
                  {(m) => <span class="tl-inbox-line">{m().first_line}</span>}
                </Show>
              </button>
            )}
          </For>
        </div>
      </Show>

      <Show when={inbox.conversation() !== null}>
        <div class="tl-inbox-thread">
          <Show when={current()}>
            {(c) => (
              <>
                <p class="tl-inbox-thread-title">
                  {c().with_display || c().with}: {c().topic}
                </p>
                <Show when={thread() && c().total > thread()!.length}>
                  <p class="tl-inbox-msg">
                    {c().total - thread()!.length} earlier messages, all read, are not shown.
                  </p>
                </Show>
              </>
            )}
          </Show>
          <Show when={threadError()}>
            <p class="tl-inbox-msg tl-inbox-error">{threadError()}</p>
          </Show>
          <For each={thread() ?? []}>
            {(m) => (
              <article class="tl-inbox-message" classList={{ mine: m.sender === props.me() }}>
                <header class="tl-inbox-header">
                  <For each={messageHeader(m, props.me())}>{(line) => <div>{line}</div>}</For>
                </header>
                <div class="tl-inbox-body">{m.body}</div>
                <Show when={m.files.length > 0}>
                  <div class="tl-inbox-files">
                    Files:{" "}
                    {m.files
                      .map((f) =>
                        f.expired ? `${f.name} (expired)` : `${f.name} (${fileSize(f.size)})`,
                      )
                      .join(", ")}
                  </div>
                </Show>
              </article>
            )}
          </For>

          <Show when={thread() && thread()!.length > 0}>
            <div class="tl-inbox-reply">
              <textarea
                class="tl-inbox-reply-box"
                aria-label="Reply"
                placeholder="Type a reply"
                rows={3}
                value={draft()}
                onInput={(e) => setDraft(e.currentTarget.value)}
              />
              <div class="tl-inbox-actions">
                <button
                  type="button"
                  class="tl-inbox-send"
                  disabled={sending() || draft().trim() === ""}
                  onClick={() => void sendReply()}
                >
                  Send
                </button>
                <button
                  type="button"
                  class="tl-inbox-pass"
                  aria-expanded={passing()}
                  onClick={() => setPassing((v) => !v)}
                >
                  Pass to session
                </button>
              </div>
              <Show when={passing()}>
                <div class="tl-inbox-targets" role="group" aria-label="Sessions">
                  <For each={targets()}>
                    {(t) => (
                      <button type="button" class="tl-inbox-target" onClick={() => void pass(t)}>
                        {t.label}
                        <span class="tl-inbox-target-kind">
                          {t.kind === "t3" ? "T3" : "terminal"}
                        </span>
                      </button>
                    )}
                  </For>
                  <button
                    type="button"
                    class="tl-inbox-target tl-inbox-new"
                    onClick={() => void passNew()}
                  >
                    Pass to a new session
                  </button>
                </div>
              </Show>
              <Show when={status()}>
                <p class="tl-inbox-msg" role="status">
                  {status()}
                </p>
              </Show>
            </div>
          </Show>
        </div>
      </Show>
    </>
  );
};
