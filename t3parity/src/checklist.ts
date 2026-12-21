// Parses specs/002-t3-mode/t3-features.md into the items a run checks.
//
// Each section has one known shape. A, D, E and F are tables whose first
// column is the item ID. B is one line of backticked command IDs, C one
// comma-separated line of thread actions, G one "Pass on the phone:" line.
// Anything else throws, so a checklist edit can never drop items silently.

export type SectionLetter = 'A' | 'B' | 'C' | 'D' | 'E' | 'F' | 'G';

export type Item = {
  id: string;
  section: SectionLetter;
  label: string;
  /** The table cells after the ID column; empty for B, C and G. */
  cells: string[];
  /** Listed in section G: the item is also checked on the real iPhone. */
  phone: boolean;
};

export type Section = { letter: SectionLetter; title: string };

export type Checklist = { sections: Section[]; items: Item[] };

const LETTERS: readonly SectionLetter[] = ['A', 'B', 'C', 'D', 'E', 'F', 'G'];
const TABLE_SECTIONS = new Set<SectionLetter>(['A', 'D', 'E', 'F']);
const ITEM_ID = /^[a-z][a-z0-9-]*(\.[A-Za-z0-9-]+)+$/;
const COMMAND_ID = /^[a-z][A-Za-z0-9]*(\.[A-Za-z0-9]+)*$/;
const COMMAND_LIST = /^`[^`]+`(, `[^`]+`)*\.$/;
const ACTION_SLUG = /^[a-z][a-z0-9-]*$/;
const PHONE_PREFIX = 'Pass on the phone: ';
const MARKER = /^<!-- t3parity:generated [A-G] (start|end) -->$/;

function isLetter(s: string): s is SectionLetter {
  return (LETTERS as readonly string[]).includes(s);
}

function shapeError(letter: string, why: string): Error {
  return new Error(`t3-features.md section ${letter}: ${why}`);
}

/** `usage.period.day|week` -> usage.period.day, usage.period.week. */
export function expandCommand(token: string): string[] {
  const parts = token.split('|');
  const first = parts[0] ?? '';
  const prefix = first.slice(0, first.lastIndexOf('.') + 1);
  return [first, ...parts.slice(1).map((p) => prefix + p)];
}

function tableCells(line: string): string[] {
  return line
    .replace(/^\|/, '')
    .replace(/\|$/, '')
    .split(/(?<!\\)\|/)
    .map((c) => c.trim());
}

function parseTable(letter: SectionLetter, lines: string[]): Item[] {
  const rows = lines.filter((l) => l.startsWith('|'));
  const header = rows[0];
  if (header === undefined || tableCells(header)[0] !== 'ID') throw shapeError(letter, 'expected a table whose first column is ID');
  if (!/^\|(\s*-+\s*\|)+$/.test(rows[1] ?? '')) throw shapeError(letter, 'table has no separator row');
  const width = tableCells(header).length;
  return rows.slice(2).map((row) => {
    const cells = tableCells(row);
    const id = cells[0] ?? '';
    if (!ITEM_ID.test(id)) throw shapeError(letter, `row ID ${JSON.stringify(id)} is not an item ID`);
    if (cells.length !== width) throw shapeError(letter, `row ${id} has ${cells.length} cells, the header has ${width}`);
    const rest = cells.slice(1);
    return { id, section: letter, label: rest.join('; '), cells: rest, phone: false };
  });
}

