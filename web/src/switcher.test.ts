import { test } from 'node:test';
import assert from 'node:assert/strict';
import { remember, readVisits, taskDestinations, projectLoad } from './switcher.ts';
const a = { repository: { id: 'a', name: 'Client' } },
  b = { repository: { id: 'b', name: 'Service' } };
const id = '12345678-1234-4234-8234-123456789abc';
const task = {
  ...a,
  id,
  title: 'Check rounding',
  status: 'queued',
  ticket: 'EX-19',
  repositories: [a, b, b],
  currentRun: { id: 'r', harness: 'pi' },
  statusOverride: { value: 'completed' },
};
test('switching searches across ticket, secondary project and agent and reopens the last tab', () => {
  const visits = remember([{ id, tab: 'overview' }], { id, tab: 'diff' });
  assert.deepEqual(readVisits(JSON.stringify(visits)), [{ id, tab: 'diff' }]);
  assert.deepEqual(readVisits('broken'), []);
  assert.equal(
    taskDestinations([task], visits, 'EX-19 service pi')[0]?.hash,
    '#task/' + id + '/diff',
  );
  assert.equal(taskDestinations([], visits, 'EX-19').length, 0);
  assert.equal(taskDestinations([task], visits, 'nonexistent').length, 0);
});
test('project workload counts shared work once per project and ignores cosmetic moves', () => {
  const groups = projectLoad([
    task,
    { ...task, ...b, id: 'b', status: 'awaiting_plan', repositories: [b] },
  ]);
  assert.equal(groups[0]?.id, 'b');
  assert.equal(groups[0]?.waiting, 1);
  assert.deepEqual(
    groups.map((g) => g.queued),
    [1, 1],
  );
  assert.equal(groups[1]?.total, 1);
});
test('archived work does not count as waiting', () => {
  const parked = { ...task, status: 'blocked', statusOverride: null, currentRun: undefined };
  const archived = {
    ...parked,
    id: 'b',
    statusOverride: { value: 'cancelled', lane: 'cancelled' },
  };
  assert.equal(projectLoad([parked, archived])[0]?.waiting, 1);
});
