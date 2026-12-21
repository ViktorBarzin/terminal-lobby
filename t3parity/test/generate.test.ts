import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { bundleScriptUrls, commandIds, defaultBindings, extractBundle, rewriteChecklist, routePaths } from '../src/generate.ts';

// Lines copied from T3 v0.1.17-nightly.20261218.6412's main chunk. Minified
// names carry `$`, which is why the extractor cannot use \w for them.
const ROUTE_TREE = [
  'U$=i0e.update({id:`/_chat`,getParentRoute:()=>u$}),',
  'gve=v$.update({id:`/`,path:`/`,getParentRoute:()=>U$}),',
  'yve=h0e.update({id:`/usage`,path:`/usage`,getParentRoute:()=>U$}),',
  'W$=k$.update({id:`/settings`,path:`/settings`,getParentRoute:()=>U$}),',
  'Jve=nve.update({id:`/archived`,path:`/archived`,getParentRoute:()=>W$}),',
  'Cve=R$.update({id:`/threads/$environmentId/$threadId`,path:`/threads/$environmentId/$threadId`,getParentRoute:()=>u$}),',
  '$ve=sve.update({id:`/$environmentId/$threadId`,path:`/$environmentId/$threadId`,getParentRoute:()=>U$})',
].join('');

const ENUM_CHUNK = [
  'j9=[`thread.jump.1`,`thread.jump.2`],',
  'FDe=[`thread.stop`,`thread.settle`,...j9],',
  'CL=[`commandPalette.toggle`,`chat.new`],',
  'IDe=[`sidebar.toggle`,`commandPalette.toggle`,`composer.cycleHost`,`chat.citeSelection`,`usage.period.day`,`usage.period.week`,...FDe],',
  '{key:`mod+b`,command:`sidebar.toggle`},{key:`mod+w`,command:`terminal.close`,when:`terminalFocus`}',
].join('');

test('mode.native-parity: generator resolves settings children to /settings/<x>', () => {
  assert.ok(routePaths([ROUTE_TREE]).includes('/settings/archived'));
  assert.ok(!routePaths([ROUTE_TREE]).includes('/archived'));
});

test('mode.native-parity: a pathless layout adds no path segment', () => {
  const paths = routePaths([ROUTE_TREE]);
  assert.ok(paths.includes('/usage'));
  assert.ok(paths.includes('/'));
  assert.ok(paths.includes('/$environmentId/$threadId'));
  assert.ok(!paths.some((p) => p.includes('_chat')));
});

test('mode.native-parity: generator lists every keybinding command in the enum', () => {
  assert.deepEqual(commandIds([ENUM_CHUNK]), [
    'chat.citeSelection',
    'commandPalette.toggle',
    'composer.cycleHost',
    'sidebar.toggle',
    'thread.jump.1',
    'thread.jump.2',
    'thread.settle',
    'thread.stop',
    'usage.period.day',
    'usage.period.week',
  ]);
});

test('mode.native-parity: generator reads default bindings with their when clause', () => {
  assert.deepEqual(defaultBindings([ENUM_CHUNK]), [
    { key: 'mod+b', command: 'sidebar.toggle' },
    { key: 'mod+w', command: 'terminal.close', when: 'terminalFocus' },
  ]);
});

test('mode.native-parity: generator fails when the bundle has too few routes', () => {
  assert.throws(() => extractBundle(['']), /routes/);
  assert.throws(() => extractBundle([ROUTE_TREE, ENUM_CHUNK]), /found 6 routes/);
});

test('mode.native-parity: generator takes every chunk the entry script lists', () => {
  const html = '<script type="module" crossorigin src="/assets/index-BQ6kVCIv.js"></script>';
  const entry =
    'const __vite__mapDeps=(i,m=__vite__mapDeps,d=(m.f||(m.f=["assets/main-kWVttl79.js","assets/ownerWindow-C7yKTRZg.css","assets/dialog-BFn6FP-j.js"])))=>i.map(i=>d[i]);';
  assert.equal(bundleScriptUrls(html, null).entry, '/assets/index-BQ6kVCIv.js');
  assert.deepEqual(bundleScriptUrls(html, entry).chunks, ['/assets/main-kWVttl79.js', '/assets/dialog-BFn6FP-j.js']);
});

test('mode.native-parity: generator rewrites only the generated sections', () => {
  const before = readFileSync(new URL('./fixtures/checklist.md', import.meta.url), 'utf8');
  const routes = [
    '/',
    '/settings',
    '/settings/archived',
    '/usage',
    '/$environmentId/$threadId',
    '/linked/$viaEnvironmentId/$linkedEnvironmentId/$linkedThreadId',
  ];
  const commands = ['chat.citeSelection', 'composer.cycleHost', 'sidebar.toggle', 'usage.period.day', 'usage.period.week'];
  const out = rewriteChecklist(before, { routes, commands });
  const tail = (s: string) => s.slice(s.indexOf('## C.'));
  const intro = (s: string) => s.slice(0, s.indexOf('## A.'));
  assert.equal(tail(out.text), tail(before));
  assert.equal(intro(out.text), intro(before));
  assert.match(out.text, /\| route\.home \| `\/` \| sidebar, composer \|/);
  // A path written without its parent, or with other parameter names, keeps its ID and check.
  assert.match(out.text, /\| route\.archived \| `\/settings\/archived` \| lists archived threads \|/);
  assert.match(
    out.text,
    /\| route\.linked \| `\/linked\/\$viaEnvironmentId\/\$linkedEnvironmentId\/\$linkedThreadId` \| a linked thread opens \|/,
  );
  assert.match(out.text, /\| route\.usage \| `\/usage` \| opens \|/);
  assert.match(out.text, /`chat\.citeSelection`, `composer\.cycleHost`, `sidebar\.toggle`, `usage\.period\.day\|week`\./);
  assert.deepEqual(out.added, ['cmd.chat.citeSelection', 'cmd.composer.cycleHost', 'route.usage']);
  assert.deepEqual(out.removed, ['cmd.btw']);
  // A second run finds the markers and changes nothing.
  const again = rewriteChecklist(out.text, { routes, commands });
  assert.equal(again.text, out.text);
  assert.deepEqual([again.added, again.removed], [[], []]);
});
