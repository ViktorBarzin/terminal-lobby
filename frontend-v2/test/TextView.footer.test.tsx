/**
 * The Text view's footer (specs/004-text-view-footer): the statusLine chips
 * under the Composer, fed by the pane read the view already makes, and the
 * Machine card at the top of the right margin.
 *
 * Panes and rows are invented, in the shape a scratch Haiku pane drew on
 * 2026-12-27.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, waitFor } from "@solidjs/testing-library";
import { TextView } from "../src/components/TextView";
import { resetMachineState } from "../src/lib/lobby-api";

const E = "\u001b[";
const ROW = `${E}32m/tmp/x ${E}38;5;248m| ${E}35m🤖 haiku-5.5 ${E}38;5;248m| ${E}33m💰 $0.40`;
const NEXT = `${E}32m/tmp/x ${E}38;5;248m| ${E}35m🤖 haiku-5.5 ${E}38;5;248m| ${E}33m💰 $0.55`;
const PANE = `❯ \n${"─".repeat(40)}\n  /tmp/x | 🤖 haiku-5.5 | 💰 $0.40\n  ⏸ manual mode on · ← for agents\n`;

type Status = string[] | null | undefined;

function mount(harness: "claude" | "codex", statuses: Status[]) {
  let reads = 0;
  const r = render(() => (
    <TextView
      events={[]}
      pending={[]}
      harness={harness}
      onSend={async () => true}
      onStop={() => {}}
      onResolve={() => {}}
      onPane={async () => {
        const status = statuses[Math.min(reads++, statuses.length - 1)];
        return { pane: PANE, state: "done", status };
      }}
    />
  ));
  const chips = () =>
    [...r.container.querySelectorAll(".tl-chips .tl-chip")].map((c) => c.textContent);
  return {
    ...r,
    chips,
    reads: () => reads,
    /** One more pane read: the view reads again when the window gets focus. */
    reread: async () => {
      const before = reads;
      window.dispatchEvent(new Event("focus"));
      await waitFor(() => expect(reads).toBeGreaterThan(before));
    },
  };
}

beforeEach(() => {
  resetMachineState();
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response("{}", { status: 404 })),
  );
});
afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe("<TextView>: statusline chips", () => {
  it("chips.mirror-statusline: a Claude session shows its statusLine row under the Composer", async () => {
    const v = mount("claude", [[ROW]]);
    await waitFor(() => expect(v.chips()).toEqual(["/tmp/x", "🤖 haiku-5.5", "💰 $0.40"]));
    // Under the main Composer, not above it.
    const composer = v.container.querySelector(".tl-composer")!;
    const row = v.container.querySelector(".tl-chips")!;
    expect(composer.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("chips.keep-last: nothing before the first reading, and an unknown foot keeps the last row", async () => {
    const v = mount("claude", [[ROW], null, undefined, [NEXT], []]);
    expect(v.container.querySelector(".tl-chips")).toBeNull();
    await waitFor(() => expect(v.chips()).toContain("💰 $0.40"));
    await v.reread(); // null: a dialog over the foot
    expect(v.chips()).toContain("💰 $0.40");
    await v.reread(); // absent: an older server, or a sleeping session
    expect(v.chips()).toContain("💰 $0.40");
    await v.reread(); // chips.follow-pane: the row changed
    await waitFor(() => expect(v.chips()).toContain("💰 $0.55"));
    await v.reread(); // []: the box and the mode line with nothing between
    await waitFor(() => expect(v.container.querySelector(".tl-chips")).toBeNull());
  });

  it("chips.claude-only: a Codex session shows no chips", async () => {
    const v = mount("codex", [[ROW]]);
    await waitFor(() => expect(v.reads()).toBeGreaterThan(0));
    await new Promise((r) => setTimeout(r, 20));
    expect(v.container.querySelector(".tl-chips")).toBeNull();
  });
});

describe("<TextView>: the Machine card", () => {
  it("card.right-margin: the card is the first thing in the right margin", () => {
    const v = mount("claude", [[]]);
    const rail = v.container.querySelector(".tl-rail")!;
    expect(rail.firstElementChild?.classList.contains("tl-machine")).toBe(true);
  });

  it("card.desktop-only: folding the margin takes the card away", async () => {
    const v = mount("claude", [[]]);
    expect(v.container.querySelector(".tl-machine")).not.toBeNull();
    fireEvent.click(v.container.querySelector(".tl-rail-toggle")!);
    expect(v.container.querySelector(".tl-machine")).toBeNull();
  });
});
