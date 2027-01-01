/**
 * Switch records (docs/adr/0050-switch-records.md).
 *
 * When someone leaves the Text view for the Terminal, two things are kept: the
 * FACTS of what the Text view was showing, which ride on the `view.switched`
 * event like any other usage attribute (ids, kinds, counts, times), and a COPY
 * of both screens, which goes to tmux-api's switch-record route and never to
 * Loki. The Terminal visit that follows is counted by kind of key, never by
 * which key, and closes with a `terminal.visit` event and a second copy of the
 * pane, so the record shows what was done there.
 *
 * Everything here is fire-and-forget: a record that fails to send costs the
 * record and nothing else.
 */

import { apiUrl, withOwner } from "../lib/config";
import { gatedFetch } from "../lib/signin";
import type { SseStatus } from "../sse/client";
import { withVisitor } from "./analytics";
import type { TlAttrs } from "./track";

/** A record's id: joins the event, the visit and the files on disk. */
export function newRecordId(): string {
  const bytes = new Uint8Array(9);
  crypto.getRandomValues(bytes);
  return `r_${Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("")}`;
}

// ---- what the Text view showed ----------------------------------------------

export type CardKind = "permission" | "plan" | "question" | "none";

/** What the Text view's DOM held at the moment of the switch. */
export interface TimelineDom {
  rows: number;
  /** The last row's kind, from its `tl-row-<kind>` class, or "none". */
  lastRow: string;
  /** Prompts sent and not yet taken, drawn as ghosts. */
  held: number;
  card: CardKind;
  draft: boolean;
  /** Pictures attached to the unsent message. */
  draftPics: number;
}

const ROW_KIND = /\btl-row-([a-z-]+)/;

export function readTimelineDom(root: ParentNode): TimelineDom {
  const rows = Array.from(root.querySelectorAll<HTMLElement>(".tl-timeline > .tl-row"));
  const last = rows.at(-1);
  // The ghost is a user row too; its own class says more.
  const lastRow = last
    ? last.classList.contains("tl-row-ghost")
      ? "ghost"
      : (ROW_KIND.exec(last.className)?.[1] ?? "row")
    : "none";
  const card: CardKind = root.querySelector(".tl-permcard, .tl-permpanel")
    ? "permission"
    : root.querySelector(".tl-plancard")
      ? "plan"
      : root.querySelector(".tl-qcard")
        ? "question"
        : "none";
  const field = root.querySelector<HTMLTextAreaElement>(".tl-composer-input");
  const value = field?.value ?? "";
  return {
    rows: rows.length,
    lastRow,
    held: root.querySelectorAll(".tl-row-ghost").length,
    card,
    draft: value.trim() !== "",
    draftPics: value.match(/\[img\]/g)?.length ?? 0,
  };
}

/**
 * Whether the reader was at the end of the conversation, read off the page: a
 * timeline that cannot scroll is at its end, which the store's pin does not
 * say until someone has scrolled.
 */
export function timelineAtBottom(root: ParentNode): boolean {
  const tl = root.querySelector<HTMLElement>(".tl-timeline");
  if (!tl) return true;
  return tl.scrollTop + tl.clientHeight >= tl.scrollHeight - 4;
}

/** The most text a record carries from the Text view, in UTF-8 bytes. */
const MAX_RECORD_TEXT = 32 * 1024;

/**
 * The words of the timeline rows the reader could see, top to bottom, one
 * blank line between rows, cut at `max` UTF-8 bytes.
 */
export function visibleTimelineText(root: ParentNode, max = MAX_RECORD_TEXT): string {
  const timeline = root.querySelector<HTMLElement>(".tl-timeline");
  if (!timeline) return "";
  const view = timeline.getBoundingClientRect();
  const parts: string[] = [];
  for (const row of timeline.querySelectorAll<HTMLElement>(".tl-row")) {
    const r = row.getBoundingClientRect();
    if (r.bottom <= view.top || r.top >= view.bottom) continue;
    const text = (row.innerText ?? row.textContent ?? "").trim();
    if (text) parts.push(text);
  }
  return clipUtf8(parts.join("\n\n"), max);
}

