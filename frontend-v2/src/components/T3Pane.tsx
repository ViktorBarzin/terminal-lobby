import {
  createEffect,
  createMemo,
  createSignal,
  on,
  onCleanup,
  onMount,
  Show,
  untrack,
  type Accessor,
  type Component,
  type JSX,
} from "solid-js";
import { Portal } from "solid-js/web";
import { track } from "../telemetry/track";
import { openInApp, openInBrowser } from "../lib/t3-open";
import { openShare } from "../store/share-dialog";
import { ExternalLinkIcon, LinkIcon, T3Glyph } from "./Icons";
import {
  T3_FRAME_ALLOW,
  T3_LOAD_TIMEOUT_MS,
  t3OpenFailure,
  type T3OpenCause,
  type T3PaneTarget,
  type T3PaneThread,
} from "./t3pane.logic";

/**
 * The T3 pane (specs/002-t3-mode): the selected T3 thread in T3's own web
 * client, framed from the owner's T3 host by its deep link.
 *
 * ONE IFRAME FOR THE TAB. App mounts the pane once, outside the keepalive
 * slots, and the frame follows the selection by assigning `src` (research.md
 * R9). The assignment is imperative rather than a reactive `src={}` because a
 * re-select of the same row has to navigate again after the person moved to
 * another thread in T3's own sidebar, which the lobby cannot see (T3 changes
 * threads with pushState). It does so only when the frame was touched since
 * its last navigation, so a plain re-tap on a phone costs no reload.
 *
 * The frame is never focused on select: while it has focus the lobby's
 * shortcuts do not fire. The header's controls are buttons, so a click there
 * takes focus back to the lobby.
 *
 * WHAT "NOT ANSWERING" CAN SEE (`mode.unreachable`). A cross-origin frame fires
 * `load` for an error page too: the browser's own, the ingress's 502, and
 * t3-dispatch's 503 while T3 starts. So the 10 s clock catches a hang and the
 * frame's own error covers it. The row's `t3.stale` only says tmux-api's MCP
 * poll of T3 failed, which a busy T3 also causes while its web page works, so
 * a stale row gets a note with Retry above the frame and never covers or
 * reloads it, and it is not counted as a failed open: T3LobbyCallsFailing
 * counts failed polls. The pane sends no request of its own: without the
 * sign-in cookie a probe only ever reached forward-auth, never T3.
 */
