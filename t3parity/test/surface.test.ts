import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import {
  LOBBY_OPEN_IN_NEW_TAB,
  LOBBY_T3_PANE,
  LOBBY_T3_ROW,
  lobbySessionsUrl,
  PANE_ALLOW,
  SYNTHETIC_PANE_PATH,
  syntheticPaneHtml,
  t3RowAlias,
} from '../src/surface.ts';

function iframeAttributes(html: string): Map<string, string> {
  const tags = html.match(/<iframe\b[^>]*>/g) ?? [];
  assert.equal(tags.length, 1, 'exactly one iframe');
  const attrs = new Map<string, string>();
  for (const m of (tags[0] ?? '').matchAll(/([a-z-]+)(?:="([^"]*)")?/g)) {
    if (m[1] !== undefined && m[1] !== 'iframe') attrs.set(m[1], m[2] ?? '');
  }
  return attrs;
}

test('mode.frame-permissions: the synthetic pane page frames T3 with the contract allow list and no sandbox', () => {
  const src = 'https://t3.viktorbarzin.me/797957f3-ab93-4bfd-a303-75756df3472b/thread-1';
  const attrs = iframeAttributes(syntheticPaneHtml(src));
  assert.equal(
    attrs.get('allow'),
    'microphone; camera; display-capture; clipboard-read; clipboard-write; fullscreen; publickey-credentials-get; publickey-credentials-create; geolocation',
  );
  assert.equal(attrs.get('allow'), PANE_ALLOW);
  assert.equal(attrs.get('src'), src);
  assert.equal(attrs.has('sandbox'), false);
  assert.equal(attrs.has('referrerpolicy'), false);
  assert.equal(attrs.has('credentialless'), false);
});

test('mode.frame-permissions: the synthetic pane page escapes the framed address', () => {
  const attrs = iframeAttributes(syntheticPaneHtml('https://t3.example/a?x=1&y="2"'));
  assert.equal(attrs.get('src'), 'https://t3.example/a?x=1&amp;y=&quot;2&quot;');
});

test('mode.frame-permissions: the synthetic pane lives at the lobby origin', () => {
  assert.equal(SYNTHETIC_PANE_PATH, '/__t3parity');
});

// The lobby's hooks live in frontend-v2 (P4). These read the components the
// selectors aim at, so a selector naming markup the lobby does not draw fails
// here instead of as a 20-second click timeout in a live run.
const component = (name: string) =>
  readFileSync(fileURLToPath(new URL(`../../frontend-v2/src/components/${name}`, import.meta.url)), 'utf8');

test('mode.native-parity: lobby mode picks the T3 row by the alias the lobby lists for the thread', () => {
  const rows: unknown = [
    { name: 'deploy', owner: 'wizard' },
    { name: 't3_aaaaaaaaaaaa', backend: 't3', t3ThreadId: 'thread-other' },
    { name: 't3_bbbbbbbbbbbb', backend: 't3', t3ThreadId: 'thread-1', t3: { url: 'https://t3.example/env/thread-1' } },
  ];
  assert.equal(t3RowAlias(rows, 'thread-1'), 't3_bbbbbbbbbbbb');
  assert.equal(LOBBY_T3_ROW('t3_bbbbbbbbbbbb'), '.tl-card[data-name="t3_bbbbbbbbbbbb"]');
});

test('mode.native-parity: lobby mode names the thread when the lobby lists no row for it', () => {
  assert.throws(() => t3RowAlias([{ name: 'deploy' }], 'thread-9'), /thread-9/);
  assert.throws(() => t3RowAlias({ error: 'nope' }, 'thread-9'), /not a list/);
});

test('mode.native-parity: every lobby selector names markup the lobby renders', () => {
  const card = component('SessionCard.tsx');
  assert.match(card, /class="tl-card"/);
  assert.match(card, /data-name=\{s\(\)\.name\}/);
  const pane = component('T3Pane.tsx');
  assert.equal(LOBBY_T3_PANE, 'iframe.tl-t3-frame');
  assert.match(pane, /<iframe\s+class="tl-t3-frame"/);
  assert.match(pane, /class="tl-session-bar" data-mode="t3"/);
  assert.match(pane, /<button[^>]*aria-label="Open in new tab"/s);
  assert.equal(LOBBY_OPEN_IN_NEW_TAB, '.tl-session-bar[data-mode="t3"] button[aria-label="Open in new tab"]');
});

test('mode.native-parity: lobby mode reads the session list at the lobby API', () => {
  assert.equal(lobbySessionsUrl('https://terminal.viktorbarzin.me/'), 'https://terminal.viktorbarzin.me/api/sessions/sessions?fresh=1');
});
