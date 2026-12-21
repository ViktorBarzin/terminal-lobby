import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parseThread, skipReason } from '../src/run.ts';

const thread = { environmentId: '797957f3-ab93-4bfd-a303-75756df3472b', threadId: 'thread-1' };

test('mode.native-parity: --thread takes <environmentId>/<threadId>', () => {
  assert.deepEqual(parseThread(`${thread.environmentId}/${thread.threadId}`), thread);
  assert.equal(parseThread(undefined), null);
  assert.throws(() => parseThread('thread-1'), /environmentId>\/<threadId/);
  assert.throws(() => parseThread('a/b/c'), /environmentId>\/<threadId/);
});

test('mode.native-parity: a mutating check runs only with --allow-mutations on a scratch thread', () => {
  const reads = { mutates: false };
  const writes = { mutates: true };
  assert.equal(skipReason(undefined, { allowMutations: true, thread }), 'no automated check');
  assert.equal(skipReason(reads, { allowMutations: false, thread: null }), null);
  assert.match(skipReason(writes, { allowMutations: false, thread }) ?? '', /--allow-mutations/);
  assert.match(skipReason(writes, { allowMutations: true, thread: null }) ?? '', /--thread/);
  assert.equal(skipReason(writes, { allowMutations: true, thread }), null);
});
