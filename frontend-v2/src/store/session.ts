import type { SendOptions } from "./wake-send";
import { batch, createSignal, onCleanup, untrack, type Accessor } from "solid-js";
import { createStore } from "solid-js/store";
import {
  SseClient,
  type FrameCounts,
  type ReadyFrame,
  type SessionState,
  type SseStatus,
} from "../sse/client";
import { track } from "../telemetry/track";
import type { HeadInfo } from "../telemetry/stale";
import { HIDDEN_SUSPEND_MS, OFFSCREEN_SUSPEND_MS } from "../terminal/battery";
import {
  createTranscriptCache,
  sharedIndexedDbBackend,
  resumeCursor,
  type TranscriptCache,
} from "./transcript-cache";
import {
  cancelUrl,
  earlierUrl,
  eventsUrl,
  keysUrl,
  commandsUrl,
  paneUrl,
  promptUrl,
  unqueueUrl,
  cancelQueuedUrl,
  resultUrl,
  answerTextUrl,
  searchUrl,
  withOwner,
} from "../lib/config";
import type { Event, PermissionDecision, SearchHit } from "../types/events";
import { readCatalogue, type Catalogue } from "./catalogue";
import { loadQueuedEdit, saveQueuedEdit, type OpenQueuedEdit } from "./drafts";
import { isSlashCommand, sameCommand, type PendingPrompt } from "../logic/compose.logic";
import { trackPrompt } from "../lib/leaving";
import { noteUnanswered } from "../lib/unanswered";
import { fetchWithDeadline } from "../lib/http";
import { TRUST_NOTICE } from "../lib/first-prompt";
import { sendAnswer, type AnswerRequest, type AnswerResponse } from "../lib/answer-api";
import { snapshotOf, type AgentSnapshot } from "../components/agents.logic";
import { NO_STREAM, afterEvent, applyDelta, type StreamState } from "./stream";

/**
 * Transcript reads move real bytes — loadEarlier asks for up to 400KB
 * (EARLIER_STEPS_BYTES) and a full tool result is whatever the wire cap left
 * behind — so they get a longer deadline than the interactive calls beside
 * them, which are all a keystroke or a short JSON body.
 */
export const TRANSCRIPT_READ_TIMEOUT_MS = 30_000;

/**
 * How long a session stays off screen before what it holds open is let go.
 *
 * The lobby keeps every session you have opened MOUNTED and CSS-hides the rest
 * (store/keepalive.ts), so "mounted" stopped meaning "someone is reading this"
 * a long time ago. Off screen is the signal that nobody is; the grace is what
 * keeps that signal from costing anything, because flicking between two
 * sessions to compare them would otherwise be a reconnect each way.
 *
 * Thirty seconds is the number the 2026-09-11 parking design settled on for the
 * off-screen case, against sixty for a hidden tab and sixty for an unfocused
 * window: a person switching sessions comes back in seconds or not at all,
 * while a person who alt-tabbed is usually coming straight back.
 *
 * The terminal's own off-screen suspend answers the same question and wants
 * the same number, so this IS that number rather than a second copy of it.
 * terminal/battery.ts holds the knob for all three graces and imports nothing,
 * so reading it from a store costs nothing and the two cannot drift. The name
 * differs because what these callers park is an SSE stream, not a socket.
 */
export const OFF_SCREEN_PARK_MS = OFFSCREEN_SUSPEND_MS;

/**
 * How long the WINDOW stays away before the same things are let go.
 *
 * The tab going into the background and the window going behind another app
 * are the other two ways nobody is reading this, and neither is answered by the
 * off-screen question above: the session on screen is still on screen while the
 * lobby sits on a second monitor. A full minute rather than the off-screen
 * half, because a person who alt-tabbed is usually coming straight back, and
 * because a reconnect flicker on every glance at another window would cost more
 * than it saves.
 *
 * terminal/battery.ts holds this knob for the socket; this is that same number,
 * for the stream.
 */
export const WINDOW_PARK_MS = HIDDEN_SUSPEND_MS;

/**
 * How many turns the live transcript holds, before the oldest are let go.
 *
 * The same 20 the OPEN asks for (lib/config.ts sends `rev=1&turns=20`), so the
 * window a session settles at is the window it started with rather than a
 * second, larger number nothing chose. Everything below it is still on the
 * server and `loadEarlier` fetches it back a step at a time.
 */
export const TRANSCRIPT_WINDOW_TURNS = 20;

/** One read of the pane: what it shows, the session's state, and the
 *  statusLine rows under the input box, SGR kept (session-events `/pane`). */
interface PaneReading {
  pane: string;
  state: string;
  status?: string[] | null;
}

/** What a Stop handed back: the queued prompts came off Claude's queue
 *  (`restored`), and the stopped turn's own prompt came off its input line
 *  (`returned`). */
export interface StopResult {
  restored: boolean;
  returned: boolean;
  /** The prompts the server took off the queue, oldest first, when it says.
   *  Absent from a server that only says whether it took them. */
  queue?: string[];
}

