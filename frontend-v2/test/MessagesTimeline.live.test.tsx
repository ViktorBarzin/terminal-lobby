/**
 * The live line at the end of the conversation, as T3 Code draws it
 * (2026-12-11): a spinner and "Working for 14s" while a turn is open, counted
 * from the turn's start. The run of calls holding the call in flight spins on
 * its one line, and opened, the call says what it is on its own row. While Claude is stopped on the reader
 * the line says "Waiting for you" with a still dot, unless a docked card is
 * what it waits on (the card says so, and the TextView tests cover that);
 * while this device's plan answer clears the context it says so.
 *
 * One clock for the whole timeline, running only while a turn is open, and one
 * live line per open turn. A screen reader hears the kind of state change,
 * never the clock.
 */
import { describe, it, expect, afterEach, vi } from "vitest";
import { render, cleanup, fireEvent } from "@solidjs/testing-library";
import { createSignal } from "solid-js";
import { MessagesTimeline } from "../src/components/MessagesTimeline";
import { deriveRows, liveRow, type WorkingRow } from "../src/components/timeline.logic";
import type { Event } from "../src/types/events";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const ev = (e: Partial<Event> & Pick<Event, "id" | "kind">): Event => ({ session: "s", ...e });

const bash = (id: number, toolId: string, command: string, at: number): Event =>
  ev({ id, kind: "tool_use", tool: "Bash", toolId, body: JSON.stringify({ command }), at });

const askBody = JSON.stringify({
  questions: [
    {
      question: "Which colour?",
      header: "Colour",
      multiSelect: false,
      options: [{ label: "Red", description: "" }],
    },
  ],
});

const liveLines = (c: HTMLElement) =>
  Array.from(c.querySelectorAll<HTMLElement>(".tl-timeline .tl-row-live[data-live]"));
const liveLine = (c: HTMLElement) => {
  const lines = liveLines(c);
  expect(lines, "one live line per open turn").toHaveLength(1);
  return lines[0]!;
};
const words = (c: HTMLElement) => liveLine(c).querySelector(".tl-live-words")!.textContent;
const spoken = (c: HTMLElement) => c.querySelector(".tl-timeline-live")!.textContent;
const kindWord = (row: Element): string =>
  row.querySelector(".tl-group-call-kind")?.textContent ?? "";
/** Open every run of calls still shut, so its call rows are drawn. */
const openRuns = (c: HTMLElement) => {
  for (const btn of c.querySelectorAll<HTMLElement>('.tl-run-btn[aria-expanded="false"]'))
    fireEvent.click(btn);
};
const lastRow = (c: HTMLElement) =>
  Array.from(c.querySelectorAll(".tl-timeline > .tl-row")).at(-1)!;

describe("while a call runs", () => {
  it("spins on the call's run and its row, and says at the end how long the turn has worked", () => {
    vi.useFakeTimers({ now: 20_000 });
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      bash(2, "b1", "ls", 6_000),
      ev({ id: 3, kind: "tool_result", toolId: "b1", body: "a", at: 7_000 }),
      bash(4, "b2", "sleep 6 && echo b", 8_000),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    const run = container.querySelector<HTMLElement>(".tl-row-group .tl-step-run")!;
    expect(run.getAttribute("data-status")).toBe("running");
    expect(run.querySelector(".tl-run-btn .tl-group-spin")).not.toBeNull();
    openRuns(container);
    const calls = container.querySelectorAll<HTMLElement>(".tl-row-group .tl-group-call");
    expect(calls[1]!.getAttribute("data-status")).toBe("running");
    expect(kindWord(calls[1]!)).toBe("Running");
    expect(container.querySelectorAll(".tl-group-call .tl-group-spin")).toHaveLength(1);
    const line = liveLine(container);
    expect(line.getAttribute("data-live")).toBe("working");
    expect(line.querySelector(".tl-group-spin")).not.toBeNull();
    expect(words(container)).toBe("Working for 19s");
    expect(lastRow(container)).toBe(line);
  });

  it.each([
    [
      "an edit",
      {
        tool: "Edit",
        input: { file_path: "/w/src/store/session.ts", old_string: "a", new_string: "b" },
      },
      "Editing",
      "edit",
    ],
    [
      "a command",
      { tool: "Bash", input: { command: "npm test", description: "Run the card tests" } },
      "Running",
      "command",
    ],
    [
      "a search",
      { tool: "Grep", input: { pattern: "liveGroupState", path: "src" } },
      "Searching",
      "search",
    ],
  ])("gives %s in flight its verb and its icon", (_name, call, verb, icon) => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      ev({
        id: 2,
        kind: "tool_use",
        tool: call.tool,
        toolId: "c1",
        body: JSON.stringify(call.input),
        at: 2_000,
      }),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    openRuns(container);
    const row = container.querySelector(".tl-row-group .tl-group-call")!;
    expect(kindWord(row)).toBe(verb);
    expect(row.querySelector(".tl-group-call-ico")?.getAttribute("data-icon")).toBe(icon);
  });
});

