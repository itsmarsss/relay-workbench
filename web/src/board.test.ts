import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { Task } from './types.ts';
import {
  boardFilters,
  boardURL,
  savedTaskViews,
  pickTasks,
  taskLane,
  filteredTasks,
  foldedLanes,
  inTaskScope,
  toggleLane,
  boardOrder,
  placeCard,
} from './board.ts';
test('board overrides change presentation without advancing workflow gates', () => {
  const task = { id: 'x', title: 'Gate', status: 'awaiting_plan', stage: 'plan' };
  assert.equal(taskLane(task), 'approach');
  assert.equal(
    taskLane({ ...task, statusOverride: { value: 'finished', lane: 'finished' } }),
    'finished',
  );
  assert.equal(task.status, 'awaiting_plan');
  assert.equal(taskLane({ ...task, statusOverride: { value: 'unknown' } }), 'approach');
  // A finished investigation reported findings but built nothing: it is not Done.
  const investigated = { ...task, status: 'completed' as const, preset: 'investigate' };
  assert.equal(taskLane(investigated), 'investigated');
  assert.equal(taskLane({ ...investigated, preset: 'small' }), 'done');
  assert.equal(taskLane({ ...task, statusOverride: { value: 'completed' } }), 'done');
  assert.equal(
    taskLane({ ...investigated, statusOverride: { value: 'completed', lane: 'done' } }),
    'done',
  );
  assert.deepEqual(boardFilters('#tasks?q=fix+it&repo=abc&view=list'), {
    query: 'fix it',
    project: '',
    repositories: ['abc'],
    cross: false,
    agent: '',
    layout: 'list',
    scope: 'all',
    stage: '',
    sort: 'priority',
    showEmpty: false,
    hideFinished: false,
  });
});
test('task views restore preferences while explicit URLs win', () => {
  const saved = { layout: 'board' as const, showEmpty: false };
  assert.equal(boardFilters('#tasks', saved).layout, 'board');
  assert.equal(boardFilters('#tasks', saved).showEmpty, false);
  assert.equal(boardFilters('#tasks?view=list&empty=1', saved).layout, 'list');
  assert.equal(boardFilters('#tasks?view=list&empty=1', saved).showEmpty, true);
  assert.equal(boardFilters('#tasks?view=board&empty=0').showEmpty, false);
});

test('task filters preserve views in URLs and reject unknown values', () => {
  assert.equal(boardFilters('#tasks').layout, 'list');
  assert.deepEqual(
    boardFilters('#tasks?view=board&scope=attention&stage=final&sort=recent&empty=1'),
    {
      query: '',
      project: '',
      repositories: [],
      cross: false,
      agent: '',
      layout: 'board',
      scope: 'attention',
      stage: 'final',
      sort: 'recent',
      showEmpty: true,
      hideFinished: false,
    },
  );
  const invalid = boardFilters('#tasks?view=unknown&scope=unknown&stage=unknown&sort=unknown');
  assert.equal(invalid.layout, 'list');
  assert.equal(invalid.scope, 'all');
  assert.equal(invalid.stage, '');
  assert.equal(invalid.sort, 'priority');
});

test('tasks sort by what happened on them, not by the last write', () => {
  const task = (id: string, activityAt: string | undefined, updatedAt: string) =>
    ({ id, title: id, status: 'completed', activityAt, updatedAt }) as const;
  assert.deepEqual(
    filteredTasks(
      [
        task('polled', '2026-01-01', '2026-02-01'),
        task('recent', '2026-01-20', '2026-01-20'),
        task('undated', undefined, '2026-01-10'),
      ],
      boardFilters('#tasks'),
    ).map((row) => row.id),
    ['recent', 'undated', 'polled'],
  );
});

