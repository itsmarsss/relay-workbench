import assert from 'node:assert/strict';
import test from 'node:test';
import { nextStep } from './presentation.ts';
import type { Task } from './types.ts';

test('accepted work says what became of its pull requests', () => {
  const step = (...states: string[]) =>
    nextStep({
      id: 'a',
      title: 'a',
      status: 'completed',
      pullRequests: states.map((state) => ({ url: 'https://example.test/pull/7', state })),
    } as Task);
  assert.equal(step('merged'), 'Pull request merged');
  assert.equal(step('closed'), 'Pull request closed');
  assert.equal(step('merged', 'open'), 'Pull request open');
  assert.equal(step(), 'Publish or follow up');
});
