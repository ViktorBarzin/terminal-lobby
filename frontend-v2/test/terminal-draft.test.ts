import { describe, expect, it } from "vitest";
import { adoptTerminalDraft } from "../src/lib/terminal-draft";

// Words typed in the Terminal and not sent sat on Claude's input line, where
// the Text view could not see them: emo switched to Text, found an empty box,
// and went back to the Terminal to send (switch record 2026-12-15).
describe("adoptTerminalDraft", () => {
  const photo = "/var/lib/clipboard-store/emo/s/pasted-20261215-082355-4424cac6.jpg";

  it("fills an empty field with what the Terminal holds", () => {
    expect(adoptTerminalDraft(`will this work:${photo}`, "", null)).toEqual({
      kind: "fill",
      text: `will this work: ${photo}`,
    });
  });

  it("leaves a field the reader typed in alone", () => {
    expect(adoptTerminalDraft("from the terminal", "typed in text", null)).toEqual({
      kind: "none",
    });
  });

  it("follows the Terminal while the field still holds only what it took from there", () => {
    const taken = { box: "first", field: "first" };
    expect(adoptTerminalDraft("first and more", "first", taken)).toEqual({
      kind: "fill",
      text: "first and more",
    });
    expect(adoptTerminalDraft("first", "first", taken)).toEqual({ kind: "none" });
  });

  it("empties the field when the Terminal sent or cleared what it took", () => {
    expect(adoptTerminalDraft("", "first", { box: "first", field: "first" })).toEqual({
      kind: "clear",
    });
    expect(adoptTerminalDraft("", "mine", { box: "first", field: "first" })).toEqual({
      kind: "none",
    });
    expect(adoptTerminalDraft("", "", null)).toEqual({ kind: "none" });
  });

  it("says so instead of copying a picture or a paste Claude holds as a placeholder", () => {
    expect(adoptTerminalDraft("look [Image #1]", "", null)).toEqual({ kind: "notice" });
    expect(adoptTerminalDraft("[Pasted text #1 +40 lines] fix it", "", null)).toEqual({
      kind: "notice",
    });
  });
});
