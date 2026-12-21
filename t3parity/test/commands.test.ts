import assert from 'node:assert/strict';
import { test } from 'node:test';
import { evalWhen, pickBinding, playwrightChord } from '../src/checks/commands.ts';
import type { Binding } from '../src/generate.ts';

test('mode.native-parity: a when clause evaluates against the setup context', () => {
  const ctx = { composerFocus: true, editableFocus: true, composerEmpty: true };
  assert.equal(evalWhen(undefined, ctx), true);
  assert.equal(evalWhen('!terminalFocus', ctx), true);
  assert.equal(evalWhen('terminalFocus && !isMac', ctx), false);
  assert.equal(evalWhen('!terminalFocus && !previewFocus && (!editableFocus || (composerFocus && composerEmpty))', ctx), true);
  assert.equal(evalWhen('!terminalFocus && !editableFocus', ctx), false);
  assert.throws(() => evalWhen('a &&', ctx), /when clause/);
});

test('mode.native-parity: a command check reads its chord from the default bindings', () => {
  const bindings: Binding[] = [
    { key: 'mod+w', command: 'terminal.close', when: 'terminalFocus' },
    { key: 'mod+shift+1', command: 'usage.period.day', when: 'usagePageOpen' },
    { key: 'mod+z', command: 'thread.undo', when: '!terminalFocus && !editableFocus' },
    { key: 'mod+k', command: 'commandPalette.toggle', when: '!terminalFocus' },
  ];
  assert.equal(pickBinding('terminal.close', bindings), undefined);
  assert.deepEqual(pickBinding('usage.period.day', bindings), { binding: bindings[1], setup: { route: 'usage', focus: 'page' } });
  assert.deepEqual(pickBinding('thread.undo', bindings), { binding: bindings[2], setup: { route: 'thread', focus: 'page' } });
  assert.deepEqual(pickBinding('commandPalette.toggle', bindings), { binding: bindings[3], setup: { route: 'thread', focus: 'composer' } });
  assert.equal(pickBinding('chat.citeSelection', bindings), undefined);
});

test('mode.native-parity: T3 chords become Playwright key presses', () => {
  assert.equal(playwrightChord('mod+shift+['), 'Control+Shift+BracketLeft');
  assert.equal(playwrightChord('mod+alt+shift+a'), 'Control+Alt+Shift+KeyA');
  assert.equal(playwrightChord('ctrl+shift+,'), 'Control+Shift+Comma');
  assert.equal(playwrightChord('mod+shift+arrowup'), 'Control+Shift+ArrowUp');
  assert.equal(playwrightChord('mod+shift+1'), 'Control+Shift+Digit1');
  assert.equal(playwrightChord('mod++'), 'Control+Shift+Equal');
  assert.equal(playwrightChord('escape'), 'Escape');
  assert.equal(playwrightChord('shift+f6'), 'Shift+F6');
  assert.equal(playwrightChord('c'), 'KeyC');
});
