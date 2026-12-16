import test from 'node:test';
import assert from 'node:assert/strict';
import { taskHandoff } from './task-handoff.ts';

const task = {
  id: '550e8400-e29b-41d4-a716-446655440000',
  title: 'Handle edge cases',
  status: 'running',
};

test('direction distinguishes queued, included, and delivered messages using matching run data', () => {
  const summary = taskHandoff({
    ...task,
    currentRun: { id: 'current', stage: 'implement', status: 'running' },
    attempts: [
      { id: 'finished', status: 'complete', stage: 'plan', messageIds: ['m1'] },
      { id: 'current', status: 'running', stage: 'implement', messageIds: ['m2'] },
    ],
    messages: [
      { id: 'm1', text: 'Compare tradeoffs', delivery: 'delivered', attemptId: 'finished' },
      { id: 'm2', text: 'Adjust the parser', delivery: 'pending' },
      { id: 'm3', text: 'Also test mobile', delivery: 'pending' },
    ],
  });
  assert.deepEqual(
    summary.direction.recent.map((m) => [m.state, m.run]),
    [
      ['Queued', ''],
      ['In current run', 'Implementation · current'],
      ['Delivered', 'Solution design · finished'],
    ],
  );
  assert.equal(summary.direction.pending, 2);
  assert.equal(summary.next.owner, 'Relay');
  assert.match(summary.copied, /Compare tradeoffs/);
  assert.doesNotMatch(summary.copied, /handled|seen|resolved/i);
});

test('orphaned or inconsistent direction records never imply receipt', () => {
  const { direction } = taskHandoff({
    ...task,
    attempts: [
      { id: 'a', messageIds: ['different'], status: 'complete' },
      { id: 'b', status: 'failed' },
    ],
    messages: ['a', 'b', 'missing'].map((id, i) => ({
      id: String(i),
      attemptId: id,
      delivery: 'delivered',
    })),
  });
  assert.equal(direction.summary, '3 unconfirmed');
  assert.ok(direction.recent.every((m) => !m.run));
});

test('the latest report is selected across ordinary and follow-up runs by time', () => {
  const prior = {
    id: 'v',
    stage: 'verify',
    status: 'complete',
    finishedAt: '2026-06-02T12:00:00Z',
    verificationEvidence: [
      { code: 0, status: 'complete' },
      { code: 2, status: 'complete' },
      { code: 0, status: 'running' },
      { code: 1, status: 'complete', purpose: 'diagnostic' },
    ],
  };
  const followup = {
    id: 'f',
    stage: 'followup',
    status: 'complete',
    finishedAt: '2026-06-01T12:00:00Z',
    handoff: { summary: 'Readme', evidence: ['**Checked** examples'] },
  };
  const current = taskHandoff({
    ...task,
    attempts: [prior],
    deliveryRuns: [followup],
    updatedSinceVerification: { at: '2026-06-03T12:00:00Z' },
  });
  assert.equal(current.report?.detail, '1 of 2 checks failed');
  assert.equal(current.report?.beforeUpdate, true);
  const newer = taskHandoff({
    ...task,
    attempts: [prior],
    deliveryRuns: [{ ...followup, finishedAt: '2026-06-04T12:00:00Z' }],
  });
  assert.equal(newer.report?.stage, 'Follow-up');
  assert.equal(newer.report?.detail, 'Checked examples');
});

test('open comments and pending direction block acceptance, while the reviewer keeps control', () => {
  const current = taskHandoff({
    ...task,
    status: 'awaiting_final',
    messages: [{ id: 'm', text: 'Recheck', delivery: 'pending' }],
    reviewComments: [{ status: 'open' }, { resolved: false }, { resolved: true }],
  });
  assert.deepEqual(current.next, {
    owner: 'You',
    action: 'Request changes',
    blocker: 'Direction is still pending · 2 open comments',
  });
  assert.equal(taskHandoff({ ...task, status: 'awaiting_plan' }).next.action, 'Choose an approach');
  assert.equal(
    taskHandoff({
      ...task,
      status: 'blocked',
      error: 'Timeout',
      blockerDecision: { id: 'd', summary: 'Missing test data' },
    }).next.blocker,
    'Missing test data',
  );
  assert.equal(
    taskHandoff({ ...task, status: 'queued', waitingFor: { reason: 'Waiting for a slot' } }).next
      .blocker,
    'Waiting for a slot',
  );
  assert.equal(
    taskHandoff({ ...task, status: 'imported', currentRun: { id: 'old', status: 'running' } }).next
      .owner,
    'History',
  );
  assert.equal(
    taskHandoff({
      ...task,
      status: 'completed',
      currentRun: { id: 'f', stage: 'followup', status: 'running' },
    }).next.action,
    'Follow-up',
  );
  assert.equal(
    taskHandoff({ ...task, status: 'completed', branchUpdate: { status: 'review' } }).next.action,
    'Review the branch update',
  );
});

test('large or partial records keep the copy brief and put pending direction first', () => {
  const messages = Array.from({ length: 40 }, (_, i) => ({
    id: String(i),
    text: 'Original',
    attemptId: 'r',
    delivery: 'delivered',
  }));
  messages.push({ id: 'new', text: 'Keep this', attemptId: '', delivery: 'pending' });
  const { direction, report, copied } = taskHandoff({
    ...task,
    messages,
    attempts: [null, { id: 'r', status: 'complete', handoff: { summary: '🪴'.repeat(4000) } }],
  });
  assert.equal(direction.recent[0]?.text, 'Keep this');
  assert.equal(direction.recent.length, 5);
  assert.equal(direction.total, 41);
  assert.equal([...(report?.detail || '')].length, 140);
  assert.ok(copied.length < 1200);
  assert.equal(taskHandoff({ ...task, messages: null, attempts: [null] }).report, undefined);
});
