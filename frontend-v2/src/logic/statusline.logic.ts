/**
 * Statusline chips: the rows Claude's statusLine draws at the foot of its pane,
 * as the Text view draws them under the Composer (specs/004-text-view-footer,
 * CONTEXT.md "Statusline chips").
 *
 * session-events sends each row with its SGR codes kept (`/pane?status=1`).
 * A row is split at each `|` into chips; a chip is a list of runs, because one
 * part can change colour halfway: "🤖 opus-5.5" in magenta, then "↯fast" in
 * 256-colour 208 (a scratch Haiku pane, 2026-12-27). A row with no `|` is not
 * a list of parts, so it shows as one plain line.
 *
 * COLOUR (research R3). Each colour is resolved twice: for the light themes it
 * is darkened until it reads at 4.5:1 on white, and for the dark themes
 * lightened until it reads at 4.5:1 on the lightest dark card (Catppuccin
 * Mocha's #313244). The page picks one of the two by its body class (app.css
 * `.tl-chip-run`), so this file never needs to know the theme. ANSI 0-15 start
 * from the terminal's own palettes, Slate's for dark and T3 Light's for light
 * (theme/theme.css), and 16-255 from the standard xterm table. Default text and
 * the greys Claude draws its separators (248) and mode line (244) in are muted.
 */

/** A colour for each kind of theme, as `#rrggbb`. */
export interface ChipColour {
  dark: string;
  light: string;
}

/** Text in one colour. `null` is the muted text colour. */
export interface ChipRun {
  text: string;
  colour: ChipColour | null;
}

/** One row of the statusLine: chips, or one plain line when it has no `|`. */
export type StatusRow = { kind: "chips"; chips: ChipRun[][] } | { kind: "plain"; text: string };

type Rgb = readonly [number, number, number];

/** What a run's foreground is, before it is resolved to a colour. */
type Fg = { kind: "default" } | { kind: "index"; n: number } | { kind: "rgb"; rgb: Rgb };

const DEFAULT: Fg = { kind: "default" };

/** Slate's terminal palette, the default dark theme (theme.css). */
const DARK_ANSI = [
  "#161b22",
  "#ff7a8e",
  "#86e795",
  "#f4cd72",
  "#89beff",
  "#d0b0ff",
  "#7ce8ed",
  "#d2dae6",
  "#6e7888",
  "#ffa8b4",
  "#b0f5ba",
  "#ffe095",
  "#aed2ff",
  "#e5cbff",
  "#a7f4f7",
  "#f4f7fc",
].map(hexRgb);

/** T3 Light's terminal palette (theme.css). */
const LIGHT_ANSI = [
  "#2c3542",
  "#bf4657",
  "#3c7e56",
  "#927023",
  "#4866a3",
  "#845695",
  "#357f8d",
  "#d2d7df",
  "#707b8c",
  "#d45f70",
  "#55946f",
  "#ad852d",
  "#5b7cc2",
  "#996bac",
  "#4695a4",
  "#ecf0f6",
].map(hexRgb);

const LIGHT_BG: Rgb = [255, 255, 255];
const DARK_BG: Rgb = [0x31, 0x32, 0x44];
const MIN_CONTRAST = 4.5;

/** The greys that are chrome rather than content: the separators and the mode line. */
const MUTED_INDEXES = new Set([244, 248]);

const CUBE = [0, 95, 135, 175, 215, 255];

