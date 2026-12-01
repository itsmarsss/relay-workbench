import test from 'node:test';
import assert from 'node:assert/strict';
import {
  branchProblem,
  diffSummary,
  editedFields,
  planProblem,
  publishBody,
  publishPreviewPath,
  type PublishPlan,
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
