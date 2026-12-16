import test from 'node:test';
import assert from 'node:assert/strict';
import { draftRequest, jsonArray, jsonObject } from './forms.ts';
import { parseRoute, requestAgentTerminal } from './route.ts';
const config = {
  repositories: [
    {
      id: 'one',
      name: 'One',
      path: '/example',
      cwd: '.',
      strategy: 'worktree' as const,
      verificationMode: 'agent' as const,
      checks: [],
      setup: [],
      instructions: '',
    },
    {
      id: 'two',
      name: 'Two',
      path: '/example/two',
      cwd: '.',
      strategy: 'worktree' as const,
      verificationMode: 'agent' as const,
      checks: [],
      setup: [],
      instructions: '',
    },
  ],
};
test('drafts preserve selected repositories and reject injected privileged fields', () => {
  const base = {
    title: 'Task',
    description: 'Details',
    ticket: '',
    demo: false,
    repositories: ['one', 'two'],
    primary: 'two',
    preset: 'cross-repo',
    advanced: '{"dependencies":[{"repositoryId":"one","dependsOn":"two"}]}',
  };
  const result = draftRequest(base, config);
  assert.equal(result.repositoryId, 'two');
  assert.deepEqual(result.repositoryIds, ['one', 'two']);
  assert.throws(
    () => draftRequest({ ...base, advanced: '{"demo":true}' }, config),
    /Advanced options/,
  );
  assert.throws(() => draftRequest({ ...base, repositories: ['missing'] }, config), /changed/);
  assert.throws(() => draftRequest({ ...base, primary: 'missing' }, config), /primary/);
});
test('demo drafts do not accidentally select a real checkout', () => {
  const result = draftRequest(
    {
      title: 'Demo',
      description: '',
      ticket: '',
      demo: true,
      repositories: ['one'],
      primary: 'one',
      preset: null,
      advanced: '{}',
    },
    config,
  );
  assert.deepEqual(result.repositoryIds, []);
  assert.equal('repositoryId' in result, false);
});
test('returning to a live or opening terminal never asks to launch a replacement', () => {
  const id = '550e8400-e29b-41d4-a716-446655440000';
  for (const directTerminal of ['opening', 'open'] as const) {
    assert.equal(requestAgentTerminal({ id, directTerminal }), undefined);
  }
});
test('an explicit launch belongs to one visit and is consumed once', () => {
  const id = '550e8400-e29b-41d4-a716-446655440000';
  const terminal = `#task/${id}/terminals`;
  const request = requestAgentTerminal({ id });
  const visit = parseRoute(terminal, request);
  assert.ok(visit.kind === 'task');
  assert.equal(visit.terminalRequest?.take(), 'talk');
  assert.equal(visit.terminalRequest?.take(), undefined);

  const pending = requestAgentTerminal({ id }, true);
  assert.ok(pending);
  for (const hash of ['#deck', `#task/${id}/overview`, terminal.replace('550e', '450e')])
    assert.ok(!('terminalRequest' in parseRoute(hash, pending)));
  // A Back navigation or a pasted URL never carries the initial action.
  assert.ok(!('terminalRequest' in parseRoute(terminal + '?choose=true&talk=1')));
  const draft = parseRoute(terminal, pending);
  assert.ok(draft.kind === 'task');
  assert.equal(draft.terminalRequest?.take(), 'choose');
  assert.equal(draft.terminalRequest?.take(), undefined);
});
test('a stalled terminal visit cannot start an agent after its request expires', (t) => {
  t.mock.timers.enable({ apis: ['Date'] });
  const request = requestAgentTerminal({ id: '550e8400-e29b-41d4-a716-446655440000' });
  assert.ok(request);
  t.mock.timers.tick(30000);
  assert.equal(request.take(), undefined);
});
test('JSON form options reject arrays and invalid syntax', () => {
  assert.throws(() => jsonObject('[]'), /object/);
  assert.throws(() => jsonObject('{bad'), /valid JSON/);
  assert.throws(() => jsonArray('{}'), /array/);
});
test('task routes retain selected tab and reject malformed IDs', () => {
  const id = '550e8400-e29b-41d4-a716-446655440000';
  assert.deepEqual(parseRoute(`#task/${id}/terminals`), { kind: 'task', id, tab: 'terminals' });
  assert.deepEqual(parseRoute(`#task/${id}/terminal`), { kind: 'task', id, tab: 'terminals' });
  assert.deepEqual(parseRoute(`#task/${id}/unknown`), { kind: 'task', id, tab: 'overview' });
  assert.deepEqual(parseRoute('#task/not-a-task/diff'), { kind: 'deck' });
  assert.deepEqual(parseRoute('#repositories'), { kind: 'repositories' });
});
test('home and original workspace links open matching pages', () => {
  assert.deepEqual(parseRoute(''), { kind: 'overview' });
  assert.deepEqual(parseRoute('#overview'), { kind: 'overview' });
  assert.deepEqual(parseRoute('#assistant?chat=workspace'), { kind: 'relay' });
  assert.deepEqual(parseRoute('#harnesses'), { kind: 'agents' });
});
