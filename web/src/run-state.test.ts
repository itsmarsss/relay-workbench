import assert from 'node:assert/strict';
import test from 'node:test';
import { failureNote, runState } from './run-state.ts';

test('a stopped run is not a failed one', () => {
  const label = (run: Record<string, unknown>) => runState(run).label;
  assert.equal(label({ status: 'interrupted' }), 'Stopped');
  assert.equal(label({ status: 'interrupted', error: 'Could not read the log' }), 'Stopped');
  assert.equal(label({ status: 'failed', error: 'No disk space' }), 'Failed');
  assert.equal(label({ status: 'complete', handoff: { verdict: 'blocked' } }), 'Blocked');
  assert.equal(label({ status: 'complete', handoff: { verdict: 'complete' } }), 'Complete');
  assert.equal(runState(null).label, 'Pending');
});

test('failed runs only need the person when the task waits', () => {
  assert.equal(failureNote('blocked'), 'Needs you');
  assert.equal(failureNote('queued'), 'Recovering');
  assert.equal(failureNote('completed'), 'Recovered');
  assert.equal(failureNote('cancelled'), '');
});
