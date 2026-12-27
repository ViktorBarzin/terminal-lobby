import {
  createEffect,
  createMemo,
  createSignal,
  For,
  onCleanup,
  Show,
  untrack,
  useContext,
  type Accessor,
  type Component,
  type JSX,
} from "solid-js";
import { Portal } from "solid-js/web";
import { keyOf } from "../store/keepalive";
import {
  createSessionStore,
  JUMP_STEP_BYTES,
  OFF_SCREEN_PARK_MS,
  WINDOW_PARK_MS,
  type NotifyKind,
} from "../store/session";
import type { SseStatus } from "../sse/client";
import { gridCramped, type SessionGrid } from "../terminal/fit";
import { createViewMode, defaultMode, type ViewMode } from "../store/viewmode";
import { atListTarget } from "../lib/at-path";
import {
  createWatchMode,
  clearResolvedWatch,
  joinDriven,
  publishResolvedWatch,
} from "../store/watchmode";
import { pendingPermissions, deriveRows } from "./timeline.logic";
import { runMembers, sameRunMembers } from "./agents.logic";
import type { PermissionDecision } from "../types/events";
import { TextView } from "./TextView";
import { FilePreview } from "./FilePreview";
import { FindInSession } from "./FindInSession";
import { isLoaded, MAX_JUMP_STEPS } from "./find.logic";
import { createPreviewStore } from "../store/preview";
import { SoftKeys } from "./SoftKeys";
import { createCoarsePointer, createMobileFlip } from "../mobile/pointer";
import { createDismissableMenu, stopMenuActivationKey, stopMenuClick } from "./menu";
import { dismissOnPress } from "./overlay";
import { installImageClipboard, type TileBox } from "../clipboard/attach";
import { pasteIntoTerminal } from "../clipboard/paste-into-terminal";
import { ownWhile, TileFocusContext } from "../lib/ownwhile";
import {
  BrowserGlyph,
  CameraIcon,
  ClipboardIcon,
  DotsGlyph,
  TerminalGlyph,
  TextGlyph,
} from "./Icons";
import { headerSubtitle } from "./header.logic";
import { clampFontSize, type PrefsStore } from "../store/prefs";
import { stepTextSize } from "../mobile/textzoom";
import { listDir as fileList } from "../lib/file-api";
import { uploadAttachments } from "../clipboard/attach-files";
import type { ComposerSinks } from "./Composer";
import type { DraftAttachment } from "../store/drafts";
import { StatusDot } from "./StatusDot";
import { TerminalNative } from "./TerminalNative";
import { terminalFrameArgs } from "../lib/terminal-url";
import { listSessions, setSessionGrid } from "../lib/lobby-api";
import { refocusTerminal } from "../keybindings/refocus";
import { SESSION_CHANNELS, type Channel, type TerminalReport } from "../diagnostics/status";
import type {
  AttachAccess,
  BackgroundWork,
  ClaudeState,
  PiStamp,
  SessionTool,
} from "../types/lobby";
import { viewersLabel } from "./links.logic";
import { modelHarness, piLevels, type ModelState, type PiOffer } from "../lib/models";
import { setSessionModel } from "../lib/model-api";
import { setSessionMode } from "../lib/mode-api";
import { ensurePiModels, piModels } from "../lib/pi-models";
import { sendWaking } from "../store/wake-send";
import { BrowserPanel } from "./BrowserPanel";
import { panelLayout } from "./browser.logic";
import type { BrowserCardHost } from "./BrowserCard";
import type { BrowserState } from "../lib/browser-stream";
import { track } from "../telemetry/track";
import {
  createTerminalVisit,
  newRecordId,
  postSwitchRecord,
  readTimelineDom,
  textViewFacts,
  timelineAtBottom,
  visibleTimelineText,
  type TerminalVisit,
  type VisitEnd,
} from "../telemetry/switchrecord";
import { blankCause, watchBlank } from "../telemetry/blank";
import { watchStale } from "../telemetry/stale";
import { effectiveTier } from "../diagnostics/connection";
import { SessionOwnerProvider } from "../lib/session-owner";
import { createPresence, PresenceProvider } from "../store/presence";
import { othersPresent, presentLabel, sessionColors } from "./presence.logic";

/**
 * The per-session two-view surface (text + terminal), extracted from the old
 * top-level App so the lobby shell can mount ONE of these for the selected
 * session and remount it when the selection changes. Both views stay mounted
 * (CSS-hidden) so terminal state survives the Cmd/Ctrl-J toggle; the store's SSE
 * connection is opened the first time the Text view is shown (see the effect
 * below) and closed on unmount (createSessionStore onCleanup).
 */
