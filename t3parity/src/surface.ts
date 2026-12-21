// The two places a check runs: T3 at its own address (native) and T3 framed in
// the lobby's session pane (pane).
//
// The pane has two modes. `lobby` drives the real lobby: it selects the T3 row
// and uses the iframe the lobby draws. `synthetic` serves a one-iframe page at
// the lobby's own origin through page.route, with the iframe attributes from
// the lobby contract, so the infra adapters (T3's CSP `frame-ancestors` and the
// dropped X-Frame-Options) can be proven before a lobby release, and again on
// every T3 upgrade.

import type { Frame, Page } from 'playwright';

export type SurfaceKind = 'native' | 'pane';
export type FrameMode = 'lobby' | 'synthetic';
export type Surface = { kind: SurfaceKind; page: Page; frame: Frame };

/** The iframe `allow` list the lobby contract fixes (mode.frame-permissions). */
export const PANE_ALLOW =
  'microphone; camera; display-capture; clipboard-read; clipboard-write; fullscreen; publickey-credentials-get; publickey-credentials-create; geolocation';

export const SYNTHETIC_PANE_PATH = '/__t3parity';

/**
 * Markup the lobby already draws (frontend-v2 SessionCard.tsx and T3Pane.tsx).
 * A row carries its session name in `data-name`; a T3 row's name is the lobby
 * alias (`t3_` and 12 characters), which the session list maps to the thread.
 */
export const LOBBY_T3_ROW = (alias: string) => `.tl-card[data-name="${alias}"]`;
export const LOBBY_T3_PANE = 'iframe.tl-t3-frame';
export const LOBBY_OPEN_IN_NEW_TAB = '.tl-session-bar[data-mode="t3"] button[aria-label="Open in new tab"]';

const escapeAttr = (s: string) => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');

export function syntheticPaneHtml(src: string): string {
  return [
    '<!doctype html>',
    '<html><head><meta charset="utf-8"><title>t3parity pane</title>',
    '<style>html,body{margin:0;height:100%}iframe{display:block;border:0;width:100%;height:100%}</style>',
    '</head><body>',
    `<iframe id="t3" src="${escapeAttr(src)}" allow="${PANE_ALLOW}"></iframe>`,
    '</body></html>',
  ].join('');
}

export type SurfaceOptions = {
  t3Host: string;
  lobby: string;
  frame: FrameMode;
  /** `<environmentId>/<threadId>`; lobby mode needs it to pick the row. */
  thread: { environmentId: string; threadId: string } | null;
};

/** GET /api/sessions/sessions on the lobby; `fresh` skips tmux-api's 5 s cache. */
export function lobbySessionsUrl(lobby: string): string {
  return `${new URL(lobby).origin}/api/sessions/sessions?fresh=1`;
}

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null;

/** The alias of the lobby's row for a T3 thread, from the GET /sessions body. */
export function t3RowAlias(rows: unknown, threadId: string): string {
  if (!Array.isArray(rows)) throw new Error('the lobby session list is not a list');
  for (const row of rows) {
    if (isRecord(row) && row['backend'] === 't3' && row['t3ThreadId'] === threadId && typeof row['name'] === 'string') {
      return row['name'];
    }
  }
  throw new Error(`the lobby lists no T3 row for thread ${threadId}; open it in T3 or the lobby once so it joins the T3 list`);
}

async function iframeFrame(page: Page, selector: string): Promise<Frame> {
  const handle = await page.waitForSelector(selector, { timeout: 20_000 });
  const frame = await handle.contentFrame();
  if (frame === null) throw new Error(`${selector} has no content frame`);
  return frame;
}

export async function openNative(page: Page, opts: SurfaceOptions, path: string): Promise<Surface> {
  await page.goto(`${opts.t3Host}${path}`);
  return { kind: 'native', page, frame: page.mainFrame() };
}

export async function openPane(page: Page, opts: SurfaceOptions, path: string): Promise<Surface> {
  const lobbyOrigin = new URL(opts.lobby).origin;
  if (opts.frame === 'synthetic') {
    const html = syntheticPaneHtml(`${opts.t3Host}${path}`);
    await page.route(
      (url) => url.origin === lobbyOrigin && url.pathname === SYNTHETIC_PANE_PATH,
      (route) => route.fulfill({ status: 200, contentType: 'text/html; charset=utf-8', body: html }),
    );
    await page.goto(`${lobbyOrigin}${SYNTHETIC_PANE_PATH}`);
    return { kind: 'pane', page, frame: await iframeFrame(page, 'iframe#t3') };
  }
  if (opts.thread === null) throw new Error('--frame lobby needs --thread <environmentId>/<threadId> to select the T3 row');
  await page.goto(opts.lobby);
  const res = await page.request.get(lobbySessionsUrl(opts.lobby));
  if (!res.ok()) throw new Error(`GET ${lobbySessionsUrl(opts.lobby)}: ${res.status()}`);
  const alias = t3RowAlias(await res.json(), opts.thread.threadId);
  await page.click(LOBBY_T3_ROW(alias), { timeout: 20_000 });
  const frame = await iframeFrame(page, LOBBY_T3_PANE);
  if (path !== `/${opts.thread.environmentId}/${opts.thread.threadId}`) await frame.goto(`${opts.t3Host}${path}`);
  return { kind: 'pane', page, frame };
}

export function openSurface(kind: SurfaceKind, page: Page, opts: SurfaceOptions, path: string): Promise<Surface> {
  return kind === 'native' ? openNative(page, opts, path) : openPane(page, opts, path);
}
