/**
 * A turn's steps start on the reply's left edge, and a thought reads in the
 * reply's colour and size.
 *
 * Viktor, 2026-12-12, on an opened turn: "they are not aligned. or using the
 * same color". Thoughts and run lines sat 6px right of Claude's replies, and a
 * thought was a size down in a dimmer colour, so the turn read as two columns
 * in two styles. A line that tints on hover keeps its 6px of padding and pulls
 * itself out by the same 6px, so its words line up and the tint still has room.
 */
import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const css = readFileSync(resolve(process.cwd(), "src/app.css"), "utf8");

/** The body of the last top-level rule whose selector is exactly `sel`. */
function rule(sel: string): string {
  let body = "";
  for (const m of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (m[1]!.trim().split("\n").pop()!.trim() === sel) body = m[2]!;
  }
  return body;
}

describe("a turn's steps share the reply's left edge", () => {
  it("draws a thought with no side padding, in the reply's colour and size", () => {
    const body = rule(".tl-step-thought");
    expect(body).toMatch(/padding:\s*2px 0;/);
    expect(body).toMatch(/color:\s*var\(--text-primary\);/);
    expect(body).not.toMatch(/font-size/);
  });

  it.each([".tl-run-btn", ".tl-fold-btn"])("pulls %s out by its own padding", (sel) => {
    const body = rule(sel);
    expect(body).toMatch(/padding-inline:\s*6px;/);
    expect(body).toMatch(/margin-inline:\s*-6px;/);
    expect(body).toMatch(/width:\s*calc\(100% \+ 12px\);/);
  });

  it("puts the live line's words on the edge", () => {
    expect(rule(".tl-row-live")).toMatch(/padding:\s*2px 0;/);
  });

  it("keeps the fold line on the edge on a phone too", () => {
    // The phone query's own rule for the fold line, indented inside it.
    const head = /\n {2}\.tl-group-head\s*\{([^}]*)\}/.exec(css)?.[1] ?? "";
    expect(head).toMatch(/min-height:\s*46px;/);
    expect(head).not.toMatch(/padding(-inline)?:\s*0 10px|padding-inline/);
  });
});
