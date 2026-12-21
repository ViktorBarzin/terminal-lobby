/**
 * The T3 pane (specs/002-t3-mode): one iframe per lobby tab on the selected
 * thread's deep link, a header with the ways out of it, and a message with
 * Retry when T3 does not answer. Each failed open is one `t3.open_failed`.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, fireEvent, cleanup } from "@solidjs/testing-library";
import { createSignal } from "solid-js";

const tracked: { name: string; attrs?: Record<string, unknown> }[] = [];
vi.mock("../src/telemetry/track", () => ({
  track: (name: string, attrs?: Record<string, unknown>) => void tracked.push({ name, attrs }),
}));
const failures = () => tracked.filter((e) => e.name === "t3.open_failed");

import { T3Pane } from "../src/components/T3Pane";
import {
  T3_FRAME_ALLOW,
  T3_LOAD_TIMEOUT_MS,
  type T3PaneTarget,
} from "../src/components/t3pane.logic";
import { t3Nav } from "../src/lib/t3-open";
import { closeShare, shareTarget } from "../src/store/share-dialog";

const URL_A = "https://t3-wizard.example.test/env/mcp%3A1";
const URL_B = "https://t3-wizard.example.test/env/mcp%3A2";

const thread = (over: Partial<Extract<T3PaneTarget, { kind: "thread" }>> = {}): T3PaneTarget => ({
  kind: "thread",
  alias: "t3_abcdefghijkl",
  title: "Fix the login page",
  frameUrl: URL_A,
  openUrl: URL_A,
  appUrl: "t3code://threads/env/mcp:1",
  stale: false,
  shareable: true,
  ...over,
});

function mount(first: T3PaneTarget | null = thread()) {
  const [target, setTarget] = createSignal<T3PaneTarget | null>(first);
  const [nonce, setNonce] = createSignal(0);
  const onRetry = vi.fn();
  const barHost = document.createElement("div");
  document.body.appendChild(barHost);
  const r = render(() => (
    <T3Pane target={target} visible={true} nonce={nonce} barHost={barHost} onRetry={onRetry} />
  ));
  const frames = () => [...r.container.querySelectorAll<HTMLIFrameElement>("iframe")];
  const frame = () => frames()[0]!;
  const button = (label: string) =>
    [...barHost.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent?.trim() === label,
    );
  const overlayButton = (label: string) =>
    [...r.container.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent?.trim() === label,
    );
  return {
    ...r,
    barHost,
    frames,
    frame,
    button,
    overlayButton,
    setTarget,
    bump: () => setNonce((n) => n + 1),
    onRetry,
  };
}

/** Count every assignment to the iframe's src from here on. */
function watchSrc(el: HTMLIFrameElement): string[] {
  const sets: string[] = [];
  const desc = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, "src")!;
  Object.defineProperty(el, "src", {
    configurable: true,
    get: () => desc.get!.call(el),
    set: (v: string) => {
      sets.push(v);
      desc.set!.call(el, v);
    },
  });
  return sets;
}

