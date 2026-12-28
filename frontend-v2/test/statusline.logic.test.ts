/**
 * Statusline chips: the rows Claude's statusLine draws at the foot of its pane,
 * as the Text view shows them under the Composer (specs/004-text-view-footer).
 *
 * The rows below are invented, in the shape a scratch Haiku pane drew on
 * 2026-12-27 (`tmux capture-pane -e -p`): basic colours for the parts, 256
 * colour 248 for the `|` separators, 208 for "↯fast", and a part that changes
 * colour halfway through.
 */
import { describe, expect, it } from "vitest";
import {
  contrastRatio,
  isModelChip,
  statusRows,
  type StatusRow,
} from "../src/logic/statusline.logic";

const E = "\u001b[";
const SEP = `${E}38;5;248m| `;
const ROW =
  `${E}39m${E}32m/tmp/x ${SEP}${E}35m🤖 haiku-5.5 ${E}38;5;208m↯fast ` +
  `${SEP}${E}32m🧠 12% ${SEP}${E}33m💰 $0.40${E}39m`;

const chips = (row: StatusRow | undefined) => {
  if (row?.kind !== "chips") throw new Error(`not chips: ${JSON.stringify(row)}`);
  return row.chips;
};
const texts = (row: StatusRow | undefined): string[] =>
  chips(row).map((c) => c.map((r) => r.text).join(""));

/** The two chip backgrounds the colours must read on: --bg-card on the light
 *  themes, and the lightest --bg-card of the dark ones (Catppuccin Mocha). */
const LIGHT_BG = "#ffffff";
const DARK_BG = "#313244";

describe("statusRows", () => {
  it("chips.split-at-bar: one chip per | part, in order, separators gone", () => {
    const [row] = statusRows([ROW]);
    expect(texts(row)).toEqual(["/tmp/x", "🤖 haiku-5.5 ↯fast", "🧠 12%", "💰 $0.40"]);
  });

  it("chips.split-at-bar: blank parts make no chip, an emoji-only part does", () => {
    const [row] = statusRows([`${E}32ma |  | ${E}33m🕐 |   ${E}0m| b`]);
    expect(texts(row)).toEqual(["a", "🕐", "b"]);
  });

  it("chips.split-at-bar: a row of separators and spaces draws nothing", () => {
    expect(statusRows([`${E}38;5;248m |  | `, ""])).toEqual([]);
  });

  it("chips.split-at-bar: each row of a two-row statusLine is its own line", () => {
    const rows = statusRows(["a | b", "c | d"]);
    expect(rows.map(texts)).toEqual([
      ["a", "b"],
      ["c", "d"],
    ]);
  });

  it("chips.keep-colour: a part keeps its colours, run by run, across the cut", () => {
    const model = chips(statusRows([ROW])[0])[1]!;
    expect(model.map((r) => r.text)).toEqual(["🤖 haiku-5.5 ", "↯fast"]);
    expect(model[0]!.colour).not.toBeNull();
    expect(model[1]!.colour).not.toBeNull();
    expect(model[0]!.colour).not.toEqual(model[1]!.colour);
    // The colour set before the | carries into the next part when nothing
    // resets it.
    const [carried] = statusRows([`${E}31ma | b`]);
    expect(chips(carried)[1]![0]!.colour).toEqual(chips(carried)[0]![0]!.colour);
  });

  it("chips.keep-colour: default text and the separator greys are muted", () => {
    const [row] = statusRows([`plain ${E}38;5;244mmode ${E}38;5;248m| ${E}31mred${E}0m tail`]);
    const [first, second] = chips(row);
    expect(first!.every((r) => r.colour === null)).toBe(true);
    expect(second!.map((r) => [r.text, r.colour === null])).toEqual([
      ["red", false],
      [" tail", true],
    ]);
  });

  it("chips.keep-colour: 16, 256 and true colour all resolve, and background codes are skipped", () => {
    const [row] = statusRows([
      `${E}91ma | ${E}38;5;27mb | ${E}38;2;10;200;30mc | ${E}48;5;196;34md | ${E}48;2;1;2;3me`,
    ]);
    const cs = chips(row);
    expect(cs.map((c) => c[0]!.colour === null)).toEqual([false, false, false, false, false]);
    // 48;5;196 is a background and must not paint the text red: 34 is blue.
    const blue = chips(statusRows([`${E}34mx | y`])[0])[0]![0]!.colour;
    expect(cs[3]![0]!.colour).toEqual(blue);
  });

  it("chips.keep-colour: every colour reads at 4.5:1 on the chip, light and dark", () => {
    const codes = [
      ...[30, 31, 32, 33, 34, 35, 36, 37, 90, 91, 92, 93, 94, 95, 96, 97].map(String),
      ...[16, 21, 46, 196, 208, 220, 226, 231, 232, 255].map((n) => `38;5;${n}`),
      "38;2;255;255;0",
      "38;2;0;0;0",
    ];
    for (const code of codes) {
      const colour = chips(statusRows([`${E}${code}mx | y`])[0])[0]![0]!.colour;
      expect(colour, code).not.toBeNull();
      expect(contrastRatio(colour!.light, LIGHT_BG), `${code} on light`).toBeGreaterThanOrEqual(
        4.5,
      );
      expect(contrastRatio(colour!.dark, DARK_BG), `${code} on dark`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("chips.plain-fallback: a row with no | is one plain line, colours dropped", () => {
    expect(statusRows([`${E}36m  Opus · ctx 40% ${E}0m`])).toEqual([
      { kind: "plain", text: "Opus · ctx 40%" },
    ]);
  });
});

describe("contrastRatio", () => {
  it("is 21 for black on white and 1 for a colour on itself", () => {
    expect(contrastRatio("#000000", "#ffffff")).toBeCloseTo(21, 5);
    expect(contrastRatio("#927023", "#927023")).toBeCloseTo(1, 5);
  });
});

describe("isModelChip", () => {
  it("chips.model-opens-sheet: the part that names a Claude model is the model chip", () => {
    const [row] = statusRows([ROW]);
    expect(chips(row).map(isModelChip)).toEqual([false, true, false, false]);
  });

  it("chips.model-opens-sheet: each family, any case, with or without claude-", () => {
    for (const t of ["opus-5.5", "Sonnet 5.6", "🤖 claude-haiku-5-5", "Fable 5.2 [1m]"]) {
      expect(isModelChip([{ text: t, colour: null }])).toBe(true);
    }
  });

  it("chips.model-opens-sheet: a folder that holds a model's name is not the model chip", () => {
    expect(isModelChip([{ text: "/home/emo/opus-notes", colour: null }])).toBe(false);
    expect(isModelChip([{ text: "magnum-opus", colour: null }])).toBe(false);
  });
});
