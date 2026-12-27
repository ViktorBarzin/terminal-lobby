/**
 * The Machine card at the top of the Text view's right margin
 * (specs/004-text-view-footer, User Story 2). It reads tmux-api's /machine
 * body, whose `box` carries the whole box's figures.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, waitFor } from "@solidjs/testing-library";
import { MachineCard } from "../src/components/MachineCard";
import {
  currentMachineBox,
  fetchMachine,
  noteMachineHeader,
  resetMachineState,
} from "../src/lib/lobby-api";

const BOX = {
  at: 1798380000,
  cpuPct: 19.2,
  memUsedMb: 16900,
  memTotalMb: 32050,
  diskUsedBytes: 249108103168,
  diskTotalBytes: 344671125504,
  ioTier: "busy",
};
const body = (box: unknown = BOX) =>
  JSON.stringify({ verdict: { state: "working", tier: "fine" }, series: [], box });

/** A fetch that answers each call from the list, the last one forever. */
function answering(...replies: (string | "fail")[]) {
  let n = 0;
  const fn = vi.fn(async () => {
    const reply = replies[Math.min(n++, replies.length - 1)]!;
    if (reply === "fail") throw new TypeError("network down");
    return new Response(reply, { status: 200 });
  });
  vi.stubGlobal("fetch", fn);
  return fn;
}

const row = (c: HTMLElement, label: string): HTMLElement | undefined =>
  [...c.querySelectorAll<HTMLElement>(".tl-machine-row")].find(
    (r) => r.querySelector(".tl-machine-label")?.textContent === label,
  );
const value = (c: HTMLElement, label: string): string | null | undefined =>
  row(c, label)?.querySelector(".tl-machine-value")?.textContent;

beforeEach(() => resetMachineState());
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the box on the wire", () => {
  it("card.four-rows: fetchMachine keeps the box, and a header reading leaves it alone", async () => {
    answering(body());
    await fetchMachine();
    expect(currentMachineBox()).toMatchObject({ cpuPct: 19.2, ioTier: "busy" });
    noteMachineHeader(JSON.stringify({ state: "working", tier: "fine" }));
    expect(currentMachineBox()).toMatchObject({ cpuPct: 19.2 });
  });

  it("card.io-from-stall: an unknown tier and a missing CPU figure parse as not known", async () => {
    answering(body({ ...BOX, cpuPct: null, ioTier: "sideways" }));
    await fetchMachine();
    expect(currentMachineBox()).toMatchObject({ cpuPct: null, ioTier: "unknown" });
  });
});

describe("<MachineCard>", () => {
  it("card.four-rows: CPU, Memory, Disk and Disk I/O, in the words Right now uses", async () => {
    answering(body());
    const { container } = render(() => <MachineCard />);
    await waitFor(() => expect(value(container, "CPU")).toBe("19%"));
    expect(value(container, "Memory")).toBe("16.5 of 31.3 GB");
    expect(value(container, "Disk")).toBe("232 of 321 GB");
    expect(value(container, "Disk I/O")).toBe("Busy");
    // card.io-from-stall: busy wears the warning tone Right now's degraded row does.
    expect(row(container, "Disk I/O")?.getAttribute("data-tone")).toBe("warn");
  });

  it("card.io-from-stall: a box with no stall reading says Not available, in no warning tone", async () => {
    answering(body({ ...BOX, ioTier: "unknown" }));
    const { container } = render(() => <MachineCard />);
    await waitFor(() => expect(value(container, "Disk I/O")).toBe("Not available"));
    expect(row(container, "Disk I/O")?.getAttribute("data-tone")).toBeNull();
  });

  it("card.never-down: a failed read keeps the figures, dims them, and never says down", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    answering(body(), "fail");
    const { container } = render(() => <MachineCard />);
    await waitFor(() => expect(value(container, "CPU")).toBe("19%"));
    const card = container.querySelector(".tl-machine")!;
    expect(card.hasAttribute("data-stale")).toBe(false);
    await vi.advanceTimersByTimeAsync(5000);
    await waitFor(() => expect(card.getAttribute("data-stale")).toBe("true"));
    expect(value(container, "CPU")).toBe("19%");
    expect(card.textContent?.toLowerCase()).not.toContain("down");
  });

  it("card.live-while-shown: it reads again on the clock and stops once unmounted", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const fn = answering(body(), body({ ...BOX, cpuPct: 64 }));
    const { container, unmount } = render(() => <MachineCard />);
    await waitFor(() => expect(value(container, "CPU")).toBe("19%"));
    await vi.advanceTimersByTimeAsync(5000);
    await waitFor(() => expect(value(container, "CPU")).toBe("64%"));
    unmount();
    const calls = fn.mock.calls.length;
    await vi.advanceTimersByTimeAsync(15000);
    expect(fn.mock.calls.length).toBe(calls);
  });

  it("card.opens-right-now: a click calls the opener", async () => {
    answering(body());
    const onOpen = vi.fn();
    const { container } = render(() => <MachineCard onOpen={onOpen} />);
    const card = container.querySelector<HTMLElement>(".tl-machine")!;
    expect(card.tagName).toBe("BUTTON");
    fireEvent.click(card);
    expect(onOpen).toHaveBeenCalledTimes(1);
  });

  it("card.opens-right-now: with nowhere to open, the card is not a button", () => {
    answering(body());
    const { container } = render(() => <MachineCard />);
    expect(container.querySelector(".tl-machine")?.tagName).toBe("DIV");
  });
});