export const T3Pane: Component<{
  /** The selected T3 thread, or null when the selection is a tmux session. */
  target: Accessor<T3PaneTarget | null>;
  /** On screen: a T3 row is selected, and on a phone the pane is the view. */
  visible: boolean;
  /** Bumped on every activation, a re-select of the same row included. */
  nonce: Accessor<number>;
  /** The shell's bar strip (App.tsx `barHost`). */
  barHost?: HTMLElement;
  /** The phone's back button. */
  leading?: JSX.Element;
  /** Retry also re-reads the list, so a row that is no longer stale says so. */
  onRetry?: () => void;
}> = (props) => {
  /** The thread the frame holds. A tmux selection keeps the last one, so the
   *  hidden frame stays loaded and coming back to it costs no reload. */
  const thread = createMemo<T3PaneThread | null>((prev) => {
    const t = props.target();
    if (t === null) return prev;
    return t.kind === "thread" ? t : null;
  }, null);
  const frameUrl = (): string | undefined => thread()?.frameUrl;

  const [frame, setFrame] = createSignal<HTMLIFrameElement>();
  const [timedOut, setTimedOut] = createSignal(false);
  const [errored, setErrored] = createSignal(false);

  /** What the overlay says, if anything. Someone else's thread opens nothing,
   *  so nothing about it can fail. */
  const cause = (): T3OpenCause | null => {
    const t = thread();
    if (!t || t.owner) return null;
    return t3OpenFailure({
      missingUrl: !t.frameUrl,
      errored: errored(),
      timedOut: timedOut(),
    });
  };

  // ---- one attempt: a navigation, or a thread selected with nothing to frame
  /** The URL and element of the last navigation. */
  let lastUrl: string | undefined;
  let lastEl: HTMLIFrameElement | undefined;
  let lastAlias: string | undefined;
  /** Focus went into the frame since its last navigation. */
  let touched = false;
  /** This attempt has been counted (`observe.t3-open-failures`). */
  let reported = false;

  const report = (cause: T3OpenCause): void => {
    if (reported) return;
    reported = true;
    track("t3.open_failed", { "tl.cause": cause });
  };
  /** Count the current failure under its cause. */
  const reportFailure = (): void => {
    const c = untrack(cause);
    if (c) report(c);
  };

  // ---- the load clock, held while the tab is hidden -------------------------
  let timer: ReturnType<typeof setTimeout> | undefined;
  let waiting = false;
  let remaining = 0;
  let armedAt = 0;
  const disarm = (): void => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  };
  const arm = (): void => {
    if (!waiting || timer !== undefined || document.visibilityState === "hidden") return;
    armedAt = Date.now();
    timer = setTimeout(() => {
      timer = undefined;
      waiting = false;
      setTimedOut(true);
      reportFailure();
    }, remaining);
  };
  const onVisibility = (): void => {
    if (document.visibilityState === "hidden") {
      if (timer === undefined) return;
      disarm();
      remaining = Math.max(0, remaining - (Date.now() - armedAt));
    } else arm();
  };

  const newAttempt = (alias: string | undefined): void => {
    lastAlias = alias;
    reported = false;
    setTimedOut(false);
    setErrored(false);
  };

  /** What a thread shows the moment it is opened, before any load. */
  const reportAtOnce = (t: T3PaneThread): void => {
    if (t.owner) return;
    const missing = !t.frameUrl;
    const c = t3OpenFailure({
      missingUrl: missing,
      errored: false,
      timedOut: false,
    });
    if (c) report(c);
  };

  const navigate = (el: HTMLIFrameElement, url: string): void => {
    newAttempt(untrack(thread)?.alias);
    lastUrl = url;
    lastEl = el;
    touched = false;
    el.src = url;
    disarm();
    waiting = true;
    remaining = T3_LOAD_TIMEOUT_MS;
    arm();
  };

  /** The selected T3 thread's alias; undefined while a tmux row is selected. */
  const selAlias = (): string | undefined => {
    const t = props.target();
    return t?.kind === "thread" ? t.alias : undefined;
  };
  /** The selection moved since the last activation. App bumps the nonce on
   *  every activation, a tmux row's included, so only a bump that did NOT move
   *  the selection is a re-tap of the thread on screen. Going to a tmux row
   *  and back keeps the frame where the person left it in T3. */
  let movedSinceBump = false;

  createEffect(
    on([frame, thread, () => props.nonce(), selAlias], ([el, t, n, sel], prev) => {
      if (prev !== undefined && sel !== prev[3]) movedSinceBump = true;
      const bumped = prev !== undefined && n !== prev[2];
      const retap = bumped && !movedSinceBump && sel !== undefined && sel === t?.alias;
      if (bumped) movedSinceBump = false;
      if (!t) {
        lastAlias = undefined;
        return;
      }
      const url = t.frameUrl;
      const reopen = retap && touched;
      if (el && url && (url !== lastUrl || el !== lastEl || reopen)) navigate(el, url);
      else if (t.alias !== lastAlias) newAttempt(t.alias);
      reportAtOnce(t);
    }),
  );

  const retry = (): void => {
    const el = frame();
    const url = frameUrl();
    if (el && url) navigate(el, url);
    else newAttempt(thread()?.alias);
    const t = thread();
    if (t) reportAtOnce(t);
    props.onRetry?.();
  };

  onMount(() => {
    const onBlur = (): void => {
      const el = frame();
      if (el && document.activeElement === el) touched = true;
    };
    window.addEventListener("blur", onBlur);
    document.addEventListener("visibilitychange", onVisibility);
    onCleanup(() => {
      window.removeEventListener("blur", onBlur);
      document.removeEventListener("visibilitychange", onVisibility);
      disarm();
    });
  });

  /** A load ends the clock, and a late one takes back a timeout or an error:
   *  the frame answered after all. */
  const onLoad = (): void => {
    waiting = false;
    disarm();
    setTimedOut(false);
    setErrored(false);
  };
  const onError = (): void => {
    waiting = false;
    disarm();
    setErrored(true);
    reportFailure();
  };

  /** The frame. Navigated once from its ref, before it is in the document, so
   *  it never loads about:blank first; the effect above moves it after. */
  const Frame: Component = () => {
    let mine: HTMLIFrameElement | undefined;
    onCleanup(() => {
      if (frame() === mine) setFrame(undefined);
      disarm();
      waiting = false;
    });
    return (
      <iframe
        class="tl-t3-frame"
        allow={T3_FRAME_ALLOW}
        title={thread()?.title ?? "T3"}
        ref={(el) => {
          mine = el;
          const url = untrack(frameUrl);
          if (url) navigate(el, url);
          setFrame(el);
        }}
        onLoad={onLoad}
        onError={onError}
      />
    );
  };

  const host = props.barHost;
  const BarSlot: Component<{ children: JSX.Element }> = (p) =>
    host ? <Portal mount={host}>{p.children}</Portal> : <>{p.children}</>;

  return (
    <div class="tl-t3-pane" classList={{ "tl-hidden": !props.visible }}>
      {/* The bar heads the pane only while it is on screen, as a SessionView's
          does only while it is focused: there is one strip for the tab. */}
      <Show when={props.visible ? props.target() : null}>
        {(t) => (
          <BarSlot>
            <div class="tl-session-bar" data-mode="t3">
              {props.leading}
              <div class="tl-bar-head">
                <span class="tl-bar-title" title={t().title}>
                  {t().title}
                </span>
              </div>
              <Show when={thread()}>
                {(th) => (
                  <span class="tl-t3-actions">
                    <button
                      type="button"
                      class="tl-icon-btn tl-t3-action"
                      aria-label="Open in new tab"
                      title="Open in new tab"
                      onClick={() => openInBrowser(th().openUrl)}
                    >
                      <ExternalLinkIcon />
                      <span class="tl-btn-label">Open in new tab</span>
                    </button>
                    <Show when={th().appUrl}>
                      <button
                        type="button"
                        class="tl-icon-btn tl-t3-action"
                        aria-label="Open in T3 app"
                        title="Open in T3 app"
                        onClick={() => openInApp(th().appUrl)}
                      >
                        <T3Glyph />
                        <span class="tl-btn-label">Open in T3 app</span>
                      </button>
                    </Show>
                    <Show when={th().shareable}>
                      <button
                        type="button"
                        class="tl-icon-btn tl-t3-action"
                        aria-label="Share link"
                        title="Share link"
                        onClick={() => openShare({ name: th().alias })}
                      >
                        <LinkIcon />
                        <span class="tl-btn-label">Share link</span>
                      </button>
                    </Show>
                  </span>
                )}
              </Show>
            </div>
          </BarSlot>
        )}
      </Show>
      <Show when={thread()?.stale && !thread()?.owner && !cause()}>
        <div class="tl-t3-stale" role="status">
          <span>
            The lobby can't reach your T3 right now. If the page below shows an error, try again.
          </span>
          <button type="button" class="tl-set-btn" onClick={retry}>
            Retry
          </button>
        </div>
      </Show>
      <Show when={frameUrl()}>
        <Frame />
      </Show>
      <Show when={thread()?.owner}>
        {(owner) => (
          <div class="tl-t3-note" role="status">
            This thread is in {owner()}'s T3. Only its owner sees it here.
          </div>
        )}
      </Show>
      <Show when={props.target()?.kind === "gone"}>
        <div class="tl-t3-note" role="status">
          This thread was closed or archived in T3.
        </div>
      </Show>
      <Show when={cause()}>
        <div class="tl-t3-unreachable" role="alert">
          <p>T3 is not answering</p>
          <button type="button" class="tl-set-btn" onClick={retry}>
            Retry
          </button>
        </div>
      </Show>
    </div>
  );
};
