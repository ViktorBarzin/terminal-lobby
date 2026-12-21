import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { parseChecklist } from '../src/checklist.ts';

const fixture = readFileSync(new URL('./fixtures/checklist.md', import.meta.url), 'utf8');

test('mode.native-parity: checklist parser yields cmd.* ids and expands usage.period.day|week|month|quarter', () => {
  const md = fixture.replace('`usage.period.day|week`', '`usage.period.day|week|month|quarter`');
  const ids = parseChecklist(md)
    .items.filter((i) => i.section === 'B')
    .map((i) => i.id);
  assert.deepEqual(ids, [
    'cmd.btw',
    'cmd.sidebar.toggle',
    'cmd.usage.period.day',
    'cmd.usage.period.week',
    'cmd.usage.period.month',
    'cmd.usage.period.quarter',
  ]);
});

test('mode.native-parity: checklist parser splits pin / unpin into action.pin and action.unpin', () => {
  const ids = parseChecklist(fixture)
    .items.filter((i) => i.section === 'C')
    .map((i) => i.id);
  assert.deepEqual(ids, ['action.archive', 'action.pin', 'action.unpin', 'action.settle', 'action.unsettle', 'action.copy-thread-id']);
});

test('mode.native-parity: checklist parser reads table ids, route paths and phone marks', () => {
  const { items, sections } = parseChecklist(fixture);
  assert.deepEqual(
    sections.map((s) => s.letter),
    ['A', 'B', 'C', 'D', 'E', 'F', 'G'],
  );
  const byId = new Map(items.map((i) => [i.id, i]));
  assert.deepEqual(byId.get('route.settings')?.cells, ['`/settings`, `/general`', 'each opens']);
  assert.equal(byId.get('route.thread')?.phone, true);
  assert.equal(byId.get('route.home')?.phone, false);
  assert.equal(byId.get('cap.microphone')?.phone, true);
  const g = items.filter((i) => i.section === 'G');
  assert.deepEqual(
    g.map((i) => [i.id, i.phone]),
    [['mode.phone-keyboard', true]],
  );
});

test('mode.native-parity: checklist parser throws on an unknown section shape', () => {
  assert.throws(() => parseChecklist(fixture.replace('## G. Phone', '## H. Phone')), /section H/);
  assert.throws(() => parseChecklist(fixture.replace('`btw`, `sidebar.toggle`, `usage.period.day|week`.', 'btw and more')), /section B/);
  assert.throws(() => parseChecklist(fixture.replace('| chat.send-stream |', '| Chat Send |')), /section D/);
  assert.throws(() => parseChecklist(fixture.replace('| panel.terminal | open the terminal drawer |', '- panel.terminal')), /section E/);
  assert.throws(() => parseChecklist(fixture.replace('Pass on the phone: route.thread', 'Pass on the phone: route.nope')), /route\.nope/);
});
