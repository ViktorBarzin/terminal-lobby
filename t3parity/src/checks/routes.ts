// Section A: every route opens in both runs and lands on the same page.
//
// A route check proves the page opens: the final path, its first heading, and
// no "Page not found". The deeper check a row names (a setting saves, a list
// unarchives) is reported as not automated in the evidence.

import { type Item, routePathsOf } from '../checklist.ts';
import { gotoT3, signature } from './page.ts';
import type { Check, Ctx } from './types.ts';

/** The concrete address for a route path, or null when the run has no value for a parameter. */
function concretePath(path: string, ctx: Ctx): string | null {
  const thread = ctx.thread;
  const filled = path.replace(/\$([A-Za-z]+)/g, (whole, name: string) => {
    if (name === 'environmentId') return thread?.environmentId ?? ctx.environmentId;
    if (name === 'threadId' && thread !== null) return thread.threadId;
    return whole;
  });
  return filled.includes('$') ? null : filled;
}

function routeCheck(item: Item, ctx: Ctx): Check | undefined {
  const paths = routePathsOf(item)
    .map((p) => ({ p, concrete: concretePath(p, ctx) }))
    .filter((x): x is { p: string; concrete: string } => x.concrete !== null);
  if (paths.length === 0) return undefined;
  const skipped = routePathsOf(item).filter((p) => concretePath(p, ctx) === null);
  const deeper = (item.cells[1] ?? '').trim();
  const notes = [
    ...(skipped.length > 0 ? [`not opened, no value for its parameters: ${skipped.join(', ')}`] : []),
    ...(deeper !== '' && deeper !== 'opens' ? [`automated: the page opens; "${deeper}" is not automated`] : []),
  ];
  return {
    mutates: false,
    async run(s, c) {
      const seen: string[] = [];
      let ok = true;
      for (const { concrete } of paths) {
        await gotoT3(s.frame, c, concrete);
        const sig = await signature(s.frame, c);
        if (sig.notFound) ok = false;
        seen.push(`${sig.path} "${sig.heading}"${sig.notFound ? ' not found' : ''}`);
      }
      return { ok, observed: seen.join(', '), ...(notes.length > 0 ? { note: notes.join('; ') } : {}) };
    },
  };
}

export function routeChecks(items: readonly Item[], ctx: Ctx): Record<string, Check> {
  const out: Record<string, Check> = {};
  for (const item of items) {
    if (item.section !== 'A') continue;
    const check = routeCheck(item, ctx);
    if (check !== undefined) out[item.id] = check;
  }
  return out;
}