export interface SessionStore {
  /** The session's owner when it is someone else's (SessionStoreOptions). */
  owner: string | undefined;
  /** Reactive, ordered, deduped event list (Solid store proxy). */
  events: Event[];
  /** SSE connection status. */
  status: Accessor<SseStatus>;
  /** Open the transcript stream. Idempotent, and one-way: the first call
   *  connects, every later one is a no-op, and a call after close() leaves the
   *  store closed. Callers that construct with `autoStart: false` own the
   *  moment of the first connect (see the option). */
  start: () => void;
  /**
   * Has `start()` been called? Distinguishes a stream nobody has asked to open
   * from one that is trying to open, which `status` alone cannot: it reads
   * `connecting` in both cases, because that is its initial value.
   */
  started: Accessor<boolean>;
  /** Resolve a permission request. Returns true on the backend's 204. */
  resolvePermission: (reqId: string, decision: PermissionDecision) => Promise<boolean>;
  /** Send a prompt (provisional control endpoint — see blockers). Resolves
   *  false when the session refused it (409 plan-open, 5xx, unreachable) so the
   *  composer can hand the typed text back instead of destroying it.
   *
   *  `awaitReady` asks session-events to hold the prompt until Claude has drawn
   *  its input line, for a session that is still starting (a Send that woke a
   *  suspended one, store/wake-send.ts). Its 503, "not ready yet", is tried
   *  again up to READY_TRIES times in all. */
  send: (text: string, opts?: SendOptions) => Promise<boolean>;
  /** Show `text` as sent before it is, while a suspended session wakes
   *  (store/wake-send.ts); what it returns takes it down again. */
  hold: (text: string) => () => void;
  /**
   * Interrupt the running turn. `restoreQueue` is the prompts Claude has
   * queued behind it, oldest first, for a Stop that hands them back to the
   * composer: session-events takes them off Claude's queue before the
   * interrupt, which would otherwise run them as the next turn (CLI 2.1.283,
   * measured 2026-09-27). Resolves true only when the server says they came
   * off; the prompts this store was still holding for them are let go then,
   * since the transcript will never record them.
   *
   * `returnPrompt` is the prompt of the turn being stopped when Claude has
   * written nothing for it yet. The interrupt then puts it back on Claude
   * Code's input line (CLI 2.1.283, measured 2026-09-28), and session-events
   * takes it off that line so the caller can hand it back to the field.
   * `returned` is true once it did; a held copy of it is let go then too.
   */
  interrupt: (restoreQueue?: readonly string[], returnPrompt?: string) => Promise<StopResult>;
  /**
   * Take back the prompts session-events holds behind the running turn, for
   * Up in the Text view to put in the field to edit (session-events/held.go).
   * Resolves to what came back, oldest first, and empty when nothing did or
   * the request failed. The prompts this store was holding for them are let
   * go: they never reached Claude, so no record will release them.
   */
  unqueue: () => Promise<string[]>;
  /** Cancels one queued prompt; false when it could not (and says so). */
  cancelQueued: (text: string) => Promise<boolean>;
  /** The queued prompt this device has out of the queue in its edit form, or
   *  null. Survives a reload (store/drafts.ts). */
  editingQueued: Accessor<OpenQueuedEdit | null>;
  /** Takes one queued prompt out of the queue into the edit form; false when
   *  it could not (and says so). */
  editQueuedStart: (text: string) => Promise<boolean>;
  /** Keeps what the edit form holds, so a reload brings it back. */
  setQueuedDraft: (draft: string) => void;
  /** Closes the edit form. Whatever it sent went through `send`. */
  endQueuedEdit: () => void;
  /** Type an answer into the session's pane (ADR-0010). Returns true on 204. */
  answer: (keys: string[]) => Promise<boolean>;
  /** Read what the pane shows, for mirroring a blocking prompt, with the
   *  statusLine rows under its input box (`status`: null or absent when the
   *  foot could not be read, or the server predates the field). */
  pane: () => Promise<PaneReading | null>;
  /** The words typed on Claude's input line and not yet sent. */
  paneDraft: () => Promise<string | null>;
  /** Type free text into the pane WITHOUT submitting it — how the "Other"
   *  option of an AskUserQuestion is answered. Returns true on 204. */
  answerText: (text: string) => Promise<boolean>;
  /** Put ONE request to a blocking AskUserQuestion and read back what the pane
   *  shows afterwards. Null only when the call failed; a refusal is a normal
   *  reply carrying the current reading. */
  answerOne: (req: AnswerRequest) => Promise<AnswerResponse | null>;
  /** Find text anywhere in the session. The server searches the whole
   *  transcript, not the window held here. */
  search: (q: string) => Promise<SearchHit[]>;
  /** The session's own slash commands, beyond the built-ins the page ships. */
  commands: () => Promise<Catalogue>;
  /** Prompts sent from here that the transcript has not shown yet. */
  pendingPrompts: () => PendingPrompt[];
  /** True until the opening window has arrived — "not yet", not "nothing". */
  opening: () => boolean;
  /** One tool result in full, after the wire capped it. */
  fullResult: (toolId: string) => Promise<string | null>;
  /** Take one step further back through the transcript. Returns how many
   *  events arrived — 0 means the start of the session has been reached. */
  loadEarlier: (bytes?: number) => Promise<number>;
  /** False once paging has reached the start of the session. */
  hasEarlier: Accessor<boolean>;
  /** The session state frame: what a small backfill cannot carry (mode, the
   *  newest /context reading, the queue, prompt history). Null until it lands. */
  state: Accessor<SessionState | null>;
  /**
   * The session's agents and workflow runs, from the newest `agents` frame,
   * with how far the server's clock is ahead of this device's. Null until the
   * first frame, and for good against a server that predates the event, which
   * is how the panel stays away on an older deploy.
   */
  agents: Accessor<AgentSnapshot | null>;
  /**
   * The reply Claude is writing right now, from the mod's `delta` frames
   * (store/stream.ts). Published once per frame, in the same write as the
   * stored event that supersedes a block, and emptied whenever the stream is
   * lost: deltas are never replayed, so a gap could not be filled.
   */
  stream: Accessor<StreamState>;
  /**
   * The session started before the lobby's mod, so there is no event stream
   * for it yet (the `nomod` frame). Cleared by the `ready` that follows once
   * the mod connects.
   */
  noMod: Accessor<boolean>;
  /** The `nomod` frame said Claude is not running in this session at all. */
  claudeExited: Accessor<boolean>;
  /**
   * Claude is starting and has not reached the lobby yet (the `starting`
   * frame). Cleared by the `ready` once its mod connects, or by a `nomod`.
   */
  starting: Accessor<boolean>;
  /** What the stream has delivered so far, by frame, for the blank telemetry. */
  frames: () => FrameCounts;
  /** The last two heartbeat heads and when the newest arrived (telemetry/stale.ts). */
  head: Accessor<HeadInfo | null>;
  /** The newest event id held: what a reconnect resumes from. */
  cursor: () => number;
  /**
   * Close the stream because nobody is reading this session, keeping every
   * event, cursor and pending prompt held.
   *
   * Reversible, which is the whole difference from `close()`: the SSE client
   * keeps its own cursor across this, so `unpark()` asks for the gap above the
   * newest event held rather than for the window again. A no-op on a stream
   * `start()` has never opened — a terminal-only session has nothing to park,
   * and conjuring a connection in order to close it would cost exactly what
   * this exists to save.
   */
  park: () => void;
  /** Reopen a parked stream. A no-op unless `park()` closed one. */
  unpark: () => void;
  /**
   * True while `park()` has the stream closed. The drill-in's own stream, an
   * agent's transcript read beside this one, follows it, so the two park
   * together on the one decision SessionView makes.
   */
  parked: Accessor<boolean>;
  /**
   * True from the moment a parked stream is asked to reopen until it has
   * answered, and false at every other time — including before anything has
   * ever been parked.
   *
   * What is held is then as old as the park, so anything derived from it that
   * means "nothing has happened" is a guess rather than an answer. The [Text]
   * segment's activity dot is the one that matters (SessionView), and this is
   * what stops it claiming a quiet timeline it has not checked.
   */
  catchingUp: Accessor<boolean>;
  /**
   * Whether the reader is parked at the bottom of the transcript.
   *
   * The window below only slides while they are, so this is what keeps history
   * somebody scrolled up to read from being dropped underneath them. The
   * timeline is what knows; the store starts assuming yes, because a freshly
   * opened transcript is at its newest end.
   */
  setPinnedToBottom: (pinned: boolean) => void;
  /**
   * Where the store currently believes the reader is.
   *
   * Exposed because the store also moves it ITSELF: `loadEarlier` unpins, so
   * that a window just paged in is not trimmed straight back out before the
   * timeline has had a chance to report the scroll. A view that kept its own
   * copy of what it last published then went stale against that, and — since it
   * only reports CHANGES — could never say `true` again. The store is the one
   * answer; read it rather than remembering it.
   */
  pinned: Accessor<boolean>;
  close: () => void;
}

/**
 * How big a step back is, in bytes, as a reader keeps going.
 *
 * One glance upward is cheap; somebody genuinely reading backwards stops paying
 * a round trip per screen. The ladder resets when they stop, so the cost of
 * looking is always the first rung. The server clamps the top of it
 * independently (session-events MaxResponseBytes).
 */
export const EARLIER_STEPS_BYTES = [40_000, 80_000, 160_000, 400_000];

/** What a jump to a search hit asks for: it already knows it is reaching far. */
export const JUMP_STEP_BYTES = 400_000;

/**
 * Where the newest `turns` turns begin in an id-ordered event list, or 0 when
 * there are not that many to begin with.
 *
 * The turn boundaries are `components/timeline.logic.ts`'s, deliberately: the
 * window the reader sees is derived from these same events, so counting turns a
 * different way here would drop rows the timeline was still grouping together.
 * A transcript carrying no `turnId` — which is every transcript today — has its
 * turns synthesized at user messages, so a long run of assistant output with no
 * prompt in it is one turn and stays whole however long it runs.
 */
export function windowStart(events: readonly Event[], turns: number): number {
  if (turns <= 0 || events.length === 0) return 0;
  const starts: number[] = [];
  const seenKeys = new Set<string>();
  let current: string | null = null;
  let synthetic = 0;
  for (let i = 0; i < events.length; i++) {
    const e = events[i]!;
    let key: string;
    if (e.turnId) {
      key = e.turnId;
    } else if (e.kind === "user" || current === null) {
      synthetic += 1;
      key = `s${synthetic}`;
    } else {
      key = current;
    }
    current = key;
    // First appearance only. An id that comes back after another turn has
    // started rejoins the turn it named, exactly as groupTurns has it, rather
    // than opening a second one.
    if (seenKeys.has(key)) continue;
    seenKeys.add(key);
    starts.push(i);
  }
  if (starts.length <= turns) return 0;
  return starts[starts.length - turns]!;
}

/**
 * Merge two id-ordered event lists into one, dropping ids already present.
 *
 * Backfill arrives newest-first and below what is held; live events arrive
 * above it; a split turn's prompt arrives from below the cursor and can repeat
 * on the next step. One ordered merge covers all three without the caller
 * having to know which case it is in.
 */
export function mergeById(held: Event[], arrived: Event[]): Event[] {
  if (arrived.length === 0) return held;
  const out: Event[] = [];
  let i = 0;
  let j = 0;
  while (i < held.length || j < arrived.length) {
    const a = held[i];
    const b = arrived[j];
    if (a && (!b || a.id <= b.id)) {
      if (b && b.id === a.id) j++; // already held
      out.push(a);
      i++;
    } else if (b) {
      out.push(b);
      j++;
    }
  }
  return out;
}

