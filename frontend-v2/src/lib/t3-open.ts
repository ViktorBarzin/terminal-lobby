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

/** How the page hands a link to the T3 app. An object so a test can stand
 *  in for the navigation, which jsdom does not perform. */
export const t3Nav = {
  toApp(appUrl: string): void {
    window.location.href = appUrl;
  },
};

/** Hand the thread to the T3 app. */
export function openInApp(appUrl: string): void {
  if (appUrl) t3Nav.toApp(appUrl);
}