function hexRgb(hex: string): Rgb {
  const n = Number.parseInt(hex.slice(1), 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

function rgbHex(c: Rgb): string {
  return `#${c.map((v) => Math.round(v).toString(16).padStart(2, "0")).join("")}`;
}

/** xterm's 256-colour table from 16 up: a 6x6x6 cube, then 24 greys. */
function xterm(n: number): Rgb {
  if (n >= 232) {
    const g = 8 + (n - 232) * 10;
    return [g, g, g];
  }
  const i = n - 16;
  return [CUBE[Math.floor(i / 36)]!, CUBE[Math.floor(i / 6) % 6]!, CUBE[i % 6]!];
}

function luminance(c: Rgb): number {
  const lin = (v: number): number => {
    const s = v / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * lin(c[0]) + 0.7152 * lin(c[1]) + 0.0722 * lin(c[2]);
}

/** WCAG contrast ratio between two `#rrggbb` colours, 1 to 21. */
export function contrastRatio(a: string, b: string): number {
  const la = luminance(hexRgb(a));
  const lb = luminance(hexRgb(b));
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

/** Mix `c` toward `to` in small steps until it reads on `bg`. */
function readableOn(c: Rgb, bg: Rgb, to: Rgb): string {
  const bgHex = rgbHex(bg);
  for (let step = 0; step <= 20; step++) {
    const t = step / 20;
    const mix = (i: 0 | 1 | 2): number => c[i] + (to[i] - c[i]) * t;
    const hex = rgbHex([mix(0), mix(1), mix(2)]);
    if (contrastRatio(hex, bgHex) >= MIN_CONTRAST) return hex;
  }
  return rgbHex(to);
}

function resolve(fg: Fg): ChipColour | null {
  if (fg.kind === "default") return null;
  if (fg.kind === "index" && MUTED_INDEXES.has(fg.n)) return null;
  const dark = fg.kind === "rgb" ? fg.rgb : fg.n < 16 ? DARK_ANSI[fg.n]! : xterm(fg.n);
  const light = fg.kind === "rgb" ? fg.rgb : fg.n < 16 ? LIGHT_ANSI[fg.n]! : xterm(fg.n);
  return {
    dark: readableOn(dark, DARK_BG, [255, 255, 255]),
    light: readableOn(light, LIGHT_BG, [0, 0, 0]),
  };
}

/** Apply one SGR's parameters to the foreground in force. */
function applySgr(fg: Fg, params: string): Fg {
  const p = params === "" ? [0] : params.split(/[;:]/).map((s) => (s === "" ? 0 : Number(s)));
  let out = fg;
  for (let i = 0; i < p.length; i++) {
    const v = p[i]!;
    if (v === 0 || v === 39) out = DEFAULT;
    else if (v >= 30 && v <= 37) out = { kind: "index", n: v - 30 };
    else if (v >= 90 && v <= 97) out = { kind: "index", n: v - 90 + 8 };
    else if (v === 38 || v === 48) {
      // An extended colour: 5;n or 2;r;g;b. A background's arguments are
      // skipped so they are never read as a foreground code.
      const form = p[i + 1];
      const args = form === 5 ? p.slice(i + 2, i + 3) : form === 2 ? p.slice(i + 2, i + 5) : [];
      i += 1 + args.length;
      if (v === 48) continue;
      if (form === 5 && args.length === 1) out = { kind: "index", n: clamp(args[0]!, 0, 255) };
      if (form === 2 && args.length === 3) {
        const [r, g, b] = args.map((a) => clamp(a, 0, 255));
        out = { kind: "rgb", rgb: [r!, g!, b!] };
      }
    }
  }
  return out;
}

function clamp(v: number, lo: number, hi: number): number {
  return Number.isFinite(v) ? Math.min(hi, Math.max(lo, v)) : lo;
}

const SGR = /\u001b\[([0-9;:]*)m/g;
/** Any other escape session-events let through: dropped, never drawn. */
const OTHER_ESCAPE = /\u001b\[[0-9;:?]*[A-Za-z]|\u001b./g;

/** One row as runs of text and the foreground each is drawn in. */
function runsOf(row: string): { text: string; fg: Fg }[] {
  const runs: { text: string; fg: Fg }[] = [];
  let fg: Fg = DEFAULT;
  let at = 0;
  const push = (text: string): void => {
    const clean = text.replace(OTHER_ESCAPE, "");
    if (clean) runs.push({ text: clean, fg });
  };
  for (const m of row.matchAll(SGR)) {
    push(row.slice(at, m.index));
    fg = applySgr(fg, m[1] ?? "");
    at = m.index + m[0].length;
  }
  push(row.slice(at));
  return runs;
}

const sameColour = (a: ChipColour | null, b: ChipColour | null): boolean =>
  a === b || (a !== null && b !== null && a.dark === b.dark && a.light === b.light);

/** Merge same-colour neighbours and trim the chip's outer whitespace; a chip
 *  of whitespace alone comes back empty. */
function tidy(chip: readonly ChipRun[]): ChipRun[] {
  const out: ChipRun[] = [];
  for (const r of chip) {
    const last = out[out.length - 1];
    if (last && sameColour(last.colour, r.colour)) last.text += r.text;
    else out.push({ ...r });
  }
  while (out.length > 0 && out[0]!.text.trim() === "") out.shift();
  while (out.length > 0 && out[out.length - 1]!.text.trim() === "") out.pop();
  if (out.length > 0) out[0]!.text = out[0]!.text.trimStart();
  if (out.length > 0) out[out.length - 1]!.text = out[out.length - 1]!.text.trimEnd();
  return out;
}

function rowOf(raw: string): StatusRow | null {
  const runs = runsOf(raw);
  const text = runs.map((r) => r.text).join("");
  if (!text.includes("|")) {
    const plain = text.trim();
    return plain ? { kind: "plain", text: plain } : null;
  }
  const chips: ChipRun[][] = [[]];
  for (const run of runs) {
    const colour = resolve(run.fg);
    run.text.split("|").forEach((piece, i) => {
      if (i > 0) chips.push([]);
      if (piece) chips[chips.length - 1]!.push({ text: piece, colour });
    });
  }
  const kept = chips.map(tidy).filter((c) => c.length > 0);
  return kept.length > 0 ? { kind: "chips", chips: kept } : null;
}

/** The statusLine rows as the chips draw them. Rows with nothing to show are dropped. */
export function statusRows(rows: readonly string[]): StatusRow[] {
  return rows.map(rowOf).filter((r): r is StatusRow => r !== null);
}

/** A Claude model family as a statusLine names it: "opus-5.5", "Sonnet 5.6",
 *  "claude-haiku-5-5", at the start of a word or after "claude-". */
const MODEL_NAME = /(?:^|\s|claude[- ])(?:opus|sonnet|haiku|fable)\b/i;

/**
 * Whether a chip is the one that names the session's model, which opens the
 * model sheet (chips.model-opens-sheet). A statusLine is the person's own
 * script, so the chip is found by what it says. A part with a `/` is a path,
 * even when a folder in it is named after a model.
 */
export function isModelChip(chip: readonly ChipRun[]): boolean {
  const text = chip.map((r) => r.text).join("");
  return !text.includes("/") && MODEL_NAME.test(text);
}
