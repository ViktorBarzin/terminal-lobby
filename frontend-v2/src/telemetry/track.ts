/**
 * Usage events from the lobby (docs/adr/0006-usage-telemetry.md).
 *
 * The page cannot write to the journal, so events are batched and POSTed to
 * tmux-api's /telemetry intake, which already authenticates the caller and
 * therefore owns attribution — the browser never says who it is. From there
 * they reach Loki via the journal promtail already ships.
 *
 * Two rules this module exists to keep:
 *
 *   1. Telemetry never breaks the app. Every failure path is swallowed, the
 *      buffer is bounded, and a dead intake costs one dropped batch.
 *   2. Nothing is recorded but WHICH feature ran. No prompt text, no file
 *      contents, no keystrokes — attribute values are ids, names and counts.
 *      One exception, and it is not here: a switch from the Text view to the
 *      Terminal keeps a copy of both screens through its own route, which
 *      never reaches Loki (telemetry/switchrecord.ts, ADR-0050).
 *
 * `TlEvent` mirrors the Go catalog in telemetry/events.go: the union makes a
 * typo a compile error here, and the server drops anything it does not know.
 * Add an event to BOTH, in the same commit.
 */

import { apiUrl } from "../lib/config";
import { BUILD_ID } from "../lib/config";
import { gatedFetch } from "../lib/signin";
import { visitorId, withVisitor } from "./analytics";
import { DEVICE_ATTR, deviceId, mirrorDeviceId } from "./device";

export type TlEvent =
  // app lifecycle
  | "app.loaded"
  | "app.reloaded"
  | "app.update_failed"
  | "app.error"
  // session lifecycle
  // Emitted when a create input OPENS, so the gap to session.created is the
  // window a speculative pre-warm has to work in. Without it there is no way
  // to tell whether starting Claude at that moment covers its ~2.4s boot or
  // only part of it, which is what decides whether the standing pool slot is
  // still worth its ~530MB.
  | "session.create_opened"
  // A New-session composer's first prompt, Send to Accepted on this clock:
  // tl.ms, tl.slot (warm | booting | stale | none | unknown), tl.hidden.
  // tmux-api counts it for the slow-first-prompt alert.
  | "prompt.accepted"
  | "session.created"
  | "session.selected"
  | "session.reopened"
  // A link named a session the first list did not have; the lobby went home
  // and said so. tl.kind own | foreign.
  | "session.link_missing"
  // A T3 thread did not open in the T3 pane (specs/002-t3-mode,
  // observe.t3-open-failures). tl.cause timeout | error, once per
  // attempt. tmux-api counts it as tl_t3_open_failures_total{user,cause}.
  | "t3.open_failed"
  | "session.attached"
  // Opening a transcript in Text mode: did this device already hold it, how
  // many events did it seed from, and how many did the server still send.
  // Without the pair, "the cache works" is a claim rather than a measurement.
  | "text.open"
  | "text.terminal_draft"
  | "text.answer_sent"
  | "text.answer_failed"
  | "session.detached"
  | "session.moved"
  | "session.killed"
  | "session.restored"
  // projects & layout
  | "project.created"
  | "project.renamed"
  | "project.deleted"
  | "project.dir_changed"
  | "project.member_added"
  | "project.member_removed"
  | "project.mode_changed"
  | "project.coown_changed"
  | "layout.reordered"
  | "layout.group_toggled"
  | "sidebar.toggled"
  // The text view's agent margin folded or opened (tl.to: collapsed | expanded).
  | "agents.rail_toggled"
  // The agent set holds running work the panel keeps hidden (agents.logic
  // panelPresent), once per set of running ids: tl.runs, tl.agents, tl.turn,
  // tl.owed, tl.quiet_ms (since the newest write). A seven-hour workflow run
  // went unseen on 2026-10-04 with nothing in the journal to say so.
  | "agents.panel_held"
  // sharing
  | "share.granted"
  | "share.revoked"
  // acting as another user (admin). tl.to is the target; the server emits its
  // own admin.actas at /whoami and at attach, which is the authoritative
  // record — these two are the CLIENT's view of when the switch was asked for.
  | "admin.actas"
  | "admin.actas.exit"
  // Text view load (the reverse-open design, 2026-08-28). first_paint is stream
  // open -> first row on screen, which nothing measured before: the change
  // exists to move it, and a number nobody can see is a change nobody can
  // verify. window_grew is one step back through history (tl.reason: scroll |
  // jump).
  | "text.first_paint"
  | "text.window_grew"
  // The Text view on screen for two seconds with no rows (CONTEXT.md "Blank",
  // telemetry/blank.ts), and when that ended (tl.why: rows | left | closed).
  | "text.blank"
  | "text.blank_ended"
  // The Text view on screen with rows but no longer receiving them: behind the
  // server's head or hearing no heartbeat (telemetry/stale.ts).
  | "text.stale"
  | "text.stale_ended"
  // A picture in the Text view opened full size (2026-09-24). tl.kind is file |
  // block and tl.source is bubble | prose | tool, never the path or the image.
  | "text.picture_opened"
  // navigation & keyboard
  | "palette.opened"
  | "palette.action"
  | "help.opened"
  // The session's view changed (store/viewmode.ts saveMode): tl.to is text |
  // terminal, tl.session the session. t3 also appears from 2026-10-12 until
  // the T3 view was retired (ADR-0046).
  | "view.switched"
  // watch mode (attach read-only): tl.to is "ro" or "rw"
  | "watch.switched"
  // images & transfers
  | "gallery.opened"
  | "gallery.image_opened"
  | "image.pasted"
  | "image.uploaded"
  | "image.dropped"
  | "image.shown"
  | "file.transferred"
  // files
  | "file.previewed"
  | "file.edit_opened"
  | "file.saved"
  // terminal surface
  | "terminal.copied"
  | "terminal.pasted"
  | "terminal.paste_failed"
  | "terminal.softkey"
  | "terminal.gesture"
  // A Terminal visit after a switch from the Text view, by key KIND counts
  // (telemetry/switchrecord.ts).
  | "terminal.visit"
  // settings
  | "settings.opened"
  | "prefs.changed"
  | "theme.changed"
  // notifications
  | "notify.opt_in"
  | "notify.push_subscribed"
  | "notify.push_unsubscribed"
  | "notify.shown"
  | "notify.clicked"
  // The iOS cold-launch chain. sw.js reports notify.stash_written itself (it
  // cannot reach this batcher), and the page reports what boot decided.
  | "notify.stash_read"
  // The tap, as sw.js saw it: tl.kind is acked | posted | opened | focused |
  // failed. The worker is the emitter, for the same reason as above; the name
  // lives here so the Go catalog and this union stay diffable (the parity check
  // in test/docs.truth.test.ts reads both).
  | "notify.tap"
  // Whether the app-icon count could be drawn at all (iOS may not expose the
  // Badging API inside a service worker).
  | "notify.badge_set"
  // the conversation
  | "claude.prompt_sent"
  | "claude.cancelled"
  // the session browser (design 2026-10-01): the panel opened (tl.kind = card
  // | bar, tl.to = the view), control taken, and handed back (tl.ms held).
  // Never a URL or anything from the page. Copy and paste carry tl.via (key |
  // button | page) and tl.outcome (copied | empty | refused | pasted), never
  // the text.
  | "browser.panel_open"
  | "browser.take_control"
  | "browser.hand_back"
  | "browser.copy"
  | "browser.paste";

