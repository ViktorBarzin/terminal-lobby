import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  IDLE_COMPACT_MARGIN_MS, IdleCompact, type IdleCompactConfig, type IdleCompactDeps, type IdleCompactUsage, parseIdleCompact,
} from '../hooks/lib/idlecompact.ts';
import type { IdleCompactEvent } from '../hooks/lib/wire.ts';

const HOUR = 3_600_000;
const ON: IdleCompactConfig = { enabled: true, minTokens: 100_000 };

async function settle() {
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

// A manual clock: a timer fires only when the test advances time past it.
class FakeClock {
  now = 0;
  timers: { at: number; fn: () => void; live: boolean }[] = [];
  after = (ms: number, fn: () => void) => {
    const t = { at: this.now + ms, fn, live: true };
    this.timers.push(t);
    return { cancel: () => { t.live = false; } };
  };
  armed() {
    return this.timers.filter((t) => t.live);
  }
  async advance(ms: number) {
    const end = this.now + ms;
    for (;;) {
      await settle();
      const next = this.armed().sort((a, b) => a.at - b.at)[0];
      if (!next || next.at > end) break;
      next.live = false;
      this.now = Math.max(this.now, next.at);
      next.fn();
    }
    this.now = end;
    await settle();
  }
}

function setup(
  over: { usage?: IdleCompactUsage; status?: 'busy' | 'waiting' | 'idle' } = {},
  wrap: (d: IdleCompactDeps) => IdleCompactDeps = (d) => d,
) {
  const clock = new FakeClock();
  const sent: IdleCompactEvent[] = [];
  const world: {
    usage: IdleCompactUsage;
    status: 'busy' | 'waiting' | 'idle';
    compacts: number;
    compactReply: () => Promise<{ skip?: string; tokensBefore?: number }>;
  } = {
    usage: over.usage ?? { tokens: 150_000, promptCache: { isWarm: true, expiresAt: HOUR, ttl: '1h' } },
    status: over.status ?? 'idle',
    compacts: 0,
    compactReply: () => Promise.resolve({ tokensBefore: 152_000 }),
  };
  const deps: IdleCompactDeps = {
    usage: async () => world.usage,
    state: async () => world.status,
    after: clock.after,
    compact: () => {
      world.compacts++;
      return world.compactReply();
    },
    send: (ev) => { sent.push(ev); },
    now: () => clock.now,
  };
  const idle = new IdleCompact(wrap(deps));
  return { clock, sent, world, idle };
}

// An enabled instance that heard a turn end with nothing in the background,
// then the session go idle.
async function idleWith(over: Parameters<typeof setup>[0] = {}) {
  const s = setup(over);
  s.idle.setConfig(ON);
  s.idle.onTurnEnd(0);
  s.idle.onState('idle');
  await settle();
  return s;
}

test('compact.off-switch: a hello reply without idleCompact, or with a malformed one, reads as off', () => {
  for (const body of [
    null, undefined, 'x', {}, { token: 't' }, { idleCompact: null }, { idleCompact: { enabled: 'true', minTokens: 100000 } },
    { idleCompact: { enabled: true } }, { idleCompact: { enabled: true, minTokens: 0 } },
    { idleCompact: { enabled: true, minTokens: -5 } }, { idleCompact: { enabled: true, minTokens: '100000' } },
    { idleCompact: { enabled: true, minTokens: Number.NaN } }, { idleCompact: { enabled: false, minTokens: 100000 } },
  ]) {
    assert.equal(parseIdleCompact(body).enabled, false, JSON.stringify(body));
  }
  assert.deepEqual(parseIdleCompact({ token: 't', idleCompact: { enabled: true, minTokens: 80000 } }), { enabled: true, minTokens: 80000 });
});

test('compact.off-switch: while disabled nothing is armed and nothing is sent', async () => {
  const { clock, sent, world, idle } = setup();
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  idle.setConfig({ enabled: false, minTokens: 100_000 });
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(clock.timers.length, 0);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

test('compact.off-switch: turning off cancels an armed timer', async () => {
  const { clock, sent, world, idle } = await idleWith();
  assert.equal(clock.armed().length, 1);
  idle.setConfig({ enabled: false, minTokens: 100_000 });
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

test('compact.before-cache-expires: the timer fires 5 minutes before the reported expiry', async () => {
  const { clock, world } = await idleWith();
  assert.equal(IDLE_COMPACT_MARGIN_MS, 300_000);
  await clock.advance(HOUR - IDLE_COMPACT_MARGIN_MS - 1);
  assert.equal(world.compacts, 0);
  await clock.advance(1);
  assert.equal(world.compacts, 1);
});

test('compact.before-cache-expires: an expiry less than 5 minutes away fires at once', async () => {
  const { clock, world } = await idleWith({ usage: { tokens: 150_000, promptCache: { isWarm: true, expiresAt: 60_000, ttl: '1h' } } });
  await clock.advance(0);
  assert.equal(world.compacts, 1);
});

test('compact.before-cache-expires: a 5-minute cache arms nothing and says short-ttl once per instance', async () => {
  const { clock, sent, world, idle } = await idleWith({
    usage: { tokens: 150_000, promptCache: { isWarm: true, expiresAt: 300_000, ttl: '5m' } },
  });
  assert.equal(clock.armed().length, 0);
  idle.onTurnStart({});
  idle.onState('busy');
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: 0, outcome: 'skipped', tokens: 150_000, reason: 'short-ttl' }]);
});

test('compact.before-cache-expires: nothing cached yet arms nothing', async () => {
  const { clock, sent } = await idleWith({ usage: { tokens: 150_000 } });
  assert.equal(clock.armed().length, 0);
  assert.deepEqual(sent, []);
});

test('compact.before-cache-expires: an expiry that moved later re-arms for it without an event', async () => {
  const { clock, sent, world } = await idleWith();
  // A background request read the cache meanwhile: the expiry moved 20 min on.
  world.usage = { tokens: 150_000, promptCache: { isWarm: true, expiresAt: HOUR + 1_200_000, ttl: '1h' } };
  await clock.advance(HOUR - IDLE_COMPACT_MARGIN_MS);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
  await clock.advance(1_200_000);
  assert.equal(world.compacts, 1);
});

test('compact.when-idle-and-large: an idle session at 100k+ tokens compacts and logs the size before', async () => {
  const { clock, sent, world } = await idleWith();
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'compacted', tokens: 152_000 }]);
});

