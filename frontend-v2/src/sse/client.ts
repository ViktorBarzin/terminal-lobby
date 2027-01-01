import {
  parseAgentSet,
  parseEvent,
  parseLive,
  type AgentSet,
  type Event,
  type ReadyFrame,
  type SessionState,
  type StreamDelta,
} from "../types/events";

import { gatedFetch, isSignInLost, whenSignedIn } from "../lib/signin";

export type { ReadyFrame, SessionState };

/**
 * The `nomod` frame: a Claude session that started before the lobby's mod
 * existed, so the server has no event stream for it yet (ADR-0036). It sends
 * this instead of history, keeps the stream open, and closes it once the mod
 * connects, which reconnects the client onto the ordinary exchange.
 */
export interface NoModFrame {
  /** When the server restarts the session onto the mod: "when-idle". */
  restart?: string;
  /** "exited": Claude ran in this session and is not running now, so no
   *  restart is coming. */
  claude?: string;
}

/**
 * The `starting` frame: Claude is running in the session, or about to be, and
 * has not reached the lobby yet (CONTEXT.md "Starting"). The server holds the
 * stream and ends it when the mod says hello, which reconnects the client onto
 * the ordinary exchange. If no hello comes within `waitS` a `nomod` frame
 * follows on the same stream.
 */
export interface StartingFrame {
  waitS?: number;
}

/** What one client's streams have delivered, by frame, since it was made. */
export interface FrameCounts {
  state: number;
  back: number;
  live: number;
  ready: number;
  nomod: number;
  starting: number;
  head: number;
  errors: number;
}

/**
 * Connection status.
 *
 * `no-transcript` is NOT a failure: session-events answers
 * `404 session not registered` for a tmux session no Claude ever ran in
 * (session-events/main.go), and Text mode is the default view for EVERY
 * session — so a plain shell lands on this state by design. It is terminal
 * until the session registers, which is why it is distinct from
 * `reconnecting`.
 */
export type SseStatus = "connecting" | "open" | "reconnecting" | "no-transcript" | "closed";

/** A named frame's JSON payload, or null when it is not an object at all. */
function parseJSON<T>(data: string): T | null {
  try {
    const v: unknown = JSON.parse(data);
    return v && typeof v === "object" ? (v as T) : null;
  } catch {
    return null;
  }
}

/** The status session-events returns when a session has no event stream. */
const NO_STREAM_STATUS = 404;

/** How long a classification probe may take before its answer stops mattering. */
const PROBE_TIMEOUT_MS = 5000;

/**
 * How long a stream may go silent before a wake signal stops trusting it.
 * session-events heartbeats every 20s (session-events/main.go `-heartbeat`), so
 * two missed beats is the natural window. Since 2026-10-03 the main stream's
 * heartbeat is a named `head` frame the browser does surface, but it feeds the
 * stale telemetry only and does not count as activity here (the held streams
 * for nomod and starting still send a `:` comment, which EventSource ignores).
 * Silence therefore does not prove a stream is dead, only that it is
 * UNVERIFIED, which is why this window gates a wake-triggered revalidation
 * rather than a standalone stall timer: an idle session is silent for hours and
 * must not be torn down for it.
 */
const DEFAULT_STALL_MS = 45000;

/**
 * Read the stream endpoint's HTTP status without consuming it. EventSource
 * hides the status behind an opaque `error` event, so this is the only way the
 * client can tell "there is nothing here" from "the connection dropped".
 * Returns null when the endpoint could not be reached at all (unknown → treat
 * as transient).
 *
 * The timeout is not a nicety: classifyFailure() awaits this with the source
 * already closed and no timer armed, so a request that never settles — the
 * signature of a half-open mobile network — stalls the client permanently.
 * Aborting turns that into a plain "unknown", which routes to the normal
 * reconnect ladder. The signal also bounds the body release below: aborting
 * errors the response stream, so a hung cancel() cannot outlive it either.
 */
