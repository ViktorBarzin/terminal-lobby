import { describe, expect, it } from "vitest";
import { beforeEach } from "vitest";
import { adoptTerminalDraft, loadTaken, saveTaken } from "../src/lib/terminal-draft";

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

  // emo cleared words the box took from the Terminal, and the next focus put
  // them back, seven times over two days. He went to the Terminal and deleted
  // them there, one Backspace per letter (switch record 2026-12-18).
  it("does not put back a line the reader took out of the field", () => {
    const taken = { box: "old words", field: "old words" };
    expect(adoptTerminalDraft("old words", "", taken)).toEqual({ kind: "none" });
    expect(adoptTerminalDraft("old words", "something else", taken)).toEqual({ kind: "none" });
  });

  it("still offers a line the Terminal changed after the reader cleared the old one", () => {
    expect(adoptTerminalDraft("new words", "", { box: "old words", field: "old words" })).toEqual({
      kind: "fill",
      text: "new words",
    });
  });

  it("says so instead of copying a picture or a paste Claude holds as a placeholder", () => {
    expect(adoptTerminalDraft("look [Image #1]", "", null)).toEqual({ kind: "notice" });
    expect(adoptTerminalDraft("[Pasted text #1 +40 lines] fix it", "", null)).toEqual({
      kind: "notice",
    });
  });
});

// A phone reloads on updates and when iOS evicts the tab; what the box took
// has to outlive that, or the cleared words come back after each reload.
describe("loadTaken and saveTaken", () => {
  beforeEach(() => localStorage.clear());

  it("keeps what the box took per session across a reload", () => {
    saveTaken("a", { box: "old words", field: "old words" });
    saveTaken("b", { box: "other", field: "other" });
    expect(loadTaken("a")).toEqual({ box: "old words", field: "old words" });
    expect(loadTaken("b")).toEqual({ box: "other", field: "other" });
    saveTaken("a", null);
    expect(loadTaken("a")).toBeNull();
    expect(loadTaken("b")).toEqual({ box: "other", field: "other" });
  });

  it("reads a damaged record as nothing taken", () => {
    localStorage.setItem("tl:terminal-draft-taken:v1", "{not json");
    expect(loadTaken("a")).toBeNull();
    localStorage.setItem("tl:terminal-draft-taken:v1", JSON.stringify({ a: { box: 3 } }));
    expect(loadTaken("a")).toBeNull();
  });
});
