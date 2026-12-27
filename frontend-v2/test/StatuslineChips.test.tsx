/**
 * The chips row under the Composer (specs/004-text-view-footer). Rows are
 * invented, in the shape a scratch Haiku pane drew on 2026-12-27.
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { render } from "@solidjs/testing-library";
import { StatuslineChips } from "../src/components/StatuslineChips";

const E = "\u001b[";
const ROW = `${E}32m/tmp/x ${E}38;5;248m| ${E}35m🤖 haiku-5.5 ${E}38;5;208m↯fast ${E}38;5;248m| ${E}33m💰 $0.40`;

describe("<StatuslineChips>", () => {
  it("chips.split-at-bar: one chip per part, in the row's order", () => {
    const { container } = render(() => <StatuslineChips rows={[ROW]} />);
    const chips = [...container.querySelectorAll(".tl-chip")].map((c) => c.textContent);
    expect(chips).toEqual(["/tmp/x", "🤖 haiku-5.5 ↯fast", "💰 $0.40"]);
  });

  it("chips.keep-colour: a coloured run carries its light and dark colour", () => {
    const { container } = render(() => <StatuslineChips rows={[ROW]} />);
    const run = container.querySelector<HTMLElement>(".tl-chip-run[data-colour]")!;
    expect(run.style.getPropertyValue("--c-dark")).toMatch(/^#[0-9a-f]{6}$/);
    expect(run.style.getPropertyValue("--c-light")).toMatch(/^#[0-9a-f]{6}$/);
  });

  it("chips.plain-fallback: a row with no | is one muted monospace line", () => {
    const { container } = render(() => <StatuslineChips rows={["just words"]} />);
    expect(container.querySelector(".tl-chip")).toBeNull();
    expect(container.querySelector(".tl-chips-plain")?.textContent).toBe("just words");
  });

  it("outcome.no-composer-shift: no rows, or only blank ones, render no element at all", () => {
    expect(render(() => <StatuslineChips rows={[]} />).container.innerHTML).toBe("");
    expect(render(() => <StatuslineChips rows={["  |  "]} />).container.innerHTML).toBe("");
  });

  describe("chips.one-line-phone: the fade marks only a row that is cut", () => {
    /** Lays the row out `content` px wide in a `box` px row, and runs each
     *  ResizeObserver callback once when it starts observing. */
    function layout(content: number, box: number): void {
      vi.stubGlobal(
        "ResizeObserver",
        class {
          constructor(private readonly cb: () => void) {}
          observe(): void {
            this.cb();
          }
          disconnect(): void {}
        },
      );
      vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(content);
      vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(box);
    }
    afterEach(() => {
      vi.unstubAllGlobals();
      vi.restoreAllMocks();
    });

    it("chips.one-line-phone: a row that fits carries no fade", () => {
      layout(400, 760);
      const { container } = render(() => <StatuslineChips rows={[ROW]} />);
      expect(container.querySelector(".tl-chips-row")!.hasAttribute("data-overflow")).toBe(false);
    });

    it("chips.one-line-phone: a row wider than its box is marked to fade", () => {
      layout(500, 360);
      const { container } = render(() => <StatuslineChips rows={[ROW]} />);
      expect(container.querySelector(".tl-chips-row")!.hasAttribute("data-overflow")).toBe(true);
    });
  });
});
