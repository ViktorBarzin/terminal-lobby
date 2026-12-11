// When Claude starts to think, before the thought has any words.
//
// The stream says nothing useful at that moment: a thinking block opens with
// an `engine` chunk, opaque, and its words arrive only when the summary is
// ready, often seconds later. The terminal's spinner knows at once: its `mode`
// turns `thinking` a few ms after the block opens. This turns that flip into a
// mark for the block the thought will stream into, so the lobby can say
// "Thinking…" from the start instead of "Working…".
//
// Only the main thread's open step is marked: a subagent's thinking is read in
// its own drill-in, and between steps the spinner's mode says nothing of a
// block.

export type ThinkingMark = { turnId: string; index: number; block: number };

type Step = { turnId: string; index: number };

export class ThinkingStart {
  #step: Step | null = null;
  // The highest block index the step has streamed, -1 before any.
  #last = -1;
  // A mark was sent, or thinking words came, since the last other output.
  #thinking = false;

  stepStarted(e: { turnId: string; index: number; agentId?: string }): void {
    if (e.agentId !== undefined) return;
    this.#step = { turnId: e.turnId, index: e.index };
    this.#last = -1;
    this.#thinking = false;
  }

  stepDone(agentId?: string): void {
    if (agentId !== undefined) return;
    this.#step = null;
  }

  // One chunk of the main step. An engine chunk carries no index and changes
  // nothing: it opens and closes blocks of every kind.
  chunk(index: number | undefined, kind?: string): void {
    if (index === undefined) return;
    if (index > this.#last) this.#last = index;
    this.#thinking = kind === 'thinking';
  }

  // The spinner's mode as it was drawn; a mark when a thought has just begun.
  spinner(mode: string): ThinkingMark | null {
    if (mode !== 'thinking') {
      this.#thinking = false;
      return null;
    }
    if (this.#step === null || this.#thinking) return null;
    this.#thinking = true;
    return { turnId: this.#step.turnId, index: this.#step.index, block: this.#last + 1 };
  }
}
