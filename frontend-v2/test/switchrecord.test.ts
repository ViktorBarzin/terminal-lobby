/**
 * Switch records (ADR-0050): what the Text view was showing when someone left
 * it for the Terminal, and what they then did there, by kind and count only.
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  addInput,
  createTerminalVisit,
  emptyKeyCounts,
  readTimelineDom,
  timelineAtBottom,
  textViewFacts,
  visibleTimelineText,
  type TimelineDom,
} from "../src/telemetry/switchrecord";

describe("addInput counts terminal input by kind, never by content", () => {
  const count = (...chunks: string[]) => {
    const c = emptyKeyCounts();
    for (const d of chunks) addInput(c, d);
    return c;
  };

  it("counts typed characters, Enter, Tab, Esc and Ctrl+C", () => {
    const c = count("l", "s", "\r", "\t", "\x1b", "\x03");
    expect(c).toMatchObject({ k_text: 2, k_enter: 1, k_tab: 1, k_esc: 1, k_ctrl_c: 1, k_ctrl: 0 });
  });

  it("counts arrows in both cursor modes", () => {
    const c = count("\x1b[A", "\x1b[B", "\x1bOC", "\x1bOD");
    expect(c.k_arrow).toBe(4);
    expect(c.k_esc).toBe(0);
  });

  it("counts other control keys, Backspace among them", () => {
    expect(count("\x7f", "\x15", "\x04").k_ctrl).toBe(3);
  });

  it("counts a paste once, whatever its length", () => {
    const c = count("\x1b[200~hello world\x1b[201~", "a long line of pasted text\rand another");
    expect(c.k_paste).toBe(2);
    expect(c.k_text).toBe(0);
    expect(c.k_enter).toBe(0);
  });

  // The wheel is counted from the page's own wheel events, which fire in
  // every tmux mouse mode; the report it also sends would count it twice.
  it("counts a mouse report as nothing", () => {
    expect(count("\x1b[<64;10;5M", "\x1b[<0;10;5m")).toEqual(emptyKeyCounts());
  });

  // Found live 2026-12-14: clicking into the Terminal counted one control
  // key, which was xterm saying it had focus. What the terminal answers on its
  // own (focus in and out, device attributes, cursor position, colour and
  // other OSC or DCS replies) is not a key anyone pressed.
  it("counts the terminal's own reports as nothing", () => {
    expect(
      count(
        "\x1b[I",
        "\x1b[O",
        "\x1b[?1;2c",
        "\x1b[>0;276;0c",
        "\x1b[12;40R",
        "\x1b[0n",
        "\x1b]11;rgb:0000/0000/0000\x1b\\",
        "\x1b]10;rgb:ffff/ffff/ffff\x07",
        "\x1bP>|xterm.js(5.5.0)\x1b\\",
      ),
    ).toEqual(emptyKeyCounts());
  });

  it("counts a short burst of typed characters as typing", () => {
    expect(count("ok").k_text).toBe(2);
  });
});

describe("createTerminalVisit", () => {
  afterEach(() => vi.useRealTimers());

  it("ends once, with the reason, the time and the counts", () => {
    vi.useFakeTimers();
    vi.setSystemTime(1_000_000);
    const onEnd = vi.fn();
    const v = createTerminalVisit("r_abc123", onEnd);
    v.input("y");
    v.input("\r");
    v.scroll();
    v.copy();
    vi.setSystemTime(1_042_000);
    v.end("text");
    v.end("hidden");
    expect(onEnd).toHaveBeenCalledTimes(1);
    expect(onEnd).toHaveBeenCalledWith({
      "tl.record": "r_abc123",
      "tl.end": "text",
      "tl.dwell_ms": 42_000,
      "tl.k_text": 1,
      "tl.k_enter": 1,
      "tl.k_arrow": 0,
      "tl.k_esc": 0,
      "tl.k_ctrl_c": 0,
      "tl.k_ctrl": 0,
      "tl.k_tab": 0,
      "tl.k_paste": 0,
      "tl.scrolls": 1,
      "tl.copies": 1,
    });
  });

  it("counts one scroll for a burst of wheel events", () => {
    vi.useFakeTimers();
    const onEnd = vi.fn();
    const v = createTerminalVisit("r_abc123", onEnd);
    for (let i = 0; i < 20; i++) {
      v.scroll();
      vi.advanceTimersByTime(30);
    }
    vi.advanceTimersByTime(1_000);
    v.scroll();
    v.end("text");
    expect(onEnd.mock.calls[0]![0]["tl.scrolls"]).toBe(2);
  });

  it("ends itself after ten minutes", () => {
    vi.useFakeTimers();
    const onEnd = vi.fn();
    createTerminalVisit("r_abc123", onEnd);
    vi.advanceTimersByTime(10 * 60_000);
    expect(onEnd).toHaveBeenCalledTimes(1);
    expect(onEnd.mock.calls[0]![0]["tl.end"]).toBe("cap");
  });

  it("counts nothing after it ended", () => {
    const onEnd = vi.fn();
    const v = createTerminalVisit("r_abc123", onEnd);
    v.end("session");
    v.input("x");
    expect(v.ended()).toBe(true);
    expect(onEnd.mock.calls[0]![0]["tl.k_text"]).toBe(0);
  });
});

/** A Text view as the DOM draws it, small. */
function textView(html: string): HTMLElement {
  const root = document.createElement("section");
  root.innerHTML = html;
  document.body.append(root);
  return root;
}

