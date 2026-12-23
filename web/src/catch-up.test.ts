import test from 'node:test';
import assert from 'node:assert/strict';
import {
  afterSeen,
  age,
  headline,
  onlyTasks,
  rowAction,
  rowSentence,
  unseen,
  type CatchUpItem,
  type CatchUpView,
} from './catch-up.ts';

const item = (taskId: string, extra: Partial<CatchUpItem> = {}): CatchUpItem => ({
  taskId,
  title: taskId,
  repositories: [],
  status: 'completed',
  state: 'It works.',
  changes: [],
  ...extra,
});
const change = (at: string) => ({ kind: 'stage', text: 'Done', at });
const ask = {
  kind: 'plan' as const,
  question: 'Choose an approach.',
  ifNothing: 'Nothing is built.',
  since: '2026-01-01T00:00:00Z',
};
const view: CatchUpView = {
  at: '2026-01-02T00:00:00.000Z',
  groups: [
    {
      id: 'needsYou',
      items: [item('plan', { asks: [ask], new: true, changes: [change('2026-01-01')] })],
    },
    {
      id: 'changed',
      items: [
        item('done', { changes: [change('2026-01-01')] }),
        item('moving', {
          status: 'running',
          run: { id: 'r', stage: 'review' },
          changes: [change('2026-01-01')],
        }),
        item('newer', { changes: [change('2026-01-03'), change('2026-01-01')] }),
      ],
    },
    {
      id: 'working',
      items: [item('busy', { status: 'running', run: { id: 's', stage: 'plan' } })],
    },
    { id: 'quiet', items: [item('stuck', { reasons: ['No activity.'] })] },
  ],
};
const ids = (value: CatchUpView) =>
  value.groups.map((group) => group.id + ':' + group.items.map((row) => row.taskId).join(','));

test('marking as seen clears news but keeps decisions, running work and anything newer', () => {
  const after = afterSeen(view, view.at);
  assert.deepEqual(ids(after), [
    'needsYou:plan',
    'changed:newer',
    'working:moving,busy',
    'quiet:stuck',
  ]);
  assert.deepEqual(after.groups[0]!.items[0]!.changes, []);
  assert.equal(after.groups[1]!.items[0]!.changes.length, 1);
  assert.equal(unseen(after).length, 1);
  assert.equal(unseen(view).length, 4, 'the original view is left alone for undo');
});

test('marking a filtered view leaves other tasks unseen', () => {
  assert.equal(ids(afterSeen(view, view.at, new Set(['done'])))[1], 'changed:moving,newer');
  assert.deepEqual(ids(onlyTasks(view, new Set(['stuck'])))[3], 'quiet:stuck');
});

test('the headline counts groups in plain words', () => {
  assert.equal(headline(view), '1 needs you · 3 changed · 1 being worked on · 1 looks stuck');
  assert.equal(headline(onlyTasks(view, new Set())), 'Nothing needs you and nothing changed');
});

test('a row says the question, the reason or where the task stands', () => {
  const now = Date.parse('2026-01-01T03:00:00Z');
  const [plan] = view.groups[0]!.items;
  assert.equal(rowSentence(plan!, 'needsYou'), 'Choose an approach.');
  assert.equal(rowAction(plan!, 'needsYou'), 'Choose');
  assert.equal(age({ ...plan!, since: ask.since }, 'needsYou', now), 'waiting 3h');
  assert.equal(rowSentence(view.groups[3]!.items[0]!, 'quiet'), 'No activity.');
  // The last result is not where a running task stands now.
  const running = item('x', { stateFrom: 'result', run: { id: 'r', stage: 'plan' } });
  assert.equal(rowSentence(running, 'working'), '');
  assert.equal(rowSentence({ ...running, stateFrom: 'brief' }, 'working'), 'It works.');
});
