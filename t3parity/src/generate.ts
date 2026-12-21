// Regenerates sections A (routes) and B (keybinding commands) of
// specs/002-t3-mode/t3-features.md from the web client a T3 host serves, and
// writes the default key bindings the command checks press.
//
// It reads two build-tool conventions, not T3 API: TanStack Router's generated
// route tree (`X=Y.update({id:...,path:...,getParentRoute:()=>Z})`) and Vite's
// `__vite__mapDeps` chunk list. A floor of 30 routes and 50 commands catches a
// build whose shape changed.
//
// Usage: node src/generate.ts --t3-host http://127.0.0.1:3773
//          [--checklist ../specs/002-t3-mode/t3-features.md] [--out <file>]
//          [--bindings data/bindings.json]

import { readFileSync, writeFileSync } from 'node:fs';
import { parseArgs } from 'node:util';
import { parseChecklist, routePathsOf } from './checklist.ts';

export const MIN_ROUTES = 30;
export const MIN_COMMANDS = 50;

export type Binding = { key: string; command: string; when?: string };
export type Bundle = { routes: string[]; commands: string[]; bindings: Binding[] };

const NAME = '[A-Za-z0-9_$]+';
const ROUTE_DEF = new RegExp(
  `(${NAME})=${NAME}\\.update\\(\\{id:\`([^\`]*)\`(?:,path:\`([^\`]*)\`)?,getParentRoute:\\(\\)=>(${NAME})\\}\\)`,
  'g',
);
const BINDING = /\{key:`([^`]*)`,command:`([^`]*)`(?:,when:`([^`]*)`)?\}/g;

type RouteDef = { path: string | undefined; parent: string };

function joinPath(parent: string, path: string | undefined): string {
  if (path === undefined) return parent;
  const joined = `${parent.replace(/\/$/, '')}/${path.replace(/^\//, '')}`;
  return joined.length > 1 ? joined.replace(/\/$/, '') : '/';
}

/** Every full route path in the bundle, in bundle order, without the floor. */
export function routePaths(sources: readonly string[]): string[] {
  const out: string[] = [];
  for (const source of sources) {
    const defs = new Map<string, RouteDef>();
    for (const m of source.matchAll(ROUTE_DEF)) defs.set(m[1] ?? '', { path: m[3], parent: m[4] ?? '' });
    const full = (name: string, seen: Set<string>): string => {
      const def = defs.get(name);
      if (def === undefined || seen.has(name)) return '/';
      seen.add(name);
      return joinPath(full(def.parent, seen), def.path);
    };
    for (const [name, def] of defs) if (def.path !== undefined) out.push(full(name, new Set()));
  }
  return [...new Set(out)];
}

/** Array literals of template strings and spreads, by name, in one chunk. */
function stringArrays(source: string): Map<string, string[]> {
  const arrays = new Map<string, string[]>();
  for (const m of source.matchAll(
    new RegExp(`(?<![A-Za-z0-9_$.])(${NAME})=\\[((?:\`[^\`]*\`|\\.\\.\\.${NAME})(?:,(?:\`[^\`]*\`|\\.\\.\\.${NAME}))*)\\]`, 'g'),
  )) {
    arrays.set(m[1] ?? '', (m[2] ?? '').split(','));
  }
  return arrays;
}

/** The keybinding command enum: the largest array holding `commandPalette.toggle`, spreads resolved. */
export function commandIds(sources: readonly string[]): string[] {
  let best: string[] = [];
  for (const source of sources) {
    const arrays = stringArrays(source);
    const resolve = (name: string, seen: Set<string>): string[] => {
      if (seen.has(name)) return [];
      seen.add(name);
      return (arrays.get(name) ?? []).flatMap((el) => (el.startsWith('...') ? resolve(el.slice(3), seen) : [el.slice(1, -1)]));
    };
    for (const name of arrays.keys()) {
      const ids = resolve(name, new Set());
      if (ids.includes('commandPalette.toggle') && ids.length > best.length) best = ids;
    }
  }
  return [...new Set(best)].sort();
}

export function defaultBindings(sources: readonly string[]): Binding[] {
  const seen = new Set<string>();
  const out: Binding[] = [];
  for (const source of sources) {
    for (const m of source.matchAll(BINDING)) {
      const binding: Binding = { key: m[1] ?? '', command: m[2] ?? '' };
      if (m[3] !== undefined) binding.when = m[3];
      const k = JSON.stringify(binding);
      if (!seen.has(k)) {
        seen.add(k);
        out.push(binding);
      }
    }
  }
  return out;
}

export function extractBundle(sources: readonly string[]): Bundle {
  const routes = routePaths(sources);
  if (routes.length < MIN_ROUTES)
    throw new Error(`T3 bundle shape changed: found ${routes.length} routes, expected at least ${MIN_ROUTES}`);
  const commands = commandIds(sources);
  if (commands.length < MIN_COMMANDS)
    throw new Error(`T3 bundle shape changed: found ${commands.length} commands, expected at least ${MIN_COMMANDS}`);
  return { routes, commands, bindings: defaultBindings(sources) };
}

/** The entry script from index.html, and once it is fetched, the JS chunks its __vite__mapDeps lists. */
export function bundleScriptUrls(indexHtml: string, entryJs: string | null): { entry: string; chunks: string[] } {
  const entry = /<script[^>]*\bsrc="(\/assets\/index-[^"]+\.js)"/.exec(indexHtml)?.[1];
  if (entry === undefined) throw new Error('index.html has no /assets/index-*.js entry script');
  if (entryJs === null) return { entry, chunks: [] };
  const list = /__vite__mapDeps=\(i,m=__vite__mapDeps,d=\(m\.f\|\|\(m\.f=\[([^\]]*)\]/.exec(entryJs)?.[1];
  if (list === undefined) throw new Error(`${entry} has no __vite__mapDeps list`);
  const chunks = [...list.matchAll(/"(assets\/[^"]+\.js)"/g)].map((m) => `/${m[1] ?? ''}`);
  return { entry, chunks };
}

// ---- Rewriting the checklist ----

const marker = (letter: 'A' | 'B', end: 'start' | 'end') => `<!-- t3parity:generated ${letter} ${end} -->`;

type Row = { id: string; paths: string[]; check: string };

function slug(path: string): string {
  if (path === '/') return 'home';
  const segments = path.split('/').filter((s) => s !== '');
  const fixed = segments.filter((s) => !s.startsWith('$'));
  const words = fixed.length > 0 ? fixed : segments.map((s) => s.slice(1));
  return words
    .join('-')
    .replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

/** Parameter names do not matter for matching: `/linked/$via` is `/linked/$viaEnvironmentId`. */
const shape = (path: string) => path.replace(/\$[A-Za-z0-9_]+/g, '$');

/**
 * The live route a hand-written path means: the same path, or the only live
 * path that ends with it (`/archived` written for `/settings/archived`). Rows
 * keep their ID and check text, so IDs stay permanent across regenerations.
 */
function resolvePath(path: string, routes: readonly string[]): string | undefined {
  const want = shape(path);
  const exact = routes.find((r) => shape(r) === want);
  if (exact !== undefined) return exact;
  const suffix = routes.filter((r) => shape(r).endsWith(want));
  return suffix.length === 1 ? suffix[0] : undefined;
}

function routeRows(existing: Row[], routes: readonly string[]): Row[] {
  const claimed = new Set<string>();
  const rows = existing
    .map((r) => {
      const paths: string[] = [];
      for (const p of r.paths) {
        const live = resolvePath(p, routes);
        if (live !== undefined && !claimed.has(live)) {
          claimed.add(live);
          paths.push(live);
        }
      }
      return { ...r, paths };
    })
    .filter((r) => r.paths.length > 0);
  const covered = new Set(rows.flatMap((r) => r.paths));
  const ids = new Set(existing.map((r) => r.id));
  for (const path of [...routes].filter((p) => !covered.has(p)).sort()) {
    let id = `route.${slug(path)}`;
    for (let n = 2; ids.has(id); n++) id = `route.${slug(path)}-${n}`;
    ids.add(id);
    rows.push({ id, paths: [path], check: 'opens' });
  }
  return rows;
}

/** Commands sorted; IDs of three or more segments that share their first two are written `a.b.x|y`. */
function commandLine(commands: readonly string[]): string {
  const tokens: string[] = [];
  const groups = new Map<string, string[]>();
  for (const c of [...commands].sort()) {
    const parts = c.split('.');
    if (parts.length < 3) {
      tokens.push(c);
      continue;
    }
    const prefix = parts.slice(0, -1).join('.');
    const group = groups.get(prefix);
    if (group === undefined) {
      const fresh = [c];
      groups.set(prefix, fresh);
      tokens.push(`\0${prefix}`);
    } else group.push(parts.at(-1) ?? '');
  }
  const out = tokens.map((t) => (t.startsWith('\0') ? (groups.get(t.slice(1)) ?? []).join('|') : t));
  return `${out.map((t) => `\`${t}\``).join(', ')}.`;
}

/** Wraps the first line matching `isBlockLine` (and the lines after it that also match) in a section with markers. */
function withMarkers(lines: string[], heading: string, letter: 'A' | 'B', isBlockLine: (l: string) => boolean): string[] {
  if (lines.includes(marker(letter, 'start'))) return lines;
  const h = lines.findIndex((l) => l.startsWith(heading));
  if (h < 0) throw new Error(`checklist has no "${heading}" heading`);
  const next = lines.findIndex((l, i) => i > h && l.startsWith('## '));
  const end = next < 0 ? lines.length : next;
  const first = lines.findIndex((l, i) => i > h && i < end && isBlockLine(l));
  if (first < 0) throw new Error(`section ${letter} has no block to generate`);
  let last = first;
  while (last + 1 < end && isBlockLine(lines[last + 1] ?? '')) last++;
  return [
    ...lines.slice(0, first),
    marker(letter, 'start'),
    ...lines.slice(first, last + 1),
    marker(letter, 'end'),
    ...lines.slice(last + 1),
  ];
}

function replaceBetween(lines: string[], letter: 'A' | 'B', body: string[]): string[] {
  const s = lines.indexOf(marker(letter, 'start'));
  const e = lines.indexOf(marker(letter, 'end'));
  if (s < 0 || e < s) throw new Error(`checklist markers for section ${letter} are broken`);
  return [...lines.slice(0, s + 1), ...body, ...lines.slice(e)];
}

export function rewriteChecklist(
  markdown: string,
  bundle: { routes: readonly string[]; commands: readonly string[] },
): { text: string; added: string[]; removed: string[] } {
  const before = parseChecklist(markdown);
  const existing: Row[] = before.items
    .filter((i) => i.section === 'A')
    .map((i) => ({ id: i.id, paths: routePathsOf(i), check: i.cells[1] ?? '' }));
  const rows = routeRows(existing, bundle.routes);

  let lines = markdown.split('\n');
  lines = withMarkers(lines, '## A.', 'A', (l) => l.startsWith('|'));
  lines = withMarkers(lines, '## B.', 'B', (l) => l.startsWith('`'));
  lines = replaceBetween(lines, 'A', [
    '| ID | Route | Check |',
    '|---|---|---|',
    ...rows.map((r) => `| ${r.id} | ${r.paths.map((p) => `\`${p}\``).join(', ')} | ${r.check} |`),
  ]);
  lines = replaceBetween(lines, 'B', [commandLine(bundle.commands)]);
  const text = lines.join('\n');

  const after = parseChecklist(text);
  const ids = (c: typeof before) => new Set(c.items.filter((i) => i.section === 'A' || i.section === 'B').map((i) => i.id));
  const was = ids(before);
  const now = ids(after);
  return {
    text,
    added: [...now].filter((id) => !was.has(id)).sort(),
    removed: [...was].filter((id) => !now.has(id)).sort(),
  };
}

// ---- CLI ----

async function fetchText(url: string): Promise<string> {
  const res = await fetch(url);
  if (!res.ok) throw new Error(`GET ${url}: ${res.status}`);
  return res.text();
}

async function main(): Promise<void> {
  const { values } = parseArgs({
    options: {
      't3-host': { type: 'string' },
      checklist: { type: 'string', default: new URL('../../specs/002-t3-mode/t3-features.md', import.meta.url).pathname },
      out: { type: 'string' },
      bindings: { type: 'string', default: new URL('../data/bindings.json', import.meta.url).pathname },
    },
  });
  const host = values['t3-host']?.replace(/\/$/, '');
  if (host === undefined) throw new Error('--t3-host is required, e.g. http://127.0.0.1:3773');
  const env = JSON.parse(await fetchText(`${host}/.well-known/t3/environment`)) as { serverVersion?: string };
  const html = await fetchText(`${host}/`);
  const { entry } = bundleScriptUrls(html, null);
  const entryJs = await fetchText(host + entry);
  const { chunks } = bundleScriptUrls(html, entryJs);
  const sources = [entryJs, ...(await Promise.all(chunks.map((c) => fetchText(host + c))))];
  const bundle = extractBundle(sources);

  const checklist = readFileSync(values.checklist, 'utf8');
  const { text, added, removed } = rewriteChecklist(checklist, bundle);
  writeFileSync(values.out ?? values.checklist, text);
  writeFileSync(
    values.bindings,
    `${JSON.stringify({ serverVersion: env.serverVersion ?? 'unknown', commands: bundle.commands, bindings: bundle.bindings }, null, 2)}\n`,
  );
  const mb = (sources.reduce((n, s) => n + s.length, 0) / 1e6).toFixed(1);
  console.log(
    `T3 ${env.serverVersion ?? 'unknown'}: ${chunks.length + 1} scripts, ${mb} MB, ${bundle.routes.length} routes, ${bundle.commands.length} commands, ${bundle.bindings.length} default bindings`,
  );
  console.log(`added: ${added.join(', ') || 'none'}`);
  console.log(`removed: ${removed.join(', ') || 'none'}`);
}

if (import.meta.main) {
  main().catch((err: unknown) => {
    console.error(err instanceof Error ? err.message : err);
    process.exit(1);
  });
}