// Found live 2026-12-14: a four-row conversation that could not scroll read
// as not at the bottom, because the store's pin had never been set. The
// reader sees what the page shows: a timeline that cannot scroll is at its end.
describe("timelineAtBottom", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });
  const sized = (top: number, height: number, full: number) => {
    const root = textView(`<div class="tl-timeline"></div>`);
    const tl = root.querySelector(".tl-timeline") as HTMLElement;
    Object.defineProperty(tl, "scrollTop", { value: top });
    Object.defineProperty(tl, "clientHeight", { value: height });
    Object.defineProperty(tl, "scrollHeight", { value: full });
    return root;
  };
  it("is at the bottom when the timeline cannot scroll", () => {
    expect(timelineAtBottom(sized(0, 500, 400))).toBe(true);
  });
  it("is at the bottom within a few pixels of the end", () => {
    expect(timelineAtBottom(sized(1497, 500, 2000))).toBe(true);
  });
  it("is not at the bottom when scrolled up", () => {
    expect(timelineAtBottom(sized(0, 500, 2000))).toBe(false);
  });
});

describe("readTimelineDom", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("reads rows, the last row's kind, held prompts, the card and the draft", () => {
    const root = textView(`
      <div class="tl-timeline">
        <div class="tl-row tl-row-user">hi</div>
        <div class="tl-row tl-row-group">Ran 2 commands</div>
        <div class="tl-row tl-row-user tl-row-ghost">later</div>
        <div class="tl-row tl-row-live" data-live="working">Working for 8s</div>
      </div>
      <div class="tl-qcard tl-permcard">Allow?</div>
      <textarea class="tl-composer-input">see [img] and [img]</textarea>`);
    (root.querySelector("textarea") as HTMLTextAreaElement).value = "see [img] and [img]";
    expect(readTimelineDom(root)).toEqual({
      rows: 4,
      lastRow: "live",
      held: 1,
      card: "permission",
      draft: true,
      draftPics: 2,
    });
  });

  it("reads an empty view as no rows and no card", () => {
    const root = textView(`<div class="tl-timeline"></div>`);
    expect(readTimelineDom(root)).toEqual({
      rows: 0,
      lastRow: "none",
      held: 0,
      card: "none",
      draft: false,
      draftPics: 0,
    });
  });

  it("tells a plan card and a question card apart", () => {
    expect(readTimelineDom(textView(`<div class="tl-qcard tl-plancard"></div>`)).card).toBe("plan");
    expect(readTimelineDom(textView(`<div class="tl-qcard"></div>`)).card).toBe("question");
  });
});

