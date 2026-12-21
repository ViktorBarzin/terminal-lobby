// What a check reads from T3's document, the same way in both runs.

import type { Frame } from 'playwright';
import type { Ctx } from './types.ts';

export const COMPOSER = '[data-testid="composer-editor"]';

/** Navigates the surface's frame and waits until T3 has drawn a page. */
export async function gotoT3(frame: Frame, ctx: Ctx, path: string): Promise<void> {
  await frame.goto(`${ctx.t3Host}${path}`, { waitUntil: 'load' });
  await settle(frame);
}

export async function settle(frame: Frame): Promise<void> {
  await frame.waitForFunction(
    () => document.querySelector('h1, h2, [data-testid="composer-editor"], [role="dialog"]') !== null,
    undefined,
    {
      timeout: 20_000,
    },
  );
  await frame.waitForTimeout(1_000);
}

/** The scratch thread's route when the run has one, else T3's home. */
export function threadPath(ctx: Ctx): string {
  return ctx.thread === null ? '/' : `/${ctx.thread.environmentId}/${ctx.thread.threadId}`;
}

export function normalizePath(path: string, ctx: Ctx): string {
  let p = path;
  if (ctx.thread !== null) p = p.split(ctx.thread.threadId).join('$threadId');
  p = p.split(ctx.environmentId).join('$environmentId');
  return p.replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/g, '$id');
}

export type Signature = {
  path: string;
  heading: string;
  notFound: boolean;
  dialogs: string[];
  slots: Record<string, string>;
  focus: string;
  appearance: string;
  toasts: number;
};

export async function signature(frame: Frame, ctx: Ctx): Promise<Signature> {
  const raw = await frame.evaluate(() => {
    const visible = (e: Element) => {
      const r = e.getBoundingClientRect();
      return r.width > 0 && r.height > 0;
    };
    const label = (e: Element) => (e.getAttribute('aria-label') ?? e.textContent ?? '').trim().replace(/\s+/g, ' ').slice(0, 40);
    const headings = [...document.querySelectorAll('h1, h2')].filter(visible).map(label);
    const slots: Record<string, string> = {};
    for (const e of document.querySelectorAll('[data-slot][data-state]')) {
      const slot = e.getAttribute('data-slot') ?? '';
      if (!(slot in slots)) slots[slot] = e.getAttribute('data-state') ?? '';
    }
    const a = document.activeElement;
    const html = document.documentElement;
    return {
      path: location.pathname,
      heading: headings[0] ?? '',
      notFound: headings.some((h) => /page not found/i.test(h)),
      dialogs: [...document.querySelectorAll('[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]')]
        .filter(visible)
        .map((e) => `${e.getAttribute('role') ?? ''}:${e.getAttribute('aria-label') ?? ''}`)
        .sort(),
      slots,
      focus:
        a === null || a === document.body
          ? 'body'
          : `${a.tagName.toLowerCase()}${a.getAttribute('data-testid') ? `#${a.getAttribute('data-testid')}` : ''}`,
      appearance: `${html.className} ${html.getAttribute('data-theme') ?? ''} ${html.style.colorScheme}`,
      toasts: document.querySelectorAll('[data-sonner-toast], [role="status"]').length,
    };
  });
  return { ...raw, path: normalizePath(raw.path, ctx) };
}

/** What a key press changed, worded so that a toggle reads the same in either direction. */
export function describeChange(before: Signature, after: Signature): string {
  const parts: string[] = [];
  if (after.path !== before.path) parts.push(`path ${after.path}`);
  for (const d of after.dialogs) if (!before.dialogs.includes(d)) parts.push(`opened ${d}`);
  for (const d of before.dialogs) if (!after.dialogs.includes(d)) parts.push(`closed ${d}`);
  for (const slot of new Set([...Object.keys(before.slots), ...Object.keys(after.slots)]).values()) {
    if (before.slots[slot] !== after.slots[slot]) parts.push(`${slot} toggled`);
  }
  if (after.appearance !== before.appearance) parts.push('appearance changed');
  if (after.toasts > before.toasts) parts.push('toast shown');
  if (parts.length === 0 && after.focus !== before.focus) parts.push(`focus ${after.focus}`);
  return parts.join(', ');
}

/** Gives the frame focus and a user activation by clicking T3's composer, or the first heading. */
export async function activate(frame: Frame): Promise<void> {
  const composer = frame.locator(COMPOSER).first();
  if ((await composer.count()) > 0) await composer.click({ timeout: 5_000 });
  else await frame.locator('h1, h2').first().click({ timeout: 5_000 });
}

/** Gives up on `work` after `ms`, so a browser API that never settles cannot stall the run. */
export async function within<T>(ms: number, work: Promise<T>): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error(`timed out after ${ms} ms`)), ms);
  });
  try {
    return await Promise.race([work, timeout]);
  } finally {
    clearTimeout(timer);
  }
}
