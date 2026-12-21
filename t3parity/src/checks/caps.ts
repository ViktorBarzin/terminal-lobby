// Section F: the browser features T3 calls, each tried inside T3's document.
// In the pane run that document is the framed one, so each check proves the
// frame passes the permission or capability through (mode.frame-permissions).
// Headless browsers have fake media devices: these checks prove delegation,
// not audio or video quality.

import type { Observation } from '../results.ts';
import { activate, gotoT3, threadPath, within } from './page.ts';
import type { Check, Ctx } from './types.ts';
import type { Surface } from '../surface.ts';

/** Items a browser may refuse inside any cross-origin frame; they need the pane's "Open in new tab". */
export const FRAME_FORBIDDEN = new Set(['cap.notifications', 'cap.top-navigation']);

const errorText = (e: unknown) => (e instanceof Error ? (e.message.split('\n')[0] ?? e.message) : String(e));

async function onThread(s: Surface, ctx: Ctx): Promise<void> {
  await gotoT3(s.frame, ctx, threadPath(ctx));
  await activate(s.frame);
}

function inFrame(run: (s: Surface, ctx: Ctx) => Promise<Observation>): Check {
  return {
    mutates: false,
    async run(s, ctx) {
      try {
        return await run(s, ctx);
      } catch (e) {
        return { ok: false, observed: `error: ${errorText(e)}` };
      }
    },
  };
}

/** A string the page returns: `ok:<observed>` or `fail:<observed>`. */
function fromPage(result: string): Observation {
  const ok = result.startsWith('ok:');
  return { ok, observed: result.slice(result.indexOf(':') + 1) };
}

function media(kind: 'audio' | 'video'): Check {
  return inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const fn =
      kind === 'audio'
        ? async () => {
            try {
              const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
              const kinds = stream.getTracks().map((t) => t.kind);
              for (const t of stream.getTracks()) t.stop();
              return `ok:${kinds.join(',')} track`;
            } catch (e) {
              return `fail:${e instanceof Error ? e.name : String(e)}`;
            }
          }
        : async () => {
            try {
              const stream = await navigator.mediaDevices.getUserMedia({ video: true });
              const kinds = stream.getTracks().map((t) => t.kind);
              for (const t of stream.getTracks()) t.stop();
              return `ok:${kinds.join(',')} track`;
            } catch (e) {
              return `fail:${e instanceof Error ? e.name : String(e)}`;
            }
          };
    return fromPage(await within(10_000, s.frame.evaluate(fn)));
  });
}

