import { test } from 'node:test';
import assert from 'node:assert/strict';
import { T3Hello, t3HelloBody, t3ThreadOf } from '../hooks/lib/t3hello.ts';
import type { T3HelloDeps } from '../hooks/lib/t3hello.ts';
import type { Reply } from '../hooks/lib/link.ts';
import type { HelloBody } from '../hooks/lib/wire.ts';

// A manual clock: timers fire only when the test advances time.
class FakeClock {
  now = 0;
  timers: { at: number; fn: () => void }[] = [];
  after = (ms: number, fn: () => void) => { this.timers.push({ at: this.now + ms, fn }); };
  async advance(ms: number) {
    const end = this.now + ms;
    for (;;) {
      await settle();
      this.timers.sort((a, b) => a.at - b.at);
      const next = this.timers[0];
      if (!next || next.at > end) break;
      this.timers.shift();
      this.now = Math.max(this.now, next.at);
      next.fn();
    }
    this.now = end;
    await settle();
  }
}

async function settle() {
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

function setup(replies: (Reply | Error)[] = [], over: Partial<T3HelloDeps> = {}) {
  const clock = new FakeClock();
  const posts: { path: string; body: unknown }[] = [];
  const deps: T3HelloDeps = {
    post: async (path, body) => {
      posts.push({ path, body });
      const r = replies.shift() ?? { status: 200, body: { t3: true } };
      if (r instanceof Error) throw r;
      return r;
    },
    now: () => clock.now,
    after: clock.after,
    random: () => 0,
    ...over,
  };
  return { clock, posts, hello: new T3Hello(deps) };
}

function body(sid: string, transcript: string): HelloBody {
  return t3HelloBody({
    sid, cwd: '/w', transcript, model: 'm', version: 'v', instance: 'i', t3Thread: 'thread-1',
  });
}

test('share.t3-from-agent-files: t3ThreadOf returns T3CODE_THREAD_ID for a T3-spawned Claude', () => {
  assert.equal(t3ThreadOf({ T3CODE_THREAD_ID: 'abc' }), 'abc');
  assert.equal(t3ThreadOf({}), '');
  assert.equal(t3ThreadOf({ T3CODE_THREAD_ID: '' }), '');
});

test('share.t3-from-agent-files: t3ThreadOf returns nothing when TMUX_PANE is set (tmux sessions keep today\'s hello)', () => {
  assert.equal(t3ThreadOf({ T3CODE_THREAD_ID: 'abc', TMUX_PANE: '%3' }), '');
});

test('share.t3-from-agent-files: t3ThreadOf returns nothing for a Claude started from a T3 thread\'s shell (CLAUDECODE or CLAUDE_PID set)', () => {
  assert.equal(t3ThreadOf({ T3CODE_THREAD_ID: 'abc', CLAUDECODE: '1' }), '');
  assert.equal(t3ThreadOf({ T3CODE_THREAD_ID: 'abc', CLAUDE_PID: '4242' }), '');
});

test('share.t3-from-agent-files: the T3 hello body has empty pane/tmux/session, the transcript and t3Thread', () => {
  const b = body('s1', '/h/.claude/projects/-w/s1.jsonl');
  assert.deepEqual(b, {
    sid: 's1', pane: '', tmux: '', session: '', cwd: '/w', transcript: '/h/.claude/projects/-w/s1.jsonl', model: 'm',
    version: 'v', mod: b.mod, instance: 'i', ops: [], dropped: 0, t3Thread: 'thread-1',
  });
  assert.match(b.mod, /^\d+\.\d+\.\d+$/);
});

test('share.t3-from-agent-files: one post per (sid, transcript); a new sid after /clear posts again', async () => {
  const { clock, posts, hello } = setup();
  hello.report(body('s1', '/t/s1.jsonl'));
  hello.report(body('s1', '/t/s1.jsonl'));
  await clock.advance(10);
  hello.report(body('s1', '/t/s1.jsonl'));
  assert.equal(posts.length, 1);
  assert.equal(posts[0]?.path, '/mod/v1/hello');
  assert.deepEqual(posts[0]?.body, body('s1', '/t/s1.jsonl'));
  assert.ok(hello.has('s1', '/t/s1.jsonl'));
  assert.ok(!hello.has('s2', '/t/s2.jsonl'));
  hello.report(body('s2', '/t/s2.jsonl'));
  await clock.advance(10);
  assert.equal(posts.length, 2);
  assert.equal((posts[1]?.body as HelloBody).sid, 's2');
});

test('share.t3-from-agent-files: retries with backoff on failure, stops on 2xx and on 400', async () => {
  const { clock, posts, hello } = setup([new Error('refused'), { status: 503, body: null }, { status: 200, body: { t3: true } }]);
  hello.report(body('s1', '/t/s1.jsonl'));
  await clock.advance(1);
  assert.equal(posts.length, 1);
  await clock.advance(400);
  assert.equal(posts.length, 1, 'waits out the backoff');
  await clock.advance(200);
  assert.equal(posts.length, 2, 'retries after a network error');
  await clock.advance(1100);
  assert.equal(posts.length, 3, 'retries after a 5xx');
  await clock.advance(120_000);
  assert.equal(posts.length, 3, 'stops after the 2xx');

  const old = setup([{ status: 400, body: null }]);
  old.hello.report(body('s1', '/t/s1.jsonl'));
  await old.clock.advance(120_000);
  assert.equal(old.posts.length, 1, 'a session-events that refuses an empty pane is not asked again');
  old.hello.report(body('s1', '/t/s1.jsonl'));
  await old.clock.advance(10);
  assert.equal(old.posts.length, 1);
});

test('share.t3-from-agent-files: asks the trusted listener before posting unless TL_MOD_URL is set', async () => {
  let trust = false;
  let asked = 0;
  const { clock, posts, hello } = setup([], { trusted: async () => { asked++; return trust; } });
  hello.report(body('s1', '/t/s1.jsonl'));
  await clock.advance(1);
  assert.equal(asked, 1);
  assert.equal(posts.length, 0, 'an untrusted listener is not told');
  trust = true;
  await clock.advance(2000);
  assert.equal(asked, 2);
  assert.equal(posts.length, 1, 'asked again after the backoff, then posted');

  // With TL_MOD_URL set the caller passes no `trusted`: the post goes at once.
  const direct = setup();
  direct.hello.report(body('s1', '/t/s1.jsonl'));
  await direct.clock.advance(1);
  assert.equal(direct.posts.length, 1);
});

test('share.t3-from-agent-files: a module without timers any more stops retrying quietly', async () => {
  const { clock, posts, hello } = setup([new Error('refused')], {
    after: () => { throw new Error('unloaded'); },
  });
  hello.report(body('s1', '/t/s1.jsonl'));
  await clock.advance(120_000);
  assert.equal(posts.length, 1);
});
