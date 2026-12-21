// Runs the T3 feature checklist twice, natively and in the lobby's pane, and
// writes specs/002-t3-mode/t3-features-results.md (requirement mode.native-parity).
//
// Usage:
//   homelab browser as vbarzin --reason "t3 parity run" --format json \
//     | node src/run.ts --storage-state - --frame synthetic [--thread <env>/<id>]
//   homelab browser as --end vbarzin
//
// Both runs share one browser context, so cookies, localStorage and IndexedDB
// are the same in both (cap.storage). Permissions are granted to the T3 host
// and to the lobby origin: a frame's permission is decided at the top level.

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { parseArgs } from 'node:util';
import { type Browser, type BrowserContext, type BrowserContextOptions, chromium, type Page, webkit } from 'playwright';
import { type Item, parseChecklist } from './checklist.ts';
import { FRAME_FORBIDDEN } from './checks/caps.ts';
import { buildChecks } from './checks/index.ts';
import { threadPath, within } from './checks/page.ts';
import type { Check, Ctx } from './checks/types.ts';
import type { Binding } from './generate.ts';
import {
  type ItemResult,
  type Observation,
  parsePhoneNotes,
  renderResults,
  SHOTS_DIR,
  type VerdictInput,
  verdictOf,
} from './results.ts';
import { type FrameMode, LOBBY_OPEN_IN_NEW_TAB, openSurface, type Surface, type SurfaceKind, type SurfaceOptions } from './surface.ts';

export type Thread = { environmentId: string; threadId: string };

export function parseThread(value: string | undefined): Thread | null {
  if (value === undefined) return null;
  const parts = value.split('/');
  const [environmentId, threadId] = parts;
  if (parts.length !== 2 || !environmentId || !threadId) throw new Error(`--thread ${JSON.stringify(value)}: expected <environmentId>/<threadId>`);
  return { environmentId, threadId };
}

/** Why an item is reported as manual instead of run, or null to run it. */
export function skipReason(
  check: Pick<Check, 'mutates'> | undefined,
  opts: { allowMutations: boolean; thread: Thread | null },
): string | null {
  if (check === undefined) return 'no automated check';
  if (!check.mutates) return null;
  if (!opts.allowMutations) return 'changes T3 state; runs only with --allow-mutations';
  if (opts.thread === null) return 'changes T3 state; needs a scratch thread in --thread';
  return null;
}

const CHECK_TIMEOUT_MS = 90_000;
const PERMISSIONS = ['microphone', 'camera', 'clipboard-read', 'clipboard-write', 'geolocation', 'notifications'];
const CHROMIUM_ARGS = [
  '--use-fake-ui-for-media-stream',
  '--use-fake-device-for-media-stream',
  '--auto-select-desktop-capture-source=Entire screen',
];

const errorText = (e: unknown) => (e instanceof Error ? (e.message.split('\n')[0] ?? e.message) : String(e));

async function readStdin(): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of process.stdin) chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(String(chunk)));
  return Buffer.concat(chunks).toString('utf8');
}

type StorageState = Exclude<BrowserContextOptions['storageState'], string | undefined>;

/** The Playwright storage state `homelab browser as --format json` prints. */
function parseStorageState(text: string): StorageState {
  const v: unknown = JSON.parse(text);
  const cookies: unknown = typeof v === 'object' && v !== null ? Reflect.get(v, 'cookies') : undefined;
  const origins: unknown = typeof v === 'object' && v !== null ? Reflect.get(v, 'origins') : undefined;
  if (!Array.isArray(cookies) || !Array.isArray(origins))
    throw new Error('--storage-state -: stdin is not a Playwright storage state ({"cookies": [...], "origins": [...]})');
  // Playwright checks each cookie and origin entry when the context opens.
  return { cookies, origins } as StorageState;
}

function isBinding(v: unknown): v is Binding {
  if (typeof v !== 'object' || v === null) return false;
  const when: unknown = Reflect.get(v, 'when');
  return typeof Reflect.get(v, 'key') === 'string' && typeof Reflect.get(v, 'command') === 'string' && (when === undefined || typeof when === 'string');
}

type Environment = { environmentId: string; serverVersion: string };

async function preflight(t3Host: string): Promise<Environment> {
  const url = `${t3Host}/.well-known/t3/environment`;
  const res = await fetch(url);
  if (!res.ok) throw new Error(`GET ${url}: ${res.status}`);
  const body: unknown = await res.json();
  const field = (k: string): string => {
    const v: unknown = typeof body === 'object' && body !== null ? Reflect.get(body, k) : undefined;
    if (typeof v !== 'string') throw new Error(`${url} has no ${k}`);
    return v;
  };
  return { environmentId: field('environmentId'), serverVersion: field('serverVersion') };
}

