/**
 * The T3 pane on a phone (specs/002-t3-mode, mode.phone-keyboard). A framed
 * page's own viewport does not move with the on-screen keyboard, so the pane
 * gives up the keyboard's height at its foot and T3 lays out above it. The
 * shell publishes --kb-offset (mobile/viewport.ts).
 *
 * CSS text, because jsdom runs no layout. Only the real iPhone settles whether
 * T3's message box stays in view.
 */
import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const css = readFileSync(resolve(process.cwd(), "src/app.css"), "utf8").replace(
  /\/\*[\s\S]*?\*\//g,
  "",
);

/** The declaration block of the first rule with exactly this selector. */
function rule(selector: string, within = css): string {
  for (const m of within.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const sel = m[1]!
      .trim()
      .split("\n")
      .map((s) => s.trim())
      .join("\n");
    if (sel === selector) return m[2]!;
  }
  throw new Error(`no rule for ${selector}`);
}

/** The bodies of every `@media <query>` block (each runs to a `}` at column 0). */
function blocks(query: string): string[] {
  const esc = query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return [...css.matchAll(new RegExp(`@media ${esc}\\s*\\{([\\s\\S]*?)\\n\\}`, "g"))].map(
    (m) => m[1]!,
  );
}

describe("the T3 pane", () => {
  it("mode.phone-keyboard: gives up the keyboard's height on a touch screen", () => {
    const coarse = blocks("(pointer: coarse)").find((b) => b.includes(".tl-t3-pane"));
    expect(coarse, "no (pointer: coarse) block styles .tl-t3-pane").toBeDefined();
    const pane = rule(".tl-t3-pane", coarse);
    expect(pane).toMatch(/padding-bottom:\s*var\(--kb-offset,\s*0px\)/);
    expect(pane).toMatch(/box-sizing:\s*border-box/);
  });

  it("mode.in-pane: fills the shell body, with the frame taking the rest", () => {
    const pane = rule(".tl-t3-pane");
    expect(pane).toMatch(/display:\s*flex/);
    expect(pane).toMatch(/flex-direction:\s*column/);
    expect(pane).toMatch(/position:\s*relative/);
    const frame = rule(".tl-t3-frame");
    expect(frame).toMatch(/flex:\s*1/);
    expect(frame).toMatch(/border:\s*0/);
  });
});
