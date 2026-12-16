import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  expiryValue,
  localExpiry,
  memoryPayload,
  memoryState,
  newDraft,
  type Memory,
} from './memory.ts';

const now = Date.parse('2030-02-01T10:00:00Z');
const task: Memory = {
  ...newDraft('billing'),
  title: 'Invoice rounding',
  content: 'Round the final total.',
  evidence: 'Invoice calculation tests',
  id: 'rule',
  revision: 3,
  approvedRevision: 3,
  status: 'active',
  source: { type: 'agent', taskId: 'billing' },
  updatedAt: '2030-02-01T09:40:00Z',
  expiresAt: null,
};

test('the memory library defaults to global while task capture stays local', () => {
  assert.equal(newDraft('').scope, 'global');
  assert.equal(newDraft('billing').scope, 'task');
  assert.equal(newDraft('billing').targetId, 'billing');
  assert.throws(() => memoryPayload({ ...task, targetId: '' }, ''), /target/);
  assert.throws(() => memoryPayload({ ...task, scope: 'project', targetId: '' }, ''), /target/);
  assert.throws(() => memoryPayload({ ...task, title: '   ' }, ''), /title/);
  assert.throws(() => memoryPayload({ ...task, evidence: '🟠'.repeat(2001) }, ''), /bytes/);
});

test('promotion keeps the exact inspected revision, clears targets and excludes provenance fields', () => {
  const payload = memoryPayload({ ...task, scope: 'global' }, '', task);
  assert.deepEqual(payload, {
    scope: 'global',
    targetId: '',
    kind: 'observation',
    revision: 3,
    title: task.title,
    content: task.content,
    evidence: task.evidence,
    status: 'active',
    expiresAt: null,
  });
  const created = memoryPayload({ ...task, scope: 'project', targetId: 'invoices' }, '');
  assert.equal('revision' in created, false);
  assert.equal(created.targetId, 'invoices');
});

test('editing a proposal or disabled entry requires a separate explicit activation', () => {
  const stale = { ...task, approvedRevision: 2 };
  assert.equal(memoryState(task, now), 'active');
  assert.equal(memoryState(stale, now), 'proposed');
  for (const row of [
    stale,
    { ...task, status: 'disabled' as const },
    { ...task, status: 'proposed' as const },
  ]) {
    assert.notEqual(memoryPayload(row, '', row).status, 'active');
    assert.equal(memoryPayload(row, '', row, true).status, 'active');
  }
});

test('local expiry round-trips the original offset and refuses invalid or past dates', () => {
  const previous = '2030-11-03T01:15:12.123456-04:00';
  assert.equal(expiryValue(localExpiry(previous), previous), previous);
  assert.equal(expiryValue('', previous), null);
  assert.equal(localExpiry(expiryValue('2030-12-25T20:10', null)), '2030-12-25T20:10');
  assert.throws(() => expiryValue('2030-02-30T12:00', null), /valid date/);
  assert.equal(memoryState({ ...task, expiresAt: new Date(now).toISOString() }, now), 'expired');
  assert.equal(memoryState({ ...task, expiresAt: 'invalid' }, now), 'expired');
  assert.throws(() => memoryPayload(task, '2029-01-01T00:00', task, true, now), /future/);
});
