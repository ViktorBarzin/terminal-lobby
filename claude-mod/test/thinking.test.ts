import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ThinkingStart } from '../hooks/lib/thinking.ts';

test('a thinking spinner in an open main step marks the next block once', () => {
  const t = new ThinkingStart();
  t.stepStarted({ turnId: 'T', index: 0 });
  assert.deepEqual(t.spinner('thinking'), { turnId: 'T', index: 0, block: 0 });
  assert.equal(t.spinner('thinking'), null);
});

test('the mark names the block after the last one the step streamed', () => {
  const t = new ThinkingStart();
  t.stepStarted({ turnId: 'T', index: 2 });
  t.chunk(0);
  t.chunk(1);
  assert.deepEqual(t.spinner('thinking'), { turnId: 'T', index: 2, block: 2 });
});

test('thinking again after other work in the same step is a new mark', () => {
  const t = new ThinkingStart();
  t.stepStarted({ turnId: 'T', index: 0 });
  assert.deepEqual(t.spinner('thinking'), { turnId: 'T', index: 0, block: 0 });
  t.chunk(0);
  t.spinner('responding');
  t.chunk(1);
  assert.deepEqual(t.spinner('thinking'), { turnId: 'T', index: 0, block: 2 });
});

test('the spinner is quiet outside a main step', () => {
  const t = new ThinkingStart();
  assert.equal(t.spinner('thinking'), null);
  t.stepStarted({ turnId: 'T', index: 0, agentId: 'a1' });
  assert.equal(t.spinner('thinking'), null);
  t.stepStarted({ turnId: 'T', index: 1 });
  t.stepDone();
  assert.equal(t.spinner('thinking'), null);
});

test('a subagent step leaves the main step open', () => {
  const t = new ThinkingStart();
  t.stepStarted({ turnId: 'T', index: 0 });
  t.stepStarted({ turnId: 'T', index: 0, agentId: 'a1' });
  t.stepDone('a1');
  assert.deepEqual(t.spinner('thinking'), { turnId: 'T', index: 0, block: 0 });
});

test('a block the thinking chunks already opened is not marked', () => {
  const t = new ThinkingStart();
  t.stepStarted({ turnId: 'T', index: 0 });
  t.chunk(0, 'thinking');
  assert.equal(t.spinner('thinking'), null);
});
