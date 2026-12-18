/**
 * Words left unsent on Claude's input line, taken into the Text view's box.
 *
 * Typed in the Terminal, they were invisible in Text: emo switched to Text,
 * found an empty box, and went back to the Terminal to send his message and
 * its photo (switch record 2026-12-15). Each time the Text view comes on
 * screen it reads the line (GET /pane?draft=1) and decides here what its box
 * does with it. Reading is all that happens on screen: the line is emptied
 * only by a send, whose prompt clears it before typing (sessionio Prompt).
 */

/** What the box last took from the Terminal: the line as read, and the field
 *  as it stood right after, tokens for pictures and all. */
export interface TakenDraft {
  box: string;
  field: string;
}

export type DraftAdoption =
  | { kind: "fill"; text: string }
  | { kind: "clear" }
  | { kind: "notice" }
  | { kind: "none" };

import { STORE_ROOT } from "./attachments";
import { lsGet, lsSet } from "./storage";

/** Where each session's TakenDraft is kept, per browser. A phone reloads on
 *  each update and whenever iOS evicts the tab, and a TakenDraft lost to that
 *  put words the reader had cleared back into the box. */
const TAKEN_KEY = "tl:terminal-draft-taken:v1";
/** Sessions remembered at most; the oldest go first. */
const TAKEN_MAX = 40;

function isTaken(v: unknown): v is TakenDraft {
  if (typeof v !== "object" || v === null) return false;
  const r = v as Record<string, unknown>;
  return typeof r.box === "string" && typeof r.field === "string";
}

function readAllTaken(): Record<string, unknown> {
  try {
    const all: unknown = JSON.parse(lsGet(TAKEN_KEY) ?? "{}");
    return typeof all === "object" && all !== null ? (all as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

/** What the box last took from this session's Terminal, or null. */
export function loadTaken(session: string): TakenDraft | null {
  const t = readAllTaken()[session];
  return isTaken(t) ? t : null;
}

/** Remember what the box took from this session's Terminal; null forgets. */
export function saveTaken(session: string, taken: TakenDraft | null): void {
  const all = readAllTaken();
  delete all[session];
  if (taken !== null) all[session] = taken;
  const names = Object.keys(all);
  for (const name of names.slice(0, Math.max(0, names.length - TAKEN_MAX))) delete all[name];
  lsSet(TAKEN_KEY, names.length === 0 ? null : JSON.stringify(all));
}

/** A dropped file's path, typed onto the line straight after the word before
 *  it ("work:/var/lib/clipboard-store/..."), which is how emo's photo reached
 *  Claude. Spaced off, the box can show it as the chip it is. */
const GLUED_PATH = new RegExp(`(\\S)(${STORE_ROOT.replace(/[/.]/g, "\\$&")}/)`, "g");

/** A picture or a long paste Claude keeps as a placeholder. The words behind
 *  it are not on the line, so the box cannot carry them, and a send from Text
 *  would clear them. */
const PLACEHOLDER = /\[(?:Image|Pasted text) #\d+/;

export function adoptTerminalDraft(
  box: string,
  field: string,
  taken: TakenDraft | null,
): DraftAdoption {
  const line = box.trim();
  const ours = taken !== null && field === taken.field;
  if (line === "") return ours && field !== "" ? { kind: "clear" } : { kind: "none" };
  if (PLACEHOLDER.test(line)) return { kind: "notice" };
  // The box offers a line once. Words the reader took out of the field stay
  // out, even though the Terminal still holds them (switch record
  // 2026-12-18); the next send empties the line instead.
  if (taken !== null && taken.box === line) return { kind: "none" };
  if (field.trim() === "" || ours) {
    return { kind: "fill", text: line.replace(GLUED_PATH, "$1 $2") };
  }
  return { kind: "none" };
}