async function grantAll(context: BrowserContext, origins: readonly string[]): Promise<string[]> {
  const refused: string[] = [];
  for (const origin of origins) {
    for (const permission of PERMISSIONS) {
      // WebKit knows fewer permissions than Chromium; one it refuses is listed, not fatal.
      await context.grantPermissions([permission], { origin }).catch(() => refused.push(`${permission}@${origin}`));
    }
  }
  return refused;
}

/** Whether the lobby pane's "Open in new tab" reaches the same thread at the T3 host. */
async function openInNewTab(page: Page, opts: SurfaceOptions): Promise<NonNullable<VerdictInput['openInNewTab']>> {
  if (opts.frame !== 'lobby' || opts.thread === null) return 'unchecked';
  const want = `${opts.t3Host}/${opts.thread.environmentId}/${opts.thread.threadId}`;
  try {
    const popup = page.context().waitForEvent('page', { timeout: 10_000 });
    await page.click(LOBBY_OPEN_IN_NEW_TAB, { timeout: 10_000 });
    const tab = await popup;
    await tab.waitForLoadState('domcontentloaded');
    const reached = tab.url().startsWith(want);
    await tab.close();
    return reached ? 'works' : 'missing';
  } catch {
    return 'missing';
  }
}

type Shot = { kind: SurfaceKind; png: Buffer };