export async function probeViaFetch(
  url: string,
  timeoutMs: number = PROBE_TIMEOUT_MS,
): Promise<number | null> {
  if (typeof fetch === "undefined") return null;
  try {
    const res = await gatedFetch(url, {
      credentials: "same-origin",
      cache: "no-store",
      headers: { Accept: "text/event-stream" },
      signal: AbortSignal.timeout(timeoutMs),
    });
    // A 200 here is a LIVE stream; cancelling releases it immediately so the
    // EventSource — not this probe — is what actually reads the events.
    try {
      await res.body?.cancel();
    } catch {
      /* already closed */
    }
    return res.status;
  } catch {
    return null;
  }
}

/** Minimal EventSource surface — abstracted so tests inject a fake. */
export interface EventSourceLike {
  onopen: ((ev: unknown) => void) | null;
  onerror: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: string; lastEventId?: string }) => void) | null;
  /** Named events. Optional so a stub that only speaks `onmessage` still
   *  satisfies this — the only named event is `ready`, and a stream that never
   *  sends it is handled by a timeout rather than by waiting forever. */
  addEventListener?: (type: string, fn: (ev: { data: string }) => void) => void;
  close(): void;
}

export interface SseClientOptions {
  session: string;
  /** builds the stream URL, carrying the resume cursor (see lib/config). */
  url: (session: string, lastEventId: number, epoch?: string) => string;
  onEvent: (e: Event) => void;
  /**
   * One frame of the opening backfill — history, newest first.
   *
   * A separate lane from `onEvent` because the two arrive in opposite
   * directions. The live lane dedups with `id <= cursor`, which is correct
   * while ids only ever rise; applied to a DESCENDING backfill it would drop
   * every frame after the first.
   */
  onBackfill?: (e: Event) => void;
  /** The session state frame, computed over the whole log (see SessionState). */
  onState?: (s: SessionState) => void;
  /**
   * The history held is not this session's any more — drop it.
   *
   * Called when the stream comes back on a log that is not the one this client
   * was reading (see `ready`), just before it re-opens from the start. Without
   * it the store would keep the previous conversation and paint the new one
   * underneath it.
   */
  onReset?: () => void;
  /**
   * The log's epoch moved while this client was reading it: the source
   * appended an event a replay of its transcript would not reproduce, so its
   * ids are its own from here on (session-events `epochFrame`). The ids held
   * are still this source's, so nothing is dropped; the new epoch is what any
   * copy of them must be stored against.
   */
  onEpoch?: (epoch: string) => void;
  onStatus?: (s: SseStatus) => void;
  /**
   * The opening window is complete — everything the server had when the stream
   * opened has been delivered, and what follows is live.
   *
   * A client cannot tell that from the events alone: they just stop for a
   * moment. Without it the transcript paints a partial window and rebuilds it
   * as the rest lands (see store/session.ts).
   */
  onReady?: (r: ReadyFrame) => void;
  /**
   * The session's agents and workflow runs, as a whole set (the named
   * `agents` frame): once on every open and resume, then again whenever the
   * set changes. Outside the id space, so it never moves the cursor, and a
   * server that predates it simply never calls this.
   */
  onAgents?: (a: AgentSet) => void;
  /**
   * Part of the reply Claude is still writing (a `delta` payload on the live
   * lane). Outside the id space: it never moves the cursor, and a reconnect
   * never replays it.
   */
  onDelta?: (d: StreamDelta) => void;
  /** Claude is starting and has not reached the lobby (the `starting` frame). */
  onStarting?: (s: StartingFrame) => void;
  /** The heartbeat: the newest event id the server holds (the `head` frame). */
  onHead?: (head: number) => void;
  /** The session has no mod connection yet (the `nomod` frame). */
  onNoMod?: (n: NoModFrame) => void;
  /** injectable for tests; defaults to the browser EventSource. */
  createSource?: (url: string) => EventSourceLike;
  /** reads the stream URL's HTTP status (null = unreachable). Injectable so
   *  tests and Node callers can supply the ingress' auth header. */
  probeStatus?: (url: string) => Promise<number | null>;
  setTimer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>;
  clearTimer?: (id: ReturnType<typeof setTimeout>) => void;
  random?: () => number;
  /** wall clock, injectable so tests can age a connection without waiting. */
  now?: () => number;
  baseDelayMs?: number;
  maxDelayMs?: number;
  /** how often to re-check a session whose stream does not exist yet, once
   *  the quick first re-checks have found nothing. */
  probeIntervalMs?: number;
  /** the first re-check after a 404, doubled on each miss up to
   *  probeIntervalMs. */
  firstProbeMs?: number;
  /** silence after which a wake signal stops trusting an open source. */
  stallTimeoutMs?: number;
}

