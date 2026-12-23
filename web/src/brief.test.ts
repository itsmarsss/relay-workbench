import test from 'node:test';
import assert from 'node:assert/strict';
import { briefText, directionsOf, ledger, receipt, steerOptions, type Direction } from './brief.ts';

const task = {
  currentRun: { id: 'live', status: 'running', stage: 'implement' },
  attempts: [
    { id: 'over', status: 'complete' },
    { id: 'live', status: 'running' },
  ],
  messages: [
    { id: 'a', role: 'user', text: 'Old', delivery: 'delivered' },
    { id: 'x', role: 'assistant', text: 'Reply' },
    { id: 'b', role: 'user', text: 'Unanswered', shownAt: 't', attemptId: 'over' },
    { id: 'c', role: 'user', text: 'Reading', shownAt: 't', attemptId: 'live', standing: true },
    { id: 'd', role: 'user', text: 'Soon', when: 'now', delivery: 'pending' },
    { id: 'e', role: 'user', text: 'Later', delivery: 'pending' },
    {
      id: 'f',
      role: 'user',
      text: 'No',
      shownAt: 't',
      attemptId: 'over',
      outcome: 'declined',
      note: 'Unsafe',
    },
    {
      id: 'g',
      role: 'user',
      text: 'Gone',
      shownAt: 't',
      outcome: 'addressed',
      endedAt: 't',
      standing: true,
    },
  ],
};

test('directions keep their place in the message list as their number', () => {
  assert.deepEqual(
    directionsOf(task).map((row) => [row.number, row.state]),
    [
      [1, 'shown'],
      [3, 'shown'],
      [4, 'shown'],
      [5, 'queued'],
      [6, 'queued'],
      [7, 'declined'],
      [8, 'ended'],
    ],
  );
  assert.deepEqual(directionsOf({}), []);
});

test('a receipt never reads as followed unless the agent said so', () => {
  const receipts = directionsOf(task).map((row) => receipt(row, task));
  assert.deepEqual(
    receipts.map((row) => row.label),
    [
      'Included in an earlier run',
      'Shown to the agent, no answer yet',
      'Shown to the agent, no answer yet',
      'Waiting',
      'Waiting',
      'Declined by the agent',
      'Ended',
    ],
  );
  assert.match(receipts[1]!.detail, /ended without saying/);
  assert.equal(receipts[2]!.detail, '');
  assert.match(receipts[3]!.detail, /current step/);
  assert.match(receipts[4]!.detail, /next run/);
  assert.equal(receipts[5]!.detail, 'Unsafe');
  for (const row of receipts.slice(0, 5))
    assert.doesNotMatch(row.label + row.detail, /done|follow/i);
  // Verification takes no direction, whatever was asked for.
  const checking = { ...task, currentRun: { ...task.currentRun, stage: 'verify' } };
  assert.match(receipt(directionsOf(task)[3]!, checking).detail, /next run/);
});

test('standing directions are pinned until they end, the rest read newest first', () => {
  const { pinned, rest } = ledger(directionsOf(task));
  assert.deepEqual(
    pinned.map((row) => row.number),
    [4],
  );
  assert.deepEqual(
    rest.map((row) => row.number),
    [8, 7, 6, 5, 3, 1],
  );
});

test('the composer offers only what can happen now', () => {
  const modes = (status: string, run?: object, live = true, extra = {}) =>
    steerOptions(
      { status, ...(run ? { currentRun: { status: 'running', ...run } } : {}), ...extra },
      live,
    ).map((row) => row.mode);
  assert.deepEqual(modes('running', { stage: 'implement', harness: 'claude' }), [
    'now',
    'next',
    'redirect',
  ]);
  assert.deepEqual(modes('running', { stage: 'implement', harness: 'pi' }), ['next', 'redirect']);
  assert.deepEqual(modes('running', { stage: 'verify', harness: 'codex' }), ['next']);
  assert.deepEqual(modes('running', { stage: 'implement', harness: 'claude' }, false), ['next']);
  assert.deepEqual(modes('queued'), ['next']);
  assert.deepEqual(modes('awaiting_plan'), ['replan']);
  assert.deepEqual(modes('awaiting_final'), ['changes']);
  assert.deepEqual(modes('completed'), ['followup']);
  assert.deepEqual(modes('paused'), ['next'], 'nothing can be implemented before an approach');
  assert.deepEqual(modes('paused', undefined, true, { chosenApproach: { id: 'x' } }), [
    'next',
    'changes',
  ]);
  const hint = (run: object) =>
    steerOptions({ status: 'running', currentRun: { status: 'running', ...run } }, true)[0]!.hint;
  assert.match(hint({ stage: 'verify' }), /Checks are running.*next run/);
  assert.match(hint({ stage: 'plan', harness: 'pi' }), /Pi cannot.*next run/);
});

test('copied briefs keep who decided and what was declined', () => {
  const text = briefText('Fix it', 'id', {
    revision: 1,
    goal: 'Fix it',
    state: 'Fixed.',
    next: '',
    facts: [{ id: 'f1', text: 'Parser drops NOT', evidence: 'a.ts:3', at: '' }],
    ruledOut: [],
    questions: [],
    decisions: [{ by: 'person', text: 'Approach: Small', rejected: 'Large', at: '' }],
    directions: [{ number: 2, text: 'No', state: 'declined', note: 'Unsafe' } as Direction],
  });
  assert.match(text, /Where it stands: Fixed\./);
  assert.match(text, /- Parser drops NOT · a\.ts:3/);
  assert.match(text, /- You: Approach: Small · Instead of: Large/);
  assert.match(text, /- 2\. No · declined · Unsafe/);
  assert.doesNotMatch(text, /Next:|Ruled out/);
});