function clipUtf8(s: string, max: number): string {
  const bytes = new TextEncoder().encode(s);
  if (bytes.length <= max) return s;
  // A cut inside a character leaves a replacement mark, which is dropped.
  return new TextDecoder().decode(bytes.slice(0, max)).replace(/�$/, "");
}

export interface TextFactsInput {
  record: string;
  now: number;
  dom: TimelineDom;
  /** The Text view's own reading of the turn (TextView onLiveState). */
  live: "running" | "awaiting" | "done" | undefined;
  starting: boolean;
  noMod: boolean;
  exited: boolean;
  sse: SseStatus;
  atBottom: boolean;
  /** When this session's Text view last came on screen. */
  shownAt?: number;
  /** When the stream last delivered anything. */
  lastFrameAt?: number;
  /** When this person last sent from the Text view in this session. */
  lastPromptAt?: number;
  /** When the open turn started, when one is open. */
  turnStartedAt?: number;
}

/**
 * The facts for `view.switched`. The state says first why there is no
 * conversation, when there is none, and only then what the turn is doing.
 */
export function textViewFacts(i: TextFactsInput): TlAttrs {
  const state = i.starting
    ? "starting"
    : i.noMod
      ? "nomod"
      : i.exited
        ? "exited"
        : i.dom.rows === 0
          ? "blank"
          : (i.live ?? "unknown");
  const since = (t: number | undefined) => (t === undefined ? undefined : Math.max(0, i.now - t));
  const out: TlAttrs = {
    "tl.record": i.record,
    "tl.state": state,
    "tl.held": i.dom.held,
    "tl.card": i.dom.card,
    "tl.last_row": i.dom.lastRow,
    "tl.rows": i.dom.rows,
    "tl.at_bottom": i.atBottom,
    "tl.sse": i.sse,
    "tl.draft": i.dom.draft,
    "tl.pending_pics": i.dom.draftPics,
  };
  const times: [string, number | undefined][] = [
    ["tl.dwell_ms", since(i.shownAt)],
    ["tl.turn_ms", i.live === "done" ? undefined : since(i.turnStartedAt)],
    ["tl.since_event_ms", since(i.lastFrameAt)],
    ["tl.since_prompt_ms", since(i.lastPromptAt)],
  ];
  for (const [k, v] of times) if (v !== undefined) out[k] = v;
  return out;
}

// ---- what was done in the Terminal ------------------------------------------

export interface KeyCounts {
  k_text: number;
  k_enter: number;
  k_arrow: number;
  k_esc: number;
  k_ctrl_c: number;
  k_ctrl: number;
  k_tab: number;
  k_paste: number;
  scrolls: number;
}

export const emptyKeyCounts = (): KeyCounts => ({
  k_text: 0,
  k_enter: 0,
  k_arrow: 0,
  k_esc: 0,
  k_ctrl_c: 0,
  k_ctrl: 0,
  k_tab: 0,
  k_paste: 0,
  scrolls: 0,
});

