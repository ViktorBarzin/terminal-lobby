/**
 * The ways out of the lobby to a T3 thread (specs/002-t3-mode,
 * `mode.open-elsewhere`). Selecting a T3 row shows it in the lobby's own T3
 * pane (components/T3Pane.tsx); these are the row menu's and the pane header's
 * "Open in new tab" and "Open in T3 app".
 */

/** The links of one T3 thread, as a fresh create carries them. */
export interface T3Target {
  url: string;
  appUrl: string;
  /** What the pane calls it until a poll lists the row. */
  title?: string;
}

/** Open a URL in a new tab with no handle back to this page. */
export function openInBrowser(url: string): void {
  window.open(url, "_blank", "noopener");
}

/** How long the hidden launch frame stays: long enough for the browser to
 *  hand the link to the app or show its "Open T3 Code?" prompt. */
const LAUNCH_FRAME_MS = 5_000;

/**
 * Hand an app link to the T3 app (`mode.open-elsewhere`). On a desktop the
 * link goes through a hidden frame: pointing the lobby page itself at
 * t3code:// counts as leaving it in Chrome and drops the lobby's live
 * connections, so the tab stopped answering after "Open in T3 app". On a
 * phone the page itself navigates, because iOS Safari opens apps only from a
 * top-level navigation and the page goes to the background anyway.
 */
export function launchApp(
  appUrl: string,
  deps: { coarsePointer: boolean; assign: (url: string) => void },
): void {
  if (deps.coarsePointer) {
    deps.assign(appUrl);
    return;
  }
  const frame = document.createElement("iframe");
  frame.dataset.t3AppLaunch = "";
  frame.style.display = "none";
  frame.setAttribute("src", appUrl);
  document.body.appendChild(frame);
  setTimeout(() => frame.remove(), LAUNCH_FRAME_MS);
}

/** How the page hands a link to the T3 app. An object so a test can stand
 *  in for the navigation, which jsdom does not perform. */
export const t3Nav = {
  toApp(appUrl: string): void {
    launchApp(appUrl, {
      coarsePointer: window.matchMedia?.("(pointer: coarse)").matches === true,
      assign: (url) => {
        window.location.href = url;
      },
    });
  },
};

/** Hand the thread to the T3 app. */
export function openInApp(appUrl: string): void {
  if (appUrl) t3Nav.toApp(appUrl);
}
