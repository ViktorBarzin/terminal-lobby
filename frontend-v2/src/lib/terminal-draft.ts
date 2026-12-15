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
  if (ours && taken.box === line) return { kind: "none" };
  if (field.trim() === "" || ours) {
    return { kind: "fill", text: line.replace(GLUED_PATH, "$1 $2") };
  }
  return { kind: "none" };
}