let opened: unknown[][];
/** Any request the pane might send of its own. */
let probe: ReturnType<typeof vi.fn<typeof fetch>>;
beforeEach(() => {
  vi.useFakeTimers();
  tracked.length = 0;
  opened = [];
  vi.stubGlobal("open", (...a: unknown[]) => void opened.push(a));
  probe = vi.fn<typeof fetch>(async () => new Response(null));
  vi.stubGlobal("fetch", probe);
});
afterEach(() => {
  cleanup();
  closeShare();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

describe("<T3Pane>", () => {
  it("mode.deep-link: the iframe's src is the row's t3.url", () => {
    const { frame } = mount();
    expect(frame().getAttribute("src")).toBe(URL_A);
    expect(frame().getAttribute("title")).toBe("Fix the login page");
    expect(frame().classList.contains("tl-t3-frame")).toBe(true);
  });

  it("mode.follows-selection: a target change keeps one iframe and moves it", () => {
    const { frames, setTarget } = mount();
    setTarget(thread({ alias: "t3_bbbbbbbbbbbb", frameUrl: URL_B, openUrl: URL_B }));
    expect(frames()).toHaveLength(1);
    expect(frames()[0]!.getAttribute("src")).toBe(URL_B);
  });

  it("mode.follows-selection: a re-select after the frame took focus re-navigates", () => {
    const { frame, bump } = mount();
    const sets = watchSrc(frame());
    // A re-tap with the frame untouched costs no reload.
    bump();
    expect(sets).toEqual([]);
    frame().focus();
    expect(document.activeElement).toBe(frame());
    window.dispatchEvent(new Event("blur"));
    bump();
    expect(sets).toEqual([URL_A]);
    // Touched is spent by that navigation.
    bump();
    expect(sets).toEqual([URL_A]);
  });

  it("mode.follows-selection: a tmux selection in between keeps the frame loaded", () => {
    const { frames, frame, setTarget } = mount();
    const el = frame();
    const sets = watchSrc(el);
    setTarget(null);
    expect(frames()).toEqual([el]);
    setTarget(thread());
    expect(frames()).toEqual([el]);
    expect(sets).toEqual([]);
  });

  it("mode.frame-permissions: passes every permission T3 asks for, with no sandbox", () => {
    const { frame } = mount();
    expect(frame().getAttribute("allow")).toBe(T3_FRAME_ALLOW);
    expect(frame().hasAttribute("sandbox")).toBe(false);
    expect(frame().hasAttribute("referrerpolicy")).toBe(false);
    for (const p of [
      "microphone",
      "camera",
      "display-capture",
      "clipboard-read",
      "clipboard-write",
    ])
      expect(T3_FRAME_ALLOW).toContain(p);
  });

  it("mode.open-elsewhere: Open in new tab opens the thread with no opener", () => {
    const { button } = mount();
    fireEvent.click(button("Open in new tab")!);
    expect(opened).toEqual([[URL_A, "_blank", "noopener"]]);
  });

  it("mode.open-elsewhere: Open in T3 app hands the app link over", () => {
    const toApp = vi.spyOn(t3Nav, "toApp").mockImplementation(() => {});
    const { button } = mount();
    fireEvent.click(button("Open in T3 app")!);
    expect(toApp).toHaveBeenCalledWith("t3code://threads/env/mcp:1");
  });

  it("mode.open-elsewhere: no app button when the row has no app link", () => {
    const { button } = mount(thread({ appUrl: "" }));
    expect(button("Open in T3 app")).toBeUndefined();
    expect(button("Open in new tab")).toBeDefined();
  });

  it("share.t3-links: Share link opens the Share dialog on the alias", () => {
    const { button } = mount();
    fireEvent.click(button("Share link")!);
    expect(shareTarget()).toEqual({ name: "t3_abcdefghijkl" });
  });

  it("share.t3-links: no Share link in a lens", () => {
    const { button } = mount(thread({ shareable: false }));
    expect(button("Share link")).toBeUndefined();
  });

  it("mode.unreachable: no load within 10 s says T3 is not answering, with Retry", () => {
    const { container, overlayButton } = mount();
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS - 1);
    expect(container.textContent).not.toContain("T3 is not answering");
    vi.advanceTimersByTime(1);
    expect(container.textContent).toContain("T3 is not answering");
    expect(overlayButton("Retry")).toBeDefined();
  });

  it("mode.unreachable: Retry re-sets src, hides the message and refreshes the list", () => {
    const { container, frame, overlayButton, onRetry } = mount();
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    const sets = watchSrc(frame());
    fireEvent.click(overlayButton("Retry")!);
    expect(sets).toEqual([URL_A]);
    expect(container.textContent).not.toContain("T3 is not answering");
    expect(onRetry).toHaveBeenCalledTimes(1);
    // The timer restarted with the attempt.
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    expect(container.textContent).toContain("T3 is not answering");
  });

  it("mode.unreachable: a load at 9 s shows nothing", () => {
    const { container, frame } = mount();
    vi.advanceTimersByTime(9_000);
    fireEvent.load(frame());
    vi.advanceTimersByTime(30_000);
    expect(container.textContent).not.toContain("T3 is not answering");
    expect(failures()).toEqual([]);
  });

  it("mode.unreachable: a stale row shows a note with Retry and leaves the frame usable", () => {
    // Stale means tmux-api's MCP poll of T3 failed, not that T3's web page
    // did: a slow poll must not hide a working frame.
    const { container, frames, overlayButton } = mount(thread({ stale: true }));
    const note = container.querySelector(".tl-t3-stale");
    expect(note?.getAttribute("role")).toBe("status");
    expect(note?.textContent).toContain("The lobby can't reach your T3 right now");
    expect(overlayButton("Retry")).toBeDefined();
    expect(container.querySelector(".tl-t3-unreachable")).toBeNull();
    expect(frames()).toHaveLength(1);
  });

  it("observe.t3-open-failures: a stale row is not a failed open", () => {
    // T3LobbyCallsFailing already counts failed MCP polls.
    const { container, frame } = mount(thread({ stale: true }));
    fireEvent.load(frame());
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS * 3);
    expect(container.querySelector(".tl-t3-unreachable")).toBeNull();
    expect(failures()).toEqual([]);
  });

  it("mode.unreachable: Retry on a stale row re-opens the frame and re-reads the list", () => {
    const { frame, overlayButton, onRetry } = mount(thread({ stale: true }));
    fireEvent.load(frame());
    const sets = watchSrc(frame());
    fireEvent.click(overlayButton("Retry")!);
    expect(sets).toEqual([URL_A]);
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("mode.unreachable: a row that stops being stale drops the note and reloads nothing", () => {
    // Reloading would interrupt typing in T3 and throw away where the person was.
    const { container, frame, setTarget } = mount(thread({ stale: true }));
    fireEvent.load(frame());
    const sets = watchSrc(frame());
    setTarget(thread({ stale: false }));
    expect(sets).toEqual([]);
    expect(container.querySelector(".tl-t3-stale")).toBeNull();
  });

  it("mode.unreachable: a late load clears the timeout message", () => {
    const { container, frame } = mount();
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    expect(container.textContent).toContain("T3 is not answering");
    fireEvent.load(frame());
    expect(container.textContent).not.toContain("T3 is not answering");
  });

  it("mode.unreachable: the pane sends no request of its own beside the frame", () => {
    // A cookie-less probe only ever reached forward-auth, and a failed one
    // covered a frame that loaded.
    const { frame, setTarget, overlayButton } = mount();
    fireEvent.load(frame());
    setTarget(thread({ alias: "t3_bbbbbbbbbbbb", frameUrl: URL_B, openUrl: URL_B }));
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    fireEvent.click(overlayButton("Retry")!);
    expect(probe).not.toHaveBeenCalled();
  });

  it("mode.unreachable: a load after an error takes the message back", () => {
    const { container, frame } = mount();
    fireEvent.error(frame());
    expect(container.textContent).toContain("T3 is not answering");
    fireEvent.load(frame());
    expect(container.textContent).not.toContain("T3 is not answering");
    expect(failures()).toHaveLength(1);
  });

  it("mode.native-parity: selecting a tmux row never reloads the hidden frame", () => {
    // App bumps the nonce on every activation, a tmux one included.
    const { frame, setTarget, bump } = mount();
    fireEvent.load(frame());
    const sets = watchSrc(frame());
    frame().focus();
    window.dispatchEvent(new Event("blur"));
    setTarget(null);
    bump();
    expect(sets).toEqual([]);
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS * 2);
    expect(failures()).toEqual([]);
    // Coming back to the same thread keeps where the person was in T3.
    setTarget(thread());
    bump();
    expect(sets).toEqual([]);
    // A second tap on the row that is already showing re-opens its thread.
    bump();
    expect(sets).toEqual([URL_A]);
  });

  it("mode.unreachable: the clock holds while the tab is hidden", () => {
    let state: DocumentVisibilityState = "visible";
    vi.spyOn(document, "visibilityState", "get").mockImplementation(() => state);
    const { container } = mount();
    vi.advanceTimersByTime(5_000);
    state = "hidden";
    document.dispatchEvent(new Event("visibilitychange"));
    vi.advanceTimersByTime(60_000);
    expect(container.textContent).not.toContain("T3 is not answering");
    state = "visible";
    document.dispatchEvent(new Event("visibilitychange"));
    vi.advanceTimersByTime(4_999);
    expect(container.textContent).not.toContain("T3 is not answering");
    vi.advanceTimersByTime(1);
    expect(container.textContent).toContain("T3 is not answering");
  });

  it("mode.unreachable: a gone thread says it was closed or archived", () => {
    const { container, frames } = mount({ kind: "gone", alias: "t3_abcdefghijkl", title: "x" });
    expect(container.textContent).toContain("This thread was closed or archived in T3.");
    expect(frames()).toHaveLength(0);
  });

  it("observe.t3-open-failures: a timeout is one event with cause timeout", () => {
    const { frame } = mount();
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS * 3);
    fireEvent.load(frame());
    expect(failures()).toEqual([{ name: "t3.open_failed", attrs: { "tl.cause": "timeout" } }]);
  });

  it("observe.t3-open-failures: an iframe error is one event with cause error", () => {
    const { frame, container } = mount();
    fireEvent.error(frame());
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    expect(container.textContent).toContain("T3 is not answering");
    expect(failures()).toEqual([{ name: "t3.open_failed", attrs: { "tl.cause": "error" } }]);
  });

  it("observe.t3-open-failures: an own row with no t3.url is one event with cause error", () => {
    const { frames } = mount(thread({ frameUrl: undefined }));
    expect(frames()).toHaveLength(0);
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    expect(failures()).toEqual([{ name: "t3.open_failed", attrs: { "tl.cause": "error" } }]);
  });

  it("observe.t3-open-failures: each Retry is a new attempt", () => {
    const { overlayButton } = mount();
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    fireEvent.click(overlayButton("Retry")!);
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    expect(failures().map((e) => e.attrs?.["tl.cause"])).toEqual(["timeout", "timeout"]);
  });

  it("mode.owner-only: a foreign target renders no iframe and names the owner", () => {
    const { frames, container } = mount(thread({ frameUrl: undefined, owner: "emo" }));
    expect(frames()).toHaveLength(0);
    expect(container.textContent).toContain("emo's T3");
    vi.advanceTimersByTime(T3_LOAD_TIMEOUT_MS);
    expect(failures()).toEqual([]);
  });

  it("mode.in-pane: the header heads the pane with the thread's title", () => {
    const { barHost } = mount();
    expect(barHost.querySelector(".tl-session-bar .tl-bar-head .tl-bar-title")?.textContent).toBe(
      "Fix the login page",
    );
  });
});