function parseCommands(lines: string[]): Item[] {
  const list = lines.filter((l) => l.startsWith('`'));
  const line = list[0];
  if (list.length !== 1 || line === undefined || !COMMAND_LIST.test(line))
    throw shapeError('B', 'expected one line of backticked command IDs');
  return [...line.matchAll(/`([^`]+)`/g)].flatMap((m) =>
    expandCommand(m[1] ?? '').map((command) => {
      if (!COMMAND_ID.test(command)) throw shapeError('B', `${JSON.stringify(command)} is not a command ID`);
      return { id: `cmd.${command}`, section: 'B' as const, label: command, cells: [], phone: false };
    }),
  );
}

function parseActions(lines: string[]): Item[] {
  const list = lines.filter((l) => /^[a-z]/.test(l) && l.endsWith('.') && l.includes(', '));
  const line = list[0];
  if (list.length !== 1 || line === undefined) throw shapeError('C', 'expected one comma-separated line of actions');
  return line
    .slice(0, -1)
    .split(', ')
    .flatMap((entry) => entry.split(' / '))
    .map((raw) => {
      const slug = raw.trim().toLowerCase().replace(/\s+/g, '-');
      if (!ACTION_SLUG.test(slug)) throw shapeError('C', `${JSON.stringify(raw)} is not an action name`);
      return { id: `action.${slug}`, section: 'C' as const, label: raw.trim(), cells: [], phone: false };
    });
}

function parsePhone(lines: string[], items: Item[]): Item[] {
  const list = lines.filter((l) => l.startsWith(PHONE_PREFIX));
  const line = list[0];
  if (list.length !== 1 || line === undefined || !line.endsWith('.')) throw shapeError('G', `expected one "${PHONE_PREFIX}..." line`);
  const extra: Item[] = [];
  for (const raw of line.slice(PHONE_PREFIX.length, -1).split(', ')) {
    const quoted = /^`([^`]+)`$/.exec(raw);
    if (quoted?.[1] !== undefined) {
      // A backticked ID names a spec requirement that has no row above.
      extra.push({ id: quoted[1], section: 'G', label: quoted[1], cells: [], phone: true });
      continue;
    }
    // An ID may carry a note in parentheses: `chat.attach (picker and photo)`.
    const id = raw.replace(/ \([^)]*\)$/, '');
    const item = items.find((i) => i.id === id);
    if (item === undefined) throw shapeError('G', `${JSON.stringify(id)} names no item in sections A-F`);
    item.phone = true;
  }
  return extra;
}

export function parseChecklist(markdown: string): Checklist {
  const sections: Section[] = [];
  const bodies = new Map<SectionLetter, string[]>();
  let current: string[] | null = null;
  for (const line of markdown.split('\n')) {
    const heading = /^## ([A-Z])\. (.*)$/.exec(line);
    if (heading) {
      const letter = heading[1] ?? '';
      if (!isLetter(letter) || bodies.has(letter)) throw shapeError(letter, 'unknown or repeated section');
      sections.push({ letter, title: `${letter}. ${heading[2] ?? ''}` });
      current = [];
      bodies.set(letter, current);
      continue;
    }
    if (line.startsWith('## ')) throw new Error(`t3-features.md: unknown heading ${JSON.stringify(line)}`);
    current?.push(line);
  }
  for (const letter of LETTERS) if (!bodies.has(letter)) throw shapeError(letter, 'missing');

  const items: Item[] = [];
  for (const { letter } of sections) {
    const lines = (bodies.get(letter) ?? []).map((l) => l.trim()).filter((l) => l !== '' && !MARKER.test(l));
    const list = lines.find((l) => /^([-*+]|\d+\.) /.test(l));
    if (list !== undefined) throw shapeError(letter, `list line ${JSON.stringify(list)} is not a known shape`);
    if (TABLE_SECTIONS.has(letter)) items.push(...parseTable(letter, lines));
    else if (letter === 'B') items.push(...parseCommands(lines));
    else if (letter === 'C') items.push(...parseActions(lines));
    else items.push(...parsePhone(lines, items));
  }
  const seen = new Set<string>();
  for (const { id } of items) {
    if (seen.has(id)) throw new Error(`t3-features.md: item ${id} appears twice`);
    seen.add(id);
  }
  return { sections, items };
}

/** The route paths a section A item names in its Route column. */
export function routePathsOf(item: Item): string[] {
  return [...(item.cells[0] ?? '').matchAll(/`([^`]+)`/g)].map((m) => m[1] ?? '');
}
