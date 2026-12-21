// Section B: each keybinding command, pressed by its default chord.
//
// The chord and its `when` clause come from the bindings the generator read
// out of the bundle (data/bindings.json), never from a list typed here. A
// command runs when one of three setups satisfies its clause: the scratch
// thread with the composer focused, the same page with focus off any editable,
// or the usage page. Commands that need a focused terminal or preview, an open
// picker, a running turn or the desktop app have no setup and stay manual.

import type { Binding } from '../generate.ts';
import type { Item } from '../checklist.ts';
import { activate, describeChange, gotoT3, signature, threadPath } from './page.ts';
import type { Check, Ctx } from './types.ts';

export type Setup = { route: 'thread' | 'usage'; focus: 'composer' | 'page' };

const SETUPS: readonly Setup[] = [
  { route: 'thread', focus: 'composer' },
  { route: 'thread', focus: 'page' },
  { route: 'usage', focus: 'page' },
];

/** Commands that change T3 state when pressed on the scratch thread. */
const MUTATING = new Set([
  'thread.settle',
  'thread.pin',
  'thread.undo',
  'thread.stop',
  'thread.regenerateTitle',
  'thread.toggleRead',
  'thread.steerQueuedMessage',
  'composer.sendAlternate',
  'composer.sendBackground',
  'composer.sendAndNewThread',
  'composer.sendAndNextThread',
]);

/** Commands whose effect is a clipboard write, which the page signature cannot see. */
const COPIES = new Set(['thread.copyReference', 'pullRequest.copyNumber']);

type WhenContext = Record<string, boolean>;

function setupContext(setup: Setup, hasThread: boolean): WhenContext {
  const composer = setup.focus === 'composer';
  return {
    composerFocus: composer,
    editableFocus: composer,
    composerEmpty: true,
    usagePageOpen: setup.route === 'usage',
    draftThreadRoute: setup.route === 'thread' && !hasThread,
  };
}

/** Evaluates a T3 `when` clause: identifiers, `!`, `&&`, `||` and parentheses. Unknown identifiers are false. */
export function evalWhen(when: string | undefined, ctx: WhenContext): boolean {
  if (when === undefined || when.trim() === '') return true;
  const tokens = when.match(/[A-Za-z_][A-Za-z0-9_]*|&&|\|\||[!()]|\S/g) ?? [];
  let i = 0;
  const fail = (): never => {
    throw new Error(`cannot read when clause ${JSON.stringify(when)}`);
  };
  const primary = (): boolean => {
    const t = tokens[i++];
    if (t === '!') return !primary();
    if (t === '(') {
      const v = or();
      if (tokens[i++] !== ')') fail();
      return v;
    }
    if (t === undefined || !/^[A-Za-z_]/.test(t)) return fail();
    return ctx[t] ?? false;
  };
  const and = (): boolean => {
    let v = primary();
    while (tokens[i] === '&&') {
      i++;
      v = primary() && v;
    }
    return v;
  };
  const or = (): boolean => {
    let v = and();
    while (tokens[i] === '||') {
      i++;
      v = and() || v;
    }
    return v;
  };
  const v = or();
  if (i !== tokens.length) fail();
  return v;
}

export function pickBinding(
  command: string,
  bindings: readonly Binding[],
  hasThread = true,
): { binding: Binding; setup: Setup } | undefined {
  for (const binding of bindings.filter((b) => b.command === command)) {
    const setup = SETUPS.find((s) => evalWhen(binding.when, setupContext(s, hasThread)));
    if (setup !== undefined) return { binding, setup };
  }
  return undefined;
}

const NAMED: Record<string, string> = {
  '[': 'BracketLeft',
  ']': 'BracketRight',
  ',': 'Comma',
  '.': 'Period',
  '=': 'Equal',
  '+': 'Shift+Equal',
  '-': 'Minus',
  '/': 'Slash',
  ';': 'Semicolon',
  "'": 'Quote',
  '`': 'Backquote',
};
const MODIFIERS: Record<string, string> = { mod: 'Control', ctrl: 'Control', cmd: 'Meta', meta: 'Meta', alt: 'Alt', shift: 'Shift' };

/** `mod+shift+[` -> `Control+Shift+BracketLeft`, for a Linux browser where mod is Control. */
export function playwrightChord(chord: string): string {
  const parts = chord.endsWith('++') ? [...chord.slice(0, -2).split('+'), '+'] : chord.split('+');
  const key = parts.pop() ?? '';
  const mods = parts.map((m) => MODIFIERS[m] ?? m);
  let name: string;
  if (/^[a-z]$/.test(key)) name = `Key${key.toUpperCase()}`;
  else if (/^[0-9]$/.test(key)) name = `Digit${key}`;
  else if (/^f[0-9]{1,2}$/.test(key)) name = key.toUpperCase();
  else if (key in NAMED) name = NAMED[key] ?? key;
  else name = key.replace(/^arrow(.)/, (_, c: string) => `Arrow${c.toUpperCase()}`).replace(/^./, (c) => c.toUpperCase());
  const [extraMod, base] = name.includes('+') ? name.split('+') : [undefined, name];
  if (extraMod !== undefined && !mods.includes(extraMod)) mods.push(extraMod);
  return [...mods, base].join('+');
}

function commandCheck(command: string, ctx: Ctx): Check | undefined {
  const pick = pickBinding(command, ctx.bindings, ctx.thread !== null);
  if (pick === undefined) return undefined;
  const chord = playwrightChord(pick.binding.key);
  return {
    mutates: MUTATING.has(command),
    async run(s, c) {
      const { frame, page } = s;
      await gotoT3(frame, c, pick.setup.route === 'usage' ? '/usage' : threadPath(c));
      await activate(frame);
      if (pick.setup.focus === 'page')
        await frame.evaluate(() => {
          const a = document.activeElement;
          if (a instanceof HTMLElement) a.blur();
        });
      const copies = COPIES.has(command);
      if (copies) await frame.evaluate(() => navigator.clipboard.writeText('t3parity-sentinel'));
      const before = await signature(frame, c);
      await page.keyboard.press(chord);
      await frame.waitForTimeout(800);
      const after = await signature(frame, c);
      let change = describeChange(before, after);
      if (copies) {
        const clip = await frame.evaluate(() => navigator.clipboard.readText());
        if (clip !== 't3parity-sentinel') change = change === '' ? 'clipboard written' : `${change}, clipboard written`;
      }
      const note = `${pick.binding.key}${pick.binding.when ? ` when ${pick.binding.when}` : ''}`;
      return change === '' ? { ok: false, observed: 'no visible effect', note } : { ok: true, observed: change, note };
    },
  };
}

export function commandChecks(items: readonly Item[], ctx: Ctx): Record<string, Check> {
  const out: Record<string, Check> = {};
  for (const item of items) {
    if (item.section !== 'B') continue;
    const check = commandCheck(item.label, ctx);
    if (check !== undefined) out[item.id] = check;
  }
  return out;
}