test('compact.when-idle-and-large: the context size stands in when the engine records no tokensBefore', async () => {
  const { clock, sent, world } = await idleWith();
  world.compactReply = () => Promise.resolve({});
  await clock.advance(HOUR);
  assert.equal(sent[0]?.outcome, 'compacted');
  assert.equal(sent[0]?.tokens, 150_000);
});

test('compact.when-idle-and-large: the threshold is the configured minTokens, inclusive', async () => {
  const { clock, world, idle } = setup({ usage: { tokens: 80_000, promptCache: { isWarm: true, expiresAt: HOUR, ttl: '1h' } } });
  idle.setConfig({ enabled: true, minTokens: 80_000 });
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
});

test('compact.skips-others: a session below the threshold is not compacted and the skip says below-threshold', async () => {
  const { clock, sent, world } = await idleWith({ usage: { tokens: 99_999, promptCache: { isWarm: true, expiresAt: HOUR, ttl: '1h' } } });
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'skipped', tokens: 99_999, reason: 'below-threshold' }]);
});

test('compact.skips-others: unknown context size counts as below the threshold', async () => {
  const { clock, sent, world } = await idleWith({ usage: { promptCache: { isWarm: true, expiresAt: HOUR, ttl: '1h' } } });
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.equal(sent[0]?.reason, 'below-threshold');
  assert.equal(sent[0]?.tokens, 0);
});

test('compact.idle-means-quiet: busy, or waiting on the person, cancels the timer', async () => {
  for (const [status, waitingFor] of [['busy', undefined], ['waiting', 'permission prompt'], ['idle', 'dialog open']] as const) {
    const { clock, sent, world, idle } = await idleWith();
    idle.onState(status, waitingFor);
    await clock.advance(2 * HOUR);
    assert.equal(world.compacts, 0, `${status}/${waitingFor}`);
    assert.deepEqual(sent, []);
  }
});

