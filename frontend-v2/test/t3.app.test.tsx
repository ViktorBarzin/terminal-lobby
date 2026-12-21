/**
 * THE T3 PANE IN THE REAL SHELL (specs/002-t3-mode).
 *
 * A T3 row selects like a tmux one, and App shows it in the one T3 pane. Its
 * alias must never reach a SessionView: attaching to a name creates a tmux
 * session of that name. Mocked scenery is reopen-last.test.tsx's: SessionView,
 * Sidebar and lib/lobby-api. The lobby store and the shell are real.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, waitFor } from "@solidjs/testing-library";
import type { ComponentProps } from "solid-js";
import type { SessionView as RealSessionView } from "../src/components/SessionView";
import type { LobbyStore } from "../src/store/lobby";
import type { Layout, Session, Whoami } from "../src/types/lobby";
import { emptyLayout, emptyWorkspaces } from "../src/types/lobby";

type ViewProps = ComponentProps<typeof RealSessionView>;

const T3 = "t3_abcdefghijkl";
const DEEP = "https://t3-wizard.example.test/env/mcp%3A1";

const world = vi.hoisted(() => ({
  sessions: [] as Partial<Session>[],
  store: null as LobbyStore | null,
}));

vi.mock("../src/lib/lobby-api", async (importOriginal) => {
  const real = await importOriginal<typeof import("../src/lib/lobby-api")>();
  return {
    ...real,
    lobbyApi: {
      ...real.lobbyApi,
      whoami: async (): Promise<Whoami> => ({ authentik: "wizard", osUser: "wizard" }),
      listSessions: async (): Promise<Session[]> => world.sessions as Session[],
      getLayout: async (): Promise<Layout> => emptyLayout(),
      putLayout: async (): Promise<void> => {},
    },
    getWorkspaces: async () => emptyWorkspaces(),
    putWorkspaces: async (): Promise<void> => {},
    availableCommands: async () => ({}),
    listUsers: async (): Promise<string[]> => [],
  };
});

vi.mock("../src/components/SessionView", () => ({
  SessionView: (props: ViewProps) => <div class="tl-session-view" data-session={props.session} />,
}));

vi.mock("../src/components/Sidebar", () => ({
  Sidebar: (props: { store: LobbyStore }) => {
    world.store = props.store;
    return <aside class="tl-sidebar" />;
  },
}));

import { App } from "../src/components/App";

/** Every session a SessionView is mounted for, on screen or not. */
const mountedViews = (root: HTMLElement) =>
  [...root.querySelectorAll<HTMLElement>("[data-session]")].map((el) => el.dataset.session);
const pane = (root: HTMLElement) => root.querySelector<HTMLElement>(".tl-t3-pane");
const frames = (root: HTMLElement) => [
  ...root.querySelectorAll<HTMLIFrameElement>("iframe.tl-t3-frame"),
];

let opened: unknown[][];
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
  opened = [];
  vi.stubGlobal("open", (...a: unknown[]) => void opened.push(a));
  world.sessions = [
    { name: "issues", attached: 0, created: 1_700_000_000 },
    {
      name: T3,
      attached: 0,
      created: 1_700_000_100,
      backend: "t3",
      title: "Fix the login page",
      url: "https://t3-wizard.example.test/",
      t3: { url: DEEP, stale: false },
    },
  ];
  world.store = null;
  localStorage.clear();
  window.location.hash = "";
});

afterEach(() => {
  vi.unstubAllGlobals();
  window.location.hash = "";
});

describe("the T3 pane in the shell", () => {
  it("mode.t3-for-t3-rows-only: a T3 selection mounts no terminal, and the pane frames it", async () => {
    const { container } = render(() => <App />);
    const root = container as HTMLElement;
    await waitFor(() => expect(world.store?.polls()).toBeGreaterThan(0));
    expect(pane(root)).toBeNull();

    world.store!.select(T3);
    await waitFor(() => expect(frames(root)).toHaveLength(1));
    expect(frames(root)[0]!.getAttribute("src")).toBe(DEEP);
    expect(pane(root)!.classList.contains("tl-hidden")).toBe(false);
    expect(mountedViews(root)).not.toContain(T3);
    expect(opened).toEqual([]);

    // Back to a tmux session: its slot shows, and the pane hides but stays.
    world.store!.select("issues");
    await waitFor(() => expect(mountedViews(root)).toContain("issues"));
    expect(pane(root)!.classList.contains("tl-hidden")).toBe(true);
    expect(frames(root)).toHaveLength(1);
    expect(mountedViews(root)).not.toContain(T3);
  });

  it("mode.t3-for-t3-rows-only: a t3_ alias off the list mounts no terminal and reads as gone", async () => {
    const { container } = render(() => <App />);
    const root = container as HTMLElement;
    await waitFor(() => expect(world.store?.polls()).toBeGreaterThan(0));
    world.store!.select("t3_zzzzzzzzzzzz");
    await waitFor(() => expect(pane(root)).not.toBeNull());
    expect(root.textContent).toContain("This thread was closed or archived in T3.");
    expect(mountedViews(root)).not.toContain("t3_zzzzzzzzzzzz");
  });

  it("mode.row-names-thread: the palette calls closing a T3 thread Archive, as its confirm does", async () => {
    const { container } = render(() => <App />);
    const root = container as HTMLElement;
    await waitFor(() => expect(world.store?.polls()).toBeGreaterThan(0));
    const palette = () => document.querySelector<HTMLElement>('[role="dialog"]')?.textContent ?? "";
    const toggle = () =>
      window.dispatchEvent(
        new KeyboardEvent("keydown", {
          key: "K",
          code: "KeyK",
          ctrlKey: true,
          shiftKey: true,
          bubbles: true,
        }),
      );

    world.store!.select(T3);
    await waitFor(() => expect(frames(root)).toHaveLength(1));
    toggle();
    await waitFor(() => expect(palette()).toContain("Archive current thread"));
    expect(palette()).not.toContain("Kill current session");
    toggle();

    world.store!.select("issues");
    await waitFor(() => expect(mountedViews(root)).toContain("issues"));
    toggle();
    await waitFor(() => expect(palette()).toContain("Kill current session"));
    expect(palette()).not.toContain("Archive current thread");
  });
});