describe("before the first call", () => {
  it("draws the live line at the end, saying Claude is working", () => {
    vi.useFakeTimers({ now: 10_000 });
    const events = [ev({ id: 1, kind: "user", body: "go", at: 4_000 })];
    const { container } = render(() => <MessagesTimeline events={events} />);
    const line = liveLine(container);
    expect(line.querySelector(".tl-group-spin")).not.toBeNull();
    expect(words(container)).toBe("Working for 6s");
    // It is the last row, after the bubble that opened the turn.
    expect(lastRow(container)).toBe(line);
  });

  it("comes before the queued prompts, which land after it", () => {
    const events = [ev({ id: 1, kind: "user", body: "go", at: 4_000 })];
    const { container } = render(() => <MessagesTimeline events={events} queued={["also this"]} />);
    const rows = Array.from(container.querySelectorAll(".tl-timeline > .tl-row"));
    const live = rows.findIndex((r) => r.classList.contains("tl-row-live"));
    const ghost = rows.findIndex((r) => r.classList.contains("tl-row-ghost"));
    expect(live).toBeGreaterThan(-1);
    expect(ghost).toBeGreaterThan(live);
  });
});

describe("while Claude waits on the reader", () => {
  it("says so with a still dot and no spinner", () => {
    vi.useFakeTimers({ now: 5_000 });
    const events = [
      ev({ id: 1, kind: "user", body: "pick", at: 1_000 }),
      ev({
        id: 2,
        kind: "tool_use",
        tool: "AskUserQuestion",
        toolId: "q1",
        body: askBody,
        at: 2_000,
      }),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    const line = liveLine(container);
    expect(line.getAttribute("data-live")).toBe("waiting");
    expect(words(container)).toBe("Waiting for you · 3s");
    expect(line.querySelector(".tl-group-spin")).toBeNull();
    expect(line.querySelector(".tl-live-dot")).not.toBeNull();
  });

  it("waits after the group whose call a prompt holds", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      bash(2, "b1", "rm -rf x", 2_000),
    ];
    const rows = deriveRows(events);
    const live: WorkingRow = { ...liveRow(rows)!, waiting: true };
    const { container } = render(() => (
      <MessagesTimeline events={events} rows={rows} live={live} />
    ));
    const line = liveLine(container);
    expect(line.getAttribute("data-live")).toBe("waiting");
    expect(line.querySelector(".tl-group-spin")).toBeNull();
    expect(line.previousElementSibling?.classList.contains("tl-row-group")).toBe(true);
  });
});