test('task queue prioritizes decisions and searches every selected repository', () => {
  const tasks = [
    { id: 'done', title: 'Done', status: 'completed', updatedAt: '2026-01-04' },
    { id: 'draft', title: 'Draft', status: 'draft', updatedAt: '2026-01-03' },
    {
      id: 'running',
      title: 'Running',
      status: 'running',
      stage: 'implement',
      updatedAt: '2026-01-02',
    },
    {
      id: 'approval',
      title: 'Review',
      status: 'awaiting_final',
      updatedAt: '2026-01-01',
      repositories: [{ repository: { id: 'second', name: 'Secondary repo' } }],
    },
  ];
  const original = structuredClone(tasks);
  const filters = boardFilters('#tasks');
  assert.deepEqual(
    filteredTasks(tasks, filters).map((task) => task.id),
    ['approval', 'running', 'draft', 'done'],
  );
  assert.deepEqual(
    filteredTasks(tasks, { ...filters, scope: 'attention' }).map((task) => task.id),
    ['approval'],
  );
  assert.deepEqual(
    filteredTasks(tasks, { ...filters, query: 'SECONDARY', repositories: ['second'] }).map(
      (task) => task.id,
    ),
    ['approval'],
  );
  assert.deepEqual(
    filteredTasks(tasks, { ...filters, stage: 'progress' }).map((task) => task.id),
    ['running'],
  );
  assert.equal(
    filteredTasks(tasks, { ...filters, scope: 'attention', repositories: ['missing'] }).length,
    0,
  );
  assert.deepEqual(tasks, original, 'Filtering and sorting must not change workflow state');
});

test('parked tasks leave the attention queue without changing workflow status', () => {
  const task = { id: 'x', title: 'Later', status: 'blocked', stage: 'verify' };
  const parked = { ...task, statusOverride: { value: 'parked', lane: 'parked' } };
  assert.equal(taskLane(task), 'attention');
  assert.equal(taskLane(parked), 'parked');
  assert.equal(inTaskScope(parked, 'attention'), false);
  assert.equal(inTaskScope(parked, 'parked'), true);
  assert.equal(boardFilters('#tasks?scope=parked&stage=parked').scope, 'parked');
  assert.equal(boardFilters('#tasks?scope=parked&stage=parked').stage, 'parked');
  assert.equal(parked.status, 'blocked');
});

test('folded stages restore in board order and ignore unusable saved values', () => {
  assert.deepEqual(foldedLanes('["done","unknown","backlog","done"]'), ['backlog', 'done']);
  for (const saved of [null, '', 'not json', '{"done":true}', '"done"'])
    assert.deepEqual(foldedLanes(saved), []);
  assert.deepEqual(toggleLane(['backlog'], 'done'), ['backlog', 'done']);
  assert.deepEqual(toggleLane(['backlog', 'done'], 'backlog'), ['done']);
});

test('placed cards keep their order and unplaced cards lead their stage', () => {
  const card = (id: string, updatedAt: string, boardRank?: number) => ({
    id,
    title: id,
    status: 'draft',
    stage: 'draft',
    updatedAt,
    boardRank,
  });
  const tasks = [
    card('a', '2026-01-01T00:00:00Z', 1),
    card('b', '2026-01-02T00:00:00Z', 0),
    card('c', '2026-01-03T00:00:00Z'),
    { ...card('d', '2026-01-04T00:00:00Z', 2), status: 'awaiting_plan', stage: 'plan' },
  ];
  const board = { ...boardFilters('#tasks?view=board'), layout: 'board' as const };
  const ids = (rows: { id: string }[]) => rows.map((task) => task.id);
  // Without placement the queue order is unchanged; with it, ranks decide and new work leads.
  assert.deepEqual(ids(filteredTasks(tasks, board)), ['d', 'c', 'b', 'a']);
  assert.deepEqual(ids(filteredTasks(tasks, board, true)), ['c', 'b', 'a', 'd']);
  assert.deepEqual(ids(filteredTasks(tasks, { ...board, sort: 'title' }, true)), [
    'a',
    'b',
    'c',
    'd',
  ]);
  assert.deepEqual(boardOrder(tasks), ['b', 'a', 'd']);
  // Dropping a card writes its whole stage as shown, so the unplaced card keeps its spot.
  assert.deepEqual(placeCard(tasks, 'a', 'backlog', 'c'), ['d', 'a', 'c', 'b']);
  assert.deepEqual(placeCard(tasks, 'c', 'backlog', null), ['d', 'b', 'a', 'c']);
  assert.deepEqual(placeCard(tasks, 'b', 'backlog', 'missing'), ['d', 'c', 'a', 'b']);
  // A card dragged in from another stage joins the target stage; its old stage is untouched.
  assert.deepEqual(placeCard(tasks, 'd', 'backlog', 'a'), ['c', 'b', 'd', 'a']);
  assert.deepEqual(placeCard(tasks, 'a', 'approach', 'd'), ['b', 'a', 'd']);
});

