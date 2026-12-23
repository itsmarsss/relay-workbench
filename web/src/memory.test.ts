import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  checkText,
  confirmedText,
  expiryValue,
  filterMemories,
  localExpiry,
  memoryPayload,
  memorySearchText,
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

test('library search indexes only scoped results and recognizes updated text and names', () => {
  const rows: Memory[] = [
    task,
    { ...task, id: 'elsewhere', targetId: 'other' },
    { ...task, id: 'global', scope: 'global', targetId: '' },
  ];
  let reads = 0;
  const index = (name: string) =>
    memorySearchText(
      () => {
        reads++;
        return name;
      },
      new Map([['billing', 'Payments workflow']]),
    );
  const search = index('Currency');
  const filters = { query: '  ', scope: '', status: 'all' as const, limit: 25 };
  assert.equal(filterMemories(rows, search, filters, now).counts.all, 3);
  assert.equal(reads, 0);
  filters.scope = 'task/billing';
  filters.query = 'WORKFLOW Currency  calculation\tfinal';
  assert.equal(filterMemories(rows, search, filters, now).visible[0]?.row, task);
  filters.query = 'currency total';
  assert.equal(filterMemories(rows, search, filters, now).counts.all, 1);
  assert.equal(reads, 1);
  const changed = { ...task, content: 'Changed', revision: 4 };
  assert.equal(filterMemories([changed], search, filters, now).counts.all, 0);
  assert.equal(filterMemories(rows, index('Renamed'), filters, now).counts.all, 0);
});

test('paging limits rendered entries without truncating counts or reordering the preview', () => {
  const rows: Memory[] = Array.from({ length: 2000 }, (_, i) => ({
    ...task,
    id: String(i),
    status: i % 4 === 1 ? 'disabled' : 'active',
    approvedRevision: i % 4 === 2 ? 0 : task.revision,
    expiresAt: i % 4 === 3 ? new Date(now + 1000).toISOString() : null,
  }));
  const search = memorySearchText(() => '', new Map());
  const filters = { query: '', scope: 'task', status: 'active' as const, limit: 25 };
  const before = filterMemories(rows, search, filters, now);
  assert.deepEqual(before.counts, {
    all: 2000,
    active: 1000,
    disabled: 500,
    proposed: 500,
    expired: 0,
  });
  assert.equal(before.remaining, 975);
  assert.equal(before.visible.length, 25);
  assert.equal(before.visible[1]?.row.id, '3');
  const after = filterMemories(rows, search, filters, now + 1000);
  assert.equal(after.counts.expired, 500);
  assert.equal(after.remaining, 475);
  assert.equal(after.visible[1]?.row.id, '4');
});

test('each check says plainly what to look at', () => {
  const since = '2030-01-20T12:00:00Z';
  const day = new Date(since).toLocaleDateString(undefined, { dateStyle: 'medium' });
  const check = { state: 'checked' as const, files: [], since, days: 12 };
  const citations = [{ path: 'docs/guide.md', line: 4 }];
  assert.equal(checkText(task), '');
  assert.equal(checkText({ ...task, check }), 'Checked 12 days ago');
  assert.equal(checkText({ ...task, check: { ...check, days: 1 } }), 'Checked 1 day ago');
  assert.equal(checkText({ ...task, check: { ...check, days: 0 } }), 'Checked today');
  assert.equal(checkText({ ...task, kind: 'preference', check }), '');
  assert.equal(
    checkText({ ...task, citations, check }),
    'Checked · no change since ' + day + ' in docs/guide.md',
  );
  assert.match(checkText({ ...task, status: 'proposed', check }), /names no file/);
  assert.equal(
    checkText({ ...task, check: { ...check, state: 'old', days: 97 } }),
    'Not checked in 97 days',
  );
  const files = [
    { path: 'docs/guide.md', problem: 'changed' as const },
    { path: 'gone.md', problem: 'missing' as const },
    { path: '.env', problem: 'unreadable' as const },
  ];
  const doubtful = { ...task, check: { ...check, state: 'changed' as const, files } };
  assert.equal(
    checkText(doubtful),
    `docs/guide.md changed since ${day} · gone.md is missing · .env could not be checked`,
  );
  assert.match(confirmedText(doubtful), /cannot check gone\.md, \.env\. Edit the evidence/);
  assert.equal(confirmedText({ ...task, check }), 'Memory confirmed.');
  assert.equal('check' in memoryPayload(doubtful, '', doubtful), false);
});
