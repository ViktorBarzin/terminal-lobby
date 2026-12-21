import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, fireEvent, cleanup } from "@solidjs/testing-library";
import { SessionCard, PreloadHoverContext } from "../src/components/SessionCard";
import { closeShare, shareTarget } from "../src/store/share-dialog";
import type { Session } from "../src/types/lobby";
import type { LobbyStore } from "../src/store/lobby";

/**
 * A T3 row in the sidebar (docs/plans/2026-10-31-t3-hosts-claude-design.md,
 * "The list", decisions 5, 7 and 8): a thread in the user's own T3 Code,
 * listed beside the tmux sessions with a T3 mark and the usual state dot. A
 * click selects it, which shows it in the lobby's T3 pane (specs/002-t3-mode),
 * never in a terminal and never in a new tab. Its menu offers the two ways to
 * open it elsewhere, Rename, Share link and Archive.
 */

const t3Row = (over: Partial<Session> = {}): Session => ({
  name: "t3_abcdefghijkl",
  title: "Fix the login page",
  attached: 0,
  lastActivity: 0,
  created: 0,
  tool: "claude",
  state: "awaiting",
  owner: "wizard",
  origin: "user",
  backend: "t3",
  t3ThreadId: "mcp:1",
  url: "https://t3.example.test/env/mcp%3A1",
  appUrl: "t3code://threads/env/mcp:1",
  t3: { url: "https://t3.example.test/env/mcp%3A1", stale: false },
  ...over,
});

function cardStore(over: Partial<LobbyStore> = {}): LobbyStore {
  return {
    sessions: [],
    me: () => "wizard",
    selected: () => null,
    whoami: () => ({ authentik: "wizard", osUser: "wizard" }),
    hold: () => () => {},
    workingSince: () => null,
    layout: () => ({
      version: 1,
      projects: [{ name: "p", sessions: [] }],
      ungrouped: [],
      ungroupedIndex: 0,
    }),
    killing: () => false,
    select: vi.fn(),
    kill: vi.fn(async () => {}),
    archive: vi.fn(async () => true),
    rename: vi.fn(async () => true),
    restart: vi.fn(async () => true),
    setState: vi.fn(async () => true),
    ...over,
  } as unknown as LobbyStore;
}