export const SessionView: Component<{
  session: string;
  /** What the bar SHOWS for this session: its title when it has one, else its
   *  name. Passed in rather than looked up because this view is given a name,
   *  not a session — and it stays reactive, so a retitle repaints the bar
   *  without re-mounting the terminal. */
  label?: string;
  /** FALSE while an ancestor is display:none — the phone layout hides the whole
   *  session pane to give the list the screen. It folds into TerminalNative's
   *  `active`, so the terminal knows it is hidden and stops fitting: a fit
   *  measured against a 0x0 box would resize the REAL tmux window, and tmux
   *  sizes a window to its smallest attached client — every other client on
   *  that session would be dragged down with it. Defaults to visible. */
  visible?: boolean;
  /**
   * WHICH SESSIONS ARE ON SCREEN, as one value that changes when that set does
   * and at no other time. The shell's own stamp over the visible set
   * (App.tsx) — its content is never read here, only the fact that it moved.
   *
   * It is what makes every visible tile re-claim its Grid after a change to the
   * visible set: leaving a workspace, closing a tile, the window shrinking past
   * what the tree needs. A tile whose box also changed refits and claims on its
   * own; this is for the ones whose box did not, which a pinned tmux window
   * would otherwise never hear from again. See the effect beside `claimGrid`.
   *
   * Absent outside a workspace, where the session on screen is the only one
   * there is and nothing can change the set without changing this view's own
   * box.
   */
  visibleSet?: Accessor<unknown>;
  /**
   * TRUE while this mount is only a PRELOAD: a hover attached it, and nobody
   * has asked to see it yet (ADR-0026). It changes two things and nothing else
   * — the attach carries `pre` at arg5, and the transcript stream stays shut —
   * and it goes false when the click promotes this same mount into the session
   * on screen. Absent means an ordinary view, which is every other call site.
   */
  preloading?: () => boolean;
  /**
   * The preload's attach reported itself. `landed` means the socket is up and
   * the terminal drawn, which is what lets the slot survive the pointer
   * leaving; `failed` means it will not happen — the session died between the
   * poll and the dwell, and a `pre` attach never creates one — so the slot is
   * dropped rather than held for its TTL around a dead terminal.
   *
   * Only a preloading mount speaks. Fires unguarded by visibility, unlike
   * `status.onTerminalConn`: a preload is hidden by definition, so that guard
   * would silence exactly the mount this is for.
   */
  onPreload?: (state: "landed" | "failed") => void;
  /** Bar slots. On a phone the shell bar is folded into this one to buy back a
   *  40px row, so the shell's own controls are passed in rather than duplicated
   *  here. Both are empty on a desktop, where the shell bar carries them itself.
   *
   *  `leading` is a control (the round back button); `menuExtra` is
   *  `.tl-menu-item` rows for the header's "…" menu, because at 390px the
   *  header holds a back button, the title and one icon group and nothing
   *  more. Clicking anything in there closes the menu. */
  leading?: JSX.Element;
  menuExtra?: JSX.Element;
  /**
   * WHERE THE SESSION BAR IS DRAWN: the shell's own strip, outside every slot.
   *
   * THE BAR IS NOT PART OF A TILE, and cannot be. It is `flex: 0 0 auto` at
   * 41px of arithmetic (sidebar.css: 28px of controls, 6px of padding each
   * side, a 1px border) and 49px measured, so a bar drawn INSIDE the focused
   * slot is that height this tile's terminal does not get — and a tile IS the
   * size of its tmux window (`claimGrid`). Measured on 2026-09-12 in Chrome at
   * 1440x900, two tiles side by side: clicking from A to B grew A's terminal
   * host from 785px to 833px and shrank B's by the same 48px. Both
   * ResizeObservers fire, both debounced fits land, and one click sent three
   * grid POSTs across two sessions, moving one of them from 49 rows to 46 for
   * every device attached to it. Clicking a tile is not a resize, so it must
   * not be one.
   *
   * The design says where it goes instead: "session bar | one bar, showing the
   * focused tile's session. Its contents change as focus moves" — one bar, in
   * the SHELL. This is that shell strip, handed down as the element to portal
   * into, so the bar's markup stays here (it reads this view's mode, watch
   * state, picker, font controls and menus, none of which the shell holds)
   * while its BOX belongs to the shell column. A tile then has no bar at all
   * and its rectangle never changes with focus.
   *
   * ABSENT MEANS DRAW IT IN PLACE, which is this component standing alone: the
   * bar sits at the top of `.tl-session-view`, exactly where it has always sat.
   * That is what a `SessionView` rendered outside the shell gets, and it is
   * also the reason a lone session looks unchanged either way — with one slot
   * on screen, "the top of the view" and "the shell strip above the body" are
   * the same 41px in the same column.
   */
  barHost?: HTMLElement;
  /** real OS-user owner when this is a shared/foreign attach (else undefined). */
  owner?: string;
  /** The EFFECTIVE OS user (whoami.osUser — the act-as target in a lens). What
   *  decides whether an attachment path in a message is ours to fetch: the
   *  clipboard read-back routes resolve inside the CALLER's own store directory,
   *  so a path belonging to someone else stays plain text (design 2026-08-17
   *  decisions 7 and 12). */
  me?: () => string;
  /** TRUE while the app is CREATING this session (the poll has never seen it):
   *  the terminal attach is what brings its tmux into being, so it must not wait
   *  for the Terminal view the way an existing session's attach does. */
  creating?: boolean;
  /** the owning project's base directory, so a session born here starts in the
   *  project rather than in $HOME (the attach URL's arg3). */
  dir?: string;
  /**
   * TRUE while the idle sweep has this session's claude process killed: its
   * pane holds a dead shell behind frozen scrollback, and a prompt posted at
   * it would be accepted and lost.
   *
   * From the session list, like `driven` and `background` beside it. Absent on
   * every caller that has no list to read — the dock, the tests — which is the
   * same as saying the session is live, and is what every caller meant before
   * the sweep existed.
   */
  suspended?: () => boolean;
  /** Bring a suspended session back (tmux-api resume); false when it would
   *  not. A Send at a suspended session calls it (store/wake-send.ts). Absent
   *  on callers with no session list, where nothing is ever suspended. */
  resume?: () => Promise<boolean>;
  /** TRUE when someone is already DRIVING this session (a read-write client is
   *  attached). With no explicit Watch choice recorded, this view joins as a
   *  viewer — read ONCE when the view takes the session on, never after, since
   *  the count includes this client's own attach. */
  driven?: () => boolean;
  /** What this session still owes: background agents or workflows it launched
   *  that have not reported back. From the session list, because the transcript
   *  closes the turn when the main thread stops talking and cannot see them. */
  background?: () => BackgroundWork | undefined;
  /** The session's project name, from the session list; "" or absent for an
   *  ungrouped session. The header's subtitle starts with it. */
  project?: () => string | undefined;
  /** The session's hook-stamped state, from the session list (ADR-0001).
   *  Absent where there is no list, which offers no Stop in the Text view. */
  claudeState?: () => ClaudeState | undefined;
  /** The size of the session's tmux window — its Grid — from the session list,
   *  or null when nobody could say.
   *
   *  A WATCHING view draws at it: a watcher declines to claim the Grid (see
   *  `claimGrid` below), so the window keeps whatever its drivers gave it, and
   *  a terminal fitted to the tile instead leaves tmux drawing that smaller
   *  window into a corner with a border and a field of dots around it. Handed
   *  on to TerminalNative, where `fitTarget` (terminal/fit.ts) is the rule.
   *
   *  A DRIVING view watches it for disagreement, which is the other half of
   *  the same number: a device that has had the window claimed out from under
   *  it is the one device that cannot feel it, because nothing of its own
   *  changed. See the re-claim effect below `reclaimGrid`. */
  grid?: () => SessionGrid | null;
  /** The user this tab is acting as ("" = an ordinary tab). A lens comes up
   *  WATCHING every session it opens, and the controls that type into the pty
   *  are inert with it — until you take control, which re-attaches read-write
   *  and is remembered under this user rather than against your own session of
   *  the same name. */
  lens?: () => string;
  /** The session's browser, from the session list (tmux-api reads the
   *  session's `@tl_browser`): live, frozen, or absent when it has none. It
   *  draws the bar's browser button and lets a Browser card offer the panel.
   *  Absent on callers with no list, where no browser is ever shown. */
  browser?: () => BrowserState | undefined;
  /** How the caller may attach someone else's session, from the session list.
   *  A ro share only watches its browser; empty or absent for your own. */
  access?: () => AttachAccess | "" | undefined;
  /** How many people are reading this session through a public link, from
   *  the session list. Absent while nobody is, and on a session not yours. */
  viewers?: () => number | undefined;
  /** The viewer badge's Stop: revoke every public link on this session. */
  onStopLinks?: () => void;
  /** Whether this caller may make public links to this session (your own,
   *  never in a lens), and the bar menu's Share… that opens the dialog. */
  shareable?: () => boolean;
  onShare?: () => void;
  /** current roamed newCommand key, for a newly-created session's terminal. */
  newCommand?: () => string;
  /** The model and effort a NEWLY-CREATED session launches on, as flags on the
   *  command (lib/terminal-url.ts). Like `newCommand`, only meaningful while
   *  `creating`: `tmux new-session -A` ignores the command for a session that
   *  already exists, so an attach to a live one carries neither. */
  newLaunch?: () => { model: string; effort: string };
  /** Which CLI this session is running, from the session list's own `tool`
   *  (tmux-api reads it off the pane's process tree). It decides which model
   *  and effort lists the composer's chip offers, and a session running a plain
   *  shell — or one nothing has reported a tool for — gets no chip at all. */
  tool?: () => SessionTool | undefined;
  /** The session's working directory from the session list, where `@`
   *  completion lists relative paths from (lib/at-path.ts). */
  cwd?: () => string | undefined;
  /** What a pi session stamped about itself, off the session list: its model,
   *  its thinking level and the levels that model supports. The chip reads
   *  them, because the lobby reads no pi transcript to find a model in.
   *  Absent, or empty, for every other session. */
  piStamp?: () => PiStamp | undefined;
  /** roamed prefs — the A−/A+ buttons step fontSize, which the store persists
   *  and pushes live into the terminal via window.__tlPrefsLive. Optional so a
   *  test can mount the view without one (the buttons then no-op). */
  prefs?: PrefsStore;
  /** surface control-channel errors to the app's toast stack. */
  notify?: (message: string, kind: NotifyKind) => void;
  /** the terminal's attention signal (bell / output while nobody is looking)
   *  -> lobby tab badge. The lobby owns the tab title and favicon, so the
   *  terminal reports and the shell decides what to paint. */
  onTerminalAttention?: (kind: "bell" | "output", session: string | null) => void;
  /** open the session image gallery (🖼) — owned by the lobby shell. */
  onOpenGallery?: () => void;
  /** TRUE while a lobby overlay (palette, shortcuts help, Settings, gallery)
   *  owns the keyboard. It travelled down for the Ctrl/Cmd+J view toggle, an
   *  always-on window listener here that answered to no when-clause and so
   *  needed the shell's shared context: flipping the view BEHIND an overlay is
   *  invisible and leaves the overlay standing. That listener went when the
   *  dock reclaimed the chord, and nothing in this component reads the prop
   *  now. App still passes it (App.tsx's `overlayOpen`) and
   *  test/SessionView.viewswitch.test.tsx still pins that Ctrl+J does not
   *  toggle the view, with or without an overlay. Kept rather than removed
   *  because dropping it edits the shell's wiring, which is more than the
   *  comment sweep it was found in. */
  overlayOpen?: () => boolean;
  /** Every OTHER session, for the bar's tap-to-switch picker (phone only). */
  otherSessions?: () => { name: string; owner?: string; label?: string }[];
  /** Switch to another session from the bar's picker. */
  onSwitchSession?: (name: string, owner?: string) => void;
  /** the file-preview overlay's open + unsaved-draft state, published UP so the
   *  shell's keybinding context can refuse to switch session out from under an
   *  unsaved edit (the preview store is per-session and dies with this view). */
  onPreviewState?: (state: { open: boolean; dirty: boolean }) => void;
  /** The connection status this bar's badge shows, and the way to open the
   *  panel behind it. Absent in tests and in the dock, where the badge is not
   *  drawn at all (ADR-0016). */
  status?: {
    channels: () => readonly Channel[];
    onOpen: () => void;
    /** publish this view's transcript stream status UP to the shared model. */
    onTranscript: (s: SseStatus | null) => void;
    /** the terminal's socket, and the two ways to talk to it. */
    onTerminalConn: (r: TerminalReport | null) => void;
    askConn: (ask: () => void) => void;
    retryConn: (retry: () => void) => void;
  };
}> = (props) => {
  /**
   * The session's name NOW. This view is keyed by birth name and outlives the
   * rename that lands seconds after a create (store/keepalive.ts `keyOf`), so
   * everything here reads the name when it acts rather than once at mount. The
   * open terminal socket and transcript stream are left alone; their next
   * connect uses the new name.
   */
  const session = createMemo(() => props.session);
  /** The bar's "2 viewing", empty while nobody is reading through a link. */
  const linkViewers = createMemo(() => viewersLabel(props.viewers?.()));
  /** Somebody else's session: every session-events call names its owner, and
   *  runs as them (ADR-0043). Fixed for the view's life, like its session. */
  const foreignOwner = props.owner && props.owner !== props.me?.() ? props.owner : undefined;
  /** Why a guest cannot attach a file: the store is per account, so an upload
   *  lands under the guest, where the owner's agent cannot read it. */
  const guestNoUploads = `Files and pictures cannot be attached in ${foreignOwner}'s session: they would be stored under your account, where ${foreignOwner}'s Claude cannot read them.`;
  const store = createSessionStore(session, {
    notify: props.notify,
    autoStart: false,
    owner: foreignOwner,
  });
  /**
   * A session with no Claude in it opens in the Terminal (Viktor, 2026-11-23):
   * its Text view had only a note pointing at the Terminal, twice. Both signals
   * are session-events' own reading, which already tells a Claude still
   * starting from one that is not there, so a new session does not flash
   * through the Terminal while its login shell execs Claude. Not a suspended
   * session, whose Claude was only put away and comes back on opening.
   */
  const viewDefault = (): ViewMode =>
    (store.claudeExited() || store.status() === "no-transcript") && !props.suspended?.()
      ? "terminal"
      : defaultMode();
  const [mode, setMode] = createViewMode(session, viewDefault);
  /**
   * Put this session on a model or an effort level.
   *
   * No ladder: the session is on screen and answering, so it is ready by
   * definition — the rungs exist for a session created a moment ago, which is
   * the new-session composer's problem rather than this one's.
   */
  // ---- a pi session's chip --------------------------------------------------
  // Its rows are pi's own list, read once for the page if nothing has read it
  // yet (the new-session composer refreshes it on every open), and the levels
  // the session's model supports. A memo, so the read follows the tool and not
  // every session poll that happens to re-find the same one.
  const isPi = createMemo(() => modelHarness(props.tool?.()) === "pi");
  createEffect(() => {
    if (isPi()) void ensurePiModels();
  });
  const piReading = (): ModelState | undefined => {
    if (!isPi()) return undefined;
    const p = props.piStamp?.();
    if (!p?.piModel && !p?.piThinking) return undefined;
    return {
      ...(p.piModel ? { model: p.piModel } : {}),
      ...(p.piThinking ? { effort: p.piThinking } : {}),
    };
  };
  const piOffer = (): PiOffer | undefined =>
    isPi()
      ? {
          models: (piModels()?.models ?? []).map((m) => m.ref),
          levels: piLevels(props.piStamp?.()?.piLevels),
        }
      : undefined;

  const setModel = (choice: { model: string; effort: string }) => {
    const h = modelHarness(props.tool?.());
    if (!h)
      return Promise.resolve({
        ok: false as const,
        reason: "No model to pick here.",
      });
    return setSessionModel({
      session: session(),
      owner: foreignOwner,
      harness: h,
      model: choice.model,
      effort: choice.effort,
      ladder: [0],
    });
  };
  /**
   * This view was mounted by a HOVER, before the user said they wanted the
   * session (ADR-0026).
   *
   * It goes FALSE the moment the user commits, and that is the whole of the
   * promotion on this side: the mount stays, the socket stays, the slot simply
   * stops being a preload and starts being the session on screen.
   *
   * Declared up here because `createWatchMode` below reads it while it builds
   * its latch, and a `const` declared after the call would be in its TDZ.
   */
  const preloading = () => props.preloading?.() === true;
  // Watch mode is per (session, device) and lives only in this browser — the
  // desktop keeps driving the same session while the phone watches it.
  //
  // THE DECISION IS TAKEN ONCE AND NEVER RE-TAKEN, which is why the session
  // accessor is the bare name and reads nothing else.
  //
  // Promotion used to re-latch it, so that a session something else started
  // driving inside the slot's 60 s would not come up read-write on the click.
  // That read `driven` at click time, and `driven` is true for every session
  // holding an attached client — which, because the lobby keeps every session
  // you visit mounted for a day, is most of them once the lobby has been open
  // a while. So clicking a preloaded card resolved to WATCH as a matter of
  // course, and sessions accumulated in watch mode on their own (Viktor,
  // 2026-09-12: "i want sessions to not switch modes when inactive").
  //
  // Removing it restores what store/watchmode.ts's header already says, and
  // what a previous version of this same bug cost a revert: a reading that
  // counts our own client is sampled at a decision point, never tracked. The
  // window it closed is not a new hazard — opening a session another device is
  // driving has always attached read-write and claimed the grid, and a preload
  // still refuses to attach at all when it resolves to watch at dwell time.
  const [watch, , toggleWatch] = createWatchMode(
    session,
    // A guest invited to drive joins driving (watchmode.ts joinDriven).
    () => joinDriven(props.driven?.() ?? false, !!foreignOwner, props.access?.()),
    () => props.lens?.() ?? "",
    // The join decision is taken once per session, and a rename is not a new
    // session: this is the key the view is mounted under.
    () => keyOf({ name: session(), owner: props.owner }),
  );
  // AND A PRELOAD TELLS THE SIDEBAR NOTHING. `createWatchMode` publishes what
  // it resolved, and a card prefers that over its own live answer
  // (store/watchmode.ts `resolvedWatchFor`) — so a hidden speculative mount
  // would freeze every hovered card's eye marker on whatever was true 250 ms
  // after the pointer arrived. Created after that publish, so it runs after it.
  createEffect(() => {
    // Publishing is what the sidebar reads, and a preload must not reach it —
    // but the publish inside `createWatchMode` now runs once, because the
    // decision is taken once. So this effect owns both halves: withhold while
    // the mount is speculative, and put the ALREADY-DECIDED answer back the
    // moment it stops being. `watch()` is read, never recomputed; promotion
    // publishes what dwell time decided.
    const decided = watch();
    const name = session();
    if (preloading()) clearResolvedWatch(name);
    else publishResolvedWatch(name, decided);
    // A rename re-runs this under the new name; the old one names nothing.
    onCleanup(() => {
      if (session() !== name) clearResolvedWatch(name);
    });
  });
  /** The user this tab is acting as, "" in an ordinary tab. */
  const lens = () => props.lens?.() ?? "";
  /**
   * This view is the one on screen.
   *
   * The lobby keeps every session you have opened mounted and CSS-hides the
   * ones you are not looking at (store/keepalive.ts), so "mounted" stopped
   * meaning "in front of you". Everything global — the ⌘/Ctrl-J toggle, find,
   * paste, the terminal bridge — is claimed against this rather than against
   * mount, or a hidden session would answer for the visible one.
   */
  const onScreen = () => props.visible !== false;
  /** Who else has this session open, and what they are typing (ADR-0043).
   *  Connected while the session is on screen: being present means having it
   *  in front of you. */
  const presence = createPresence({ session, owner: foreignOwner, active: onScreen });
  const presenceView = {
    presence,
    // Read live: `me` can still be loading when the view mounts, and an empty
    // owner would make every sender look like a guest.
    get owner() {
      return foreignOwner ?? props.me?.() ?? "";
    },
    get me() {
      return props.me?.() ?? "";
    },
  };
  /** Who else is here, each in the colour their messages are drawn in, so
   *  the chip is the key to the bubbles (ADR-0043). Empty while you are alone. */
  const others = createMemo(() => {
    const colors = sessionColors(presenceView.owner, presence.senders(), presence.people());
    return othersPresent(presence.people(), props.me?.()).map((p) => ({
      p,
      color: colors.get(p.user) ?? 0,
    }));
  });
  const present = createMemo(() => presentLabel(others().map((o) => o.p)));
  /**
   * This view is the one the KEYSTROKES are going to.
   *
   * A Workspace puts several sessions on screen at once (ADR-0027), so
   * `onScreen` stopped picking out one view: four tiles all answer yes to it.
   * Exactly one answers yes to this — `App.tsx` provides the context around
   * each slot as `() => k.key === selectedKey()`, so the focused tile IS the
   * selected session, and the URL, the session bar and the window handles
   * cannot disagree about where a paste is about to land.
   *
   * Read from the component body, where Solid has an owner: `useContext`
   * cannot answer anywhere else (lib/ownwhile.ts states the same rule for the
   * handles it gates). `onScreen` is kept in the conjunction rather than
   * assumed: a view that is not on screen is not the focused tile whatever the
   * context says, and hidden preload mounts are exactly that case.
   *
   * OUTSIDE a workspace this is `onScreen()`. The default context value is
   * `true` — a lone session, the phone, and every test that renders one view on
   * its own sit outside any provider — and inside the shell only the selected
   * session is visible when no workspace is on screen, so the two questions
   * have one answer, as they did before tiles existed.
   */
  const tileFocused = useContext(TileFocusContext);
  const focused = () => onScreen() && tileFocused();

  /* ---- the preload (ADR-0026) -------------------------------------------
   *
   * A preload is the ordinary view in every respect but four. Its attach
   * carries `pre` at arg5, so tmux joins it with the ignore-size flag and it
   * cannot move the session's window. It holds back the transcript stream a
   * remembered Text view would otherwise open. It says nothing to the shared
   * connection model or to the sidebar, because nobody asked for it. And it
   * refuses to attach at all if its join decision comes out read-only.
   *
   * `preloading` itself is declared above, beside the watch latch that reads it.
   */
  /**
   * THIS MOUNT BEGAN AS A PRELOAD, which is a different question from whether
   * it still is one. Frozen on purpose: the preload REPORT belongs to the mount
   * the hover paid for (`notePreload`), and so does the one-off focus the
   * reveal owes it. The attach mode is not frozen with it — see the `preload:`
   * argument below, which reads `preloading()` live.
   *
   * A WATCH IS NOT A PRELOAD AND CANNOT BE MADE INTO ONE. Both ride arg5,
   * `terminalFrameArgs` throws on the pair, and a read-only attach calls
   * PinGrid, which `grid.go` never reverts. The card declines to preload a
   * session it would open watching, and `driven` can still flip inside the
   * 250 ms dwell — so a preload whose join resolves read-only attaches NOTHING
   * and reports itself failed, which drops the slot. Clicking the card then
   * opens it the ordinary read-only way, one mount later. Sending `ro` from
   * the hidden mount instead would pin the window of a session the pointer
   * merely crossed, for the life of that session.
   */
  const preloadAttach = untrack(() => preloading());

  /**
   * IS THE WINDOW AWAY — hidden behind another tab, or behind another app?
   *
   * The other two thirds of the same question the terminal's battery saver
   * asks of its socket (terminal/battery.ts, `isAway`). Read live off the
   * document and re-read on visibilitychange, rather than kept as a flag, for
   * the reason that file gives: a stored copy is a task behind whenever the
   * browser queues the event.
   *
   * The tab being hidden, and nothing else. `document.hasFocus()` was here for
   * a few hours on 2026-09-11 and came out with the matching input in
   * battery.ts: parking the session you are LOOKING AT because the window sits
   * behind an editor costs the terminal bell, and that file carries the whole
   * reckoning.
   */
  const readWindowAway = (): boolean => typeof document !== "undefined" && document.hidden;
  const [windowAway, setWindowAway] = createSignal(readWindowAway());
  const noteWindow = (): void => {
    setWindowAway(readWindowAway());
  };
  if (typeof window !== "undefined") {
    document.addEventListener("visibilitychange", noteWindow);
    onCleanup(() => {
      document.removeEventListener("visibilitychange", noteWindow);
    });
  }

  /**
   * The transcript stream is parked while nobody is reading this session.
   *
   * Every session visited stays mounted for 24 hours, so without this each one
   * holds an open SSE stream for the rest of the day and re-derives its whole
   * timeline on every frame an event arrives in — a cost that grows with the
   * number of sessions visited rather than with the one in front of you.
   *
   * THE SAME THREE CONDITIONS THE SOCKET PARKS ON, and for the same reason: a
   * session behind another session, a tab in the background, and a window
   * sitting visible behind an editor. Off screen alone was the first cut of
   * this, and it left the ONE session on screen streaming and re-deriving for
   * as long as the lobby sat on a second monitor — which is the case the
   * parking design was written for. A visible-but-unfocused window still runs
   * its rAFs at full rate, so nothing else was throttling that derive.
   *
   * The graces are battery.ts's, through the store: half a minute for a session
   * merely behind another one, a full minute for the two window-wide ones.
   *
   * The countdown is re-armed only when there is none running, so an effect
   * re-run while the session is still away does not restart it — otherwise a
   * session whose Text view opened while it was off screen would push its own
   * park 30 seconds further out.
   *
   * This sits ABOVE the two status effects on purpose. They publish this view's
   * stream and terminal status up to the shared model, and returning to a
   * parked session would otherwise publish `closed` for one flush before the
   * reopen below corrected it.
   */
  let parkTimer: ReturnType<typeof setTimeout> | undefined;
  const cancelPark = (): void => {
    if (parkTimer === undefined) return;
    clearTimeout(parkTimer);
    parkTimer = undefined;
  };
  createEffect(() => {
    const offScreen = !onScreen();
    if (!offScreen && !windowAway()) {
      cancelPark();
      store.unpark();
      return;
    }
    // Nothing to park until the Text view has opened the stream, and the effect
    // re-runs by itself when that happens.
    if (!store.started() || parkTimer !== undefined) return;
    parkTimer = setTimeout(
      () => {
        parkTimer = undefined;
        store.park();
      },
      offScreen ? OFF_SCREEN_PARK_MS : WINDOW_PARK_MS,
    );
  });
  onCleanup(cancelPark);

  // The terminal's two levers, captured on mount and published UP only while
  // this view is the one on screen. Every visited session stays mounted, so the
  // shell must be talking to the terminal a person is actually looking at —
  // registering at mount would leave it holding whichever mounted last.
  let terminalAsk: () => void = () => {};
  let terminalRetry: () => void = () => {};
  // The soft-key row's Copy button. A no-op until the terminal has mounted
  // (xterm arrives through two dynamic imports), which is the honest answer for
  // a tap that lands before there is a terminal to copy from.
  let terminalCopy: () => void = () => {};
  createEffect(() => {
    if (!props.status) return;
    // A PRELOAD SAYS NOTHING HERE EITHER. It is hidden by definition, so the
    // branch below would fire on mount and withdraw the terminal channel of
    // the session someone is actually reading: an amber badge over a dropped
    // socket would clear, the Reconnect button beside it would go, and an
    // in-flight `Run check` would resolve `null` — all from a pointer resting
    // on an unrelated card.
    if (preloading()) return;
    if (!onScreen()) {
      // Leaving the screen withdraws this view's terminal from the model, the
      // same way the transcript below withdraws its stream. Without it, going
      // from one session to another read as a DROP — the outgoing terminal's
      // `working` falling to the incoming one's `connecting` — and the panel
      // reported "dropped once" about two sockets that were both fine.
      props.status.onTerminalConn(null);
      return;
    }
    props.status.askConn(() => terminalAsk());
    props.status.retryConn(() => terminalRetry());
    // Coming BACK needs an ask. The terminal reports one change at a time, so
    // one that was already open when this view left the screen will not
    // volunteer anything on return — and the row would sit on "not reporting"
    // above a working terminal. Harmless before it has mounted: the ask is a
    // no-op then, and the socket reports as it connects anyway.
    terminalAsk();
  });
  // The transcript stream this view owns, published to the shared status model
  // (and withdrawn when the view goes off screen, so the badge never reports a
  // stream belonging to a session nobody is reading).
  // A stream nobody has asked to open is NOT a stream in trouble. The store's
  // first connect is deferred until the Text view is shown, and `status` reads
  // `connecting` until then — its initial value — so publishing it unguarded
  // made a terminal-only session report "The transcript stream is reconnecting"
  // forever and painted the badge amber over a session that was working
  // perfectly (Viktor, 2026-09-02). Null reads as `unknown`, which colours
  // nothing and says "not open".
  createEffect(() =>
    props.status?.onTranscript(onScreen() && store.started() ? store.status() : null),
  );
  /** Why the pty controls are inert, or "" when they are not. Watching at all
   *  makes them inert — a read-only tmux client drops what it is sent — so this
   *  answers for an ordinary Watch too, not only for a lens. */
  /** Shared with you to watch only: there is no control to take. */
  const watchOnlyShare = () => !!foreignOwner && props.access?.() === "ro";
  const inertReason = () =>
    watchOnlyShare()
      ? `${foreignOwner} shared this session for watching only`
      : !watch()
        ? ""
        : lens()
          ? `Watching ${lens()}: take control to type in their session`
          : "Watching: this device does not type into the session";
  // The sidebar reads this view's resolved state for the open session; drop it
  // when the view goes so a stale decision cannot outlive the attach it
  // described.
  onCleanup(() => clearResolvedWatch(session()));

  /**
   * The last grid this view claimed, and when. A claim is idempotent and cheap,
   * but the terminal fires one on every landed fit and on every focus, so a
   * drag-resize or a click-happy minute would otherwise be a request each.
   */
  let claimedGrid = "";
  let claimedAt = 0;
  /** How long the same grid stays claimed before it is worth saying again. */
  const GRID_CLAIM_QUIET_MS = 1500;
  /** The size the terminal last reported, whether or not the claim went out.
   *  What {@link reclaimGrid} says again when the visible set moves under a
   *  terminal whose own box did not change. */
  let lastGrid: { cols: number; rows: number } | null = null;
  /**
   * Point this session's tmux window at the device reading it.
   *
   * TWO REFUSALS, both of which have to be here rather than in the terminal or
   * the server:
   *
   *   - WATCHING. A read-only client taking the size is the whole of what
   *     PinGrid refuses, and the server cannot tell this device from the
   *     desktop it is watching — one identity header, and no way to say which
   *     tmux client an HTTP request belongs to. So the watching device declines,
   *     and that is what keeps Watch mode's promise that a phone opening a
   *     session never reflows the desktop driving it.
   *   - SOMEONE ELSE'S SESSION. The endpoint acts on the caller's own OS user,
   *     so a shared attach would only ever 404 against a name it does not have.
   *
   * Fire-and-forget past that: the client swallows its own failures, and a
   * window that did not move is a terminal at the wrong width rather than
   * anything to report.
   */
  const claimGrid = (cols: number, rows: number): void => {
    // Recorded BEFORE the refusals, because the refusals are about whether this
    // device may speak and this is a note of what the terminal measured. A tile
    // that starts watching and later drives has the right number to say without
    // waiting for its next fit.
    lastGrid = { cols, rows };
    if (watch()) return;
    if (props.owner && props.owner !== props.me?.()) return;
    // A THIRD REFUSAL, and it is the preload's whole promise. This endpoint
    // makes the caller's client the one the window follows, which is exactly
    // what a hover must not do: the first claim clears the ignore-size flag, so
    // claiming from a hidden speculative attach would move a phone's window to
    // this desktop's size for a session nobody here has opened (ADR-0026). The
    // claim that REVEALS this same terminal is the promotion.
    if (preloading()) return;
    const grid = `${cols}x${rows}`;
    const now = Date.now();
    if (grid === claimedGrid && now - claimedAt < GRID_CLAIM_QUIET_MS) return;
    claimedGrid = grid;
    claimedAt = now;
    void setSessionGrid(session(), cols, rows);
  };

  /**
   * How long after the visible set moves this view says its size again.
   *
   * Longer than the terminal's own refit debounce (TerminalNative
   * REFIT_DEBOUNCE_MS, 120 ms), on purpose and by a margin. A tile whose BOX
   * changed refits inside that window and claims the grid it arrived at, and
   * the quiet window above then swallows this one as the same numbers said
   * twice. A tile whose box did not change never refits, so nothing else would
   * ever speak for it — and that is the case this exists for. Waiting is what
   * keeps a stale size off the wire: claiming immediately would pin the window
   * to the grid the tile had BEFORE it grew, and Claude Code would re-wrap its
   * output to a width that was already gone.
   */
  const GRID_RECLAIM_MS = 250;
  let reclaimTimer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => clearTimeout(reclaimTimer));

  /**
   * EVERY VISIBLE TILE SAYS ITS SIZE AGAIN WHEN THE VISIBLE SET MOVES, which is
   * the whole of the design's "a tile is the size the session is" outside the
   * one case a resize already covers.
   *
   * A pinned tmux window re-reads its clients on an attach, a detach or a
   * resize, and on nothing else (CONTEXT.md "Grid", tmux-api/grid_size.go).
   * Revealing a slot, hiding its neighbour, closing a tile or leaving a
   * workspace is none of those three, so a window narrowed to fit a tile stays
   * narrow after the tile that narrowed it is gone. Measured on 2026-09-06,
   * before tiles existed and by the same mechanism: a desktop reading at 231x62
   * sat inside a 60-column window, and a page reload was the only way out.
   *
   * WHAT DRIVES IT, and what deliberately does not. `props.visibleSet` changes
   * when the set of sessions on screen changes and at no other time — not when
   * a divider moves, not when the window is resized, not forty times a second
   * while a handle is under a finger. Those two ARE resizes: the slot's box
   * changes, the terminal's ResizeObserver fires, the debounced fit lands and
   * claims on its way out, and the design's "the claim lands once the drag
   * settles, not per pointer move" is that debounce rather than anything here.
   *
   * BOTH REFUSALS STAND, because this goes back through `claimGrid` rather than
   * around it: a watching tile never claims, and neither does a preload or
   * somebody else's session. A view with no measurement yet says nothing at all
   * — its boot fit is about to claim for the first time, and inventing a size
   * to beat it there would pin the window to a guess.
   */
  createEffect(() => {
    props.visibleSet?.();
    const shown = untrack(onScreen);
    clearTimeout(reclaimTimer);
    if (!shown) return;
    reclaimTimer = setTimeout(() => {
      const last = lastGrid;
      if (last) claimGrid(last.cols, last.rows);
    }, GRID_RECLAIM_MS);
  });

  /**
   * Whether the Grid last polled fitted this terminal. Starts true so a view
   * that opens on a window already too small claims once and then goes quiet,
   * rather than once per poll.
   */
  let gridFitted = true;

  /**
   * Is this browser the one being USED? `document.hasFocus()`, read at the
   * moment it is asked.
   *
   * Not the parking signal. `windowAway` above is `document.hidden` alone, and
   * focus was deliberately left out of it on 2026-09-11 because a lobby left
   * visible on a second monitor is open precisely to be noticed
   * (terminal/battery.ts). This is a different question with the opposite
   * answer: taking a session's window back from another device is an action,
   * and an unfocused lobby must not take one. Without it the desktop wins
   * every time — a phone taking a session over claims the Grid, the desktop
   * behind it is cramped, and it would grab the window back inside a second
   * while nobody was even sitting at it. With it, the phone keeps the session
   * for as long as it is the screen being used.
   *
   * THE SIGNAL HAS TO BE REACTIVE, and `document.hasFocus()` is not. The
   * effect below is woken by the session poll, and a poll that reports the
   * same too-small window twice wakes nothing — so a claim deferred for want
   * of focus would sit there until the Grid happened to change again.
   * Measured while building this: unfocus, another device claims, focus
   * returns, and twelve seconds later the window was still 60 columns. The
   * counter is what the effect subscribes to.
   */
  const [focusRev, setFocusRev] = createSignal(0);
  const noteFocus = (): void => {
    setFocusRev((n) => n + 1);
  };
  if (typeof window !== "undefined") {
    window.addEventListener("focus", noteFocus);
    onCleanup(() => window.removeEventListener("focus", noteFocus));
  }
  const beingUsed = (): boolean => typeof document === "undefined" || document.hasFocus();

  /**
   * SAY IT AGAIN WHEN SOMEBODY ELSE'S DEVICE LEAVES THIS ONE TOO SMALL.
   *
   * The case none of the triggers above can see. A claim goes out when this
   * terminal's own box changes and when the visible set moves; a pinned window
   * also follows a tmux client attaching, detaching or resizing. A second
   * device claiming the Grid is none of those FROM HERE — this view did not
   * change, its box did not change, its client did not resize — so the one
   * client that has just been shrunk is the one nothing tells. tmux draws the
   * smaller window into the top-left corner of this client, borders it, and
   * fills the rest with its own dots.
   *
   * Reported by Viktor on 2026-09-16 with a screenshot of exactly that, while
   * DRIVING (the bar read "Watch", not "Watching"): `health` is pinned, he
   * submitted a prompt into it at 15:07:16, and no `session.grid_sized` went
   * out all day. The Grid rides the session list, so the disagreement is
   * visible even though it cannot be felt — `gridCramped` (terminal/fit.ts) is
   * the comparison, and carries why only the cramped side of it speaks.
   *
   * ONE CLAIM PER DISAGREEMENT, and the latch is what keeps it there. A claim
   * that lands is followed by a poll that fits, which re-arms this; a claim
   * that changes nothing — an unpinned session, where `SizeGrid` leaves the
   * window to tmux on purpose — would otherwise be a POST per poll for as long
   * as the session is open. A device that takes the Grid a second time is a
   * fresh fits-then-does-not, so it is answered again.
   *
   * EVERY REFUSAL STILL STANDS, because this goes through `claimGrid`: a
   * watcher never claims (its terminal is drawn at the Grid instead, which is
   * the whole of `fitTarget`), and neither does a preload or a foreign
   * session. `claimedGrid` is cleared first because the numbers this sends are
   * the ones it last sent — the quiet window exists to swallow a repeat, and
   * this is the one case where the repeat is the point.
   */
  createEffect(() => {
    const grid = props.grid?.();
    focusRev();
    const mine = untrack(() => lastGrid);
    if (!mine || !untrack(onScreen)) return;
    if (!gridCramped(mine, grid)) {
      gridFitted = true;
      return;
    }
    // Not latched while unfocused: this is a claim deferred, not one made, and
    // coming back to the tab has to be able to make it.
    if (!gridFitted || !beingUsed()) return;
    gridFitted = false;
    claimedGrid = "";
    claimGrid(mine.cols, mine.rows);
  });

  /**
   * The preload's attach, in the vocabulary `store/preload.ts` speaks.
   *
   * `open` is the slot landing: from there it survives the pointer leaving,
   * because hover, glance away, click is a common mouse path. `closed` is the
   * ladder giving up, which for a `pre` attach mostly means the session went
   * away between the poll and the dwell — a preload never creates one. Every
   * other phase is the socket still trying, and says nothing.
   */
  const notePreload = (report: TerminalReport): void => {
    if (!preloadAttach) return;
    if (report.state === "open") props.onPreload?.("landed");
    else if (report.state === "closed") props.onPreload?.("failed");
  };

  /**
   * A preload whose join resolves READ-ONLY gives the slot back unattached.
   *
   * The card declines to preload a session it would open watching, and the
   * preload store re-checks only what it can see from where it sits — pointer
   * type, ownership, already open. Neither closes the 250 ms in between, and
   * the lobby poll lands `driven: true` inside it often enough to matter. A
   * read-only attach calls PinGrid and `grid.go` never reverts a pin, so the
   * one thing this must not do is send `ro` anyway.
   *
   * `failed` is the store's word for "this attach will not happen", and it
   * drops the slot rather than leaving a mount waiting out the 60 s TTL. The
   * click still works: it comes back as an ordinary read-only open, which is
   * what it would have been with no hover at all.
   */
  createEffect(() => {
    if (preloading() && watch()) props.onPreload?.("failed");
  });

  /**
   * A revealed preload takes the keyboard, because nothing else will.
   *
   * TerminalNative focuses itself once, at boot, and only when the boot fit
   * found a box — which a mount inside `display: none` never does. So an
   * ordinary first open lands with the cursor in the terminal and a preloaded
   * one would land with it on `<body>`, where the first thing typed goes
   * nowhere. This is the one place that difference can be closed from.
   *
   * `queueMicrotask` because the bridge it calls is claimed by an effect
   * created LATER than this one (TerminalNative's `ownWhile`, inside its async
   * mount), so calling it inline would reach the terminal going off screen.
   * Once only, and only for a mount that started as a preload. A kept session
   * coming back on screen is the terminal's own to answer now, from the effect
   * on `active` that TerminalNative gained with the ported TerminalView focus
   * (`becameActive`), which covers a revealed preload too. This stays because
   * it is the narrower claim and costs one focus call.
   */
  let revealed = false;
  createEffect(() => {
    if (!preloadAttach || revealed) return;
    if (preloading() || !onScreen() || mode() !== "terminal") return;
    revealed = true;
    queueMicrotask(() => refocusTerminal());
  });

  // The transcript stream is opened by the Text view, not by mounting this one.
  // v1 is terminal-first: a session opens on the Terminal view and Text is
  // opt-in, so a store that connected at construction spent a
  // `/events/<session>` stream — and, on a mobile network, its reconnect ladder
  // — on a view most sessions never show. A plain shell session has no Claude
  // transcript at all: session-events answers 404, so the eager connect also
  // cost a console error per session per load.
  //
  // Only the FIRST connect is deferred, and only to the view. Once open the
  // stream stays open while the TERMINAL is showing too, because the Text
  // icon's activity dot is precisely the promise that the timeline keeps
  // filling behind it. What it does not survive is the session leaving the
  // screen: the park effect above closes it after a grace and reopens it on
  // return, and the dot below says so while that is in flight. `start()` is
  // idempotent and one-way — a parked stream comes back through `unpark()`, not
  // through here — so this effect re-running (and the remembered-Text case,
  // where it is true on the very first run) opens exactly one stream.
  //
  // A PRELOAD OPENS NOTHING, whatever view it would land on. A hover that
  // crossed a session last read in Text mode would otherwise open its
  // `/events` stream and its `watchPanes` subscriber on the server, which is
  // the cost ADR-0026 says a preload does not pay. The gate lifts on
  // promotion and this effect re-runs then: the click is what asks for the
  // transcript.
  createEffect(() => {
    if (mode() === "text" && !preloading()) store.start();
  });

  const runOf = createMemo(() => runMembers(store.agents()?.set), undefined, {
    equals: sameRunMembers,
  });
  const rows = createMemo(() => deriveRows(store.events, { runOf: runOf() }));

  // A person looking at a Text view with nothing in it (telemetry/blank.ts).
  // What is drawn is counted on screen rather than from `rows`, because rows
  // that exist and never reach the screen are one of the things this exists
  // to tell apart.
  let textSection: HTMLElement | undefined;
  const textWatched = () => onScreen() && mode() === "text" && !preloading() && !windowAway();
  /** Facts both watches report: the link tier and whether this is the home-screen app. */
  const pageAttrs = () => {
    const nav = typeof navigator !== "undefined" ? navigator : undefined;
    return {
      "tl.tier": effectiveTier(),
      "tl.standalone":
        (nav as { standalone?: boolean } | undefined)?.standalone === true ||
        (typeof matchMedia === "function" && matchMedia("(display-mode: standalone)").matches),
    };
  };
  watchBlank({
    get session() {
      return session();
    },
    watching: textWatched,
    drawn: () => textSection?.querySelectorAll("[data-eid], [data-eids]").length ?? 0,
    closed: () => store.status() === "closed",
    attrs: () => {
      const f = store.frames();
      return {
        "tl.cause": blankCause({
          tool: props.tool?.() ?? "",
          sse: store.status(),
          starting: store.starting(),
          noMod: store.noMod(),
          exited: store.claudeExited(),
          ready: f.ready,
          events: store.events.length,
        }),
        "tl.sse": store.status(),
        "tl.started": store.started(),
        "tl.parked": store.parked(),
        "tl.opening": store.opening(),
        "tl.starting": store.starting(),
        "tl.nomod": store.noMod(),
        "tl.exited": store.claudeExited(),
        "tl.f_state": f.state,
        "tl.f_back": f.back,
        "tl.f_live": f.live,
        "tl.f_ready": f.ready,
        "tl.f_nomod": f.nomod,
        "tl.f_starting": f.starting,
        "tl.f_err": f.errors,
        "tl.events": store.events.length,
        "tl.rows": rows().length,
        "tl.claude": props.claudeState?.() ?? "",
        "tl.tool": props.tool?.() ?? "",
        ...pageAttrs(),
      };
    },
    track,
  });

  // A Text view that shows rows but has stopped receiving them
  // (telemetry/stale.ts): behind the server's head, or hearing no heartbeat.
  watchStale({
    get session() {
      return session();
    },
    watching: textWatched,
    head: store.head,
    cursor: store.cursor,
    open: () => store.status() === "open",
    attrs: () => ({
      "tl.sse": store.status(),
      "tl.cursor": store.cursor(),
      "tl.head": store.head()?.head ?? 0,
      "tl.events": store.events.length,
      "tl.claude": props.claudeState?.() ?? "",
      "tl.f_live": store.frames().live,
      "tl.f_err": store.frames().errors,
      ...pageAttrs(),
    }),
    track,
  });
  const pending = createMemo(() => pendingPermissions(store.events));

  // ---- file preview surface (roadmap pillar #6) ---------------------------
  // Session-integrated overlay: opens from a Read/Edit/Write path in the
  // transcript, a transcript-derived recent-files list, or an explicit path.
  // Created here (per-session) so it disposes on session switch and its
  // recent-files list tracks THIS session's events.
  const preview = createPreviewStore({
    events: () => store.events,
    // Route editor save toasts through the session's notify → app toast stack.
    // Left undefined the store falls back to the app-wide toast singleton.
    notify: props.notify,
  });

  // Publish the overlay's state to the shell. The shell cannot read this store
  // (it is created here, per session), and it is the shell that owns the chords
  // which would unmount us mid-edit — so the state has to travel up. Reset on
  // unmount: this component's disposal IS the switch, and a stale "dirty" left
  // behind would jam every later chord.
  createEffect(() => {
    props.onPreviewState?.({ open: preview.isOpen(), dirty: preview.dirty() });
  });
  onCleanup(() => props.onPreviewState?.({ open: false, dirty: false }));

  const maxId = createMemo(() => {
    const last = store.events[store.events.length - 1];
    return last ? last.id : 0;
  });
  const [seenText, setSeenText] = createSignal(0);
  createEffect(() => {
    if (mode() === "text") setSeenText(maxId());
  });
  /**
   * The Text icon's activity dot: has the timeline moved since you last
   * read it?
   *
   * `maxId() > seenText()` can only answer that while something is listening,
   * and since the stream parks with the session there is a moment — from
   * returning to a session until its resume lands — where the newest id held is
   * as old as the park. Answering "nothing new" from it would be a guess, and
   * the guess is wrong in the direction that costs something: a quiet-looking
   * icon over a turn that finished while you were elsewhere. So the dot
   * declines to go dark until the stream has spoken, and it stays lit if the
   * resume never lands at all, which is the honest answer to "I do not know".
   *
   * It is only ever a moment, and only on the way back from a real park: a
   * first open sets nothing, and a switch away and back inside the grace parks
   * nothing.
   */
  const textDot = createMemo(
    () => mode() !== "text" && (maxId() > seenText() || store.catchingUp()),
  );

  // The terminal's attention signals go up to the lobby (tab title, favicon)
  // and nowhere else. The Terminal icon had a mirror of the Text icon's dot for
  // pty output behind the Text view until the T3 pass, but a working session
  // redraws its pane every second, so that dot latched within a moment of
  // opening Text and stayed lit, while the conversation already shows what the
  // pane does (live check, 2026-09-28). The prototype's header has none.
  const noteAttention = (kind: "bell" | "output", from: string | null): void => {
    props.onTerminalAttention?.(kind, from);
  };

  // Ctrl/Cmd+J belongs to the scratch-shell dock, as it does on the vanilla
  // page, and the view toggle has had no chord since. Viktor settled that on
  // 2026-09-06: the [Text|Terminal] control (the header's view icon since
  // 2026-09-27) is enough, and the reasoning plus
  // the note not to add a binding row are in keybindings/bindings.logic.ts.

  // Publish the toggle so the lobby's command dispatcher can reach it without
  // the shell owning the view mode. Same bridge pattern as __tlOpenFind.
  //
  // Nothing dispatches `view.toggle` today (2026-09-06): App.tsx's palette
  // action list has no entry for it and the Shortcuts sheet only prints chords,
  // so this bridge is installed for a caller that does not exist yet. It stays
  // because the missing piece is the palette entry, and this is what that entry
  // would need in order to reach whichever session is mounted.
  const toggleView = (): boolean => {
    switchView(mode() === "text" ? "terminal" : "text");
    return true;
  };
  ownWhile(onScreen, "__tlToggleView", toggleView);

  /**
   * The session was ASKED FOR, so give its surface the keyboard.
   *
   * Every activation funnels through the store's `select` (a card click, its
   * Enter, Alt+1..9, the palette, a notification tap) and the shell calls this
   * from there. TerminalNative takes the keyboard for itself whenever it comes
   * on screen, which is the whole of the answer while the selection MOVES; this
   * is for the case where it does not move, and the click that lands on the
   * card of the session already showing is the one people make: the card takes
   * the focus a press gives it, the terminal loses it, and nothing was going to
   * change to hand it back.
   *
   * WHICH SURFACE is the reason this lives here rather than in the shell: the
   * text view's composer owns the keyboard while it shows, and the terminal
   * must not take it back the moment someone re-picks the session they are
   * typing a prompt into. False says "nothing here took it", which is also the
   * answer for a session that has not finished mounting its terminal — that one
   * focuses itself at boot.
   */
  const focusSession = (): boolean => (mode() === "terminal" ? refocusTerminal() : false);
  ownWhile(onScreen, "__tlFocusSession", focusSession);

  // Find in session. The overlay searches the whole transcript on the server;
  // opening a hit is the part that happens here, because reaching an event from
  // before the open window means loading the turns in between first.
  const [finding, setFinding] = createSignal(false);
  const openFind = (): boolean => {
    // Only the text view has a transcript to search. In terminal mode the
    // reader has the pty's own search, and pretending otherwise would open an
    // overlay over a session whose rows are not mounted.
    if (mode() !== "text") return false;
    setFinding(true);
    return true;
  };
  ownWhile(onScreen, "__tlOpenFind", openFind);

  /**
   * Scroll to an event, loading earlier turns until it is reachable.
   *
   * Two things can put a row out of reach, and they need different answers: the
   * event is older than the window held (load earlier), or its row exists in
   * the data but has not been mounted yet by the progressive fill (wait a
   * frame). The loop does both, bounded by MAX_JUMP_STEPS — a hit can sit
   * thousands of events back, and a jump that never ends is worse than one that
   * says it could not get there.
   */
  const jumpToEvent = async (id: number): Promise<void> => {
    for (let step = 0; step < MAX_JUMP_STEPS; step++) {
      if (window.__tlScrollToEvent?.(id)) return;
      if (!isLoaded(store.events, id)) {
        if (!store.hasEarlier()) break;
        // A jump names its own step: it already knows it is reaching far, and
        // it must not leave the reader's next glance upward expensive by
        // climbing the ladder a scroll would have climbed.
        if ((await store.loadEarlier(JUMP_STEP_BYTES)) === 0) break;
        continue;
      }
      // Loaded but not mounted yet — the fill adds rows a chunk per frame.
      await new Promise((r) => requestAnimationFrame(() => r(null)));
    }
    // One last try after the loop, so a row that mounted on the final frame is
    // not reported as missing.
    if (!window.__tlScrollToEvent?.(id)) {
      props.notify?.("Couldn't reach that match. Try loading earlier turns", "error");
    }
  };

  // The bar's session picker. Same dismissable-menu machinery as the bar's
  // overflow menu, so a press anywhere else closes it.
  const picker = createDismissableMenu(() => () => {});

  /**
   * Send a message, waking the session first while the idle sweep has it
   * suspended (store/wake-send.ts says why the send then waits on the server).
   * False puts the text back in the field, for a wake or a send that failed.
   */
  const send = sendWaking({
    suspended: () => props.suspended?.() ?? false,
    resume: () => props.resume?.() ?? Promise.resolve(false),
    send: (t, o) => store.send(t, o),
    notify: (msg, kind) => props.notify?.(msg, kind),
    hold: (t) => store.hold(t),
  });
  /** Stop, handing back the queued prompts the Text view names (item 8). */
  const stop = (restoreQueue?: readonly string[], returnPrompt?: string) =>
    store.interrupt(restoreQueue, returnPrompt);

  /**
   * `@` completion. The composer asks for a directory relative to the session's
   * own cwd, or its project's when the list reports none (absolute when the
   * token starts with /), and gets back bare
   * names — directories keep their trailing slash so picking one continues into
   * it rather than ending the token.
   */
  const listDir = async (dir: string): Promise<string[]> => {
    const target = atListTarget(dir, { cwd: props.cwd?.(), projectDir: props.dir });
    if (!target) return [];
    try {
      const entries = await fileList(target);
      return entries.map((e) => (e.isDir ? `${e.name}/` : e.name));
    } catch {
      // A path that does not exist yet is an ordinary state while typing.
      return [];
    }
  };

  /**
   * Attach files to the text view's composer: upload each one, and return the
   * ones the chat can actually read back (design 2026-08-17).
   *
   * The SERVER decides what became attachable. An image always reaches the
   * per-(user, session) store; a document does only up to the store cap, and
   * above it stays an ephemeral /tmp transfer whose path is still useful to
   * Claude but which a chip would outlive. `stored:false` is that answer, and it
   * earns a toast rather than a chip — sending a message whose attachment quietly
   * expires in seven days would be worse than saying so now.
   *
   * The routine itself is shared with the new-session composer, which does the
   * same work at a different moment: it holds its files until the session it is
   * creating exists (clipboard/attach.ts).
   */
  const attachFiles = (files: File[]): Promise<DraftAttachment[]> => {
    if (foreignOwner) {
      props.notify?.(guestNoUploads, "warning");
      return Promise.resolve([]);
    }
    return uploadAttachments(files, session(), { notify: props.notify });
  };

  const resolve = (reqId: string, d: PermissionDecision) => void store.resolvePermission(reqId, d);

  // ---- mobile input subsystem (design pillar #2 — Mobile/Touch) -----------
  // Coarse-pointer only. The soft-key toolbar + mobile compose route bytes into
  // the LIVE session pty through `sendBytesToPty` below (both views stay
  // mounted, so the pty is alive even while text mode shows).
  // `body.has-soft-keys` reserves
  // a REAL height so the view surface shrinks above the toolbar.
  const coarse = createCoarsePointer();
  // The header carries a title, the view icon and "…", and the per-session
  // actions live behind the "…" on every device. No poll to hold here — that
  // contract belongs to the sidebar's menus, whose list a poll can rebuild
  // underneath them.
  const barMenu = createDismissableMenu(() => () => {});

  // ---- the session browser (design 2026-10-01-session-browser-design.md) ---
  //
  // The Browser panel opens inside this session's own pane, beside whichever
  // view shows, and only when somebody opens it: from a Browser card in the
  // conversation, or from the bar's browser button.
  const flip = createMobileFlip();
  const [browserOpen, setBrowserOpen] = createSignal(false);
  // The pane's width decides whether the panel sits beside the view or covers
  // the pane (browser.logic `panelLayout`): a narrow desktop window or tile
  // has no room for both. Measured only while the panel is open.
  let views: HTMLElement | undefined;
  const [paneWidth, setPaneWidth] = createSignal<number | null>(null);
  createEffect(() => {
    if (!browserOpen() || !views || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      const last = entries.at(-1);
      if (last) setPaneWidth(last.contentRect.width);
    });
    ro.observe(views);
    onCleanup(() => ro.disconnect());
  });
  const browserLayout = () => panelLayout({ phone: flip(), paneWidth: paneWidth() });
  const openBrowser = (from: "card" | "bar"): void => {
    if (browserOpen()) return;
    setBrowserOpen(true);
    track("browser.panel_open", { "tl.kind": from, "tl.to": mode() });
  };
  /** Somebody else's session: the relay finds its socket under their user. */
  const browserOwner = (): string | undefined =>
    props.owner && props.owner !== props.me?.() ? props.owner : undefined;
  /** Who may drive the browser follows Attach mode: a Lens and a ro share only
   *  watch. session-events enforces it; this only hides what would not work. */
  const canControlBrowser = (): boolean => !lens() && props.access?.() !== "ro";
  const browserCards: BrowserCardHost = {
    get session() {
      return session();
    },
    owner: browserOwner(),
    state: () => props.browser?.(),
    active: () => onScreen() && mode() === "text" && !store.parked(),
    onOpen: () => openBrowser("card"),
  };

  /** What the Text view's conversation says the session is doing, while it
   *  is on screen (TextView onLiveState). */
  const [textLive, setTextLive] = createSignal<"running" | "awaiting" | "done" | undefined>();

  // ---- switch records (telemetry/switchrecord.ts, ADR-0050) -----------------
  // Leaving the Text view for the Terminal keeps what the Text view showed and
  // then follows the Terminal visit, by kind of key, until it ends. Times are
  // kept as plain values: nothing draws them.
  let textShownAt: number | undefined;
  let lastFrameAt: number | undefined;
  let lastPromptAt: number | undefined;
  let turnStartedAt: number | undefined;
  let visit: TerminalVisit | undefined;
  createEffect(() => {
    if (textWatched()) textShownAt = Date.now();
  });
  createEffect(() => {
    maxId();
    store.stream();
    lastFrameAt = Date.now();
  });
  const endVisit = (why: VisitEnd): void => {
    visit?.end(why);
    visit = undefined;
  };
  // Whatever brings the Text view back ends the visit: the switch, a picture
  // attached from the gallery, a session whose default view is Text.
  createEffect(() => {
    if (mode() === "text") endVisit("text");
  });
  createEffect(() => {
    if (!onScreen()) endVisit("session");
  });
  createEffect(() => {
    if (windowAway()) endVisit("hidden");
  });
  onCleanup(() => endVisit("session"));
  /** The view switch a person asked for: the bar's button, the "Open the
   *  Terminal" link, the shortcut bridge. A switch to the Terminal from the
   *  Text view is recorded. */
  const switchView = (to: ViewMode): void => {
    if (to !== "terminal" || mode() !== "text") {
      setMode(to);
      return;
    }
    const id = newRecordId();
    const name = session();
    const owner = store.owner;
    const root = textSection;
    const facts = root
      ? textViewFacts({
          record: id,
          now: Date.now(),
          dom: readTimelineDom(root),
          live: textLive(),
          starting: store.starting(),
          noMod: store.noMod(),
          exited: store.claudeExited(),
          sse: store.status(),
          atBottom: timelineAtBottom(root),
          shownAt: textShownAt,
          lastFrameAt,
          lastPromptAt,
          turnStartedAt,
        })
      : { "tl.record": id };
    const text = root ? visibleTimelineText(root) : "";
    setMode(to, facts);
    postSwitchRecord(name, owner, { id, phase: "text_to_terminal", facts, text });
    endVisit("session");
    visit = createTerminalVisit(id, (attrs) => {
      track("terminal.visit", { ...attrs, "tl.session": name });
      postSwitchRecord(name, owner, { id, phase: "terminal_end", facts: attrs });
    });
  };
  const sendFromText: typeof send = (...args) => {
    lastPromptAt = Date.now();
    return send(...args);
  };
  /** The line under the title: "code · working · 2 agents" (header.logic.ts). */
  const subtitle = createMemo(() =>
    headerSubtitle({
      project: props.project?.(),
      state: props.claudeState?.(),
      live: mode() === "text" ? textLive() : undefined,
      watching: watch(),
      background: props.background?.(),
      tool: props.tool?.(),
    }),
  );
  /** What the Watch row's tooltip says, which is where a lens names whose
   *  session this is. */
  const watchTitle = (): string =>
    watch()
      ? lens()
        ? inertReason()
        : "Watching: this device can't type and never resizes the session"
      : lens()
        ? `Typing in ${lens()}'s session, as them. Their grid follows this window while you drive it.`
        : "Watch only: observe without typing or resizing the session";
  // The soft-key row and the Text view's send-to-terminal both write bytes at
  // the pty. A read-only tmux client discards them, so while watching this
  // refuses and says why once, rather than leaving a row of keys that look live.
  // The row itself stays put: the real keyboard is equally inert while watching,
  // and Dismiss keyboard lives in there, so removing it would strip the way off
  // a raised keyboard on a phone.
  const sendBytesToPty = (bytes: string): void => {
    if (watch()) {
      props.notify?.(inertReason(), "info");
      return;
    }
    window.__tlSendToTerminal?.(bytes);
  };
  const dismissKeyboard = (): void => {
    const el = document.activeElement as HTMLElement | null;
    el?.blur?.();
  };
  // Keyboard-offset plumbing (--kb-offset / --sk-h / --app-vh) lives in App,
  // not here. It used to be installed by this component, which meant it ran
  // once PER KEPT SESSION — every session opened in the tab stays mounted, so
  // five sessions meant five syncs writing the same three custom properties and
  // five copies of every viewport diagnostic — and, more to the point, it did
  // not run at all on the list screen, where nothing but the seeded --app-vh
  // was ever published. The sidebar's own keyboard reservation needs the live
  // value with no session open, so the sync moved up to the shell.

  /** The composer's sinks, handed over when the Text view mounts. Every gesture
   *  that lands OUTSIDE the composer arrives through these: a window drop, the
   *  Paste button, the ⌘V chord, the command palette, a gallery tile. */
  let composer: ComposerSinks | undefined;

  // ---- image clipboard subsystem (design pillar #2 — Gallery/Images) -------
  // Paste path + full-screen drop-target: an image paste/drop uploads to the
  // per-session clipboard store and the returned path is typed into the pty via
  // the tl-input bridge (window.__tlSendToTerminal); non-image drops ride /tmp.
  // Scoped to the mounted session (there IS a pty to send to). There is no
  // document boundary any more, so the one document listener sees every paste:
  // it takes the image and passes text through (clipboard/attach.ts `onPaste`),
  // and TerminalNative's own host listener, lower down the capture path, is what
  // then puts the text on the pty. Until 2026-09-05 this covered the SPA chrome
  // only (text mode, gallery), because a paste that landed inside the frame
  // belonged to the ttyd page's listeners, in a document this one could not
  // see.
  /**
   * THIS view's own box, so a DROP can be routed to the tile it landed on.
   *
   * A paste has no coordinates and belongs to whoever owns the pty, which is
   * why `active` below is `focused`. A DROP has coordinates, and measuring
   * 2026-09-12 showed what gating it on focus costs: a screenshot dragged onto
   * tile B while tile A was focused uploaded into A's directory and typed A's
   * path, with no pointerdown ever reaching B, because a file drag does not
   * send one.
   *
   * Measured from the live element rather than from the tree's rect: the rect
   * is in the canvas's coordinate space and a drop event carries viewport
   * coordinates, so the two differ by the sidebar's width. `getBoundingClientRect`
   * is already viewport-relative, which is the space the election compares in.
   *
   * Null while this view is off screen, so a hidden slot cannot take a drop.
   * A lone session returns its whole view, which is a box covering everything
   * droppable, so the single-session path lands in it exactly as it does today.
   */
  let viewRoot: HTMLDivElement | undefined;
  const tileBox = (): TileBox | null => {
    if (!onScreen() || !viewRoot) return null;
    const r = viewRoot.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return null;
    return { left: r.left, top: r.top, right: r.right, bottom: r.bottom };
  };

  const image = installImageClipboard({
    session,
    // A guest's paste would be stored under the guest (attachFiles above).
    ...(foreignOwner
      ? {
          upload: async () => {
            throw new Error(guestNoUploads);
          },
        }
      : {}),
    tileBox,
    /**
     * Take focus when a drop lands in this tile and focus is elsewhere.
     *
     * The uploaded path is typed through `sendToPty`, which resolves
     * `window.__tlSendToTerminal` — a handle `lib/ownwhile.ts` gives to the
     * FOCUSED tile and to no other. Routing the upload to tile B without
     * moving focus would swap one wrong outcome for another: the image in B's
     * gallery, B's path typed into A's pty. Selecting the session IS focusing
     * its tile, since the focused tile is the selected one.
     */
    focusTile: () => props.onSwitchSession?.(session(), props.owner),
    sendToPty: (t) => window.__tlSendToTerminal?.(t) ?? false,
    enabled: () => !watch(),
    // The one subsystem in this file that had no `onScreen` in it, and the one
    // that needed it most: its listeners are on the shared DOCUMENT, and every
    // session this tab has opened is still mounted behind a CSS class. Without
    // this each of them handled the same paste, uploading a copy into its own
    // bucket and typing its own path into the one visible terminal.
    //
    // FOCUSED rather than on screen since 2026-09-12, because a workspace put
    // the count back up: four visible tiles are four document listeners, and
    // one paste uploaded four byte-identical copies into four session
    // directories again — the 2026-08-29 report, reopened by the visible set.
    // The paste has one destination (the pty of the tile you are typing into),
    // so it has one handler, and the handler is the one that owns that pty.
    active: focused,
    // Route on the ACTIVE VIEW (design 2026-08-17 decision 5). In the text view a
    // paste or a drop belongs to the composer — which is the bug this fixes: the
    // capture-phase paste listener swallowed every image and typed its path at a
    // terminal the reader was not looking at. Watching keeps the old path, so the
    // one "nothing is typed into it" refusal still comes from one place.
    composerOwns: () => mode() === "text" && !watch(),
    onComposerFiles: async (files) => {
      const added = await attachFiles(files);
      if (added.length) attachToComposer(added);
    },
  });
  onCleanup(image.dispose);

  // Paste is performed HERE, by the app, and only the resulting text is handed
  // to xterm. A chord or a button fired from the lobby has no native `paste`
  // event to ride, so the clipboard has to be read, and the async clipboard is
  // gated on document focus (clipboard/paste-into-terminal.ts). Published on the
  // window so the command palette and the Paste chord reach the same routine as
  // the button.
  const doPaste = (): boolean => {
    // The button is disabled while watching, but this routine is also the
    // command palette's Paste, the Paste chord and the soft-keys' Paste — all of
    // which reach it without a button. Answered here so every one of them says
    // the same thing instead of appearing to work.
    if (watch()) {
      props.notify?.(inertReason(), "info");
      return true;
    }
    // Routed on the ACTIVE VIEW, like every other intake (design 2026-08-17
    // decision 5). This routine is what the Paste BUTTON, the ⌘V chord, the
    // soft-keys and the command palette all take, and it still pointed at the
    // pty after the first deploy — so in text mode a pasted screenshot uploaded
    // and put its path on a terminal input line the reader could not see. On a
    // phone that button is the only way to paste, which is where the report came
    // from. `watch()` is already answered above, so the composer is drivable
    // whenever text mode is showing and it has registered.
    const toComposer = mode() === "text" ? composer : undefined;
    void pasteIntoTerminal({
      sendPasteText: (t) => {
        if (toComposer) {
          toComposer.insertText(t);
          return true;
        }
        return window.__tlPasteToTerminal?.(t) ?? false;
      },
      uploadFiles: async (files) => {
        if (!toComposer) {
          await image.uploadFiles(files, "picker");
          return;
        }
        const added = await attachFiles(files);
        if (added.length) toComposer.add(added);
      },
      // The advice when a read is refused has to match the device AND the view:
      // a phone has no ⌘/Ctrl-V but does have a long-press Paste, and in text
      // mode the terminal is not on screen to long-press.
      coarsePointer: coarse(),
      surface: toComposer ? "composer" : "terminal",
    });
    return true;
  };
  ownWhile(onScreen, "__tlDoPaste", doPaste);

  // The 🖼 gallery is a lobby overlay and the message belongs to the composer,
  // so neither has a handle on the other. Same bridge the paste routine uses.
  const attachToComposer = (items: DraftAttachment[]): boolean => {
    if (!composer || watch()) return false;
    if (mode() !== "text") setMode("text");
    composer.add(items);
    return true;
  };
  ownWhile(onScreen, "__tlAttachToComposer", attachToComposer);

  // ---- terminal controls in the session bar -------------------------------
  // A−/A+ step the ROAMED font size, so the change follows the user to their
  // other devices and reaches the live terminal through the prefs bridge
  // without dropping its WebSocket. clampFontSize keeps the step inside the
  // 6..22 the terminal page validates against, so holding A− cannot walk the
  // pref out of range.
  const stepFont = (delta: number): void => {
    const p = props.prefs;
    if (!p) return;
    p.setFontSize(clampFontSize(p.prefs().fontSize + delta));
  };

  // The Upload button is a file picker in front of the SAME intake the drop
  // path uses — one upload flow, so the toasts, the gallery routing and the
  // path typed at the prompt cannot drift apart.
  let fileInput: HTMLInputElement | undefined;
  /**
   * Where the session bar's DOM goes: the shell's strip when there is one, and
   * where it is written otherwise.
   *
   * A PORTAL RATHER THAN A LIFTED COMPONENT, and the reason is the bar's own
   * contents. It reads eleven things that live in this file and nowhere else —
   * the view mode and its two activity dots, the watch resolution and its
   * tooltips, the font stepper, the paste and upload paths, the file preview,
   * the session picker and the overflow menu, each with its own dismiss
   * controller. Moving the markup to `App.tsx` would mean hoisting all of that
   * into the shell for every mounted session, which is a far larger change than
   * the defect, and it would put four tiles' worth of state where one bar's
   * belongs. The portal moves the BOX and leaves the wiring where it is.
   *
   * `props.barHost` is read ONCE, here, rather than tracked: the shell's strip
   * is created before any slot mounts and never replaced, and a host that
   * changed under a live bar would tear down its menus mid-press.
   *
   * The container Solid appends is a plain `<div>`, which `.tl-bar-host > div`
   * makes `display: contents` (sidebar.css) — so the bar lands as a direct flex
   * child of the shell column, with exactly the geometry it had as a direct
   * flex child of `.tl-session-view`.
   */
  const host = props.barHost;
  const BarSlot: Component<{ children: JSX.Element }> = (p) =>
    host ? <Portal mount={host}>{p.children}</Portal> : <>{p.children}</>;

  const onFilesPicked = (e: Event): void => {
    const el = e.currentTarget as HTMLInputElement;
    const files = [...(el.files ?? [])];
    el.value = ""; // let the same file be picked again
    if (files.length) void image.uploadFiles(files, "picker");
  };

  return (
    <div class="tl-session-view" data-mode={mode()} ref={viewRoot}>
      {/* ONE BAR, IN THE SHELL, SHOWING THE FOCUSED TILE. The design's surface
          table: "session bar | one bar, showing the focused tile's session. Its
          contents change as focus moves" — and `TileHeader` justifies its own
          four-item restraint on that promise, keeping the context meter and the
          spend figure off the tile and on the bar, "written once there rather
          than four times across a workspace".

          TWO THINGS HAD TO CHANGE FOR THAT, and only the first one landed at
          first. Unconditional, a four-tile workspace drew four bars: four Watch
          toggles live at once, four StatusDots reporting four different
          sessions into the one shared connection channel, and ~41px of chrome
          per tile. `focused()` fixed the count. It did not fix the BOX — a bar
          inside the focused slot is that height the slot's terminal does not
          get, so clicking from tile A to tile B grew A's terminal host by 48px
          and shrank B's by 48px (measured 2026-09-12, Chrome at 1440x900: 785px
          against 833px). Both hosts' ResizeObservers fire, both debounced fits
          land, both reach `claimGrid`, and a tile IS the size of its tmux
          window — so that one click sent three grid POSTs across two sessions
          and moved one of them from 49 rows to 46, for every device attached to
          either. `BarSlot` is the second half: the bar's box belongs to the
          shell strip, so a tile has no bar at all and its rectangle does not
          move when focus does.

          Gating on `focused` rather than on a "this slot is tiled" flag is the
          same statement with one fewer prop: outside a workspace the visible
          session IS the selected one, so `focused()` is `onScreen()` there and
          the lone session keeps the bar it has always had, in the same place,
          at the same size — the shell strip sits directly above the shell body,
          which is where the top of a lone session's view is. */}
      <Show when={focused()}>
        <BarSlot>
          {/* The view's own data-mode cannot reach the bar once BarSlot has
              portalled it into the shell, so the bar carries it too: it takes
              the Text view's font while it heads one. */}
          <div class="tl-session-bar" data-mode={mode()}>
            {props.leading}
            {/* Title over "project · state" (the T3 header). The title doubles
              as the switcher on a phone: tapping it lists the others, so
              changing session does not mean going back to the list, finding it
              and tapping again. On a desktop it stays a label, since the
              sidebar is right there. Either way it shows the session's TITLE
              when it has one, like every other surface. */}
            <div class="tl-bar-head">
              <Show
                when={props.onSwitchSession && coarse()}
                fallback={
                  <span class="tl-bar-title" title={session()}>
                    {props.label ?? session()}
                  </span>
                }
              >
                <span class="tl-session-picker" ref={picker.anchor}>
                  <button
                    type="button"
                    class="tl-bar-title tl-session-switch"
                    aria-haspopup="menu"
                    aria-expanded={picker.open()}
                    title={session()}
                    onClick={() => picker.toggle()}
                  >
                    {props.label ?? session()}
                  </button>
                  <Show when={picker.open()}>
                    <div
                      class="tl-menu tl-session-menu"
                      role="menu"
                      onClick={stopMenuClick}
                      onKeyDown={stopMenuActivationKey}
                    >
                      <For each={props.otherSessions?.() ?? []}>
                        {(other) => (
                          <button
                            type="button"
                            class="tl-menu-item"
                            role="menuitem"
                            title={other.name}
                            onClick={() => {
                              picker.close();
                              props.onSwitchSession?.(other.name, other.owner);
                            }}
                          >
                            <span class="tl-session-menu-label">{other.label ?? other.name}</span>
                          </button>
                        )}
                      </For>
                    </div>
                  </Show>
                </span>
              </Show>
              <div class="tl-bar-sub">
                <span class="tl-bar-state" data-s={subtitle().dot} aria-hidden="true" />
                <span class="tl-bar-sub-text">{subtitle().text}</span>
                {/* THE badge, on both views (ADR-0016), beside the state it
                  qualifies. It shows the worst of every channel this surface
                  can honestly report, and opens the panel that says which. */}
                <Show when={props.status}>
                  {(s) => (
                    <StatusDot
                      class="tl-conn-badge"
                      channels={s().channels}
                      only={SESSION_CHANNELS}
                      onOpen={s().onOpen}
                    />
                  )}
                </Show>
              </div>
            </div>
            {/* Public-link readers (design 2026-10-06, "What the owner
              sees"): how many are reading this conversation without signing
              in, and one click to end every link on it. No confirmation, the
              same as a kill: the person reaching for Stop has just seen
              someone they did not expect. */}
            {/* Who else has the session open (ADR-0043): the owner, a
              guest, or the owner's other account. Names, unlike the
              anonymous link count beside it. */}
            <Show when={present()}>
              <span class="tl-bar-present" role="status" title={present()}>
                <span class="tl-sr-only">{present()}</span>
                <For each={others()}>
                  {(o) => (
                    <span class="tl-bar-present-who" aria-hidden="true">
                      <span class="tl-bar-present-dot" data-who={o.color} />
                      {o.p.mode === "ro" ? `${o.p.name} (watching)` : o.p.name}
                    </span>
                  )}
                </For>
              </span>
            </Show>
            <Show when={linkViewers()}>
              <span class="tl-bar-visitors" role="status">
                <span class="tl-bar-visitors-text">{linkViewers()}</span>
                <button
                  type="button"
                  class="tl-bar-visitors-stop"
                  title="Revoke every public link on this session"
                  onClick={() => props.onStopLinks?.()}
                >
                  Stop
                </button>
              </span>
            </Show>
            {/* Terminal controls, in the order the vanilla page's floating
              cluster uses them: size, then the two things you put INTO the
              session. Hidden on a coarse pointer, where a two-finger pinch sets
              the font and the soft keys carry the rest, and in the TEXT view
              (design 2026-08-17 decision 6): A−/A+ size a terminal you are not
              looking at, and Upload/Paste would type a path into it. */}
            <Show when={!coarse() && mode() === "terminal"}>
              <span class="tl-term-tools">
                <button
                  class="tl-icon-btn tl-font-btn"
                  aria-label="Smaller terminal font"
                  title="Smaller terminal font"
                  onClick={() => stepFont(-1)}
                >
                  A&#8722;
                </button>
                <button
                  class="tl-icon-btn tl-font-btn"
                  aria-label="Larger terminal font"
                  title="Larger terminal font"
                  onClick={() => stepFont(1)}
                >
                  A+
                </button>
                {/* Upload and Paste both end by TYPING a path or the clipboard into
                  the pty, so a read-only client cannot complete either — and an
                  upload is the worse half: it files the image in the session's
                  gallery first, so leaving it enabled while watching means a
                  half-done action (the image lands, the path never arrives).
                  Disabled rather than hidden, so the bar keeps its shape and the
                  tooltip says why. */}
                <button
                  class="tl-icon-btn tl-upload-btn"
                  aria-label="Upload image"
                  disabled={watch()}
                  title={inertReason() || "Upload image"}
                  onClick={() => fileInput?.click()}
                >
                  <CameraIcon />
                  <span class="tl-btn-label">Upload</span>
                </button>
                <button
                  class="tl-icon-btn tl-paste-btn"
                  aria-label="Paste from clipboard"
                  disabled={watch()}
                  title={inertReason() || "Paste from clipboard"}
                  onClick={() => doPaste()}
                >
                  <ClipboardIcon />
                  <span class="tl-btn-label">Paste</span>
                </button>
              </span>
            </Show>
            {/* The Text view's own A−/A+, in the same place. They step the
              device-local text size a pinch sets (mobile/textzoom.ts), which is
              the only way to size the transcript on a desktop. Hidden on a
              coarse pointer for the same reason as the terminal's: the pinch. */}
            <Show when={!coarse() && mode() === "text"}>
              <span class="tl-term-tools">
                <button
                  class="tl-icon-btn tl-font-btn"
                  aria-label="Smaller text"
                  title="Smaller text"
                  onClick={() => stepTextSize(-1)}
                >
                  A&#8722;
                </button>
                <button
                  class="tl-icon-btn tl-font-btn"
                  aria-label="Larger text"
                  title="Larger text"
                  onClick={() => stepTextSize(1)}
                >
                  A+
                </button>
              </span>
            </Show>
            {/* ONE GROUP: the view icon and "…". The icon names the view it
              switches TO, so the Terminal view shows a Text icon in the same
              place, and the Text icon carries the conversation's unseen dot.
              setMode is what records the view.switched telemetry. */}
            <div class="tl-bar-group">
              {/* The session's browser, while it has one (the session list's
                `browser`). Opens the panel; pressed again, closes it. */}
              <Show when={props.browser?.()}>
                {(state) => (
                  <button
                    type="button"
                    class="tl-bar-group-btn tl-browser-indicator"
                    classList={{ on: browserOpen() }}
                    data-state={state()}
                    aria-pressed={browserOpen()}
                    aria-label={state() === "frozen" ? "Browser (paused)" : "Browser"}
                    title={
                      state() === "frozen"
                        ? "This session's browser, paused while idle. Opening it wakes it"
                        : "This session's browser"
                    }
                    onClick={() => (browserOpen() ? setBrowserOpen(false) : openBrowser("bar"))}
                  >
                    <BrowserGlyph />
                    <span class="tl-browser-indicator-dot" aria-hidden="true" />
                  </button>
                )}
              </Show>
              <button
                type="button"
                class="tl-bar-group-btn tl-view-toggle"
                aria-label={mode() === "text" ? "Terminal view" : "Text view"}
                title={mode() === "text" ? "Terminal view" : "Text view (alpha, still in testing)"}
                onClick={() => switchView(mode() === "text" ? "terminal" : "text")}
              >
                <Show when={mode() === "text"} fallback={<TextGlyph />}>
                  <TerminalGlyph />
                </Show>
                <Show when={textDot()}>
                  <span class="tl-activity-dot" aria-label="new activity" />
                </Show>
              </button>
              {/* "…" holds everything else the bar used to carry as buttons:
                Find, Images, Files and Watch, then the shell's own rows. At
                390px a back button, a title and this group are all there is
                room for, and a desktop draws the same header. */}
              <span class="tl-bar-menu" ref={barMenu.anchor}>
                <button
                  type="button"
                  class="tl-bar-group-btn tl-bar-menu-btn"
                  classList={{ "tl-watch-lens-drive": !!lens() && !watch() }}
                  aria-label="Session actions"
                  aria-haspopup="menu"
                  aria-expanded={barMenu.open()}
                  onClick={barMenu.toggle}
                >
                  <DotsGlyph />
                </button>
                <Show when={barMenu.open()}>
                  <div
                    class="tl-menu"
                    role="menu"
                    onClick={stopMenuClick}
                    onKeyDown={stopMenuActivationKey}
                  >
                    {/* Find searches the transcript, so it is a Text view row.
                      On a phone there is no chord to press, so the menu is
                      where it reaches a thumb. */}
                    <Show when={mode() === "text"}>
                      <button
                        class="tl-menu-item"
                        role="menuitem"
                        onClick={() => {
                          barMenu.close();
                          openFind();
                        }}
                      >
                        Find in session
                      </button>
                    </Show>
                    {/* The gallery is view-agnostic: every image the session
                      touched, whether you are reading the transcript or
                      driving the pty. */}
                    <button
                      class="tl-menu-item"
                      role="menuitem"
                      onClick={() => {
                        barMenu.close();
                        props.onOpenGallery?.();
                      }}
                    >
                      Images
                    </button>
                    <button
                      class="tl-menu-item"
                      role="menuitem"
                      onClick={() => {
                        barMenu.close();
                        preview.show();
                      }}
                    >
                      Files
                    </button>
                    <Show when={props.shareable?.()}>
                      <button
                        class="tl-menu-item"
                        role="menuitem"
                        onClick={() => {
                          barMenu.close();
                          props.onShare?.();
                        }}
                      >
                        Share…
                      </button>
                    </Show>
                    {/* Watch mode. Reachable from the TEXT view, because the
                      Terminal view's first show is what triggers the attach,
                      and an attach that has already happened read-write has
                      already claimed the grid. The bar is shared by both
                      views, so this menu is too. */}
                    <button
                      class="tl-menu-item tl-watch-item"
                      classList={{
                        "tl-watch-on": watch(),
                        // Driving in a LENS: what you type lands in someone
                        // else's session. The tint says whose.
                        "tl-watch-lens-drive": !!lens() && !watch(),
                      }}
                      role="menuitemcheckbox"
                      aria-checked={watch()}
                      title={watchTitle()}
                      onClick={() => {
                        barMenu.close();
                        toggleWatch();
                      }}
                    >
                      {watch() ? "✓ Watching" : "Watch only"}
                    </button>
                    {/* The shell's own items (Settings). display:contents keeps the
                      menu's layout while giving their clicks somewhere to bubble
                      to — the shell has no handle on this menu to close it.

                      Every row in there is a real <button>, so Enter and Space
                      both produce a click and the click is the only thing that
                      needs to close the menu. A key handler here would be worse
                      than redundant: Space activates a button on its KEYUP, and
                      the click is that keyup's default action, so closing on the
                      keyup would unmount the row before its own click existed.
                      The listener goes on through a ref for the same reason the
                      overlay backdrops do — the wrapper is not a control. */}
                    <span
                      style={{ display: "contents" }}
                      ref={dismissOnPress(() => barMenu.close())}
                    >
                      {props.menuExtra}
                    </span>
                  </div>
                </Show>
              </span>
            </div>
          </div>
        </BarSlot>
      </Show>

      {/* tl-kb-inline: while the TERMINAL view shows, this container does NOT
          reserve room for the soft keyboard. TerminalNative takes it off its own
          host instead (its `__tlKeyboardOffset` bridge, via
          terminal/viewport.ts), so the terminal never moves out from under the
          tap that opened the keyboard. The Text view keeps the reservation: its
          composer is out here. */}
      <main
        ref={views}
        class="tl-views"
        classList={{
          "tl-kb-inline": mode() === "terminal",
          "tl-browser-split": browserOpen() && browserLayout() === "side",
        }}
      >
        <section
          class="tl-view"
          classList={{ "tl-hidden": mode() !== "text" }}
          aria-hidden={mode() !== "text"}
          ref={textSection}
        >
          <SessionOwnerProvider value={foreignOwner}>
            <PresenceProvider value={presenceView}>
              <TextView
                onScreen={onScreen()}
                textShown={mode() === "text"}
                onLiveState={setTextLive}
                onTurnStarted={(at) => {
                  turnStartedAt = at;
                }}
                parked={store.parked()}
                events={store.events}
                rows={rows}
                background={props.background}
                claudeState={props.claudeState}
                agents={store.agents}
                tool={props.tool}
                pending={pending()}
                onSend={sendFromText}
                onStop={stop}
                onUnqueue={store.unqueue}
                onCancelQueued={store.cancelQueued}
                onEditQueuedStart={store.editQueuedStart}
                queuedEdit={store.editingQueued}
                onQueuedEditDraft={store.setQueuedDraft}
                onQueuedEditEnd={store.endQueuedEdit}
                onResolve={resolve}
                sendToTerminal={coarse() ? sendBytesToPty : undefined}
                onOpenPreview={(path) => void preview.open(path)}
                onKeys={store.answer}
                onPane={store.pane}
                onPaneDraft={store.paneDraft}
                onOpenRightNow={props.status?.onOpen}
                onAnswer={store.answerOne}
                notify={props.notify}
                onCommands={store.commands}
                pendingPrompts={store.pendingPrompts}
                opening={store.opening()}
                onLoadFull={store.fullResult}
                onLoadEarlier={async () => {
                  await store.loadEarlier();
                }}
                hasEarlier={store.hasEarlier()}
                onPinned={store.setPinnedToBottom}
                pinned={store.pinned()}
                onOpenTerminal={() => switchView("terminal")}
                stream={store.stream}
                noMod={store.noMod()}
                claudeExited={store.claudeExited()}
                starting={store.starting()}
                sessionState={store.state()}
                onListDir={listDir}
                session={session()}
                me={props.me?.() ?? ""}
                showPromptSource={props.prefs?.prefs().textView.showPromptSource}
                harness={modelHarness(props.tool?.())}
                onSetModel={setModel}
                suspended={() => props.suspended?.() ?? false}
                // A shell has no transcript, and session-events registers only
                // Claude's (a Codex stream answers 404).
                noTranscript={
                  props.tool?.() === "shell"
                    ? "shell"
                    : props.tool?.() === "codex"
                      ? "codex"
                      : undefined
                }
                onSetMode={(m) =>
                  setSessionMode({ session: session(), owner: foreignOwner, mode: m })
                }
                stampedModel={piReading()}
                modelOffer={piOffer()}
                onAttach={attachFiles}
                inertReason={inertReason()}
                // The line's Take control: the same toggle the header's Watch
                // button flips, offered where the line says this device is only
                // watching.
                onTakeControl={watchOnlyShare() ? undefined : () => toggleWatch()}
                register={(api) => (composer = api)}
                browser={browserCards}
              />
            </PresenceProvider>
          </SessionOwnerProvider>
        </section>
        <section
          class="tl-view"
          classList={{ "tl-hidden": mode() !== "terminal" }}
          aria-hidden={mode() !== "terminal"}
          onWheel={() => visit?.scroll()}
          onTouchMove={() => visit?.scroll()}
          onCopy={() => visit?.copy()}
        >
          {/* The terminal the lobby draws itself, and the only one there is
              since term.html was deleted.

              What that does NOT claim is parity with the page it replaced.
              Clickable web links, the held-input decoration overlay,
              flow-control accounting, OSC 52 clipboard and live A−/A+ font
              resizing went with it, and sixel went on purpose (the de-iframe
              plan supersedes ADR-0004). Those are gaps to close here, not a
              reason to keep a second terminal: a way back that nobody
              maintains is a second thing to break.

              One gap has been made honest rather than closed. The Settings
              toggle for flow control went on 2026-09-06, because it wrote
              `tl-flow-control` and the accounting on this list is what would
              have read it. Porting the accounting means bringing that control
              back with it. */}
          {/* Held back while a preload resolves to a watch, and only then: the
              attach it would make pins the session's grid for life, and the
              slot is on its way out (see the `failed` report above). Every
              other mount, preload included, renders its terminal here. */}
          <Show when={!(preloading() && watch())}>
            <TerminalNative
              onInput={(data) => visit?.input(data)}
              args={terminalFrameArgs(session(), {
                cmd: props.creating ? props.newCommand?.() : undefined,
                model: props.creating ? props.newLaunch?.().model : undefined,
                effort: props.creating ? props.newLaunch?.().effort : undefined,
                dir: props.dir || undefined,
                owner: props.owner || undefined,
                watch: watch(),
                // READ LIVE, and `pre` ends the moment the user commits. The
                // socket already open keeps the args it was opened with —
                // nothing here reconnects one, and its tmux client is promoted
                // server-side by the grid call `claimGrid` makes
                // (tmux-api/grid_size.go clears ignore-size in front of its
                // sizing work). What this changes is the NEXT connect.
                //
                // A mount that kept `pre` for life re-attached as a PRELOAD
                // every time its socket came back, and a preload client cannot
                // size the session's window: tmux ignores it, and the pin's
                // hook filters it out (sessionio/grid.go `gridHook`). Measured
                // on this box 2026-09-12 — a session parked 30 s off screen,
                // which is the battery saver dropping the socket
                // (terminal/battery.ts), came back `attached,ignore-size` and
                // sat inside the 60-column window a phone had left while its
                // terminal drew 144 columns around it. Switching to Text and
                // back was the only thing that moved it, because that is
                // another fit and another claim.
                //
                // A watch still takes the slot back if one ever resolves: both
                // ride arg5 and asking for both throws.
                preload: preloading() && !watch(),
              })}
              watch={watch}
              // Asked after a drop. A session renamed since this view last
              // heard is still found: by its birth name, which the list
              // carries. An owner not known yet matches any, the safe way.
              sessionExists={async () => {
                const name = session();
                const owner = foreignOwner ?? props.me?.() ?? "";
                const list = await listSessions({ fresh: true });
                return list.some(
                  (s) =>
                    (s.name === name || s.bornAs === name) &&
                    (!owner || s.owner === undefined || s.owner === owner),
                );
              }}
              // THE SIZE OF THE SESSION'S OWN WINDOW, which this terminal draws
              // at while it is watching instead of filling its tile. Handed
              // straight through: the lobby polls it, `fitTarget` decides what
              // to do with it, and this view's only part is that the two
              // questions it answers — whether this client watches, and how big
              // the session is — arrive at the terminal together.
              grid={props.grid ?? (() => null)}
              // The bridges are named globals, so a hidden session owning them
              // would take the soft keys and paste with it. They follow the
              // session on screen even while it shows its TEXT view, because
              // that is the pty the composer's "send to terminal" means.
              ownsBridges={onScreen()}
              // WHICH of the visible views is the one being typed into, which
              // `onScreen()` above cannot say in a workspace: four tiles are on
              // screen and one holds the keyboard. The terminal needs it for
              // two things it used to decide from visibility alone — taking DOM
              // focus at boot, and claiming its six `window.__tl*` handles,
              // which it installs from inside an async mount where
              // `lib/ownwhile.ts`'s context gate cannot reach them. Everything
              // else about this terminal still follows `onScreen`: an unfocused
              // tile is attached, fitted, sized and read, exactly like the
              // focused one.
              focused={focused()}
              // A DIFFERENT question from ownsBridges, which is `onScreen()`
              // alone: this one is also false while the TEXT view shows over a
              // terminal that stays mounted and stays attached.
              // terminal/attention.ts's `view` event is exactly its negation,
              // and both halves carry weight — the text view over the terminal,
              // and this session's whole slot CSS-hidden behind another session.
              active={mode() === "terminal" && onScreen()}
              // WHICH session rang is the caller's to add: this component is
              // handed `args`, not a name. It is in our own document, so the
              // name is ours to supply and there is nothing to validate.
              onAttention={(kind) => noteAttention(kind, session())}
              // Which session's window to size, and whether this device may say
              // so at all, both belong here for the same reason `onAttention`'s
              // name does: the terminal is handed `args`, not a session.
              onGrid={claimGrid}
              // Only the session ON SCREEN speaks for the terminal channel.
              // Every visited session stays mounted, so without this guard a
              // hidden tab's terminal would keep overwriting the badge for the
              // one being looked at.
              onConn={(r) => {
                // The preload's own half is NOT gated on being on screen: a
                // preload is hidden by definition, and its slot is waiting to
                // hear whether this attach landed.
                notePreload(r);
                if (onScreen()) props.status?.onTerminalConn(r);
              }}
              // BOTH levers. Without the ask, the badge and Run check could only
              // ever read what the terminal had volunteered on its last change,
              // so a session returning to the screen above an already-open
              // terminal sat on "not reporting" (ADR-0016).
              onReady={(control) => {
                terminalRetry = control.reconnect;
                terminalAsk = control.ask;
                terminalCopy = control.copy;
              }}
            />
          </Show>
        </section>
        {/* Beside the view on a desktop, the view giving up the right of the
            pane (`.tl-browser-split`); over the whole pane when it is under
            720px wide; over the whole screen on a phone. */}
        <Show when={browserOpen()}>
          <BrowserPanel
            session={session()}
            owner={browserOwner()}
            state={() => props.browser?.()}
            onScreen={onScreen}
            canControl={canControlBrowser}
            phone={flip}
            full={() => browserLayout() === "full"}
            onStop={() => void store.interrupt()}
            onClose={() => setBrowserOpen(false)}
          />
        </Show>
      </main>

      {/* TERMINAL view only. The keys are terminal affordances — Tab, Esc, the
          arrows, Copy, Paste — and text mode has a text field, not a pty: they
          took a row above the keyboard for nothing (Viktor, 2026-08-17).
          Unmounting rather than hiding, so the toolbar's own cleanup hands
          --sk-h back to the view and the composer sits on the keyboard.

          On screen only, and that clause is load-bearing since the lobby began
          keeping sessions mounted: every mounted toolbar carries `id="soft-keys"`
          and publishes `--sk-h` from its own height, so a hidden one — measuring
          0 inside display:none — would take the reservation away from the
          toolbar you are actually looking at.

          THE FOCUSED tile, not every visible one, since workspaces landed. A
          landscape tablet is inside `coarse()` and outside `flip()`
          (mobile/pointer.ts: the flip query wants 720px or narrower), so 1024x768
          gets the full split view AND this row — three tiles meant three
          toolbars sharing one id and three writers of `--sk-h`, and closing any
          one of them ran its cleanup, which sets the variable to "0px" while the
          other two are still on screen. The remaining views then give the
          keyboard's room back and their bottom rows sit under the toolbar. One
          keyboard, one row, and it belongs to the tile the keyboard is typing
          into. */}
      <Show when={coarse() && mode() === "terminal" && focused()}>
        <SoftKeys
          send={(bytes) => {
            visit?.input(bytes);
            sendBytesToPty(bytes);
          }}
          onCopy={() => {
            visit?.copy();
            terminalCopy();
          }}
          onPaste={() => doPaste()}
          onDismissKeyboard={dismissKeyboard}
        />
      </Show>

      <Show when={image.dropActive()}>
        <div class="tl-drop-overlay" aria-hidden="true">
          {watch()
            ? inertReason()
            : mode() === "text"
              ? "Drop files — they attach to the message you are writing"
              : "Drop files — paths are typed into the session (images join its gallery)"}
        </div>
      </Show>

      <Show when={preview.isOpen()}>
        <FilePreview store={preview} />
      </Show>

      <Show when={finding()}>
        <FindInSession
          onSearch={store.search}
          onJump={jumpToEvent}
          onClose={() => setFinding(false)}
        />
      </Show>

      {/* The Upload button's picker. `capture` is deliberately absent: on a
          phone that would force the camera and skip the photo library, and the
          soft-key row owns upload on touch anyway. */}
      <input
        ref={fileInput}
        type="file"
        accept="image/*"
        multiple
        class="tl-hidden-input"
        aria-hidden="true"
        tabindex={-1}
        onChange={onFilesPicked}
      />
    </div>
  );
};