test('compact.idle-means-quiet: a turn that starts cancels the timer, and no event says so', async () => {
  const { clock, sent, world, idle } = await idleWith();
  idle.onTurnStart({});
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

test('compact.idle-means-quiet: a timer that fires on a session no longer idle skips with busy', async () => {
  const { clock, sent, world } = await idleWith();
  world.status = 'busy';
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.equal(sent[0]?.reason, 'busy');
});

test('compact.idle-means-quiet: a cold cache at the fire skips with cache-cold', async () => {
  const { clock, sent, world } = await idleWith();
  world.usage = { tokens: 150_000, promptCache: { isWarm: false, expiresAt: HOUR, ttl: '1h' } };
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.equal(sent[0]?.reason, 'cache-cold');
});

// Claude Code's session.state stays idle while a background shell or a
// Monitor runs: only the turn end (classic Stop's background_tasks) says so.
test('compact.idle-means-quiet: a background shell still running at the turn end skips with busy', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnEnd(1);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'skipped', tokens: 150_000, reason: 'busy' }]);
});

// An Interrupt or a StopFailure lists no background work: session.state,
// busy while a background agent runs, decides alone.
test('compact.idle-means-quiet: after a turn end with no background list, a background agent still running skips with busy', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnEnd('unlisted');
  idle.onState('idle');
  await settle();
  world.status = 'busy';
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.equal(sent[0]?.reason, 'busy');
});

test('compact.idle-means-quiet: an instance that heard no turn end arms nothing and says nothing', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(clock.timers.length, 0);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

test('compact.idle-means-quiet: a turn that started after the last turn end arms nothing until it ends', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnEnd(0);
  idle.onTurnStart({});
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(clock.armed().length, 0);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

// Claude Code 2.1.353 raises classic Interrupt in place of Stop for a turn
// that Esc or Ctrl+C, a denied permission or a rewind ended, and StopFailure
// for one an API error ended. session.state may go idle before or after it.
test('compact.when-idle-and-large: an interrupted, a denied and a failed turn are compacted after the delay', async () => {
  for (const [turn, idleBeforeTurnEnd] of [['interrupted', false], ['denied', true], ['failed', true]] as const) {
    const { clock, sent, world, idle } = setup();
    idle.setConfig(ON);
    idle.onTurnStart({});
    world.status = 'busy';
    idle.onState('busy');
    if (idleBeforeTurnEnd) {
      world.status = 'idle';
      idle.onState('idle');
      idle.onTurnEnd('unlisted');
    } else {
      idle.onTurnEnd('unlisted');
      world.status = 'idle';
      idle.onState('idle');
    }
    await clock.advance(HOUR - IDLE_COMPACT_MARGIN_MS - 1);
    assert.equal(world.compacts, 0, turn);
    await clock.advance(1);
    assert.equal(world.compacts, 1, turn);
    assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'compacted', tokens: 152_000 }], turn);
  }
});

test('compact.when-idle-and-large: a turn end heard while the session still reads busy arms when it goes idle', async () => {
  const { clock, world, idle } = setup({ status: 'busy' });
  idle.setConfig(ON);
  idle.onTurnEnd(0);
  await settle();
  assert.equal(clock.armed().length, 0);
  world.status = 'idle';
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
});

// turn.start reaches every hook for a subagent's or a fork's loop too, with
// its agentId: only the main loop's starts a new quiet spell.
test('compact.idle-means-quiet: a subagent or fork turn that starts in the quiet spell leaves the timer armed', async () => {
  const { clock, world, idle } = await idleWith();
  idle.onTurnStart({ agentId: 'a1b2c3' });
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
});

test('compact.once-per-quiet-spell: our own compaction\'s summarizer fork does not start a quiet spell or a busy skip', async () => {
  const { clock, sent, world, idle } = await idleWith();
  world.compactReply = async () => {
    // The summarizer runs as a fork of the main loop, and the session reads busy.
    idle.onTurnStart({ agentId: 'compact-fork' });
    idle.onState('busy');
    return { tokensBefore: 152_000 };
  };
  await clock.advance(HOUR);
  idle.onCompacted();
  // The summary request moved the expiry an hour on; the session is idle again.
  world.usage = { tokens: 20_000, promptCache: { isWarm: true, expiresAt: 2 * HOUR, ttl: '1h' } };
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 1);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'compacted', tokens: 152_000 }]);
  // A fresh quiet spell after the next main turn compacts again: the fork did
  // not take the spell's place.
  idle.onTurnStart({});
  world.usage = { tokens: 150_000, promptCache: { isWarm: true, expiresAt: 4 * HOUR, ttl: '1h' } };
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 2);
});