/**
 * The prompt guard's reason, when this is its refusal: 409 with `{"applied":
 * false, "reason": "plan-open"}`, "permission-open" for a tool permission
 * prompt, "question-open" for a question, "menu-open" for a codex menu,
 * "trust-open" for Claude's folder-trust dialog, or "dialog-open" for a dialog
 * drawn as the prompt went (session-events refusal.go). "" for a 409 with any other body, JSON or
 * not, and for a body that fails to read.
 */
/**
 * How many times an `awaitReady` send is tried while the server answers 503.
 * Each try is held up to 4 s (session-events PromptReadyWait), so three cover
 * a `claude --resume` of a large transcript on a loaded box (3.1 s measured on
 * a quiet one) with room to spare.
 */
const READY_TRIES = 3;

/**
 * The largest prompt body sent as a keepalive request. The Fetch spec caps
 * what keepalive requests in flight may carry at 64 KiB together; this leaves
 * room for another one, a telemetry beacon, say.
 */
const KEEPALIVE_MAX_BYTES = 60_000;

/**
 * How far behind this device's clock a record's time may read and still be the
 * record of a prompt sent from here. Only used once the stream has started over
 * and event ids no longer compare; the record is stamped by the server, and a
 * phone's clock can be seconds out.
 */
const UNANSWERED_CLOCK_SLACK_MS = 60_000;

/** A prompt whose request got no answer (lib/unanswered.ts). */
interface Unanswered {
  text: string;
  /** The newest event id when it was sent, or null once ids no longer compare. */
  afterId: number | null;
  sentAt: number;
  land: () => void;
}

async function promptRefusal(res: Response): Promise<string> {
  if (res.status !== 409) return "";
  try {
    const body: unknown = await res.json();
    return typeof body === "object" &&
      body !== null &&
      "reason" in body &&
      typeof body.reason === "string"
      ? body.reason
      : "";
  } catch {
    return "";
  }
}

/** Toast severity forwarded to the app (subset of the toast ToastKind). */
export type NotifyKind = "info" | "error" | "warning" | "success";

export interface SessionStoreOptions {
  /** surface a control-channel error to the app's toast stack. Omitted in
   *  tests; when present, failures ALSO toast but still never throw (the read
   *  path stays intact). */
  notify?: (message: string, kind: NotifyKind) => void;
  /** connect the stream at construction (default true). `false` hands the first
   *  connect to `start()`, for a caller that knows whether the transcript is
   *  being LOOKED at: v1 opens a session on the Terminal view, so constructing
   *  the store is no longer evidence that anyone wants the stream. Same shape as
   *  the lobby store's `autoStart`. */
  autoStart?: boolean;
  /** injected in tests; defaults to the tab's shared IndexedDB-backed cache. */
  cache?: TranscriptCache;
  /** The account that owns the session, when it is not yours: a guest's
   *  view (ADR-0043). Every request then names it, and session-events runs
   *  it as that owner. Undefined for your own session. */
  owner?: string;
}

/**
 * Wires the resumable SSE client into a Solid store. Events arrive already
 * ordered + deduped by the client (server replays from the Last-Event-ID
 * cursor), so we simply append. Control writes POST to session-events'
 * /prompt/<session> (body {text}) and /cancel/<session>; failures never break
 * the read path (the transcript still tails), but they surface as an error
 * toast via `notify` so a dropped prompt/cancel/permission isn't silent.
 *
 * The stream itself is opened at construction by default, or by `start()` when
 * built with `autoStart: false` — one connect either way, never a reconnect on
 * top of a live one, and `close()` is final.
 */
let sharedCache: TranscriptCache | null = null;
/** The tab's transcript cache. One IndexedDB handle for every session store. */
function defaultTranscriptCache(): TranscriptCache {
  if (!sharedCache) sharedCache = createTranscriptCache(sharedIndexedDbBackend());
  return sharedCache;
}

/** A reply's list of prompt texts, or undefined when it is not one. */
function textsOf(v: unknown): string[] | undefined {
  return Array.isArray(v) && v.every((t) => typeof t === "string") ? v : undefined;
}