describe("the view's own reading of the turn", () => {
  it("draws no live line when the view says no turn is open", () => {
    const events = [ev({ id: 1, kind: "user", body: "/help", at: 1_000 })];
    const { container } = render(() => <MessagesTimeline events={events} live={null} />);
    expect(liveLines(container)).toHaveLength(0);
  });

  it("says the context is clearing for the plan this device approved", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "plan it", at: 1_000 }),
      ev({ id: 2, kind: "text", body: "Here is the plan.", at: 2_000 }),
      ev({ id: 3, kind: "turn_end", at: 3_000 }),
    ];
    const { container } = render(() => <MessagesTimeline events={events} clearing />);
    const line = liveLine(container);
    expect(line.getAttribute("data-live")).toBe("clearing");
    expect(words(container)).toBe("Clearing the context and starting the plan…");
    expect(line.querySelector(".tl-group-spin")).not.toBeNull();
  });

  it("draws nothing once the turn has ended", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      ev({ id: 2, kind: "text", body: "done", at: 2_000 }),
      ev({ id: 3, kind: "turn_end", at: 3_000 }),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    expect(liveLines(container)).toHaveLength(0);
  });

  // The drill-in draws the agent's own working row; the live line would be a
  // second indicator for the same turn.
  it("leaves the drill-in to its working row", () => {
    const events = [ev({ id: 1, kind: "user", body: "go", at: 1_000 })];
    const { container } = render(() => (
      <MessagesTimeline
        events={events}
        rows={deriveRows(events, { fold: false, group: false })}
        workingRow
      />
    ));
    expect(liveLines(container)).toHaveLength(0);
    expect(container.querySelectorAll(".tl-row-working")).toHaveLength(1);
  });
});

describe("the clock", () => {
  it("ticks once a second while a turn is open, and stops when it closes", () => {
    vi.useFakeTimers({ now: 10_000 });
    const open = [ev({ id: 1, kind: "user", body: "go", at: 5_000 })];
    const [events, setEvents] = createSignal<Event[]>(open);
    const { container } = render(() => <MessagesTimeline events={events()} />);
    expect(words(container)).toBe("Working for 5s");
    vi.advanceTimersByTime(3_000);
    expect(words(container)).toBe("Working for 8s");
    expect(vi.getTimerCount(), "one interval for the whole timeline").toBe(1);
    setEvents([
      ...open,
      ev({ id: 2, kind: "text", body: "done", at: 9_000 }),
      ev({ id: 3, kind: "turn_end", at: 9_000 }),
    ]);
    expect(vi.getTimerCount(), "no clock while nothing runs").toBe(0);
  });
});

describe("what a screen reader hears", () => {
  it("speaks once per change of state, never per tick of the clock", async () => {
    vi.useFakeTimers({ now: 10_000 });
    const working = [ev({ id: 1, kind: "user", body: "go", at: 9_000 })];
    const [events, setEvents] = createSignal<Event[]>(working);
    const { container } = render(() => <MessagesTimeline events={events()} />);
    const region = container.querySelector(".tl-timeline-live")!;
    expect(region.getAttribute("aria-live")).toBe("polite");
    expect(spoken(container)).toBe("Claude is working");

    const changes: string[] = [];
    const mo = new MutationObserver(() => changes.push(region.textContent ?? ""));
    mo.observe(region, { childList: true, characterData: true, subtree: true });
    vi.advanceTimersByTime(4_000);
    await Promise.resolve();
    expect(changes, "no announcement from the clock").toEqual([]);
    // The ticking row itself is kept out of the log's announcements.
    expect(liveLine(container).getAttribute("aria-live")).toBe("off");

    setEvents([
      ...working,
      ev({
        id: 2,
        kind: "tool_use",
        tool: "AskUserQuestion",
        toolId: "q1",
        body: askBody,
        at: 11_000,
      }),
    ]);
    await Promise.resolve();
    expect(spoken(container)).toBe("Claude is waiting for you");
    setEvents([
      ...working,
      ev({ id: 3, kind: "text", body: "done", at: 12_000 }),
      ev({ id: 4, kind: "turn_end", at: 12_000 }),
    ]);
    await Promise.resolve();
    expect(spoken(container)).toBe("Claude finished");
    mo.disconnect();
  });

  it("says nothing on arrival at an idle session", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      ev({ id: 2, kind: "turn_end", at: 2_000 }),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    expect(spoken(container)).toBe("");
  });
});

