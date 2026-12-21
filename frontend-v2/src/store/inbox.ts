/**
 * The lobby's inbox state (specs/001-agent-inbox, User Story 8): how many
 * messages wait for the person, and whether the bell's panel is open and on
 * which conversation.
 *
 * The count rides the sessions poll (`lobby.bell-count`): every poll that
 * returns asks tmux-api once, so the bell, the tab title and the app badge move
 * on the same cadence as the session list. A failed read keeps the last count
 * and records why, which the panel shows.
 *
 * The panel's open state lives here rather than in the bell, so a push tap or a
 * `?inbox=` link can open it on a conversation from outside the sidebar
 * (`lobby.push`).
 */
import { createEffect, createSignal, on, type Accessor } from "solid-js";
import { inboxApi, InboxError, type InboxApi } from "../lib/inbox-api";

export interface InboxStore {
  api: InboxApi;
  /** Messages to the person still unread. */
  unread: Accessor<number>;
  /** Why the last count could not be read, or "" when it was. */
  error: Accessor<string>;
  /** Is the bell's panel open? */
  open: Accessor<boolean>;
  /** The conversation the panel shows, or null for the list. */
  conversation: Accessor<number | null>;
  /** Counts the times show() named the conversation already shown, as a
   *  push tap does when a new message lands in it: the panel reads it again. */
  reshown: Accessor<number>;
  setOpen(open: boolean): void;
  /** The bell: open on the list, or close. */
  toggle(): void;
  /** Open the panel on one conversation; on the one it shows, read it again. */
  show(conversation: number): void;
  /** From a conversation back to the list. */
  back(): void;
  /** Read the count now, as after a read or a reply. */
  refresh(): Promise<void>;
}

export function createInboxStore(
  opts: { polls?: Accessor<number>; api?: InboxApi } = {},
): InboxStore {
  const api = opts.api ?? inboxApi;
  const [unread, setUnread] = createSignal(0);
  const [error, setError] = createSignal("");
  const [open, setOpenSignal] = createSignal(false);
  const [conversation, setConversation] = createSignal<number | null>(null);
  const [reshown, setReshown] = createSignal(0);

  let inFlight: Promise<void> | null = null;
  const refresh = (): Promise<void> => {
    if (inFlight) return inFlight;
    inFlight = api
      .unread()
      .then((n) => {
        setUnread(n);
        setError("");
      })
      .catch((e: unknown) => {
        setError(e instanceof InboxError ? e.message : "The inbox could not be read.");
      })
      .finally(() => {
        inFlight = null;
      });
    return inFlight;
  };

  const polls = opts.polls;
  if (polls) {
    createEffect(
      on(polls, (n) => {
        if (n > 0) void refresh();
      }),
    );
  }

  return {
    api,
    unread,
    error,
    open,
    conversation,
    reshown,
    setOpen: (v) => void setOpenSignal(v),
    toggle: () => {
      if (open()) {
        setOpenSignal(false);
        return;
      }
      setConversation(null);
      setOpenSignal(true);
    },
    show: (c) => {
      if (conversation() === c) setReshown((n) => n + 1);
      else setConversation(c);
      setOpenSignal(true);
    },
    back: () => setConversation(null),
    refresh,
  };
}
