import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  decisionKey,
  selectedDecisions,
  effectHeadline,
  evidenceLine,
  groupProposals,
  pageTitle,
  pendingConfirmations,
  primaryLabel,
  primaryRequest,
  selectable,
  answerable,
  waitingAsks,
  type InboxItem,
  type Proposal,
} from './approvals.ts';

test('a card leads with exactly what its button does', () => {
  assert.equal(
    effectHeadline('approve', { option: { id: 'a', title: 'Focused fix' }, recommended: true }),
    'Approve “Focused fix” (recommended)',
  );
  assert.equal(
    effectHeadline('accept', { diff: { summary: '2 files changed, 9 insertions(+)' } }),
    'Accept the result · 2 files changed, 9 insertions(+)',
  );
  assert.equal(
    effectHeadline('publish', { repository: 'calc', branch: 'relay/fix' }),
    'Open a draft pull request for calc from relay/fix',
  );
  assert.equal(
    effectHeadline('pause', { run: { stage: 'implement' } }),
    'Pause the running implementation stage',
  );
  // Never "No field changes" for a workflow action.
  assert.equal(effectHeadline('start', {}), 'Start the task');
});

test('verification and review read as what was checked on these files', () => {
  assert.equal(
    evidenceLine('Verified', { current: true, checks: 3, failing: 0 }),
    'Verified · 3 checks passed',
  );
  assert.equal(
    evidenceLine('Verified', { current: true, checks: 2, failing: 1 }),
    'Verified · 1 of 2 checks failing',
  );
  assert.equal(evidenceLine('Reviewed', { current: false }), 'Not reviewed on these files');
  assert.equal(evidenceLine('Verified', { waived: true }), 'Verification waived');
});

test('proposals keep their order and one answer’s batch becomes one card', () => {
  const p = (id: string, createdAt: string, extra: Partial<Proposal> = {}): Proposal => ({
    id,
    kind: 'task',
    reason: 'r',
    status: 'pending',
    body: {},
    createdAt,
    messageId: 'm1',
    operation: 'accept',
    ...extra,
  });
  const groups = groupProposals([
    p('c', '3'),
    p('a', '1'),
    p('b', '2'),
    p('d', '4', { operation: 'pause' }),
    p('e', '5', { status: 'applied' }),
  ]);
  assert.deepEqual(
    groups.map((group) => group.map((item) => item.id)),
    [['a', 'b', 'c'], ['d'], ['e']],
  );
});

test('inbox primary actions answer the chat that waits, or act on the gate', () => {
  const plan: InboxItem = {
    id: 'plan:t',
    kind: 'plan',
    taskId: 't',
    taskRevision: 'rev',
    plan: { planAttemptId: 'p1', recommended: { id: 'a', title: 'Focused' } },
  };
  assert.deepEqual(primaryRequest(plan), {
    path: '/api/tasks/t/approve-plan',
    body: { optionId: 'a', planAttemptId: 'p1', taskRevision: 'rev' },
  });
  assert.equal(primaryLabel(plan), 'Approve recommended');
  const folded: InboxItem = {
    id: 'final:t',
    kind: 'final',
    taskId: 't',
    taskRevision: 'rev',
    confirmation: {
      id: 'confirmation:x',
      kind: 'confirmation',
      chatId: 'c1',
      approval: {
        id: 'x',
        tool: 'mcp__relay__run_task_action',
        rule: 'relay accept',
        reason: '',
        status: 'pending',
        createdAt: '',
        preview: { operation: 'accept', items: [] },
      },
    },
  };
  assert.deepEqual(primaryRequest(folded), {
    path: '/api/chats/c1/permission',
    body: { approvalId: 'x', decision: 'allow' },
  });
  assert.equal(primaryLabel(folded), 'Allow');
  const proposal: InboxItem = {
    id: 'proposal:p',
    kind: 'proposal',
    chatId: 'c2',
    proposal: { id: 'p', kind: 'task', reason: '', status: 'failed', body: {} },
  };
  assert.deepEqual(primaryRequest(proposal)?.body, { proposalId: 'p', decision: 'retry' });
  assert.equal(primaryLabel(proposal), 'Refresh and retry');
  assert.equal(selectable({ ...proposal, stale: 'the plan was replaced' }), false);
  assert.equal(pendingConfirmations([plan, folded]), 1);
});

test('the tab title shows what waits, confirmations first', () => {
  assert.equal(pageTitle('Relay', 0, 0), 'Relay');
  assert.equal(pageTitle('Relay', 3, 0), '(3) Relay');
  assert.equal(pageTitle('Relay', 3, 1), '(3) Confirm a step · Relay');
});