/**
 * The steps show as they happen (grilled 2026-12-11): Emo left the Text view
 * for the Terminal because a turn's steps sat behind a press. Every group of
 * the open turn shows as it runs; the turn still folds to its answer when it
 * settles. Since 2026-12-12 the reasoning leads (Viktor: Emo reads the
 * thoughts, not the commands): a run of calls is one line that spins while a
 * call in it is out, and opens to the calls.
 */
describe("the steps show as they happen", () => {
  const out = (id: number, toolId: string, at: number): Event =>
    ev({ id, kind: "tool_result", toolId, body: "ok", at });
  const calls = (c: HTMLElement) => Array.from(c.querySelectorAll<HTMLElement>(".tl-group-call"));
  const runs = (c: HTMLElement) => Array.from(c.querySelectorAll<HTMLElement>(".tl-step-run"));

  it("draws the running group's calls as one spinning line, its calls one press away", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      bash(2, "b1", "ls", 2_000),
      out(3, "b1", 2_500),
      bash(4, "b2", "sleep 6", 3_000),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    expect(container.querySelector(".tl-row-group .tl-group-head")).toBeNull();
    expect(runs(container).map((r) => r.querySelector(".tl-run-sum")!.textContent)).toEqual([
      "Ran 1 command · Running sleep 6…",
    ]);
    expect(runs(container)[0]!.querySelector(".tl-group-spin")).not.toBeNull();
    expect(calls(container)).toHaveLength(0);
    openRuns(container);
    expect(
      calls(container).map((c) => c.querySelector(".tl-group-call-label")!.textContent),
    ).toEqual(["ls", "sleep 6"]);
    expect(calls(container)[1]!.getAttribute("data-status")).toBe("running");
  });

  it("lists every group of the open turn, with Claude's words between them", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      bash(2, "b1", "ls", 2_000),
      out(3, "b1", 2_500),
      ev({ id: 4, kind: "text", body: "Found it, fixing.", at: 2_600 }),
      bash(5, "b2", "sleep 6", 3_000),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    expect(container.querySelectorAll(".tl-row-group")).toHaveLength(2);
    expect(runs(container)).toHaveLength(2);
    openRuns(container);
    expect(calls(container)).toHaveLength(2);
    expect(container.textContent).toContain("Found it, fixing.");
  });

  it("folds a lone group behind the turn's fold when its turn settles", () => {
    const start = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      bash(2, "b1", "ls", 2_000),
      out(3, "b1", 2_500),
    ];
    const [events, setEvents] = createSignal<Event[]>(start);
    const { container } = render(() => <MessagesTimeline events={events()} />);
    expect(runs(container)).toHaveLength(1);
    setEvents([
      ...start,
      ev({ id: 4, kind: "text", body: "done", at: 3_000 }),
      ev({ id: 5, kind: "turn_end", at: 3_000 }),
    ]);
    expect(runs(container)).toHaveLength(0);
    fireEvent.click(container.querySelector(".tl-fold-btn")!);
    expect(runs(container)).toHaveLength(1);
    openRuns(container);
    expect(calls(container)).toHaveLength(1);
  });

  it("folds a settled turn to its answer, and opened, shows every run of calls", () => {
    const events = [
      ev({ id: 1, kind: "user", body: "go", at: 1_000 }),
      bash(2, "b1", "ls", 2_000),
      out(3, "b1", 2_500),
      ev({ id: 4, kind: "text", body: "Found it, fixing.", at: 2_600 }),
      bash(5, "b2", "make", 3_000),
      out(6, "b2", 4_000),
      ev({ id: 7, kind: "text", body: "Fixed.", at: 5_000 }),
      ev({ id: 8, kind: "turn_end", at: 5_000 }),
    ];
    const { container } = render(() => <MessagesTimeline events={events} />);
    expect(container.querySelectorAll(".tl-row-group")).toHaveLength(0);
    expect(calls(container)).toHaveLength(0);
    fireEvent.click(container.querySelector(".tl-fold-btn")!);
    expect(runs(container)).toHaveLength(2);
    openRuns(container);
    expect(
      calls(container).map((c) => c.querySelector(".tl-group-call-label")!.textContent),
    ).toEqual(["ls", "make"]);
  });
});
