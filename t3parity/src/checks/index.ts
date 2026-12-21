import type { Item } from '../checklist.ts';
import { capChecks } from './caps.ts';
import { commandChecks } from './commands.ts';
import { routeChecks } from './routes.ts';
import type { Check, Ctx } from './types.ts';

/**
 * Every automated check, by item ID. Sections C, D and E have none yet: a
 * thread action or a panel needs a scripted path through T3's own menus, and
 * those items are reported as manual until one is written.
 */
export function buildChecks(items: readonly Item[], ctx: Ctx): Record<string, Check> {
  return { ...routeChecks(items, ctx), ...commandChecks(items, ctx), ...capChecks };
}