export const capChecks: Record<string, Check> = {
  'cap.microphone': media('audio'),
  'cap.camera': media('video'),

  'cap.screen': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const result = await within(
      10_000,
      s.frame.evaluate(async () => {
        try {
          const stream = await navigator.mediaDevices.getDisplayMedia({ video: true });
          const kinds = stream.getTracks().map((t) => t.kind);
          for (const t of stream.getTracks()) t.stop();
          return `ok:${kinds.join(',')} track`;
        } catch (e) {
          return `fail:${e instanceof Error ? e.name : String(e)}`;
        }
      }),
    );
    return fromPage(result);
  }),

  'cap.clipboard': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const result = await within(
      10_000,
      s.frame.evaluate(async () => {
        try {
          await navigator.clipboard.writeText('t3parity-clipboard');
          const back = await navigator.clipboard.readText();
          return back === 't3parity-clipboard' ? 'ok:write and read' : `fail:read back ${JSON.stringify(back)}`;
        } catch (e) {
          return `fail:${e instanceof Error ? e.name : String(e)}`;
        }
      }),
    );
    return fromPage(result);
  }),

  'cap.fullscreen': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const result = await within(
      10_000,
      s.frame.evaluate(async () => {
        try {
          await document.documentElement.requestFullscreen();
          const entered = document.fullscreenElement !== null;
          await document.exitFullscreen();
          return entered ? 'ok:entered fullscreen' : 'fail:no fullscreen element';
        } catch (e) {
          return `fail:${e instanceof Error ? e.name : String(e)}`;
        }
      }),
    );
    return fromPage(result);
  }),

  'cap.passkey': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const result = await s.frame.evaluate(() => {
      if (typeof PublicKeyCredential === 'undefined') return 'fail:no PublicKeyCredential';
      // Chromium reports the frame's Permissions Policy; other engines have no reader for it.
      const policy: unknown = Reflect.get(document, 'featurePolicy');
      const allows = (feature: string): string => {
        if (typeof policy !== 'object' || policy === null) return 'unknown';
        const fn: unknown = Reflect.get(policy, 'allowsFeature');
        return typeof fn === 'function' ? String(Reflect.apply(fn, policy, [feature])) : 'unknown';
      };
      const get = allows('publickey-credentials-get');
      const create = allows('publickey-credentials-create');
      const ok = get !== 'false' && create !== 'false';
      return `${ok ? 'ok' : 'fail'}:policy get=${get} create=${create}`;
    });
    return fromPage(result);
  }),

  'cap.location': inFrame(async (s, ctx) => {
    await ctx.context.setGeolocation({ latitude: 51.5, longitude: -0.12 });
    await onThread(s, ctx);
    const result = await within(
      10_000,
      s.frame.evaluate(
        () =>
          new Promise<string>((resolve) => {
            navigator.geolocation.getCurrentPosition(
              (p) => resolve(`ok:position ${p.coords.latitude},${p.coords.longitude}`),
              (e) => resolve(`fail:geolocation error ${e.code}`),
              { timeout: 8_000 },
            );
          }),
      ),
    );
    return fromPage(result);
  }),

  'cap.notifications': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const result = await within(
      10_000,
      s.frame.evaluate(async () => {
        if (typeof Notification === 'undefined') return 'fail:no Notification';
        const permission = await Notification.requestPermission();
        if (permission !== 'granted') return `fail:permission ${permission}`;
        return new Promise<string>((resolve) => {
          const n = new Notification('t3parity');
          n.onshow = () => {
            n.close();
            resolve('ok:permission granted, shown');
          };
          n.onerror = () => resolve('fail:permission granted, error on show');
          setTimeout(() => resolve('ok:permission granted, no show event'), 3_000);
        });
      }),
    );
    return fromPage(result);
  }),

  'cap.popup': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const popup = s.page.context().waitForEvent('page', { timeout: 10_000 });
    const opened = await s.frame.evaluate(() => window.open(`${location.origin}/settings/about`, '_blank') !== null);
    if (!opened) return { ok: false, observed: 'window.open returned null' };
    const p = await popup;
    await p.waitForLoadState('domcontentloaded');
    const path = new URL(p.url()).pathname;
    await p.close();
    return { ok: true, observed: `popup opened ${path}` };
  }),

  'cap.download': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    const download = s.page.waitForEvent('download', { timeout: 10_000 });
    await s.frame.evaluate(() => {
      const a = document.createElement('a');
      a.href = URL.createObjectURL(new Blob(['t3parity'], { type: 'text/plain' }));
      a.download = 't3parity.txt';
      document.body.append(a);
      a.click();
      a.remove();
    });
    const d = await download;
    const name = d.suggestedFilename();
    await d.cancel();
    return { ok: true, observed: `download ${name}` };
  }),

  'cap.storage': inFrame(async (s, ctx) => {
    await onThread(s, ctx);
    // The native run writes the nonce; the pane run must find it before it
    // writes, so a partitioned frame (its own storage bucket) fails.
    const result = await within(
      10_000,
      s.frame.evaluate(
        async ({ nonce, kind }) => {
          const db = await new Promise<IDBDatabase>((resolve, reject) => {
            const req = indexedDB.open('t3parity', 1);
            req.onupgradeneeded = () => req.result.createObjectStore('kv');
            req.onsuccess = () => resolve(req.result);
            req.onerror = () => reject(req.error);
          });
          const idbGet = () =>
            new Promise<unknown>((resolve, reject) => {
              const req = db.transaction('kv').objectStore('kv').get('nonce');
              req.onsuccess = () => resolve(req.result);
              req.onerror = () => reject(req.error);
            });
          if (kind === 'native') {
            localStorage.setItem('t3parity.nonce', nonce);
            await new Promise<void>((resolve, reject) => {
              const tx = db.transaction('kv', 'readwrite');
              tx.objectStore('kv').put(nonce, 'nonce');
              tx.oncomplete = () => resolve();
              tx.onerror = () => reject(tx.error);
            });
          }
          const ls = localStorage.getItem('t3parity.nonce') === nonce;
          const idb = (await idbGet()) === nonce;
          db.close();
          const bc = await new Promise<boolean>((resolve) => {
            const a = new BroadcastChannel('t3parity');
            const b = new BroadcastChannel('t3parity');
            b.onmessage = (e) => resolve(e.data === nonce);
            a.postMessage(nonce);
            setTimeout(() => resolve(false), 2_000);
          });
          return `${ls && idb && bc ? 'ok' : 'fail'}:localStorage ${ls ? 'shared' : 'missing'}, IndexedDB ${idb ? 'shared' : 'missing'}, BroadcastChannel ${bc ? 'delivers' : 'silent'}`;
        },
        { nonce: ctx.nonce, kind: s.kind },
      ),
    ).catch((e: unknown) => `fail:${errorText(e)}`);
    return fromPage(result);
  }),

  'cap.websocket': inFrame(async (s, ctx) => {
    const host = new URL(ctx.t3Host).host;
    const opened = s.page.waitForEvent('websocket', { predicate: (ws) => new URL(ws.url()).host === host, timeout: 20_000 });
    await s.frame.goto(`${ctx.t3Host}${threadPath(ctx)}`);
    const ws = await opened;
    await ws.waitForEvent('framereceived', { timeout: 15_000 });
    return { ok: !ws.isClosed(), observed: `${new URL(ws.url()).pathname} open, frames received` };
  }),

  'cap.top-navigation': inFrame(async (s, ctx) => {
    // A throwaway page: navigating the top window would take the run's page away.
    const fresh = await ctx.openSurface(s.kind, threadPath(ctx));
    try {
      await gotoT3(fresh.frame, ctx, threadPath(ctx));
      await activate(fresh.frame);
      const target = `${ctx.t3Host}/settings/about?t3parity=top`;
      const nav = fresh.page
        .waitForURL((u) => u.searchParams.get('t3parity') === 'top', { timeout: 10_000 })
        .then(
          () => true,
          () => false,
        );
      await fresh.frame
        .evaluate((url) => {
          window.top?.location.assign(url);
        }, target)
        .catch(() => undefined);
      return (await nav) ? { ok: true, observed: 'top window navigated' } : { ok: false, observed: 'top window stayed' };
    } finally {
      await fresh.page.close();
    }
  }),
};
