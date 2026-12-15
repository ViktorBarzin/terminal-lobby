/**
 * Words typed in the Terminal and not sent sit on Claude's input line. Emo
 * switched to Text, found its box empty, and went back to the Terminal to send
 * his question and its photo (switch record 2026-12-15). The view now takes
 * them into its own box when it comes on screen, the photo as a chip.
 */
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, cleanup } from "@solidjs/testing-library";
import { createSignal } from "solid-js";
import { TextView } from "../src/components/TextView";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const PHOTO = "/var/lib/clipboard-store/emo/s1/pasted-20261215-082355-4424cac6.jpg";

function mount(box: () => string | null, opts: { inert?: string } = {}) {
  const [onScreen, setOnScreen] = createSignal(false);
  const onPaneDraft = vi.fn(async () => box());
  const r = render(() => (
    <TextView
      session="s1"
      events={[]}
      pending={[]}
      onSend={async () => true}
      onStop={() => {}}
      onResolve={() => {}}
      harness="claude"
      onPane={async () => ({ pane: "", state: "done" })}
      onPaneDraft={onPaneDraft}
      onScreen={onScreen()}
      inertReason={opts.inert}
    />
  ));
  const field = () => r.container.querySelector("textarea") as HTMLTextAreaElement;
  return { ...r, field, onPaneDraft, setOnScreen };
}

describe("<TextView> — words left on Claude's input line", () => {
  it("come into the box when the view comes on screen, a photo as a chip", async () => {
    vi.useFakeTimers();
    const v = mount(() => `will this module work:${PHOTO}`);
    await vi.advanceTimersByTimeAsync(100);
    expect(v.onPaneDraft).not.toHaveBeenCalled();
    v.setOnScreen(true);
    await vi.advanceTimersByTimeAsync(100);
    expect(v.field().value).toContain("will this module work:");
    expect(v.field().value).not.toContain(PHOTO);
    expect(v.container.querySelector(".tl-inline-chip")).not.toBeNull();
  });

  it("leave the box alone when the reader already typed in it", async () => {
    vi.useFakeTimers();
    const v = mount(() => "from the terminal");
    await vi.advanceTimersByTimeAsync(100);
    v.field().value = "mine";
    v.field().dispatchEvent(new Event("input", { bubbles: true }));
    v.setOnScreen(true);
    await vi.advanceTimersByTimeAsync(100);
    expect(v.field().value).toBe("mine");
  });

  it("are not read on a session this device only watches", async () => {
    vi.useFakeTimers();
    const v = mount(() => "theirs", { inert: "Watching emo: take control to type" });
    v.setOnScreen(true);
    await vi.advanceTimersByTimeAsync(100);
    expect(v.onPaneDraft).not.toHaveBeenCalled();
  });
});