/**
 * Resumable SSE client for a single session's event stream.
 *
 * - Resumes via the Last-Event-ID cursor (carried in the URL query, since we
 *   recreate the source on every reconnect — see lib/config.eventsUrl).
 * - Reconnects with exponential backoff + jitter; native EventSource auto-retry
 *   is disabled (we close on error and drive reconnection ourselves).
 * - Classifies a failure before reacting to it: a 404 means the session has no
 *   transcript to stream, so the ladder stops and the status says so instead of
 *   retrying a permanent condition forever. A slow re-probe keeps a session
 *   that registers LATER from being stranded.
 * - Instant retry when the tab becomes visible or the network comes back
 *   online — the two moments a mobile client most wants to catch up fast. Those
 *   are also the moments a socket most often died unannounced, so a source that
 *   has gone silent past the stall window is rebuilt rather than trusted.
 * - Dedups by id: the server replays from the cursor, so a resumed connection
 *   only surfaces events with id greater than the last one delivered.
 */
export class SseClient {
  private readonly o: Required<
    Omit<
      SseClientOptions,
      | "onStatus"
      | "createSource"
      | "onReady"
      | "onBackfill"
      | "onState"
      | "onReset"
      | "onEpoch"
      | "onAgents"
      | "onDelta"
      | "onNoMod"
      | "onStarting"
      | "onHead"
    >
  > &
    Pick<
      SseClientOptions,
      | "onStatus"
      | "createSource"
      | "onReady"
      | "onBackfill"
      | "onState"
      | "onReset"
      | "onEpoch"
      | "onAgents"
      | "onDelta"
      | "onNoMod"
      | "onStarting"
      | "onHead"
    >;
  private source: EventSourceLike | null = null;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private attempt = 0;
  /** 404s in a row since the stream last opened, which sets the re-probe. */
  private misses = 0;
  private lastEventId = 0;
  /** Which log the held ids belong to — the server's `ready.epoch`. */
  private epoch = "";
  /** when the live source last proved itself; only read while one exists. */
  private lastActivityAt = 0;
  private stopped = false;
  private status: SseStatus = "connecting";
  private readonly counts: FrameCounts = {
    state: 0,
    back: 0,
    live: 0,
    ready: 0,
    nomod: 0,
    starting: 0,
    head: 0,
    errors: 0,
  };
  private readonly onVisible = () => {
    if (typeof document !== "undefined" && document.visibilityState === "visible") {
      this.instantRetry();
    }
  };
  private readonly onOnline = () => this.instantRetry();

  constructor(opts: SseClientOptions) {
    this.o = {
      session: opts.session,
      url: opts.url,
      onEvent: opts.onEvent,
      onStatus: opts.onStatus,
      onReady: opts.onReady,
      onBackfill: opts.onBackfill,
      onState: opts.onState,
      onReset: opts.onReset,
      onEpoch: opts.onEpoch,
      onAgents: opts.onAgents,
      onDelta: opts.onDelta,
      onNoMod: opts.onNoMod,
      onStarting: opts.onStarting,
      onHead: opts.onHead,
      createSource: opts.createSource,
      probeStatus: opts.probeStatus ?? probeViaFetch,
      setTimer: opts.setTimer ?? ((fn, ms) => setTimeout(fn, ms)),
      clearTimer: opts.clearTimer ?? ((id) => clearTimeout(id)),
      random: opts.random ?? Math.random,
      now: opts.now ?? (() => Date.now()),
      baseDelayMs: opts.baseDelayMs ?? 500,
      maxDelayMs: opts.maxDelayMs ?? 15000,
      probeIntervalMs: opts.probeIntervalMs ?? 30000,
      firstProbeMs: opts.firstProbeMs ?? 1000,
      stallTimeoutMs: opts.stallTimeoutMs ?? DEFAULT_STALL_MS,
    };
  }

