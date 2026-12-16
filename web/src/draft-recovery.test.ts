import test from 'node:test';
import assert from 'node:assert/strict';
import {
  draftProjects,
  importMarker,
  restoredImport,
  scopeChanged,
  restoredAgents,
  saveRecovery,
  recoveries,
  type UnfinishedDraft,
} from './draft-recovery.ts';

function fakeStorage() {
  const rows = new Map<string, string>();
  return {
    get length() {
      return rows.size;
    },
    key: (i: number) => [...rows.keys()][i] ?? null,
    getItem: (key: string) => rows.get(key) ?? null,
    setItem: (key: string, value: string) => rows.set(key, value),
    removeItem: (key: string) => rows.delete(key),
    clear: () => rows.clear(),
  };
}
const repositories = ['one', 'two'].map((id) => ({
  id,
  name: id,
  path: '/example/' + id,
  cwd: '.',
  strategy: 'worktree' as const,
  verificationMode: 'agent' as const,
  checks: [],
  setup: [],
  instructions: 'not part of a draft',
}));
const sample: UnfinishedDraft = {
  title: 'Plan review',
  description: 'Keep this',
  ticket: 'ISSUE-1',
  demo: false,
  projects: draftProjects({ repositories }, ['two', 'one']),
  primary: 'one',
  preset: 'cross-repo',
  advanced: '{in progress',
  agents: {
    routing: { implement: 'codex', review: 'claude' },
    models: { review: 'model' },
    efforts: { review: 'high' },
    execution: { maxRepairRounds: 4 },
    smartRouting: true,
  },
};
test('unfinished tasks keep independent slots, including a partially edited override', () => {
  const storage = fakeStorage();
  const key = saveRecovery(storage, sample);
  const other = saveRecovery(storage, {
    ...sample,
    projectId: 'launch',
    title: 'Other repo',
    projects: draftProjects({ repositories }, ['one']),
  });
  assert.notEqual(key, other);
  assert.equal(recoveries(storage).length, 2);
  assert.equal(recoveries(storage).find((item) => item.key === other)?.draft.projectId, 'launch');
  assert.deepEqual(recoveries(storage).find((item) => item.key === key)?.draft, sample);
  assert.equal(storage.getItem(key)?.includes('not part of a draft'), false);
  saveRecovery(storage, { ...sample, ticket: 'ISSUE-2' }, key);
  storage.removeItem(other);
  assert.equal(recoveries(storage).length, 1);
  assert.equal(recoveries(storage)[0]?.draft.ticket, 'ISSUE-2');
});
test('a missing or repointed secondary repository invalidates the whole scope', () => {
  assert.equal(scopeChanged(sample.projects, { repositories }), false);
  assert.equal(scopeChanged(sample.projects, { repositories: repositories.slice(0, 1) }), true);
  assert.equal(
    scopeChanged(sample.projects, {
      repositories: repositories.map((r) => ({ ...r, path: '/new/path' })),
    }),
    true,
  );
  assert.equal(
    scopeChanged(sample.projects, {
      repositories: repositories.map((r) => ({ ...r, cwd: 'src' })),
    }),
    true,
  );
  assert.equal(
    scopeChanged(sample.projects, {
      repositories: repositories.map((r) => ({ ...r, strategy: 'attach' })),
    }),
    true,
  );
});
test('malformed storage leaves other unfinished drafts intact', () => {
  const storage = fakeStorage();
  const key = saveRecovery(storage, sample);
  storage.setItem(key + '-broken', '{');
  storage.setItem(
    key + '-malformed',
    JSON.stringify({ at: 1, draft: { ...sample, agents: null } }),
  );
  storage.setItem(
    key + '-missing',
    JSON.stringify({ at: 1, draft: { ...sample, primary: 'missing' } }),
  );
  storage.setItem(key + '-bad', JSON.stringify({ at: 1, draft: { ...sample, projects: [null] } }));
  storage.setItem('unrelated', storage.getItem(key)!);
  assert.deepEqual(
    recoveries(storage).map((row) => row.key),
    [key],
  );
});
test('restored agent settings drop disabled routes, associated models and unrelated fields', () => {
  const original = structuredClone(sample.agents);
  const saved = { ...sample.agents, automation: true };
  const { agents, changed } = restoredAgents(saved, {
    repositories,
    harnesses: { claude: { enabled: false } },
  });
  assert.equal(changed, true);
  assert.deepEqual(agents, {
    ...sample.agents,
    routing: { implement: 'codex' },
    models: {},
    efforts: {},
  });
  assert.deepEqual(sample.agents, original);
});

test('issue refresh retains the imported suffix across restores without duplicating its text', () => {
  const imported = {
    title: 'Ticket',
    repositoryId: 'one',
    references: ['42', 'ISSUE-42'],
    description: 'Imported issue text',
    warnings: ['Scope changed'],
  };
  const description = 'My edits\n\n---\n\n' + imported.description;
  const draft = { ...sample, description, imported: importMarker(description, imported) };
  const storage = fakeStorage();
  const key = saveRecovery(storage, draft);
  assert.deepEqual(restoredImport(recoveries(storage)[0]!.draft), imported);
  assert.equal(storage.getItem(key)!.split(imported.description).length, 2);
  assert.equal(importMarker(description + ' edited', imported), undefined);
  assert.equal(restoredImport({ ...draft, imported: { ...draft.imported!, offset: -1 } }), null);
  assert.equal(
    restoredImport({ ...draft, imported: { ...draft.imported!, repositoryId: 'other' } }),
    null,
  );
});