/** Attribute values are scalars only — see the no-content rule above. */
export type TlAttrs = Record<string, string | number | boolean | null | undefined>;

/** Buffer ceiling. Feature-level events are sparse; this is a runaway guard. */
export const MAX_BUFFER = 200;

/** Default flush cadence: often enough to survive a crash, rare enough to batch. */
const DEFAULT_FLUSH_MS = 10_000;

interface QueuedEvent {
  name: TlEvent;
  attrs: TlAttrs;
}

export interface TrackerOptions {
  /** Sends one batch. Injected in tests; defaults to fetch against the intake. */
  post?: (batch: unknown) => Promise<void>;
  /** Page-unload transport. Defaults to navigator.sendBeacon. */
  beacon?: (url: string, body: string) => boolean;
  flushMs?: number;
  /** Off in tests that drive flushing by hand. */
  autoFlush?: boolean;
  /** This installation's id. Injected in tests so a batch is comparable; the
   *  default is the localStorage-backed one from ./device. */
  deviceId?: () => string;
  /** The page's Rybbit visitor id, read at each send. Injected in tests. */
  visitorId?: () => string | undefined;
}

export interface Tracker {
  track(name: TlEvent, attrs?: TlAttrs): void;
  flush(): Promise<void>;
  /** Best-effort synchronous flush for pagehide (uses sendBeacon). */
  flushSync(): void;
  dispose(): void;
}

const INTAKE = "/telemetry";
/** How long a telemetry POST may hang before it is abandoned. */
const TELEMETRY_TIMEOUT_MS = 8000;