  /** The highest event id delivered so far (the resume cursor). */
  get cursor(): number {
    return this.lastEventId;
  }

  private setStatus(s: SseStatus): void {
    if (this.status === s) return;
    this.status = s;
    this.o.onStatus?.(s);
  }

  private defaultCreate(url: string): EventSourceLike {
    if (typeof EventSource === "undefined") {
      throw new Error("EventSource is not available in this environment");
    }
    return new EventSource(url) as unknown as EventSourceLike;
  }

  /** What this client's streams have delivered so far, by frame. */
  frames(): FrameCounts {
    return { ...this.counts };
  }

  /** Open the stream and start listening. Idempotent while a source is live. */
  connect(): void {
    if (this.stopped || this.source) return;
    // Signed out, every attempt would be one more 401 (lib/signin.ts): wait
    // for sign-in to come back, then connect. Duplicate waits are harmless,
    // since a second connect() finds the source already open.
    if (isSignInLost()) {
      this.setStatus("reconnecting");
      void whenSignedIn().then(() => this.connect());
      return;
    }
    this.setStatus(this.attempt === 0 ? "connecting" : "reconnecting");
    const create = this.o.createSource ?? this.defaultCreate.bind(this);
    const es = create(this.o.url(this.o.session, this.lastEventId, this.epoch));
    this.source = es;
    // A source that never opens is as stale as one that stopped delivering, so
    // the liveness clock starts at creation, not at onopen.
    this.markAlive();
    es.onopen = () => {
      this.attempt = 0;
      this.misses = 0;
      this.markAlive();
      this.setStatus("open");
    };
    es.onmessage = (ev) => {
      // Anything the socket delivered is proof of life — including a frame this
      // client then throws away, so record it before the parse and dedup gates.
      this.markAlive();
      this.counts.live++;
      const e = parseLive(ev.data);
      if (!e) return;
      // A delta carries no id (it is sent without an `id:` line), so it is
      // handed on before the dedup, which would drop every one of them.
      if (e.kind === "delta") {
        this.o.onDelta?.(e);
        return;
      }
      if (e.id <= this.lastEventId) return; // already delivered via replay
      this.lastEventId = e.id;
      this.o.onEvent(e);
    };
    // History, newest first. No `id:` on these frames — the browser would take
    // the OLDEST as Last-Event-ID — so the cursor is read off the payload, and
    // only ever raised: a reconnect must ask for the gap above the newest event
    // held, never replay from the bottom of the backfill.
    es.addEventListener?.("back", (ev) => {
      this.markAlive();
      this.counts.back++;
      const e = parseEvent(ev.data);
      if (!e) return;
      if (e.id > this.lastEventId) this.lastEventId = e.id;
      this.o.onBackfill?.(e);
    });
    es.addEventListener?.("state", (ev) => {
      this.markAlive();
      this.counts.state++;
      const s = parseJSON<SessionState>(ev.data);
      if (s) this.o.onState?.(s);
    });
    es.addEventListener?.("agents", (ev) => {
      this.markAlive();
      const a = parseAgentSet(ev.data);
      if (a) this.o.onAgents?.(a);
    });
    es.addEventListener?.("nomod", (ev) => {
      this.markAlive();
      this.counts.nomod++;
      this.o.onNoMod?.(parseJSON<NoModFrame>(ev.data) ?? {});
    });
    // Deliberately not markAlive: the stall window's behaviour is unchanged by
    // the heartbeat becoming visible, and this frame feeds telemetry only.
    es.addEventListener?.("head", (ev) => {
      this.counts.head++;
      const h = parseJSON<{ head?: unknown }>(ev.data)?.head;
      if (typeof h === "number") this.o.onHead?.(h);
    });
    es.addEventListener?.("starting", (ev) => {
      this.markAlive();
      this.counts.starting++;
      this.o.onStarting?.(parseJSON<StartingFrame>(ev.data) ?? {});
    });
    es.addEventListener?.("epoch", (ev) => {
      this.markAlive();
      const frame = parseJSON<{ epoch?: unknown }>(ev.data);
      if (!frame || typeof frame.epoch !== "string" || !frame.epoch) return;
      this.epoch = frame.epoch;
      this.o.onEpoch?.(frame.epoch);
    });
    es.addEventListener?.("ready", (ev) => {
      this.markAlive();
      this.counts.ready++;
      // A server on the older contract sends the last replayed id here, which
      // parses as a number rather than an object; either way the frame only
      // has to mean "the opening exchange is over".
      const frame = parseJSON<ReadyFrame>(ev.data) ?? {};
      if (this.foreignLog(frame)) {
        this.resync();
        return;
      }
      if (frame.epoch) this.epoch = frame.epoch;
      this.o.onReady?.(frame);
    });
    es.onerror = () => this.onError();
  }

