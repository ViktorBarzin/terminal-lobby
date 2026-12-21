/**
 * The shell's half of the inbox (specs/001-agent-inbox, User Story 8): the
 * count reaches the sidebar's bell and the tab title, and the `?inbox=<id>`
 * link an inbox push opens shows the bell's panel on that conversation.
 *
 * Scenery as in test/reopen-last.test.tsx: SessionView and lib/lobby-api are
 * mocked, the Sidebar is a stub that hands back the props App gives it, and
 * the inbox client answers from a fixed count.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, waitFor } from "@solidjs/testing-library";
import type { ComponentProps } from "solid-js";
import type { SessionView as RealSessionView } from "../src/components/SessionView";
import type { InboxStore } from "../src/store/inbox";
import type { Layout, Session, Whoami } from "../src/types/lobby";
import { emptyLayout, emptyWorkspaces } from "../src/types/lobby";

type ViewProps = ComponentProps<typeof RealSessionView>;

const world = vi.hoisted(() => ({ inbox: null as InboxStore | null }));

vi.mock("../src/lib/lobby-api", async (importOriginal) => {
  const real = await importOriginal<typeof import("../src/lib/lobby-api")>();
  return {
    ...real,
    lobbyApi: {
      ...real.lobbyApi,
      whoami: async (): Promise<Whoami> => ({ authentik: "emo", osUser: "emo" }),
      listSessions: async (): Promise<Session[]> => [],
      getLayout: async (): Promise<Layout> => emptyLayout(),
      putLayout: async (): Promise<void> => {},
    },
    getWorkspaces: async () => emptyWorkspaces(),
    putWorkspaces: async (): Promise<void> => {},
    availableCommands: async () => ({}),
    listUsers: async (): Promise<string[]> => [],
  };
});

vi.mock("../src/lib/inbox-api", async (importOriginal) => {
  const real = await importOriginal<typeof import("../src/lib/inbox-api")>();
  return {
    ...real,
    inboxApi: {
      ...real.inboxApi,
      unread: async () => 2,
      list: async () => ({ conversations: [], more: 0 }),
    },
  };
});

vi.mock("../src/components/SessionView", () => ({
  SessionView: (props: ViewProps) => <div class="tl-session-view" data-session={props.session} />,
}));

vi.mock("../src/components/Sidebar", () => ({
  Sidebar: (props: { inbox?: InboxStore }) => {
    world.inbox = props.inbox ?? null;
    return <aside class="tl-sidebar" />;
  },
}));

import { App } from "../src/components/App";

beforeEach(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe(): void {}
      unobserve(): void {}
      disconnect(): void {}
    },
  );
  if (typeof Element.prototype.scrollIntoView !== "function") {
    Object.defineProperty(Element.prototype, "scrollIntoView", {
      configurable: true,
      value: () => {},
    });
  }
  world.inbox = null;
  localStorage.clear();
});

afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

describe("the inbox in the shell", () => {
  // lobby.bell-count
  it("hands the sidebar the inbox and puts its unread count in the tab title", async () => {
    render(() => <App />);
    await waitFor(() => expect(world.inbox?.unread()).toBe(2));
    await waitFor(() => expect(document.title.startsWith("(2✉) ")).toBe(true));
  });

  // lobby.push
  it("opens the bell's panel on the conversation an ?inbox= link names, then drops the link", async () => {
    window.history.replaceState(null, "", "/?inbox=7");
    render(() => <App />);
    await waitFor(() => expect(world.inbox?.open()).toBe(true));
    expect(world.inbox?.conversation()).toBe(7);
    expect(window.location.search).toBe("");
  });
});