describe("visibleTimelineText", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("keeps the rows that cross the viewport, in order, and caps the size", () => {
    const root = textView(`
      <div class="tl-timeline">
        <div class="tl-row" id="a">above</div>
        <div class="tl-row" id="b">first seen</div>
        <div class="tl-row" id="c">second seen</div>
        <div class="tl-row" id="d">below</div>
      </div>`);
    const tl = root.querySelector(".tl-timeline") as HTMLElement;
    const box = (top: number, bottom: number) => ({ top, bottom }) as DOMRect;
    tl.getBoundingClientRect = () => box(100, 500);
    const at: Record<string, [number, number]> = {
      a: [0, 90],
      b: [80, 200],
      c: [300, 520],
      d: [510, 600],
    };
    for (const el of root.querySelectorAll<HTMLElement>(".tl-row")) {
      const [t, b] = at[el.id]!;
      el.getBoundingClientRect = () => box(t, b);
      Object.defineProperty(el, "innerText", { value: el.textContent });
    }
    expect(visibleTimelineText(root)).toBe("first seen\n\nsecond seen");
    expect(visibleTimelineText(root, 5)).toBe("first");
  });
});

describe("textViewFacts", () => {
  const dom: TimelineDom = {
    rows: 3,
    lastRow: "group",
    held: 0,
    card: "none",
    draft: false,
    draftPics: 0,
  };

  it("says what the Text view was showing, in ids, kinds, counts and times", () => {
    expect(
      textViewFacts({
        record: "r_abc123",
        now: 100_000,
        dom,
        live: "running",
        starting: false,
        noMod: false,
        exited: false,
        sse: "open",
        atBottom: true,
        shownAt: 40_000,
        lastFrameAt: 99_000,
        lastPromptAt: 70_000,
        turnStartedAt: 80_000,
      }),
    ).toEqual({
      "tl.record": "r_abc123",
      "tl.state": "running",
      "tl.dwell_ms": 60_000,
      "tl.turn_ms": 20_000,
      "tl.since_event_ms": 1_000,
      "tl.since_prompt_ms": 30_000,
      "tl.held": 0,
      "tl.card": "none",
      "tl.last_row": "group",
      "tl.rows": 3,
      "tl.at_bottom": true,
      "tl.sse": "open",
      "tl.draft": false,
      "tl.pending_pics": 0,
    });
  });

  it("leaves out the times it does not know", () => {
    const f = textViewFacts({
      record: "r_abc123",
      now: 100_000,
      dom,
      live: "done",
      starting: false,
      noMod: false,
      exited: false,
      sse: "open",
      atBottom: true,
    });
    expect(f).not.toHaveProperty("tl.turn_ms");
    expect(f).not.toHaveProperty("tl.since_prompt_ms");
    expect(f).not.toHaveProperty("tl.dwell_ms");
    expect(f).not.toHaveProperty("tl.since_event_ms");
  });

  it("names why there is no conversation before the live state", () => {
    const base = {
      record: "r_abc123",
      now: 1,
      dom,
      live: undefined,
      noMod: false,
      exited: false,
      sse: "open" as const,
      atBottom: true,
    };
    expect(textViewFacts({ ...base, starting: true })["tl.state"]).toBe("starting");
    expect(textViewFacts({ ...base, starting: false, noMod: true })["tl.state"]).toBe("nomod");
    expect(textViewFacts({ ...base, starting: false, exited: true })["tl.state"]).toBe("exited");
    expect(textViewFacts({ ...base, starting: false, dom: { ...dom, rows: 0 } })["tl.state"]).toBe(
      "blank",
    );
    expect(textViewFacts({ ...base, starting: false })["tl.state"]).toBe("unknown");
  });
});