const ARROW = /^\x1b(?:\[|O)[A-D]$/;
// An SGR mouse report.
// What the terminal answers on its own, never a key: focus in and out, device
// attributes, a status or cursor position report, and any OSC or DCS reply.
const REPORT = /^\x1b(?:\[[IO]$|\[[?>]?[\d;]*[cnR]$|[\]P])/;
const MOUSE = /^\x1b\[<\d+;\d+;\d+[Mm]$/;
// Longer than a typed burst, or carrying a line break inside it: a paste.
const PASTE_LEN = 16;

/**
 * Count one chunk of what the Terminal sent to the pane. Only the kind is
 * kept: a chunk becomes a number in `c` and is otherwise dropped.
 */
export function addInput(c: KeyCounts, data: string): void {
  if (!data) return;
  if (data.startsWith("\x1b[200~")) {
    c.k_paste++;
    return;
  }
  // A mouse report counts nothing: the wheel is counted from the page's own
  // wheel events (TerminalVisit.scroll), which fire whatever tmux's mouse
  // mode, and a click says nothing about what was wanted.
  if (MOUSE.test(data)) return;
  if (REPORT.test(data)) return;
  if (ARROW.test(data)) {
    c.k_arrow++;
    return;
  }
  if (data === "\x1b") {
    c.k_esc++;
    return;
  }
  if (data.startsWith("\x1b")) {
    // Any other escape sequence: a function key, Home, a modified key.
    c.k_ctrl++;
    return;
  }
  if (data.length >= PASTE_LEN || (data.length > 1 && /[\r\n]/.test(data))) {
    c.k_paste++;
    return;
  }
  for (const ch of data) {
    if (ch === "\r" || ch === "\n") c.k_enter++;
    else if (ch === "\t") c.k_tab++;
    else if (ch === "\x03") c.k_ctrl_c++;
    else if (ch < " " || ch === "\x7f") c.k_ctrl++;
    else c.k_text++;
  }
}

export type VisitEnd = "text" | "session" | "hidden" | "cap";

/** How long a Terminal visit is followed before it closes itself. */
const VISIT_CAP_MS = 10 * 60_000;

/** Wheel or touch events closer together than this are one scroll. */
const SCROLL_GAP_MS = 500;

export interface TerminalVisit {
  input: (data: string) => void;
  /** A wheel or touch-move event; a burst of them counts once. */
  scroll: () => void;
  copy: () => void;
  /** Close the visit; only the first call counts. */
  end: (why: VisitEnd) => void;
  ended: () => boolean;
}

/**
 * One Terminal visit after a switch. `onEnd` gets the `terminal.visit`
 * attributes once, when the visit ends for whatever reason comes first.
 */
export function createTerminalVisit(
  record: string,
  onEnd: (attrs: TlAttrs) => void,
): TerminalVisit {
  const started = Date.now();
  const c = emptyKeyCounts();
  let copies = 0;
  let lastScroll = Number.NEGATIVE_INFINITY;
  let done = false;
  const cap = setTimeout(() => end("cap"), VISIT_CAP_MS);
  function end(why: VisitEnd): void {
    if (done) return;
    done = true;
    clearTimeout(cap);
    onEnd({
      "tl.record": record,
      "tl.end": why,
      "tl.dwell_ms": Date.now() - started,
      "tl.k_text": c.k_text,
      "tl.k_enter": c.k_enter,
      "tl.k_arrow": c.k_arrow,
      "tl.k_esc": c.k_esc,
      "tl.k_ctrl_c": c.k_ctrl_c,
      "tl.k_ctrl": c.k_ctrl,
      "tl.k_tab": c.k_tab,
      "tl.k_paste": c.k_paste,
      "tl.scrolls": c.scrolls,
      "tl.copies": copies,
    });
  }
  return {
    input: (data) => {
      if (!done) addInput(c, data);
    },
    scroll: () => {
      if (done) return;
      const now = Date.now();
      if (now - lastScroll > SCROLL_GAP_MS) c.scrolls++;
      lastScroll = now;
    },
    copy: () => {
      if (!done) copies++;
    },
    end,
    ended: () => done,
  };
}

// ---- the copy of both screens -----------------------------------------------

export type SwitchPhase = "text_to_terminal" | "terminal_end";

/**
 * Send a record to tmux-api, which adds the pane's screen and stores it where
 * only an admin reads it. Never awaited, never reported.
 */
export function postSwitchRecord(
  session: string,
  owner: string | undefined,
  body: { id: string; phase: SwitchPhase; facts: TlAttrs; text?: string },
): void {
  try {
    const url = withOwner(apiUrl(`/sessions/${encodeURIComponent(session)}/switch-record`), owner);
    void gatedFetch(
      url,
      withVisitor(url, {
        method: "POST",
        credentials: "same-origin",
        keepalive: true,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      }),
    ).catch(() => {});
  } catch {
    /* a record is never worth an error */
  }
}