test('a completed task whose pull requests merged is finished', () => {
  const base = { id: 't', title: 'T', status: 'completed' } as Task;
  const pr = { url: 'u', number: '1', checks: '', review: '', checkedAt: '' };
  assert.equal(taskLane({ ...base, pullRequests: [{ ...pr, state: 'merged' }] }), 'finished');
  assert.equal(
    taskLane({
      ...base,
      pullRequests: [
        { ...pr, state: 'merged' },
        { ...pr, state: 'open' },
      ],
    }),
    'done',
  );
  assert.equal(taskLane(base), 'done');
  // Finished by hand and merged: the paused record does not keep it in Needs you.
  const merged = [{ ...pr, state: 'merged' }];
  assert.equal(taskLane({ ...base, status: 'paused', pullRequests: merged }), 'finished');
  assert.notEqual(taskLane({ ...base, status: 'running', pullRequests: merged }), 'finished');
});

test('one view can follow several projects and narrow by cross-project tasks and agent', () => {
  const api = { id: 'api', name: 'API' },
    ui = { id: 'web', name: 'Website' };
  const one = {
    id: 'a',
    title: 'Repair',
    status: 'blocked',
    repository: api,
    repositories: [{ repository: api }],
    currentRun: { id: '1', harness: 'codex' },
  };
  const two = {
    ...one,
    id: 'b',
    repositories: [{ repository: api }, { repository: ui }],
    ticket: 'https://example.org/repo/issues/42',
    currentRun: { id: '2', harness: 'claude', actualModel: 'opus' },
  };
  const three = { ...one, id: 'c', repository: ui, repositories: [{ repository: ui }] };
  const ids = (hash: string) =>
    filteredTasks([one, two, three], boardFilters(hash)).map((t) => t.id);
  assert.deepEqual(ids('#tasks?repo=web'), ['b', 'c']);
  assert.deepEqual(ids('#tasks?repo=web&repo=api&agent=codex'), ['a', 'c']);
  assert.deepEqual(ids('#tasks?repo=api&cross=1'), ['b']);
  assert.deepEqual(ids('#tasks?agent=claude&q=%2342+web+OPUS+Repair'), ['b']);
  assert.deepEqual(ids('#tasks?repo=missing&cross=1'), []);
  assert.deepEqual(ids('#tasks?agent=missing'), []);
});
test('saved views only restore task URLs and known filters', () => {
  const filters = boardFilters(
    '#tasks?view=board&repo=a%2Cb&repo=b&repo=b&cross=1&sort=title&agent=codex&q=notes%3F&scope=active&stage=review&empty=1',
  );
  assert.deepEqual(filters.repositories, ['a,b', 'b']);
  const url = boardURL(filters);
  assert.deepEqual(boardFilters(url), filters);
  for (const bad of ['oops', '{}', 'null', '[null, {}, 3]', null])
    assert.deepEqual(savedTaskViews(bad), []);
  assert.deepEqual(
    savedTaskViews(
      JSON.stringify([
        { name: '   ', url },
        { name: 'News', url: 'https://example.org' },
        { name: ' My view ', url: url + '&other=1' },
        { name: 'My view', url: '#tasks?view=list' },
      ]),
    ),
    [{ name: 'My view', url }],
  );
});
test('deck picks span filters, stay ordered, and respect the eight-pane limit', () => {
  const previous = ['z', 'a'];
  assert.deepEqual(pickTasks(previous, ['a', 'b', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i']), [
    'z',
    'a',
    'b',
    'c',
    'd',
    'e',
    'f',
    'g',
  ]);
  assert.deepEqual(previous, ['z', 'a']);
});

test('live work follows the process even if someone moved its board card', () => {
  const parked = {
    id: 'task',
    title: 'Queued task',
    status: 'queued',
    statusOverride: { value: 'parked', lane: 'parked' },
  };
  assert.equal(inTaskScope(parked, 'active'), true);
  assert.equal(taskLane(parked), 'parked');
  assert.equal(
    inTaskScope(
      {
        ...parked,
        status: 'completed',
        currentRun: { id: 'run', status: 'running', auxiliary: true },
      },
      'active',
    ),
    true,
  );
  assert.equal(
    inTaskScope(
      { ...parked, status: 'draft', statusOverride: { value: 'running', lane: 'progress' } },
      'active',
    ),
    false,
  );
});

test('hiding finished work keeps open PRs, ongoing work, and decisions visible on both layouts', () => {
  const quiet: Task = { id: 'accepted', title: 'Ship changes', status: 'completed' };
  const pr = {
    url: 'https://example.org/pull/9',
    number: '9',
    state: 'open',
    manual: false,
    checks: '',
    review: '',
    checkedAt: '',
  };
  const finished = { value: 'finished', lane: 'finished' };
  const tasks: Task[] = [
    quiet,
    { ...quiet, id: 'shipped', pullRequests: [{ ...pr, state: 'merged' }] },
    { ...quiet, id: 'closed', pullRequests: [{ ...pr, state: 'closed' }] },
    { ...quiet, id: 'review', pullRequests: [pr, { ...pr, state: 'merged' }] },
    { ...quiet, id: 'cancelled', status: 'cancelled' },
    { ...quiet, id: 'investigated', preset: 'investigate' },
    { ...quiet, id: 'manual', status: 'manual', statusOverride: finished },
    { ...quiet, id: 'queued', waitingFor: { reason: 'slot' } },
    { ...quiet, id: 'follow-up', currentRun: { id: 'run', status: 'running' } },
    { ...quiet, id: 'final', status: 'awaiting_final', statusOverride: finished },
    { ...quiet, id: 'backlog', status: 'draft' },
    { ...quiet, id: 'blocked', status: 'blocked' },
  ];
  const original = structuredClone(tasks);
  for (const layout of ['list', 'board']) {
    const view = boardFilters('#tasks?view=' + layout + '&hideFinished=1');
    const show = (hash: string) =>
      filteredTasks(tasks, boardFilters(boardURL(view) + hash))
        .map((t) => t.id)
        .sort();
    assert.deepEqual(show(''), ['backlog', 'blocked', 'follow-up', 'queued', 'review']);
    assert.deepEqual(show('&scope=archived'), ['cancelled', 'final', 'manual', 'shipped']);
    assert.deepEqual(show('&scope=investigated'), ['investigated']);
    assert.deepEqual(show('&stage=cancelled'), ['cancelled']);
    assert.deepEqual(show('&scope=attention'), ['blocked']);
    assert.deepEqual(show('&scope=active'), ['follow-up', 'queued']);
    assert.deepEqual(show('&q=shipped'), []);
  }
  assert.deepEqual(tasks, original);
});

test('the unfinished preference is opt-in and bookmarks and saved views pin both states', () => {
  const url =
    '#tasks?project=release&q=notes+review&repo=a&repo=b&cross=1&agent=codex&view=board&sort=recent&empty=1';
  const defaults = { hideFinished: true };
  const all = boardFilters(url);
  const active = boardFilters(url, defaults);
  assert.deepEqual(active, { ...all, hideFinished: true });
  assert.equal(boardFilters(url + '&hideFinished=0', defaults).hideFinished, false);
  assert.equal(boardFilters(url + '&hideFinished=bogus').hideFinished, false);
  const presets = savedTaskViews(
    JSON.stringify([
      { name: 'Old', url },
      { name: 'Open', url: boardURL(active) },
    ]),
  );
  assert.deepEqual(boardFilters(presets[0]!.url, defaults), all);
  assert.deepEqual(boardFilters(presets[1]!.url), active);
});

test('archived work has its own tab and stays out of All tasks, except a live run', () => {
  const base: Task = { id: 'open', title: 'Task', status: 'draft' };
  const shipped = { value: 'finished', lane: 'finished' };
  const tasks: Task[] = [
    base,
    { ...base, id: 'shipped', statusOverride: shipped },
    { ...base, id: 'cancelled', statusOverride: { value: 'cancelled', lane: 'cancelled' } },
    { ...base, id: 'live', status: 'running', statusOverride: shipped },
  ];
  const show = (hash: string) =>
    filteredTasks(tasks, boardFilters(hash))
      .map((t) => t.id)
      .sort();
  assert.deepEqual(show('#tasks'), ['live', 'open']);
  assert.deepEqual(show('#tasks?scope=archived'), ['cancelled', 'shipped']);
  assert.deepEqual(show('#tasks?scope=archived&stage=cancelled'), ['cancelled']);
  assert.deepEqual(show('#tasks?stage=finished'), ['live', 'shipped']);
  // Links saved when Shipped was its own tab.
  assert.deepEqual(show('#tasks?scope=finished'), ['cancelled', 'shipped']);
  // Saved card order still covers archived columns.
  const ranked = tasks.map((task, boardRank) => ({ ...task, boardRank }));
  assert.deepEqual(boardOrder(ranked), ['open', 'shipped', 'cancelled', 'live']);
});