  private markAlive(): void {
    this.lastActivityAt = this.o.now();
  }

  /**
   * Is the log that just opened a different one from the ids we hold?
   *
   * Ids are per-source. The same transcript replayed by a new process assigns
   * the same ids, which is why a deploy costs a reader nothing — but a NEW
   * transcript under the same session name (a new Claude in that tmux window, a
   * stamp corrected after the fact) starts again at 1. A client holding id
   * 5,000 then asks for the gap above 5,000 and is answered with nothing, which
   * on the wire is indistinguishable from being up to date. It sat there
   * showing the previous conversation for as long as the tab stayed open, and a
   * question card docked at that moment stayed docked over a dialog that had
   * been answered in the terminal minutes before.
   *
   * Two signals, and either is enough. The epoch names the transcript. The head
   * id covers the narrower case where the same log comes back SHORTER than the
   * cursor we hold — a restart does not replay the permission events that were
   * injected into the id space, so the ids can move down under us.
   *
   * A server that sends neither is one from before this contract: nothing is
   * claimed, and the client behaves exactly as it did.
   */
  private foreignLog(frame: ReadyFrame): boolean {
    if (this.lastEventId === 0) return false; // nothing held, nothing to lose
    if (frame.epoch && this.epoch && frame.epoch !== this.epoch) return true;
    return typeof frame.head === "number" && frame.head > 0 && frame.head < this.lastEventId;
  }

  /** Drop everything held and open the session again from the start. */
  private resync(): void {
    this.epoch = "";
    this.lastEventId = 0;
    this.closeSource();
    this.o.onReset?.();
    this.attempt = 0;
    this.clearTimer();
    this.connect();
  }

  private onError(): void {
    if (this.stopped) return;
    this.counts.errors++;
    this.closeSource();
    void this.classifyFailure();
  }

  /**
   * Ask the server what the failure MEANT before reacting to it. EventSource
   * reports every failure identically, so without this a permanent 404 ("this
   * session has no transcript") is indistinguishable from a dropped connection
   * and gets the same endless retry ladder.
   */
  private async classifyFailure(): Promise<void> {
    const status = await this.o.probeStatus(
      this.o.url(this.o.session, this.lastEventId, this.epoch),
    );
    // close() or an instantRetry may have overtaken the probe.
    if (this.stopped || this.source) return;
    if (status === NO_STREAM_STATUS) this.enterNoTranscript();
    else this.scheduleReconnect();
  }

  private scheduleReconnect(): void {
    this.attempt += 1;
    const backoff = Math.min(this.o.maxDelayMs, this.o.baseDelayMs * 2 ** (this.attempt - 1));
    // Full jitter in [backoff/2, backoff] avoids reconnection thundering herds.
    const delay = backoff / 2 + this.o.random() * (backoff / 2);
    this.setStatus("reconnecting");
    this.clearTimer();
    this.timer = this.o.setTimer(() => {
      this.timer = null;
      this.connect();
    }, delay);
  }