export function createSessionStore(
  name: string | Accessor<string>,
  opts: SessionStoreOptions = {},
): SessionStore {
  /**
   * The session's name NOW, read at each request rather than once. A view
   * outlives its session's rename (store/keepalive.ts `keyOf`), which lands
   * seconds after a create; a stream already open keeps going, and the next
   * connect, prompt or cancel addresses the session by the name it has.
   */
  const session: Accessor<string> = typeof name === "function" ? name : () => name;
  const owner = opts.owner || undefined;
  /** A session-events URL for this session, naming its owner for a guest. */
  const own = (url: string): string => withOwner(url, owner);
  /** The transcript cache's key. A guest's copy of someone else's session must
   *  not share a slot with a session of their own that has the same name. */
  const cacheKey = (): string => (owner ? `${owner}/${session()}` : session());
  const [events, setEvents] = createStore<Event[]>([]);
  const [status, setStatus] = createSignal<SseStatus>("connecting");
  // A fresh open backfills a bounded number of BYTES (session-events
  // OpenBackfillBytes), so there is usually history behind it. Assumed present
  // until the server's cursor says otherwise.
  const [hasEarlier, setHasEarlier] = createSignal(true);
  const [sessionState, setSessionState] = createSignal<SessionState | null>(null);
  const [agents, setAgents] = createSignal<AgentSnapshot | null>(null);
  const [stream, setStream] = createSignal<StreamState>(NO_STREAM);
  /**
   * The stream as the deltas and events received so far leave it, ahead of
   * what is published. Folded in arrival order as each one comes in, and
   * published by the frame's flush, in the same batch as the events, so a
   * stored reply and the streamed one it replaces trade places in one write.
   */
  let streamWork: StreamState = NO_STREAM;
  const [noMod, setNoMod] = createSignal(false);
  const [claudeExited, setClaudeExited] = createSignal(false);
  const [starting, setStarting] = createSignal(false);
  const [head, setHead] = createSignal<HeadInfo | null>(null);
  /**
   * Where the next step back begins.
   *
   * The server's, not `events[0].id`. A split turn's prompt rides along from
   * BELOW the cursor, so the oldest event held is not where the next step
   * starts — paging from it would skip everything in between, permanently.
   */
  let cursor = 0;
  /**
   * The oldest id still held after the window last slid, or 0 while nothing has
   * been dropped.
   *
   * It floors the cursor. A `ready` frame names where the SERVER's window
   * began, which is below turns this device has since let go of, and taking its
   * lower number would make those turns unreachable: the next step back would
   * fetch from beneath them and the gap would never close.
   */
  let droppedBelow = 0;
  /**
   * Is the reader parked at the bottom of the transcript?
   *
   * Starts true because a freshly opened transcript is at its newest end, and
   * the timeline reports it from there (`setPinnedToBottom`).
   */
  const [pinned, setPinned] = createSignal(true);
  /**
   * Is a parked stream on its way back, with nothing heard from it yet?
   *
   * Declared up here with the other reactive state because the client's own
   * callbacks below are what clear it: the `ready` frame that ends the resume,
   * and the two statuses that mean no `ready` is ever coming.
   */
  const [catchingUp, setCatchingUp] = createSignal(false);
  /** Which log the held ids belong to (the server's ready.epoch), and the cache
   *  that stores the transcript against it. */
  let cachedEpoch = "";
  /** How many events this open started with, from disk. The other half of the
   *  measurement is what the server sent anyway. */
  let seededFromCache = 0;
  /**
   * How many events the sliding window has shed since this open.
   *
   * `text.open`'s "fetched" is what crossed the wire, and the trim below runs
   * inside the same `ready` handler that reports it — so without this the
   * measurement would count what survived the trim instead, and a cached open
   * of a long session would report having fetched nothing at all.
   */
  let shed = 0;
  let openReported = false;
  const cache = opts.cache ?? defaultTranscriptCache();
  /** How far up the step ladder a run of paging has climbed. */
  let step = 0;
  /** Every id held, so a repeat costs a lookup rather than a scan. */
  const seen = new Set<number>();
  /** The events in `list` not already held, claiming them as it goes — so a
   *  repeat WITHIN one batch is caught too, not just one across batches. */
  const takeFresh = (list: Event[]): Event[] => {
    const out: Event[] = [];
    for (const e of list) {
      if (seen.has(e.id)) continue;
      seen.add(e.id);
      out.push(e);
    }
    return out;
  };

  /**
   * Arriving events are COALESCED into one store write per frame.
   *
   * Appending each event on its own made opening a session quadratic: every
   * append re-ran the transcript→rows derivation over the whole array, plus the
   * memos beside it (pending permissions, working state, prompt history, queued
   * prompts, current mode). Measured on a real 1,383-event window: deriving
   * once costs 10 ms, and deriving once per event costs 2,644 ms — 263x, and the
   * bulk of it lands during the replay burst, when hundreds of events arrive in
   * a single network chunk.
   *
   * A frame is the right grain. It collapses the burst into a couple of
   * derivations, and for live events it adds at most one frame of latency to a
   * transcript that is already a tail of a file being polled every 200 ms.
   */
  let pending: Event[] = [];
  /** History, arriving newest-first. Its own lane: it does NOT wait behind the
   *  opening hold, because painting it is what ends that hold. */
  let backfill: Event[] = [];
  let flushHandle = 0;
  const openedAt = Date.now();

  /**
   * When the first rows go on screen.
   *
   * Against a server that backfills in reverse this is the first frame that
   * arrives: history comes newest-first, so the first batch IS the last thing
   * that happened, and it lands at the bottom where it belongs and stays there.
   * Nothing is gained by waiting for the rest, and the wait is the whole
   * complaint.
   *
   * The hold survives for the other case — an older server, or a proxy that
   * drops named events — where the opening window arrives ASCENDING on the live
   * lane. Painting that as it arrives means deriving turns and folds from a
   * partial transcript and re-deriving them: measured opening a real session
   * (2026-08-18), with the row count flat at 14, the content went 2194px ->
   * 594px -> 851px as rows were torn down and rebuilt, and what sat mid-screen
   * changed four times inside a second. There, `ready` (or the timeout) is
   * still what releases it.
   */
  const [opening, setOpening] = createSignal(true);
  let holding = true;
  const OPEN_WINDOW_TIMEOUT_MS = 2500;
  let holdTimer: ReturnType<typeof setTimeout> | undefined = setTimeout(() => {
    holdTimer = undefined;
    release();
  }, OPEN_WINDOW_TIMEOUT_MS);

  /** Flip to painted, without driving a flush (the flush may be the caller). */
  const paint = (): void => {
    if (!holding) return;
    holding = false;
    setOpening(false);
    if (holdTimer) {
      clearTimeout(holdTimer);
      holdTimer = undefined;
    }
    // The number this whole design exists to move, and one nothing recorded
    // before: stream open to first row on screen.
    track("text.first_paint", {
      "tl.session": session(),
      "tl.ms": Date.now() - openedAt,
      "tl.count": events.length,
    });
  };

  const release = (): void => {
    if (!holding) return;
    paint();
    flush();
  };

  /**
   * Prompts sent from here that the transcript has not shown yet.
   *
   * Measured 2026-08-18 on a live session: the POST returns in ~23ms and the
   * tail delivers in ~50ms, but the CLI takes 620-680ms to write its own record
   * of a prompt (1.2s on a session's first turn), and unboundedly longer when
   * the prompt is QUEUED behind a running turn. Waiting for that record is why
   * a message sat invisible for most of a second after Send.
   *
   * So the prompt is shown the moment the send is accepted, and let go when the
   * transcript catches up. For a slash command that may be never — /help,
   * /context and /status are not recorded at all — which is why the two are let
   * go by different rules.
   */
  const [pendingPrompts, setPendingPrompts] = createSignal<PendingPrompt[]>([]);
  let pendingSeq = 0;

  /**
   * Prompts whose request got no answer, watched until the session shows it
   * has them (lib/unanswered.ts). Each was sent after event `afterId`, so an
   * older record of the same words does not count. A stream that starts over
   * (`reset`) leaves ids that no longer compare, and `afterId` goes null: the
   * record's own time decides then, against when the prompt went, with
   * UNANSWERED_CLOCK_SLACK_MS for this device's clock.
   */
  let unanswered: Unanswered[] = [];
  /** Whether `e` is the session's record of the prompt `u`. */
  const records = (e: Event, u: Omit<Unanswered, "land">): boolean => {
    if (e.kind !== "user" && !(e.kind === "meta" && e.meta === "command")) return false;
    if (!sameCommand(e.body ?? "", u.text)) return false;
    if (u.afterId !== null) return e.id > u.afterId;
    return (e.at ?? 0) >= u.sentAt - UNANSWERED_CLOCK_SLACK_MS;
  };
  /** Let the composer know which unanswered prompts the session has after all. */
  const landUnanswered = (has: (u: Unanswered) => boolean): void => {
    if (unanswered.length === 0) return;
    const landed = unanswered.filter(has);
    if (landed.length === 0) return;
    unanswered = unanswered.filter((u) => !landed.includes(u));
    for (const u of landed) u.land();
    opts.notify?.("Your message reached the session after all.", "info");
  };

  /**
   * Persist the transcript, off the render path.
   *
   * requestIdleCallback for the same reason the progressive mount uses it: the
   * opening burst is hundreds of events and the derivation behind it is the
   * expensive part of this view (measured 10 ms per derivation, 2,644 ms when
   * run per event). A cache write that competed with that would trade a fetch
   * the user cannot see for jank they can. Coalesced, so a burst writes once.
   */
  let cacheWriteHandle: ReturnType<typeof setTimeout> | number = 0;
  const scheduleCacheWrite = (): void => {
    if (cacheWriteHandle || closed) return;
    const run = (): void => {
      cacheWriteHandle = 0;
      if (closed || !cachedEpoch) return;
      // `events` is the store PROXY, and the cache unwraps it on the way to the
      // backend — IndexedDB cannot structured-clone a proxy, and between
      // 2026-08-28 and 2026-09-11 every write here threw DataCloneError into a
      // catch and stored nothing. The unwrap lives in transcript-cache.ts so
      // that it covers this call and every future one.
      void cache.save(cacheKey(), cachedEpoch, events, cursor);
    };
    const idle = (globalThis as { requestIdleCallback?: (cb: () => void, o?: object) => number })
      .requestIdleCallback;
    cacheWriteHandle = idle ? idle(run, { timeout: 2_000 }) : setTimeout(run, 500);
  };

  /**
   * Slide the window down to the newest TRANSCRIPT_WINDOW_TURNS turns.
   *
   * Three things go together here, and leaving any of them out breaks the
   * scroll-up that is supposed to bring the dropped turns back:
   *
   *   - the ids leave `seen` with their events. Dedup is by id, so an id held
   *     after its event has gone makes the refetch arrive and be discarded as
   *     "already held", and the reader is told there is nothing above.
   *   - the cursor moves up to the oldest event still held. Below it there is
   *     now a hole, and the next step back has to start at the near edge of it
   *     rather than at the server's, which is under the far edge.
   *   - `hasEarlier` goes back to true. It is false once paging has reached the
   *     start of the session, and a trim has just put history behind us again.
   *
   * Nothing happens while the opening window is still landing: it arrives
   * newest-first in several batches, so a trim mid-delivery would drop turns
   * that were about to be joined by older ones, and the `ready` frame that
   * names the cursor has not been read yet.
   */
  const trimWindow = (): void => {
    if (holding || !pinned()) return;
    const from = windowStart(events, TRANSCRIPT_WINDOW_TURNS);
    if (from <= 0) return;
    const kept = events.slice(from);
    for (let i = 0; i < from; i++) seen.delete(events[i]!.id);
    shed += from;
    droppedBelow = kept[0]!.id;
    cursor = droppedBelow;
    batch(() => {
      setEvents(kept);
      setHasEarlier(true);
    });
  };

  const flush = (): void => {
    flushHandle = 0;
    // History first, and never behind the hold: this batch is what ends it.
    if (backfill.length > 0) {
      const older = backfill.reverse(); // arrived newest-first
      backfill = [];
      const fresh = takeFresh(older);
      if (fresh.length > 0) setEvents((prev) => mergeById(prev, fresh));
      landUnanswered((u) => fresh.some((e) => records(e, u)));
      paint();
    }
    // Still waiting on the rest of an ASCENDING opening window: keep buffering.
    if (holding) return;
    const arrived = takeFresh(pending);
    pending = [];
    if (arrived.length > 0) {
      scheduleCacheWrite();
      landUnanswered((u) => arrived.some((e) => records(e, u)));
      // batch() so the derivation runs once for the whole group rather than once
      // per index write.
      batch(() => {
        publishStream();
        // Ordered merge rather than a bare append: with a reverse backfill in
        // flight, a live event and a history frame can land in the same batch.
        const newest = events.length > 0 ? events[events.length - 1]!.id : 0;
        if (arrived.every((e) => e.id > newest)) {
          for (const e of arrived) setEvents(events.length, e);
        } else {
          setEvents((prev) =>
            mergeById(
              prev,
              [...arrived].sort((a, b) => a.id - b.id),
            ),
          );
        }
        // The transcript caught up with something we were standing in for.
        // One record accounts for ONE prompt, oldest first: sending two in
        // quick succession queues them, and the first record must not clear the
        // second prompt as well.
        //
        // A command the CLI answered itself arrives as a `command` meta since
        // Claude Code 2.1.283, which writes /context as a system local_command
        // record rather than a user one. It speaks for a command only, by its
        // own text: it is no prompt, and says nothing about prose sent before.
        const spoken = arrived.filter(
          (e) => e.kind === "user" || (e.kind === "meta" && e.meta === "command"),
        );
        if (spoken.length > 0) {
          setPendingPrompts((cur) => {
            let left = cur;
            const drop = (i: number) => (left = left.filter((_, n) => n !== i));
            for (const e of spoken) {
              if (e.kind === "meta") {
                const ran = left.findIndex((p) => p.command && sameCommand(e.body ?? "", p.text));
                if (ran >= 0) drop(ran);
                continue;
              }
              // Either kind is let go when the transcript says the same thing.
              const said = left.findIndex((p) => sameCommand(e.body ?? "", p.text));
              if (said >= 0) {
                // Prose sent BEFORE the one just recorded, and still not
                // recorded itself, never reached Claude: the CLI records
                // prompts in the order it takes them. Kept, it sat at the end
                // of the timeline for good, held the status line on Working
                // and made a newer plan read "Plan not answered" (measured
                // 2026-09-27). A command is kept, for the reason below.
                left = left.filter(
                  (p, n) => n > said || (n < said && (p.command || p.sending || p.afterId >= e.id)),
                );
                continue;
              }
              // No text match. Prose is ALWAYS recorded, so a record made after
              // one was sent is that one — whatever the CLI did to the text on
              // the way in (it trims trailing whitespace). A command is not
              // released this way: it may never be recorded at all, and a later
              // prompt must not sweep away the only account of it. Nor is one
              // still in flight: it has not reached the pane, so a record
              // arriving now is somebody else's (typed in the terminal).
              const oldest = left.findIndex((p) => !p.command && !p.sending && p.afterId < e.id);
              if (oldest >= 0) drop(oldest);
            }
            return left;
          });
        }
      });
    }
    // A frame that carried only deltas.
    publishStream();
    // Outside the batch above, and run even when nothing arrived: the other
    // caller is the `ready` frame, whose own flush has no events in it and
    // whose byte-bounded opening window is routinely wider than 20 turns.
    trimWindow();
  };

  const publishStream = (): void => {
    if (untrack(stream) !== streamWork) setStream(streamWork);
  };

  /** Let go of the reply being streamed: the stream it came on is gone. */
  const dropStream = (): void => {
    streamWork = NO_STREAM;
    setStream(NO_STREAM);
  };

  const scheduleFlush = (): void => {
    if (flushHandle) return;
    flushHandle =
      typeof requestAnimationFrame === "function"
        ? requestAnimationFrame(flush)
        : (setTimeout(flush, 0) as unknown as number);
  };

  /**
   * Let go of the transcript held: it belongs to a log this session is no
   * longer reading.
   *
   * The client calls this when a stream comes back on a DIFFERENT log — a new
   * Claude in the same tmux window writes a new transcript, and its ids start
   * again at 1 (see SseClient.foreignLog). What is held is then a finished
   * conversation while the events about to arrive belong to another one, and
   * keeping both would interleave two sessions in one timeline. Keeping the
   * old one alone is what this defect looked like from the outside: a
   * transcript frozen mid-conversation, with an answer card still docked over a
   * question that had been answered in the terminal minutes before.
   *
   * The opening hold is re-armed with it, so the view waits for the new window
   * the way it waits for the first one rather than flashing an empty transcript.
   */
  const reset = (): void => {
    // The server named a different log, or its head is behind our cursor: what
    // is stored describes a transcript that no longer exists, so it goes too.
    // Keeping it would mean seeding the same wrong ids on the next open.
    cachedEpoch = "";
    void cache.drop(cacheKey());
    pending = [];
    backfill = [];
    seen.clear();
    // Their ids belong to the stream that just ended: the record's time
    // decides from here (`records`).
    for (const u of unanswered) u.afterId = null;
    cursor = 0;
    step = 0;
    dropStream();
    setNoMod(false);
    setClaudeExited(false);
    setStarting(false);
    // Nothing has been dropped from a transcript that no longer exists, and the
    // new one opens at its newest end the way any first open does.
    droppedBelow = 0;
    setPinned(true);
    batch(() => {
      setEvents([]);
      setPendingPrompts([]);
      setSessionState(null);
      // A new transcript is a new session directory, so the agents held
      // belong to the conversation that ended. The new stream sends its own.
      setAgents(null);
      setHasEarlier(true);
    });
    holding = true;
    setOpening(true);
    if (holdTimer) clearTimeout(holdTimer);
    holdTimer = setTimeout(() => {
      holdTimer = undefined;
      release();
    }, OPEN_WINDOW_TIMEOUT_MS);
  };

  const client = new SseClient({
    session: session(),
    url: (_name, lastEventId, epoch) => own(eventsUrl(session(), lastEventId, epoch)),
    onReset: reset,
    onEvent: (e: Event) => {
      streamWork = afterEvent(streamWork, e);
      pending.push(e);
      scheduleFlush();
    },
    onDelta: (d) => {
      streamWork = applyDelta(streamWork, d);
      scheduleFlush();
    },
    // No history is coming, so the opening hold is let go now rather than
    // after its timeout, and a resume has nothing more to catch up on.
    onNoMod: (n) => {
      setStarting(false);
      setClaudeExited(n.claude === "exited");
      setNoMod(true);
      setCatchingUp(false);
      release();
    },
    // The same for a Claude still starting: nothing is held back for a window
    // that only comes once its mod connects.
    onHead: (h: number) => setHead((p) => ({ head: h, prev: p?.head ?? 0, at: Date.now() })),
    onStarting: () => {
      setStarting(true);
      setCatchingUp(false);
      release();
    },
    onBackfill: (e: Event) => {
      backfill.push(e);
      scheduleFlush();
    },
    onState: (st: SessionState) => {
      setSessionState(st);
      // Queued behind a running turn, a prompt has no record until it runs.
      landUnanswered((u) => (st.queue ?? []).some((q) => sameCommand(q, u.text)));
    },
    // The ids held are this source's own from here on, and a copy stored
    // under the old epoch would resume against a rebuilt source that skips
    // part of the conversation (found live on 2026-09-27).
    onEpoch: (epoch: string) => {
      cachedEpoch = epoch;
      scheduleCacheWrite();
    },
    onAgents: (set) => setAgents(snapshotOf(set, Date.now())),
    onStatus: (s: SseStatus) => {
      // Neither of these will ever send a `ready`, and waiting on one would
      // leave the view saying "catching up" for good: `no-transcript` is a
      // session no Claude ever ran in, and `closed` is a stream that has been
      // stopped for the last time.
      if (s === "no-transcript" || s === "closed") setCatchingUp(false);
      // Deltas are live only: whatever streams while the connection is down is
      // lost, and appending after the gap would garble the reply. The stored
      // rows arrive on the replay instead.
      if (s !== "open") dropStream();
      setStatus(s);
    },
    onReady: (r: ReadyFrame) => {
      setCatchingUp(false);
      setNoMod(false);
      setClaudeExited(false);
      setStarting(false);
      dropStream();
      // A reverse open names where the next step back begins; a resume does
      // not, because the client's own cursor is the correct one and clobbering
      // it with a backfill cursor would strand the history already held.
      if (typeof r.cursor === "number") {
        // Never below what the window has already let go of: see droppedBelow.
        cursor = Math.max(r.cursor, droppedBelow);
        setHasEarlier(cursor > 0);
      }
      // Which log the ids in this stream belong to. Stored beside the events so
      // a later open can tell whether what it holds still describes this
      // transcript; without it the events are unusable and are not written.
      if (r.epoch) cachedEpoch = r.epoch;
      release();
      scheduleCacheWrite();
      // One record per open, once the server has said where the window ends:
      // what this device supplied against what still had to be fetched.
      if (!openReported) {
        openReported = true;
        track("text.open", {
          "tl.session": session(),
          "tl.cache": seededFromCache > 0 ? "hit" : "miss",
          "tl.cached": seededFromCache,
          "tl.fetched": Math.max(0, events.length + shed - seededFromCache),
        });
      }
    },
  });

  /**
   * Has the stream been opened, and has it been closed for good?
   *
   * `started` is a signal rather than a plain flag because the connection
   * status panel has to tell "this stream has not been asked to open" from
   * "this stream is trying and failing". Both were `connecting` from the
   * outside — the status signal's initial value — so a terminal-only session
   * reported its transcript as reconnecting forever, about a stream nobody had
   * asked for (ADR-0016).
   */
  const [started, setStarted] = createSignal(false);
  let closed = false;
  /** Is the stream closed because nobody is reading this session? A third
   *  state beside started and closed: asked for, and coming back. */
  const [parked, setParked] = createSignal(false);

  /**
   * Open the stream, resuming from what this device already holds.
   *
   * The cache read is awaited rather than raced: seeding after the window has
   * begun arriving would mean paying for the window anyway, which is the cost
   * this exists to remove. It is one IndexedDB read of one record, and it fails
   * soft — no cache, or a slow one, and this is exactly the open it always was.
   */
  const startWithCache = async (): Promise<void> => {
    const cached = await cache.read(cacheKey());
    if (closed) return;
    // A copy with no cursor cannot say where paging back starts, and the
    // oldest id held is no stand-in for it (CachedTranscript.cursor), so it
    // opens the ordinary way and is overwritten with one that can.
    if (cached && cached.events.length > 0 && typeof cached.cursor === "number") {
      cachedEpoch = cached.epoch;
      const fresh = takeFresh([...cached.events]);
      if (fresh.length > 0) {
        seededFromCache = fresh.length;
        // A resume's `ready` names no cursor: the stored one is where the next
        // step back begins.
        cursor = cached.cursor;
        batch(() => {
          setEvents(fresh);
          setHasEarlier(cursor > 0);
          setOpening(false);
        });
        holding = false;
      }
      client.resumeFrom(resumeCursor(cached.events), cached.epoch);
    }
    // The session went off screen while this read was in flight. Seeding still
    // stands — it is what makes the eventual connect a resume — but opening the
    // socket now would undo the park in the same breath as it was decided.
    // `unpark()` is what connects instead.
    if (parked()) return;
    client.start();
  };

  const start = (): void => {
    // Idempotent because the caller drives this from a Solid effect, which
    // re-runs for reasons that have nothing to do with this stream. `closed` is
    // the guard that carries weight: SseClient.start() clears the client's own
    // `stopped` flag, so an effect flushing after disposal would otherwise
    // re-open a stream the view that owned it no longer exists to read.
    if (started() || closed) return;
    setStarted(true);
    // With nothing stored there is nothing to wait for, and the stream opens
    // exactly as it always did — synchronously, in this tick.
    if (!cache.enabled) {
      client.start();
      return;
    }
    void startWithCache();
  };

  /**
   * Deliver what is buffered rather than dropping it: a stream that stops right
   * after a replay would otherwise show a timeline missing its tail. The frame
   * is cancelled first so the flush cannot run twice.
   */
  const flushNow = (): void => {
    if (flushHandle) {
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(flushHandle);
      clearTimeout(flushHandle);
      flushHandle = 0;
    }
    flush();
  };

  const close = (): void => {
    closed = true;
    flushNow();
    // Safe on a client that never opened anything: with no source, no timer and
    // no registered listeners, every teardown step inside is a no-op.
    client.close();
  };

  /**
   * Stop paying for a session nobody is looking at.
   *
   * The socket goes and everything else stays: the events, the cursor, the
   * pending prompts, the opening hold's answer. `SseClient.close()` removes its
   * listeners and closes the source properly, so this is a real close rather
   * than a pause — and `SseClient` keeps its own `lastEventId` through it,
   * which is what makes the way back a resume.
   *
   * Nothing to do before `start()`: a session showing only its terminal has no
   * transcript stream, and opening one here in order to close it would spend
   * exactly what parking exists to save.
   */
  const park = (): void => {
    // The flag is read untracked here and in `unpark`: SessionView calls them
    // from inside an effect, which must not start re-running on the write
    // just below.
    if (closed || untrack(parked) || !started()) return;
    setParked(true);
    flushNow();
    client.close();
    dropStream();
  };

  /**
   * Reopen a parked stream, from the newest event held.
   *
   * `SseClient.start()` clears its own `stopped` flag and connects on the
   * cursor it kept, so the server replays the gap rather than the window — the
   * same exchange a cached open makes, which is why this needs nothing the
   * resume path did not already have. The `ready` frame that answers is also
   * where `foreignLog` decides whether those ids still mean anything, so a
   * session whose Claude was replaced while nobody was reading it resyncs here
   * exactly as it would on any other reconnect.
   */
  const unpark = (): void => {
    if (closed || !untrack(parked)) return;
    setParked(false);
    setCatchingUp(true);
    client.start();
  };

  const setPinnedToBottom = (atBottom: boolean): void => {
    setPinned(atBottom);
    // Trim on the way back rather than waiting for the next event to drive one:
    // a session that has gone quiet would otherwise hold everything it piled up
    // while the reader was up in the history, which is exactly the session this
    // change is about.
    if (atBottom) trimWindow();
  };

  if (opts.autoStart !== false) start();
  onCleanup(close);

  /**
   * The Allow/Deny handler. It sends NOTHING, deliberately.
   *
   * 575d4f5 removed the web-mediated permission broker from session-events, so
   * the POST this used to make answered 404 from that day on, and the prod
   * ingress stopped routing the path entirely. Nothing emits a
   * permission_request either, so the panel cannot appear in the first place.
   * The entry point survives because re-enabling is a scoping decision rather
   * than a rewrite (PermissionPanel.tsx carries the reasoning); until then it
   * says so instead of spending a request on a route that cannot answer.
   */
  const resolvePermission = (_reqId: string, _decision: PermissionDecision): Promise<boolean> => {
    opts.notify?.("Permission prompts are answered in the terminal, not here", "error");
    return Promise.resolve(false);
  };

  /** Put up a prompt as sent from here, dimmed while `sending`; returns its id. */
  const showPending = (text: string): number => {
    pendingSeq += 1;
    const id = -pendingSeq;
    setPendingPrompts((cur) => [
      ...cur,
      {
        id,
        text: text.trim(),
        at: Date.now(),
        command: isSlashCommand(text),
        afterId: events.length > 0 ? (events[events.length - 1]?.id ?? 0) : 0,
        sending: true,
      },
    ]);
    return id;
  };
  const dropPending = (id: number): void => {
    setPendingPrompts((cur) => cur.filter((p) => p.id !== id));
  };

  const send = async (text: string, sendOpts?: SendOptions): Promise<boolean> => {
    const awaitReady = sendOpts?.awaitReady === true;
    const afterId = events.length > 0 ? (events[events.length - 1]?.id ?? 0) : 0;
    const sentAt = Date.now();
    // Shown before the POST rather than after it, so the message is on screen
    // the moment Send is pressed. Its own record may land before the response
    // does, which releases it as usual; the updates below then find nothing.
    const pending = showPending(text);
    try {
      const body = JSON.stringify({
        text,
        ...(awaitReady ? { awaitReady } : {}),
        ...(sendOpts?.box ? { box: sendOpts.box } : {}),
      });
      // A reload during a send (5-6 s while a suspended session wakes) cut
      // the request off, the composer put the words back for a prompt the
      // server delivered anyway, and Send was armed to send it twice
      // (deployed review round 2, 2026-09-28). The request is kept alive past
      // the unload so it can still land, and trackPrompt tells the composer
      // not to bring its words back (lib/leaving.ts). Browsers cap a keepalive
      // body at 64 KiB, so a bigger paste is not kept alive.
      const keepalive = new TextEncoder().encode(body).length <= KEEPALIVE_MAX_BYTES;
      const post = () =>
        trackPrompt(
          fetchWithDeadline(own(promptUrl(session())), {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body,
            ...(keepalive ? { keepalive: true } : {}),
          }),
        );
      let res = await post();
      // Each try is held server-side for up to PromptReadyWait (4 s), so the
      // tries need no gap of their own.
      for (let tried = 1; awaitReady && res.status === 503 && tried < READY_TRIES; tried++) {
        res = await post();
      }
      if (!res.ok) {
        // The one 409 left is the prompt guard (design doc contract 4): a
        // dialog is on the pane, where a paste and Enter would pick a menu row
        // (the plan approval, a tool permission prompt answering "Yes", a
        // question's highlighted option), so session-events refused it. The
        // text stays in the field, which the card docked in the composer's
        // place hides until the dialog is answered, and the reader is told
        // where to answer and that the words come back. The Quiet line copy
        // pointed at a message box and a Send the card has replaced (deployed
        // review round 1, 2026-09-28). The turn gate that also answered 409
        // was removed on 2026-08-15, so any other refusal (400 for an empty
        // body, 502 for a failed injection) means one thing to a reader: it
        // did not land.
        const refused = await promptRefusal(res);
        const onCard = "Answer it on the card, and your message comes back after.";
        if (refused === "plan-open") {
          opts.notify?.(`The plan approval is up. ${onCard}`, "warning");
        } else if (refused === "permission-open") {
          opts.notify?.(`Claude is asking to use a tool. ${onCard}`, "warning");
        } else if (refused === "question-open") {
          opts.notify?.(`Claude is asking a question. ${onCard}`, "warning");
        } else if (refused === "menu-open") {
          // A codex menu, which no card answers: the startup menu's
          // highlighted row is Cancel, and the Enter quit codex (deployed
          // review round 2, 2026-09-28).
          opts.notify?.(
            "The session is showing a menu. Answer it in the Terminal, then send again.",
            "warning",
          );
        } else if (refused === "trust-open") {
          opts.notify?.(TRUST_NOTICE, "warning");
        } else if (refused === "dialog-open") {
          // Claude drew a dialog as the prompt went, one the server's pane
          // readers could not name yet, and the prompt stopped short of it
          // (deployed review round 4, 2026-09-28). A card docks when it is
          // one the view knows.
          opts.notify?.(
            "Claude put up a prompt as your message went. Answer it, and send your message again.",
            "warning",
          );
        } else {
          opts.notify?.(`Couldn't send prompt (HTTP ${res.status})`, "error");
        }
      }
      if (res.ok) {
        setPendingPrompts((cur) =>
          cur.map((p) => (p.id === pending ? { ...p, sending: false } : p)),
        );
      } else {
        dropPending(pending);
      }
      return res.ok;
    } catch {
      // No answer is not a refusal: the request may have reached the server
      // and lost its response on the way back, which is what a phone's radio
      // does going offline (reported 2026-10-31). The words go back in the
      // field, and the composer takes them out again if the session shows it
      // has them. A record that already arrived settles it now.
      if (events.some((e) => records(e, { text, afterId, sentAt }))) return true;
      dropPending(pending);
      let land: () => void = () => {};
      const landed = new Promise<void>((r) => (land = r));
      unanswered.push({ text, afterId, sentAt, land });
      noteUnanswered(text, landed);
      opts.notify?.("Couldn't reach the session", "error");
      return false;
    }
  };

  const hold = (text: string): (() => void) => {
    const id = showPending(text);
    return () => dropPending(id);
  };

  const interrupt = async (
    restoreQueue?: readonly string[],
    returnPrompt?: string,
  ): Promise<StopResult> => {
    const nothing: StopResult = { restored: false, returned: false };
    const restoring = !!restoreQueue && restoreQueue.length > 0;
    const returning = !!returnPrompt && returnPrompt.trim() !== "";
    const body = {
      ...(restoring ? { restoreQueue } : {}),
      ...(returning ? { returnPrompt } : {}),
    };
    try {
      const res = await fetchWithDeadline(
        own(cancelUrl(session())),
        restoring || returning
          ? {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify(body),
            }
          : { method: "POST" },
      );
      if (!res.ok) {
        opts.notify?.(`Couldn't interrupt (HTTP ${res.status})`, "error");
        return nothing;
      }
      if (!restoring && !returning) return nothing;
      const reply = (await res.json().catch(() => null)) as {
        restored?: unknown;
        returned?: unknown;
      } | null;
      const out: StopResult = {
        restored: restoring && reply?.restored === true,
        returned: returning && reply?.returned === true,
      };
      const queue = textsOf((reply as { queue?: unknown } | null)?.queue);
      if (out.restored && queue) out.queue = queue;
      letGo([
        ...(out.restored ? (out.queue ?? restoreQueue ?? []) : []),
        ...(out.returned ? [returnPrompt ?? ""] : []),
      ]);
      return out;
    } catch {
      /* best-effort cancel */
      opts.notify?.("Couldn't interrupt the session", "error");
      return nothing;
    }
  };

  /** Drops the held copies of prompts that came back to the field. */
  const letGo = (texts: readonly string[]): void => {
    const back = new Set(texts.map((t) => t.trim()));
    if (back.size > 0)
      setPendingPrompts((cur) => cur.filter((p) => p.command || !back.has(p.text)));
  };

  const unqueue = async (): Promise<string[]> => {
    try {
      const res = await fetchWithDeadline(own(unqueueUrl(session())), { method: "POST" });
      if (!res.ok) return [];
      const reply = (await res.json().catch(() => null)) as {
        restored?: unknown;
        queue?: unknown;
      } | null;
      const queue = reply?.restored === true ? textsOf(reply.queue) : undefined;
      if (!queue) return [];
      letGo(queue);
      return queue;
    } catch {
      return [];
    }
  };

  /**
   * Takes one prompt out of what session-events holds behind the turn
   * (held.go cancelHeld) and lets go of its held copy here. When it could not,
   * a toast says why in the caller's words: Claude had it already
   * (`refused`), or the box did not answer (`failed`).
   */
  const takeHeld = async (
    text: string,
    say: { refused: string; failed: string },
  ): Promise<"taken" | "refused" | "failed"> => {
    try {
      const res = await fetchWithDeadline(own(cancelQueuedUrl(session())), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text }),
      });
      const reply = res.ok
        ? ((await res.json().catch(() => null)) as { restored?: unknown } | null)
        : null;
      if (reply?.restored === true) {
        letGo([text]);
        return "taken";
      }
      opts.notify?.(res.ok ? say.refused : say.failed, "error");
      return res.ok ? "refused" : "failed";
    } catch {
      opts.notify?.(say.failed, "error");
      return "failed";
    }
  };

  /**
   * Cancels one queued prompt, swiped away on its ghost in the Text view. It
   * never reached Claude, so it is gone.
   */
  const cancelQueued = async (text: string): Promise<boolean> =>
    (await takeHeld(text, {
      refused: "Claude already has that message, so it can't be cancelled",
      failed: "Couldn't cancel the message",
    })) === "taken";

  /**
   * The queued prompt open in this device's edit form (QueuedGhost). Every
   * edit but one still being taken out is stored, so a reload brings the form
   * back with what was typed, refused or not, and a reload mid-request leaves
   * no form for a message the server still holds.
   */
  const [editingQueued, setEditingQueuedSignal] = createSignal<OpenQueuedEdit | null>(
    untrack(() => {
      const saved = loadQueuedEdit(session());
      return saved ? { ...saved, status: saved.status ?? "ready" } : null;
    }),
  );
  const setEditingQueued = (edit: OpenQueuedEdit | null): void => {
    setEditingQueuedSignal(edit);
    // Not while it is being taken out: a reload then must not leave a form
    // for a message the server still holds.
    if (edit?.status === "taking") return;
    const kept = edit && { text: edit.text, draft: edit.draft };
    const status =
      edit?.status === "refused" || edit?.status === "failed" ? edit.status : undefined;
    saveQueuedEdit(untrack(session), kept && (status ? { ...kept, status } : kept));
  };

  /**
   * Takes a queued prompt out of the queue to edit it, as Up does in Claude
   * Code, so Claude cannot take it mid-edit. The form opens at once, before
   * the server answers, so the gesture that asked can focus it (iOS raises the
   * keyboard only then). Once the server lets go, the form holds the only copy
   * until it sends the words again or drops them. When it could not, the form
   * closes, unless something was typed: that stays, to be sent as a new
   * message or discarded.
   */
  const editQueuedStart = async (text: string): Promise<boolean> => {
    // One form at a time: a second would overwrite the first, and with it the
    // only copy of a message already off the queue.
    if (untrack(editingQueued)) {
      opts.notify?.("Finish the message you're editing first", "error");
      return false;
    }
    setEditingQueued({ text, draft: text, status: "taking" });
    const outcome = await takeHeld(text, {
      refused: "Claude already has that message, so it can't be edited",
      failed: "Couldn't edit the message",
    });
    const now = untrack(editingQueued);
    // The form was closed some other way meanwhile, or is another prompt's.
    if (!now || now.text !== text || now.status !== "taking") return outcome === "taken";
    if (outcome === "taken") setEditingQueued({ ...now, status: "ready" });
    else if (now.draft.trim() !== text.trim()) setEditingQueued({ ...now, status: outcome });
    else setEditingQueued(null);
    return outcome === "taken";
  };

  const setQueuedDraft = (draft: string): void => {
    const edit = untrack(editingQueued);
    if (edit) setEditingQueued({ ...edit, draft });
  };

  const endQueuedEdit = (): void => setEditingQueued(null);

  const answer = async (keys: string[]): Promise<boolean> => {
    try {
      const res = await fetchWithDeadline(own(keysUrl(session())), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ keys }),
      });
      if (!res.ok) opts.notify?.(`Couldn't answer (HTTP ${res.status})`, "error");
      return res.ok;
    } catch {
      opts.notify?.("Couldn't reach the session", "error");
      return false;
    }
  };

  // Free text for an "Other" answer. Separate from `send` because the pane is
  // showing a dialog, not a prompt: this types and stops, and the caller sends
  // the Enter itself once it has read the pane back and confirmed the text
  // landed in the field.
  const answerText = async (text: string): Promise<boolean> => {
    try {
      const res = await fetchWithDeadline(own(answerTextUrl(session())), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text }),
      });
      if (!res.ok) opts.notify?.(`Couldn't type the answer (HTTP ${res.status})`, "error");
      return res.ok;
    } catch {
      opts.notify?.("Couldn't reach the session", "error");
      return false;
    }
  };

  /**
   * One choice of a blocking AskUserQuestion, answered where the parser lives.
   *
   * The transport is `lib/answer-api`, which carries the same deadline and the
   * same null-on-failure convention as everything else here — it is a separate
   * module only because the wire types are shared with the card and mirror
   * `sessionio/answerapi.go`.
   *
   * No notify, deliberately, and it is the one call here that keeps that to
   * itself. A refusal comes back as a REPLY, carrying the reading of what is
   * actually on screen, and the card renders it; a toast saying "that did not
   * work" over a card that has just corrected itself is noise. The caller
   * raises the one case that is genuinely a failure, a null.
   */
  const answerOne = (req: AnswerRequest): Promise<AnswerResponse | null> =>
    sendAnswer(session(), req, owner);

  const search = async (q: string): Promise<SearchHit[]> => {
    try {
      const res = await fetchWithDeadline(own(searchUrl(session(), q)));
      if (!res.ok) return [];
      return ((await res.json()) as SearchHit[] | null) ?? [];
    } catch {
      opts.notify?.("Couldn't search this session", "error");
      return [];
    }
  };

  /**
   * The session's own slash commands. Fetched once per view rather than polled:
   * skills and commands are files on disk, and a session that gains one mid-turn
   * is rare enough that a reload is a fair price. An unreachable catalogue is
   * not an error — the composer still has the built-ins the page ships — but it
   * now comes back distinguishable from an empty one, so the menu can say which
   * it got (store/catalogue.ts carries the measurement).
   */
  const commands = (): Promise<Catalogue> =>
    readCatalogue(() => fetchWithDeadline(own(commandsUrl(session()))));

  const pane = async (): Promise<PaneReading | null> => {
    try {
      // `status=1` asks for the statusLine rows too (specs/004-text-view-footer):
      // the same one capture on the server, styled.
      const url = paneUrl(session());
      const res = await fetchWithDeadline(own(url + (url.includes("?") ? "&" : "?") + "status=1"));
      if (!res.ok) return null;
      const body = (await res.json()) as { pane: string; state: string; status?: unknown };
      const status =
        Array.isArray(body.status) && body.status.every((r): r is string => typeof r === "string")
          ? body.status
          : null;
      return { pane: body.pane, state: body.state, status };
    } catch {
      return null;
    }
  };

  /**
   * The words typed on Claude's input line and not yet sent, which the Text
   * view takes into its own box (lib/terminal-draft.ts). Null when the read
   * fails or the server predates the field.
   */
  const paneDraft = async (): Promise<string | null> => {
    try {
      const url = paneUrl(session());
      const res = await fetchWithDeadline(own(url + (url.includes("?") ? "&" : "?") + "draft=1"));
      if (!res.ok) return null;
      const body = (await res.json()) as { draft?: unknown };
      return typeof body.draft === "string" ? body.draft : null;
    } catch {
      return null;
    }
  };

  const fullResult = async (toolId: string): Promise<string | null> => {
    try {
      const res = await fetchWithDeadline(
        own(resultUrl(session(), toolId)),
        undefined,
        TRANSCRIPT_READ_TIMEOUT_MS,
      );
      if (!res.ok) {
        opts.notify?.("That output is no longer in the transcript", "warning");
        return null;
      }
      const body = (await res.json()) as { body?: string };
      return body.body ?? "";
    } catch {
      opts.notify?.("Couldn't load the full output", "error");
      return null;
    }
  };

  const loadEarlier = async (bytes?: number): Promise<number> => {
    // Reaching for history means the reader is not at the bottom: the timeline
    // only asks for this from the top of what is held, and a jump to a search
    // hit lands mid-transcript and unpins itself for the same reason. Saying so
    // here is what keeps the window from sliding what was just fetched straight
    // back out, without waiting for the timeline to report the scroll.
    setPinned(false);
    // Before the first `ready`, fall back to the oldest event held. It is the
    // right answer while nothing has split — and the only one available against
    // a server that does not send a cursor at all.
    const before = cursor > 0 ? cursor : (events[0]?.id ?? 0);
    if (before <= 1) {
      setHasEarlier(false);
      return 0;
    }
    const ask = bytes ?? EARLIER_STEPS_BYTES[Math.min(step, EARLIER_STEPS_BYTES.length - 1)]!;
    try {
      const res = await fetchWithDeadline(
        own(earlierUrl(session(), before, ask)),
        undefined,
        TRANSCRIPT_READ_TIMEOUT_MS,
      );
      if (!res.ok) return 0;
      const body = (await res.json()) as {
        events?: Event[];
        cursor?: number;
      } | null;
      const older = body?.events ?? [];
      if (typeof body?.cursor === "number") cursor = body.cursor;
      if (older.length === 0 || (body && body.cursor === 0)) setHasEarlier(false);
      if (older.length === 0) return 0;
      const fresh = takeFresh(older);
      if (fresh.length > 0) setEvents((prev) => mergeById(prev, fresh));
      // The stored copy keeps what paging brought in and where it reached, so a
      // reopen pages on from here rather than from the oldest id held.
      scheduleCacheWrite();
      // Only a step the reader drove climbs the ladder; a jump names its own
      // size and should not make the next glance upward expensive.
      if (bytes === undefined) step++;
      track("text.window_grew", {
        "tl.session": session(),
        "tl.count": fresh.length,
        "tl.bytes": ask,
        "tl.reason": bytes === undefined ? "scroll" : "jump",
      });
      return fresh.length;
    } catch {
      opts.notify?.("Couldn't load earlier turns", "error");
      return 0;
    }
  };

  return {
    owner,
    hold,
    events,
    status,
    start,
    started,
    resolvePermission,
    send,
    interrupt,
    unqueue,
    cancelQueued,
    editingQueued,
    editQueuedStart,
    setQueuedDraft,
    endQueuedEdit,
    answer,
    answerText,
    answerOne,
    search,
    pane,
    paneDraft,
    commands,
    pendingPrompts,
    opening,
    fullResult,
    loadEarlier,
    hasEarlier,
    state: sessionState,
    agents,
    stream,
    noMod,
    claudeExited,
    starting,
    frames: () => client.frames(),
    head,
    cursor: () => client.cursor,
    park,
    unpark,
    parked,
    catchingUp,
    setPinnedToBottom,
    pinned,
    close,
  };
}