test('an inbox selection stays on the decision and revision that were reviewed', () => {
  const plan: InboxItem = {
    id: 'plan:t',
    kind: 'plan',
    taskId: 't',
    taskRevision: 'r1',
    plan: { planAttemptId: 'a', recommended: { id: 'best' } },
  };
  const final: InboxItem = { id: 'final:u', kind: 'final', taskId: 'u', taskRevision: 'r2' };
  const picks = [plan, final].map(decisionKey);
  assert.deepEqual(selectedDecisions([structuredClone(final), structuredClone(plan)], picks), [
    final,
    plan,
  ]);
  assert.deepEqual(selectedDecisions([{ ...final, taskRevision: 'r3' }, plan], picks), [plan]);
  for (const replacement of [
    { ...plan, plan: { ...plan.plan, planAttemptId: 'b' } },
    { ...plan, plan: { ...plan.plan, recommended: { id: 'other' } } },
    { ...plan, stale: 'Replaced' },
    {
      ...plan,
      proposals: [
        {
          id: 'p',
          kind: 'proposal',
          chatId: 'c',
          proposal: { id: 'p', kind: 'task', reason: '', status: 'pending', body: {} },
        },
      ],
    },
  ]) {
    assert.deepEqual(selectedDecisions([replacement, final], picks), [final]);
  }
});

test('folded chat approvals have their own identity and a group cannot be selected in bulk', () => {
  const confirmation: InboxItem = {
    id: 'confirmation:c',
    kind: 'confirmation',
    chatId: 'c',
    approval: {
      id: 'one',
      tool: 'tool',
      rule: 'review',
      reason: '',
      status: 'pending',
      createdAt: '',
    },
  };
  const item: InboxItem = {
    id: 'final:t',
    kind: 'final',
    taskId: 't',
    taskRevision: 'r1',
    confirmation,
  };
  const picks = [decisionKey(item)];
  assert.deepEqual(selectedDecisions([item], picks), [item]);
  assert.deepEqual(selectedDecisions([{ ...item, confirmation: undefined }], picks), []);
  assert.deepEqual(
    selectedDecisions(
      [
        {
          ...item,
          confirmation: { ...confirmation, approval: { ...confirmation.approval!, id: 'two' } },
        },
      ],
      picks,
    ),
    [],
  );
  const row = { taskId: 't', title: 'Task', operation: 'accept', effect: {}, selected: true };
  const group = {
    ...confirmation,
    approval: { ...confirmation.approval!, preview: { items: [row, { ...row, taskId: 'u' }] } },
  };
  assert.equal(selectable(group), false);
  assert.equal(selectable({ ...item, confirmation: group }), false);
});

test('multi-repository publishing waits for the initial change check', () => {
  const item: InboxItem = {
    id: 'publish:t:r',
    kind: 'publish',
    repositories: ['A', 'B'],
    diffPending: true,
  };
  assert.equal(primaryLabel(item), '');
  assert.equal(primaryLabel({ ...item, repositories: ['A'] }), 'Review and publish…');
  assert.equal(
    primaryLabel({ ...item, diffPending: false, diffUnavailable: true }),
    'Review and publish…',
  );
  assert.equal(
    primaryLabel({ ...item, diffPending: false, diff: { summary: '1 file changed' } }),
    'Review and publish…',
  );
  assert.equal(primaryLabel({ ...item, kind: 'final' }), 'Accept');
  assert.equal(primaryLabel({ ...item, kind: 'status-script' }), 'Review script…');
  assert.equal(selectable({ ...item, kind: 'status-script' }), false);
});

test('waiting steps come oldest first, and Relay decisions are opened, not answered by key', () => {
  const approval = {
    id: 'x',
    tool: 'Bash',
    rule: 'git push',
    reason: '',
    status: 'pending',
    createdAt: '',
  };
  const push: InboxItem = { id: 'a', kind: 'confirmation', chatId: 'c', at: '2', approval };
  const plan: InboxItem = {
    id: 'b',
    kind: 'plan',
    taskId: 't',
    confirmation: {
      id: 'c',
      kind: 'confirmation',
      chatId: 'c',
      at: '1',
      approval: { ...approval, id: 'y', preview: { operation: 'approve', items: [] } },
    },
  };
  const waiting = waitingAsks([push, plan, { id: 'z', kind: 'final', taskId: 't' }]);
  assert.deepEqual(
    waiting.map((item) => item.approval!.id),
    ['y', 'x'],
  );
  assert.deepEqual(waiting.map(answerable), [false, true]);
});
