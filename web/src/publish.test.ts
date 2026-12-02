import test from 'node:test';
import assert from 'node:assert/strict';
import {
  branchProblem,
  diffSummary,
  editedFields,
  planProblem,
  publishBody,
  publishPreviewPath,
  pushUpdateBody,
  pushUpdatePending,
  pushUpdatePreviewPath,
  type PublishPlan,
  type PushUpdatePreview,
  type PublishPreview,
} from './publish.ts';

const plan: PublishPlan = {
  branch: 'relay/fix-the-widget-1a2b3c4d',
  commitMessage: 'Fix the widget\n\nGuard the save handler.',
  title: 'Fix the widget',
  body: '## Summary\n\nGuarded.',
  base: 'main',
  draft: true,
};

test('branch names follow the server rules', () => {
  assert.equal(branchProblem('team/fix-1'), '');
  assert.notEqual(branchProblem(''), '');
  assert.notEqual(branchProblem('has space'), '');
  assert.notEqual(branchProblem('--force'), '');
  assert.notEqual(branchProblem('a..b'), '');
  assert.notEqual(branchProblem('trailing/'), '');
  assert.notEqual(branchProblem('x.lock'), '');
  assert.equal(branchProblem('main', 'main'), 'The branch must differ from its base.');
});

test('a plan needs a title, and a commit message only when there is something to commit', () => {
  assert.equal(planProblem(plan, true), '');
  assert.equal(planProblem({ ...plan, title: '  ' }, true), 'Give the pull request a title.');
  assert.equal(planProblem({ ...plan, title: 'a\nb' }, true), 'Keep the title on one line.');
  assert.equal(planProblem({ ...plan, commitMessage: '' }, true), 'Write a commit message.');
  assert.equal(planProblem({ ...plan, commitMessage: '' }, false), '');
  assert.equal(planProblem({ ...plan, base: '' }, true), 'Choose a valid base branch.');
});

test('the confirmed body is exactly what the sheet shows, trimmed', () => {
  const preview = {
    taskRevision: 'r'.repeat(64),
    repository: { id: 'repo', name: 'Repo' },
  } as PublishPreview;
  const body = publishBody(preview, { ...plan, title: '  Fix the widget ', draft: false });
  assert.deepEqual(body, {
    taskRevision: 'r'.repeat(64),
    repositoryId: 'repo',
    confirmed: { ...plan, title: 'Fix the widget', draft: false },
  });
  assert.equal(publishPreviewPath('id', 'a b'), '/api/tasks/id/publish-preview?repositoryId=a%20b');
});

test('summaries and edits', () => {
  assert.equal(diffSummary({ files: 1, additions: 3, deletions: 0, paths: [] }), '1 file · +3 −0');
  assert.equal(diffSummary(null), 'Changes could not be summarized');
  assert.deepEqual(editedFields({ ...plan, title: 'Other', draft: false }, plan), [
    'title',
    'draft',
  ]);
});

const accepted = () => ({
  status: 'completed',
  reviewedFingerprint: 'fp',
  verifiedFingerprint: 'fp',
  acceptedFingerprint: 'a2',
  pushedFingerprint: 'a1',
  approvals: [
    { type: 'approach' },
    { type: 'final', fingerprint: 'fp', at: '2026-01-02T00:00:00.000Z' },
  ],
  publication: { url: 'https://x/pull/1', state: 'open' },
});

test('an update is pending only for work accepted since the last push', () => {
  const task: Record<string, unknown> = accepted();
  assert.equal(pushUpdatePending(task, task), true);
  assert.equal(
    pushUpdatePending({ ...task, pushedFingerprint: 'a2' }, { ...task, pushedFingerprint: 'a2' }),
    false,
  );
  const paused = { ...task, status: 'paused' };
  assert.equal(pushUpdatePending(paused, paused), false, 'not accepted');
  const merged = { ...task, publication: { url: 'https://x/pull/1', state: 'merged' } };
  assert.equal(pushUpdatePending(merged, merged), false);
  const running = { ...task, pushUpdate: { status: 'running' } };
  assert.equal(pushUpdatePending(running, running), false);
  const reviewing = { ...task, branchUpdate: { status: 'review' } };
  assert.equal(pushUpdatePending(reviewing, reviewing), false);
  // Before pushes were recorded: an acceptance newer than the publication.
  const legacy: Record<string, unknown> = {
    ...task,
    pushedFingerprint: undefined,
    delivery: { status: 'complete', finishedAt: '2026-01-01T00:00:00.000Z' },
  };
  assert.equal(pushUpdatePending(legacy, legacy), true);
  legacy.delivery = { status: 'complete', finishedAt: '2026-01-03T00:00:00.000Z' };
  assert.equal(pushUpdatePending(legacy, legacy), false);
  const linked: Record<string, unknown> = {
    ...task,
    publication: undefined,
    pushedFingerprint: undefined,
    pullRequestLink: {
      url: 'https://x/pull/2',
      state: 'open',
      linkedAt: '2026-01-01T00:00:00.000Z',
    },
  };
  assert.equal(pushUpdatePending(linked, linked), true);
});

test('a push sends the reviewed branch and commit, and the description only when ticked', () => {
  assert.equal(
    pushUpdatePreviewPath('id', 'a b', 'team/x'),
    '/api/tasks/id/push-update-preview?repositoryId=a%20b&remoteBranch=team%2Fx',
  );
  const preview = {
    taskRevision: 'r',
    repository: { id: 'repo', name: 'repo' },
    remoteBranch: 'team/x',
    remoteHead: 'b'.repeat(40),
    uncommitted: true,
    defaults: {
      remoteBranch: 'team/x',
      remoteHead: 'b'.repeat(40),
      commitMessage: 'Drafted',
      updateDescription: false,
      body: 'Drafted body',
    },
  } as PushUpdatePreview;
  const plan = { ...preview.defaults, commitMessage: ' Mine ', body: 'Edited' };
  assert.deepEqual(pushUpdateBody(preview, plan), {
    taskRevision: 'r',
    repositoryId: 'repo',
    confirmed: {
      remoteBranch: 'team/x',
      remoteHead: 'b'.repeat(40),
      commitMessage: 'Mine',
      updateDescription: false,
      body: '',
    },
  });
  assert.equal(
    pushUpdateBody(preview, { ...plan, updateDescription: true }).confirmed.body,
    'Edited',
  );
  assert.equal(
    pushUpdateBody({ ...preview, uncommitted: false }, plan).confirmed.commitMessage,
    'Drafted',
  );
});