test('compact.idle-means-quiet: once the background work is over, the next quiet spell compacts', async () => {
  const { clock, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnEnd(1);
  idle.onState('idle');
  // The shell's result wakes the session: a turn that ends with nothing left.
  idle.onTurnStart({});
  idle.onState('busy');
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
});

// An Interrupt or a StopFailure lists nothing, and session.state reads idle
// while a Monitor runs: the last Stop's list still stands.
test('compact.idle-means-quiet: a turn interrupted while a Monitor the last Stop listed still runs skips with busy', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnEnd(1);
  idle.onState('idle');
  // The Monitor's event wakes the session; the person presses Esc.
  idle.onTurnStart({});
  idle.onState('busy');
  idle.onTurnEnd('unlisted');
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.equal(sent[0]?.reason, 'busy');
});

// A promise the test lets go of by hand.
function gate() {
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  return { held, release };
}

test('compact.idle-means-quiet: a turn that starts while the arm reads usage leaves nothing armed', async () => {
  const g = gate();
  const { clock, world, idle } = setup({}, (d) => ({ ...d, usage: async () => { await g.held; return world.usage; } }));
  idle.setConfig(ON);
  idle.onTurnEnd(0);
  idle.onState('idle');
  idle.onTurnStart({});
  g.release();
  await settle();
  assert.equal(clock.timers.length, 0);
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 0);
});

test('compact.keeps-the-message: a turn that starts while the fire reads the session compacts nothing', async () => {
  const g = gate();
  let hold = false;
  const { clock, sent, world, idle } = setup({}, (d) => ({
    ...d,
    state: async () => {
      if (hold) await g.held;
      return world.status;
    },
  }));
  idle.setConfig(ON);
  idle.onTurnEnd(0);
  idle.onState('idle');
  await settle();
  hold = true;
  await clock.advance(HOUR);
  idle.onTurnStart({});
  g.release();
  await settle();
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

test('compact.once-per-quiet-spell: once compacted, a later fire in the same spell compacts nothing and says nothing', async () => {
  const { clock, sent, world, idle } = await idleWith();
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
  // The compaction made the session busy, then idle again, and the cache moved.
  world.usage = { tokens: 20_000, promptCache: { isWarm: true, expiresAt: 2 * HOUR, ttl: '1h' } };
  idle.onCompacted();
  idle.onState('busy');
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 1);
  assert.deepEqual(sent.map((e) => e.outcome), ['compacted']);
});

test('compact.once-per-quiet-spell: a new turn allows the next compaction', async () => {
  const { clock, world, idle } = await idleWith();
  await clock.advance(HOUR);
  idle.onTurnStart({});
  world.usage = { tokens: 150_000, promptCache: { isWarm: true, expiresAt: 3 * HOUR, ttl: '1h' } };
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 2);
});

test('compact.once-per-quiet-spell: a skip is logged once per quiet spell', async () => {
  const { clock, sent, world, idle } = await idleWith({ usage: { tokens: 50_000, promptCache: { isWarm: true, expiresAt: HOUR, ttl: '1h' } } });
  await clock.advance(HOUR);
  world.usage = { tokens: 50_000, promptCache: { isWarm: true, expiresAt: 2 * HOUR, ttl: '1h' } };
  idle.onState('busy');
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.deepEqual(sent.map((e) => e.reason), ['below-threshold']);
  idle.onTurnStart({});
  world.usage = { tokens: 50_000, promptCache: { isWarm: true, expiresAt: 3 * HOUR, ttl: '1h' } };
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.deepEqual(sent.map((e) => e.reason), ['below-threshold', 'below-threshold']);
});

test('compact.built-in-first: a compaction Claude made by itself since the turn leaves ours out', async () => {
  const { clock, sent, world, idle } = await idleWith();
  idle.onCompacted();
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'skipped', tokens: 150_000, reason: 'already-compacted' }]);
});

test('compact.once-per-quiet-spell: an auto-compaction inside a turn does not count against the quiet spell after it', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnStart({});
  // Claude compacts mid-turn at its own auto point; the turn then grows again.
  idle.onCompacted();
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
  assert.equal(sent[0]?.outcome, 'compacted');
});