/** A device that hovers (pointer: fine) or one that does not. */
function pointer(fine: boolean): void {
  vi.stubGlobal(
    "matchMedia",
    (q: string) =>
      ({
        matches: q.includes("fine") ? fine : q.includes("coarse") ? !fine : false,
        media: q,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList,
  );
}

function mount(s: Session, store = cardStore(), isUnseen = () => false) {
  const hover = { hoverEnter: vi.fn(), hoverLeave: vi.fn() };
  const r = render(() => (
    <PreloadHoverContext.Provider value={hover}>
      <SessionCard
        store={store}
        session={s}
        groupName=""
        tick={() => 0}
        isUnseen={isUnseen}
        showLastActive={() => true}
      />
    </PreloadHoverContext.Provider>
  ));
  const card = r.container.querySelector<HTMLElement>(".tl-card")!;
  return { ...r, card, hover, store };
}

const menuItems = (c: Element): string[] =>
  [...c.querySelectorAll("[role=menuitem], [role=menuitemradio]")].map(
    (b) => b.textContent?.trim() ?? "",
  );

let opened: unknown[][];
beforeEach(() => {
  opened = [];
  vi.stubGlobal("open", (...args: unknown[]) => {
    opened.push(args);
    return null;
  });
  pointer(true);
});
afterEach(() => {
  cleanup();
  closeShare();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("<SessionCard> — a T3 row", () => {
  it("wears a T3 mark beside the Claude mark and its state dot", () => {
    const { card } = mount(t3Row());
    expect(card.querySelector(".tl-card-t3 svg")).not.toBeNull();
    expect(card.querySelector(".tl-tool-claude")).not.toBeNull();
    expect(card.querySelector(".tl-state-dot, [data-state]")).not.toBeNull();
    expect(card.getAttribute("aria-label")).toContain("in T3");
    expect(card.querySelector(".tl-card-name")?.textContent).toBe("Fix the login page");
  });

  it("a tmux row has no T3 mark", () => {
    const { card } = mount(t3Row({ backend: undefined, name: "work" }));
    expect(card.querySelector(".tl-card-t3")).toBeNull();
  });

  it.each([true, false])(
    "mode.in-pane: a click selects the row and opens no tab (fine pointer: %s)",
    (fine) => {
      pointer(fine);
      const { card, store } = mount(t3Row());
      fireEvent.click(card);
      expect(store.select).toHaveBeenCalledWith("t3_abcdefghijkl", undefined);
      expect(opened).toEqual([]);
    },
  );

  it("is never preloaded on hover: it has no terminal", () => {
    const { card, hover } = mount(t3Row());
    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    expect(hover.hoverEnter).not.toHaveBeenCalled();
  });

  it("is never marked unread: it is read in T3", () => {
    const { card } = mount(t3Row({ state: "done" }), cardStore(), () => true);
    expect(card.classList.contains("tl-card-unseen")).toBe(false);
  });

  it("offers Open in T3, Open in T3 app, Rename, Share link and Archive, and nothing about a terminal", () => {
    const { container, card } = mount(t3Row());
    fireEvent.click(card.querySelector(".tl-card-actions")!);
    expect(menuItems(container)).toEqual([
      "Open in T3",
      "Open in T3 app",
      "Rename",
      "Share link…",
      "Archive",
    ]);
  });

  it("leaves Open in T3 app out when the row has no app link", () => {
    const { container, card } = mount(t3Row({ appUrl: undefined }));
    fireEvent.click(card.querySelector(".tl-card-actions")!);
    expect(menuItems(container)).toEqual(["Open in T3", "Rename", "Share link…", "Archive"]);
  });

  it("share.t3-links: Share link… opens the Share dialog on the row", () => {
    const { container, card } = mount(t3Row());
    fireEvent.click(card.querySelector(".tl-card-actions")!);
    const item = [...container.querySelectorAll("[role=menuitem]")].find(
      (b) => b.textContent?.trim() === "Share link…",
    )!;
    fireEvent.click(item);
    expect(shareTarget()).toMatchObject({ name: "t3_abcdefghijkl" });
  });

  it("Open in T3 opens the web client even on a touch screen", () => {
    pointer(false);
    const { container, card } = mount(t3Row());
    fireEvent.click(card.querySelector(".tl-card-actions")!);
    const item = [...container.querySelectorAll("[role=menuitem]")].find(
      (b) => b.textContent?.trim() === "Open in T3",
    )!;
    fireEvent.click(item);
    expect(opened).toEqual([["https://t3.example.test/env/mcp%3A1", "_blank", "noopener"]]);
  });

  it("mode.row-names-thread: Archive goes to the store, which asks first, and never kills", () => {
    const ask = vi.spyOn(window, "confirm");
    const { container, card, store } = mount(t3Row());
    fireEvent.click(card.querySelector(".tl-card-actions")!);
    const archive = [...container.querySelectorAll("[role=menuitem]")].find(
      (b) => b.textContent?.trim() === "Archive",
    )!;
    fireEvent.click(archive);
    expect(store.archive).toHaveBeenCalledWith("t3_abcdefghijkl");
    expect(store.kill).not.toHaveBeenCalled();
    // The confirm is the store's (store/lobby.ts archive), so every way of
    // closing a T3 row asks the same question; the card adds no second one.
    expect(ask).not.toHaveBeenCalled();
  });

  it("renames through the title route, and ignores an emptied box", async () => {
    const { container, card, store } = mount(t3Row());
    fireEvent.click(card.querySelector(".tl-card-actions")!);
    const rename = [...container.querySelectorAll("[role=menuitem]")].find(
      (b) => b.textContent?.trim() === "Rename",
    )!;
    fireEvent.click(rename);
    const input = container.querySelector<HTMLInputElement>(".tl-card-rename")!;
    expect(input.value).toBe("Fix the login page");
    input.value = "Login page";
    fireEvent.keyDown(input, { key: "Enter" });
    await Promise.resolve();
    expect(store.rename).toHaveBeenCalledWith("t3_abcdefghijkl", "Login page");

    fireEvent.dblClick(card);
    const again = container.querySelector<HTMLInputElement>(".tl-card-rename")!;
    again.value = "   ";
    fireEvent.keyDown(again, { key: "Enter" });
    await Promise.resolve();
    expect(store.rename).toHaveBeenCalledTimes(1);
  });

  it("a right swipe does not close it, where it kills a tmux row", () => {
    pointer(false);
    const swipeRight = (card: HTMLElement) => {
      fireEvent.pointerDown(card, { pointerType: "touch", clientX: 10, clientY: 10 });
      fireEvent.pointerMove(card, { pointerType: "touch", clientX: 200, clientY: 12 });
      fireEvent.pointerUp(card, { pointerType: "touch", clientX: 200, clientY: 12 });
    };
    const tmux = mount(t3Row({ backend: undefined, name: "work" }));
    swipeRight(tmux.card);
    expect(tmux.store.kill).toHaveBeenCalledWith("work");
    tmux.unmount();

    const { card, store } = mount(t3Row());
    swipeRight(card);
    expect(store.kill).not.toHaveBeenCalled();
    expect(store.archive).not.toHaveBeenCalled();
  });
});