async function main(): Promise<void> {
  const { values } = parseArgs({
    options: {
      't3-host': { type: 'string', default: 'https://t3.viktorbarzin.me' },
      lobby: { type: 'string', default: 'https://terminal.viktorbarzin.me' },
      frame: { type: 'string', default: 'synthetic' },
      thread: { type: 'string' },
      'storage-state': { type: 'string' },
      only: { type: 'string' },
      browser: { type: 'string', default: 'chromium' },
      shots: { type: 'string', default: 'failures' },
      out: { type: 'string', default: new URL('../../specs/002-t3-mode/t3-features-results.md', import.meta.url).pathname },
      checklist: { type: 'string', default: new URL('../../specs/002-t3-mode/t3-features.md', import.meta.url).pathname },
      bindings: { type: 'string', default: new URL('../data/bindings.json', import.meta.url).pathname },
      'phone-notes': { type: 'string' },
      'allow-mutations': { type: 'boolean', default: false },
      headed: { type: 'boolean', default: false },
    },
  });
  const t3Host = values['t3-host'].replace(/\/$/, '');
  const lobby = values.lobby.replace(/\/$/, '');
  const frame = values.frame;
  if (frame !== 'lobby' && frame !== 'synthetic') throw new Error('--frame is lobby or synthetic');
  const frameMode: FrameMode = frame;
  const browserName = values.browser;
  if (browserName !== 'chromium' && browserName !== 'webkit') throw new Error('--browser is chromium or webkit');
  if (values.shots !== 'failures' && values.shots !== 'all') throw new Error('--shots is failures or all');
  const thread = parseThread(values.thread);
  const storage = values['storage-state'];
  if (storage !== undefined && storage !== '-')
    throw new Error('--storage-state takes only "-": pipe the sign-in in, never keep it in a file');
  const storageState = storage === '-' ? parseStorageState(await readStdin()) : undefined;

  const env = await preflight(t3Host);
  const checklist = parseChecklist(readFileSync(values.checklist, 'utf8'));
  const data: unknown = JSON.parse(readFileSync(values.bindings, 'utf8'));
  const bindingsVersion: unknown = typeof data === 'object' && data !== null ? Reflect.get(data, 'serverVersion') : undefined;
  const bindings: unknown = typeof data === 'object' && data !== null ? Reflect.get(data, 'bindings') : undefined;
  if (!Array.isArray(bindings) || !bindings.every(isBinding))
    throw new Error(`${values.bindings} has no bindings list; run npm run generate`);
  if (bindingsVersion !== env.serverVersion)
    console.warn(`warning: bindings are from T3 ${String(bindingsVersion)}, the host runs ${env.serverVersion}; run npm run generate`);
  const only = values.only === undefined ? null : new Set(values.only.split(',').map((s) => s.trim()));
  if (only !== null) for (const id of only) if (!checklist.items.some((i) => i.id === id)) throw new Error(`--only ${id}: not in the checklist`);

  const launcher = browserName === 'chromium' ? chromium : webkit;
  const browser: Browser = await launcher.launch({
    headless: !values.headed,
    ...(browserName === 'chromium' ? { args: CHROMIUM_ARGS } : {}),
  });
  const browserLabel = `${browserName} ${browser.version()}`;
  const context = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    ...(storageState === undefined ? {} : { storageState }),
  });
  const lobbyOrigin = new URL(lobby).origin;
  const refused = await grantAll(context, [new URL(t3Host).origin, lobbyOrigin]);
  if (refused.length > 0) console.warn(`warning: ${browserName} refused permissions: ${refused.join(', ')}`);

  const opts: SurfaceOptions = { t3Host, lobby, frame: frameMode, thread };
  const ctx: Ctx = {
    t3Host,
    lobbyOrigin,
    environmentId: env.environmentId,
    thread,
    bindings,
    context,
    nonce: `t3parity-${Date.now().toString(36)}`,
    openSurface: async (kind, path) => openSurface(kind, await context.newPage(), opts, path),
  };
  const checks = buildChecks(checklist.items, ctx);

  const surfaces = new Map<SurfaceKind, Surface>();
  const surfaceFor = async (kind: SurfaceKind): Promise<Surface> => {
    const s = surfaces.get(kind);
    if (s !== undefined && !s.page.isClosed() && !s.frame.isDetached()) return s;
    if (s !== undefined && !s.page.isClosed()) await s.page.close();
    const fresh = await openSurface(kind, await context.newPage(), opts, threadPath(ctx));
    surfaces.set(kind, fresh);
    return fresh;
  };
  const runOne = async (kind: SurfaceKind, check: Check): Promise<{ obs: Observation; shot: Shot | null }> => {
    let s: Surface | undefined;
    let obs: Observation;
    try {
      s = await surfaceFor(kind);
      obs = await within(CHECK_TIMEOUT_MS, check.run(s, ctx));
    } catch (e) {
      obs = { ok: false, observed: `error: ${errorText(e)}` };
    }
    const png = s === undefined || s.page.isClosed() ? null : await s.page.screenshot().catch(() => null);
    return { obs, shot: png === null ? null : { kind, png } };
  };

  let lobbyVersion: string | null = null;
  const results = new Map<string, ItemResult>();
  const outDir = dirname(values.out);
  const native = await surfaceFor('native');
  if (new URL(native.page.url()).origin !== new URL(t3Host).origin)
    throw new Error(`not signed in: ${t3Host} sent the browser to ${new URL(native.page.url()).origin}; pipe a session into --storage-state -`);
  for (const item of checklist.items.filter((i: Item) => i.section !== 'G')) {
    if (only !== null && !only.has(item.id)) {
      results.set(item.id, { verdict: 'manual', shots: [], note: 'not selected by --only' });
      continue;
    }
    const check = checks[item.id];
    const skip = skipReason(check, { allowMutations: values['allow-mutations'], thread });
    if (check === undefined || skip !== null) {
      results.set(item.id, { verdict: 'manual', shots: [], note: skip ?? 'no automated check' });
      continue;
    }
    const nativeRun = await runOne('native', check);
    const pane = await runOne('pane', check);
    const frameForbidden = FRAME_FORBIDDEN.has(item.id);
    const paneSurface = surfaces.get('pane');
    const newTab =
      frameForbidden && !pane.obs.ok && paneSurface !== undefined ? await openInNewTab(paneSurface.page, opts) : undefined;
    const verdict = verdictOf({
      checked: true,
      native: nativeRun.obs,
      pane: pane.obs,
      frameForbidden,
      ...(newTab === undefined ? {} : { openInNewTab: newTab }),
    });
    const keep = values.shots === 'all' || (verdict !== 'pass' && verdict !== 'manual');
    const shots = keep ? [nativeRun.shot, pane.shot].filter((x): x is Shot => x !== null) : [];
    if (shots.length > 0) mkdirSync(join(outDir, SHOTS_DIR), { recursive: true });
    for (const shot of shots) writeFileSync(join(outDir, SHOTS_DIR, `${item.id}.${shot.kind}.png`), shot.png);
    const paneNote = newTab === undefined ? pane.obs : { ...pane.obs, note: [pane.obs.note, `Open in new tab: ${newTab}`].filter(Boolean).join('; ') };
    results.set(item.id, { verdict, native: nativeRun.obs, pane: paneNote, shots: shots.map((s) => s.kind) });
    console.log(`${verdict.padEnd(15)} ${item.id}`);
    if (lobbyVersion === null && frameMode === 'lobby' && paneSurface !== undefined && !paneSurface.page.isClosed())
      lobbyVersion = await paneSurface.page.evaluate(() => document.documentElement.dataset.tlBuild ?? null).catch(() => null);
  }
  await browser.close();

  writeFileSync(
    values.out,
    renderResults({
      date: new Date().toISOString().slice(0, 10),
      serverVersion: env.serverVersion,
      environmentId: env.environmentId,
      browser: browserLabel,
      frame: frameMode,
      lobbyVersion,
      sections: checklist.sections,
      items: checklist.items,
      results,
      phoneNotes: values['phone-notes'] === undefined ? new Map() : parsePhoneNotes(readFileSync(values['phone-notes'], 'utf8')),
    }),
  );
  const tally = new Map<string, number>();
  for (const r of results.values()) tally.set(r.verdict, (tally.get(r.verdict) ?? 0) + 1);
  console.log(`wrote ${values.out}: ${[...tally].map(([v, n]) => `${v} ${n}`).join(', ')}`);
}

if (import.meta.main) {
  main().catch((err: unknown) => {
    console.error(err instanceof Error ? err.message : err);
    process.exit(1);
  });
}
