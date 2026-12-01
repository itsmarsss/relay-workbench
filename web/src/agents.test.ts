import test from 'node:test';
import assert from 'node:assert/strict';
import { agentState, agentStateLabel } from './agents.ts';

test('only a CLI missing from PATH reads as not installed', () => {
  assert.equal(agentState({ status: 'ready' }, true, true), 'ready');
  assert.equal(agentState({ status: 'missing' }, true, true), 'missing');
  assert.equal(agentState({ status: 'unavailable', error: 'timeout' }, true, true), 'unknown');
  assert.equal(agentState({ status: 'unchecked' }, true, true), 'unknown');
  assert.equal(agentState(undefined, true, true), 'unknown');
  assert.equal(agentStateLabel.unknown, "Couldn't check");
});

test('turned-off and loading states win over the catalog', () => {
  assert.equal(agentState({ status: 'ready' }, false, true), 'off');
  assert.equal(agentState(undefined, true, false), 'checking');
});
