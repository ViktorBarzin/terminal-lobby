import { createEffect, createSignal, type Accessor } from "solid-js";
import { track, type TlAttrs } from "../telemetry/track";
import { lsGet, lsSet } from "../lib/storage";
import { isT3Session, type Session } from "../types/lobby";

/**
 * Per-session, per-device view mode (design pillar #2 switch): persist just
 * `{mode}` keyed by session id in localStorage. Per-device is deliberate — the
 * same session may be terminal on a desktop and text on a phone (T3 template,
 * minus its terminalIds/groups/height).
 *
 * The DEFAULT is the text view, on every device (Viktor, 2026-10-03). It was
 * the terminal from 2026-08-19; before that a phone opened in text and a
 * desktop in the terminal. The terminal is a tap away on the bar.
 *
 * Storage records only a deviation from that default, so a browser holds
 * "terminal" for the sessions it was chosen for and inherits text for the rest.
 * Under the terminal default nothing was stored for a terminal session, so
 * those sessions now open in text; a stored "text" still reads as text and is
 * pruned the next time the switch is pressed.
 *
 * The T3 mode (specs/002-t3-mode) is the third view, and it belongs to T3 rows
 * alone: a T3 thread shows only in it, and a tmux session never offers it
 * (`mode.t3-for-t3-rows-only`). It is not stored, because a T3 row has no other
 * view to remember. So `isMode` still accepts only text and terminal, and a
 * "t3" a browser kept from the framed view ADR-0046 retired reads, on a tmux
 * session, as the default.
 */

export type ViewMode = "text" | "terminal" | "t3";

const TMUX_MODES: readonly ViewMode[] = ["text", "terminal"];
const T3_MODES: readonly ViewMode[] = ["t3"];

/** The views a session offers: T3 alone for a T3 row, Text and Terminal for
 *  every tmux session. */
export function viewModesFor(s: Pick<Session, "backend">): readonly ViewMode[] {
  return isT3Session(s) ? T3_MODES : TMUX_MODES;
}

const isMode = (v: string | null): v is ViewMode => v === "text" || v === "terminal";

const KEY_PREFIX = "tl:viewmode:v1:";

/**
 * The default view, everywhere. Kept as a function rather than inlined so the
 * rule has one name to change and one place to test.
 */
export function defaultMode(): ViewMode {
  return "text";
}

/**
 * The view a session opens in: what this device stored for it, or `fallback`.
 *
 * `fallback` is the default in force for THIS session, which is not always the
 * global one: a session with no Claude in it opens in the Terminal (Viktor,
 * 2026-11-23), because its Text view has nothing to show but a note pointing
 * there. SessionView decides which sessions those are.
 */
export function loadMode(session: string, fallback: ViewMode = defaultMode()): ViewMode {
  const stored = lsGet(KEY_PREFIX + session);
  return isMode(stored) ? stored : fallback;
}

export function saveMode(
  session: string,
  mode: ViewMode,
  fallback: ViewMode = defaultMode(),
  /** What the view being left was showing (telemetry/switchrecord.ts). */
  facts?: TlAttrs,
): void {
  track("view.switched", { ...facts, "tl.to": mode, "tl.session": session });
  // Prune the default so storage only records deviations (T3 partialize idea).
  // The default in force for this session, so picking the Text view on a
  // session that defaults to the Terminal is remembered.
  lsSet(KEY_PREFIX + session, mode === fallback ? null : mode);
}

/**
 * Move a session's view choice onto the name a rename gave it (ADR-0022).
 *
 * Storage records only a deviation from the default, so an absent key is a
 * session nobody chose for and there is nothing to move. Without this, reading
 * a session in the text view and having its first title land put the person
 * back in the terminal, with no way to tell what had happened.
 *
 * `lsSet` rather than `saveMode`, so a rename does not appear in the telemetry
 * as somebody pressing the switch.
 */
export function carryViewMode(from: string, to: string): void {
  if (from === to) return;
  const stored = lsGet(KEY_PREFIX + from);
  if (!isMode(stored)) return;
  lsSet(KEY_PREFIX + from, null);
  lsSet(KEY_PREFIX + to, stored);
}

export function createViewMode(
  session: Accessor<string>,
  /** This session's default view; the global one when absent. Read reactively,
   *  so a session whose Claude exits moves to the Terminal unless the person
   *  chose a view for it. */
  fallback: Accessor<ViewMode> = defaultMode,
): [Accessor<ViewMode>, (m: ViewMode, facts?: TlAttrs) => void, () => void] {
  const [mode, setMode] = createSignal<ViewMode>(loadMode(session(), fallback()));
  // Re-hydrate when the session changes (each session has its own last view),
  // and when its default does.
  createEffect(() => setMode(loadMode(session(), fallback())));

  const set = (m: ViewMode, facts?: TlAttrs) => {
    setMode(m);
    saveMode(session(), m, fallback(), facts);
  };
  const toggle = () => set(mode() === "text" ? "terminal" : "text");
  return [mode, set, toggle];
}