export function createTracker(opts: TrackerOptions = {}): Tracker {
  const flushMs = opts.flushMs ?? DEFAULT_FLUSH_MS;
  const readDeviceId = opts.deviceId ?? deviceId;
  const readVisitorId = opts.visitorId ?? visitorId;
  const post =
    opts.post ??
    (async (batch: unknown) => {
      const url = apiUrl(INTAKE);
      await gatedFetch(
        url,
        withVisitor(url, {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(batch),
          // A beacon that never settles is a beacon that leaks: the batch is
          // already dropped from the buffer, so a hung POST holds a connection
          // (and, before it stopped being tracked, a sticky slow-request toast)
          // for as long as the tab lives. Nothing here is worth retrying, so the
          // deadline just lets it go.
          signal: AbortSignal.timeout(TELEMETRY_TIMEOUT_MS),
        }),
      );
    });
  const beacon =
    opts.beacon ??
    ((url: string, body: string): boolean => {
      if (typeof navigator === "undefined" || !navigator.sendBeacon) return false;
      return navigator.sendBeacon(url, new Blob([body], { type: "application/json" }));
    });

  let buffer: QueuedEvent[] = [];
  let disposed = false;
  let timer: ReturnType<typeof setInterval> | undefined;

  const batchOf = (events: QueuedEvent[]) => ({
    client: "lobby-v2",
    build: BUILD_ID,
    events,
  });

  function track(name: TlEvent, attrs: TlAttrs = {}): void {
    if (disposed) return;
    // Stamped here rather than at each call site, so an event added later
    // cannot forget it, and stamped LAST so a call site cannot overwrite the
    // dimension with something that is not this device. A reader that throws
    // costs the attribute and never the event: telemetry does not raise into
    // the app (rule 1 in the header).
    let device: string | undefined;
    try {
      device = readDeviceId();
    } catch {
      /* a browser that refuses every store; the event still goes */
    }
    buffer.push({
      name,
      attrs: device === undefined ? attrs : { ...attrs, [DEVICE_ATTR]: device },
    });
    // Keep the NEWEST events: during a storm the recent ones explain it.
    if (buffer.length > MAX_BUFFER) buffer = buffer.slice(-MAX_BUFFER);
  }

  async function flush(): Promise<void> {
    if (disposed || buffer.length === 0) return;
    const batch = batchOf(buffer);
    buffer = []; // drop-on-failure: never retry into an unbounded buffer
    try {
      await post(batch);
    } catch {
      /* telemetry is never worth surfacing */
    }
  }

  function flushSync(): void {
    if (disposed || buffer.length === 0) return;
    // sendBeacon cannot set the X-Visitor-Id header, so this batch names the
    // visitor in its body, which the intake reads when the header is absent.
    let visitor: string | undefined;
    try {
      visitor = readVisitorId();
    } catch {
      /* the batch still goes */
    }
    const body = JSON.stringify(visitor ? { ...batchOf(buffer), visitor } : batchOf(buffer));
    buffer = [];
    try {
      beacon(apiUrl(INTAKE), body);
    } catch {
      /* the tab is going away regardless */
    }
  }

  if (opts.autoFlush !== false) {
    timer = setInterval(() => void flush(), flushMs);
    if (typeof window !== "undefined") {
      // pagehide, not unload: it is the event that actually fires on iOS and
      // on bfcache navigations.
      window.addEventListener("pagehide", flushSync);
      document.addEventListener("visibilitychange", () => {
        if (document.visibilityState === "hidden") flushSync();
      });
    }
  }

  return {
    track,
    flush,
    flushSync,
    dispose() {
      disposed = true;
      if (timer) clearInterval(timer);
      if (typeof window !== "undefined") window.removeEventListener("pagehide", flushSync);
    },
  };
}

/**
 * The app-wide tracker. A module singleton because call sites are spread across
 * stores, components and keybindings, and threading one through all of them
 * would be noise — telemetry is not part of any component's contract.
 */
export const tracker: Tracker = createTracker();

// Hand the id to the service worker, which cannot read localStorage and is the
// only context awake when a notification is tapped on the cold path. Done here
// rather than at a boot call site because this module is imported by every
// surface that emits anything, so there is no order in which the mirror is
// missing while events are already flowing. Fire and forget: the write resolves
// on every path and nothing waits on it.
void mirrorDeviceId();

/** Shorthand used at call sites. */
export const track = (name: TlEvent, attrs?: TlAttrs): void => tracker.track(name, attrs);