  /**
   * There is no stream for this session. Leave the retry ladder, report the
   * state honestly, and re-check — a session becomes registered the moment a
   * Claude starts in it (POST /hooks/session-start), and that must still be
   * picked up.
   *
   * The first re-check comes a second later and each miss doubles the wait up
   * to the slow interval. A session opened right after it started 404s for
   * the second or so before its hook registers it, and a first re-check 30s
   * out left the Text view on "No messages yet." for all of that (measured on
   * 0.83.3, 2026-09-29). A plain shell still settles to one probe per interval.
   */
  private enterNoTranscript(): void {
    this.attempt = 0; // the next real connect is a first attempt, not a retry
    this.setStatus("no-transcript");
    this.clearTimer();
    const wait = Math.min(this.o.probeIntervalMs, this.o.firstProbeMs * 2 ** this.misses);
    this.misses += 1;
    this.timer = this.o.setTimer(() => {
      this.timer = null;
      void this.reprobe();
    }, wait);
  }

  private async reprobe(): Promise<void> {
    if (this.stopped || this.source) return;
    const status = await this.o.probeStatus(
      this.o.url(this.o.session, this.lastEventId, this.epoch),
    );
    if (this.stopped || this.source) return;
    if (status === NO_STREAM_STATUS) this.enterNoTranscript();
    else this.connect(); // registered (or unknown) → back to the normal path
  }

  /**
   * Reconnect now, resetting backoff — used on tab-visible / network-online.
   *
   * Both triggers mark a moment a socket commonly died without the browser
   * noticing: a phone that slept, or a network that changed under an
   * established connection. Such a stream fires no error, so `this.source` is
   * still set and simply never delivers again — and bailing out on a live
   * source stranded the client on exactly that. A source silent past the stall
   * window is therefore dropped and rebuilt; one that just delivered is left
   * alone, since reconnecting mid-turn is a visible stall for no gain. Guessing
   * wrong is cheap: the reconnect resumes from the cursor and the id dedup
   * discards whatever the replay repeats.
   */
  instantRetry(): void {
    if (this.stopped) return;
    if (this.source) {
      const silentFor = this.o.now() - this.lastActivityAt;
      if (silentFor < this.o.stallTimeoutMs) return; // still delivering
      this.closeSource();
    }
    this.attempt = 0;
    this.clearTimer();
    this.connect();
  }

  /**
   * Resume from events a previous life already collected.
   *
   * The cursor alone would not be safe — ids only mean something within one log
   * — so the epoch comes with it, and `foreignLog` then does exactly what it
   * does for any other stale cursor: if the server names a different log, or its
   * head is behind us, everything held is dropped and the session opens from the
   * start. Ignored once a stream has delivered anything, so a reconnect cannot
   * be talked backwards.
   */
  resumeFrom(lastEventId: number, epoch: string): void {
    if (this.lastEventId !== 0) return;
    if (!Number.isFinite(lastEventId) || lastEventId <= 0 || !epoch) return;
    this.lastEventId = lastEventId;
    this.epoch = epoch;
  }

  /** Attach visibility/online instant-retry listeners. No-op off-browser. */
  start(): void {
    this.stopped = false;
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", this.onVisible);
    }
    if (typeof window !== "undefined") {
      window.addEventListener("online", this.onOnline);
    }
    this.connect();
  }

  /** Permanently stop: remove listeners, cancel timers, close the source. */
  close(): void {
    this.stopped = true;
    this.clearTimer();
    this.closeSource();
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", this.onVisible);
    }
    if (typeof window !== "undefined") {
      window.removeEventListener("online", this.onOnline);
    }
    this.setStatus("closed");
  }

  private clearTimer(): void {
    if (this.timer !== null) {
      this.o.clearTimer(this.timer);
      this.timer = null;
    }
  }

  private closeSource(): void {
    if (this.source) {
      this.source.onopen = null;
      this.source.onmessage = null;
      this.source.onerror = null;
      try {
        this.source.close();
      } catch {
        /* already closed */
      }
      this.source = null;
    }
  }
}