test('compact.built-in-first: a compaction Claude makes after the turn has ended still counts', async () => {
  const { clock, sent, world, idle } = setup();
  idle.setConfig(ON);
  idle.onTurnStart({});
  idle.onTurnEnd(0);
  idle.onCompacted();
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 0);
  assert.equal(sent[0]?.reason, 'already-compacted');
});

test('compact.built-in-first: a turn clears the mark of an earlier compaction', async () => {
  const { clock, world, idle } = await idleWith();
  idle.onCompacted();
  idle.onTurnStart({});
  idle.onTurnEnd(0);
  idle.onState('idle');
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
});

test('compact.logs-each-run: a compaction a hook vetoed is a skip that says vetoed, and is not retried', async () => {
  const { clock, sent, world, idle } = await idleWith();
  world.compactReply = () => Promise.resolve({ skip: 'not now' });
  await clock.advance(HOUR);
  world.usage = { tokens: 150_000, promptCache: { isWarm: true, expiresAt: 2 * HOUR, ttl: '1h' } };
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 1);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'skipped', tokens: 150_000, reason: 'vetoed' }]);
});

test('compact.logs-each-run: a compaction that rejects is a failure with its error, and is not retried', async () => {
  const { clock, sent, world, idle } = await idleWith();
  world.compactReply = () => Promise.reject(new Error('a turn is running'));
  await clock.advance(HOUR);
  world.usage = { tokens: 150_000, promptCache: { isWarm: true, expiresAt: 2 * HOUR, ttl: '1h' } };
  idle.onState('idle');
  await clock.advance(2 * HOUR);
  assert.equal(world.compacts, 1);
  assert.deepEqual(sent, [{ type: 'idle_compact', t: HOUR - IDLE_COMPACT_MARGIN_MS, outcome: 'failed', tokens: 150_000, reason: 'a turn is running' }]);
});

test('compact.silent: a run calls compact once and sends one event, and a broken engine never throws', async () => {
  const { clock, sent, world } = await idleWith();
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
  assert.equal(sent.length, 1);
  const broken = new IdleCompact({
    usage: () => Promise.reject(new Error('gone')),
    state: () => Promise.reject(new Error('gone')),
    after: () => { throw new Error('unloaded'); },
    compact: () => Promise.reject(new Error('gone')),
    send: () => { throw new Error('gone'); },
    now: () => 0,
  });
  broken.setConfig(ON);
  broken.onState('idle');
  broken.onTurnStart({});
  broken.onTurnEnd(0);
  broken.onCompacted();
  await settle();
});

test('compact.idle-means-quiet: a hot reload into an idle session arms nothing until a turn has ended', async () => {
  const { clock, sent, world, idle } = setup();
  // A fresh module hears the hello reply but no turn end: it cannot tell
  // whether background work runs, so it waits for the next turn.
  idle.setConfig(ON);
  await clock.advance(2 * HOUR);
  assert.equal(clock.timers.length, 0);
  assert.equal(world.compacts, 0);
  assert.deepEqual(sent, []);
});

test('compact.off-switch: turning on while the session sits idle arms the timer', async () => {
  const { clock, world, idle } = setup();
  idle.onTurnEnd(0);
  idle.setConfig(ON);
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
});

test('compact.off-switch: a repeated hello reply keeps the timer already armed', async () => {
  const { clock, world, idle } = await idleWith();
  await clock.advance(30 * 60_000);
  idle.setConfig(ON);
  await clock.advance(HOUR);
  assert.equal(world.compacts, 1);
  assert.equal(clock.timers.length, 1);
});

test('compact.silent: the instance says it is compacting only while its own compaction runs', async () => {
  const s = setup();
  const seen: boolean[] = [];
  s.world.compactReply = () => {
    seen.push(s.idle.compacting);
    return Promise.resolve({ tokensBefore: 152_000 });
  };
  s.idle.setConfig(ON);
  s.idle.onTurnEnd(0);
  s.idle.onState('idle');
  await settle();
  assert.equal(s.idle.compacting, false);
  await s.clock.advance(HOUR);
  assert.deepEqual(seen, [true]);
  assert.equal(s.idle.compacting, false);
});

test('compact.silent: a failed compaction does not leave the instance compacting', async () => {
  const { clock, world, idle } = await idleWith();
  world.compactReply = () => Promise.reject(new Error('429'));
  await clock.advance(HOUR);
  assert.equal(idle.compacting, false);
});
