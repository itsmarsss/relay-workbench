import test from 'node:test';
import assert from 'node:assert/strict';
import { newDeck, panes, parseDeck, removeNode, splitNode, updateNode } from './deck.ts';
import type { Task } from './types.ts';

test('layouts retain existing panes across nested splits, updates, and close', () => {
  const deck = newDeck(),
    root = deck.tabs[0]!.root,
    first = root.id;
  const split = splitNode(root, first, 'horizontal');
  assert.equal(panes(split).length, 2);
  const second = panes(split)[1]!;
  const nested = splitNode(split, second.id, 'vertical');
  const third = panes(nested)[2]!;
  const edited = updateNode(nested, first, (pane) =>
    pane.type === 'pane' ? { ...pane, taskId: 'a5f083b8-b291-4eb4-b5b1-16679076c777' } : pane,
  );
  const reduced = removeNode(edited, second.id);
  assert.deepEqual(
    panes(reduced).map((pane) => pane.id),
    [first, third.id],
  );
  assert.equal(panes(reduced)[0]!.taskId, 'a5f083b8-b291-4eb4-b5b1-16679076c777');
});
test('saved layouts validate shape, clamp dimensions, and reject hostile data', () => {
  const deck = newDeck();
  deck.tabs[0]!.root = splitNode(deck.tabs[0]!.root, deck.tabs[0]!.root.id, 'vertical');
  if (deck.tabs[0]!.root.type === 'split') deck.tabs[0]!.root.ratio = 10000;
  const result = parseDeck(JSON.stringify(deck));
  assert.equal(result.tabs[0]!.root.type === 'split' && result.tabs[0]!.root.ratio, 80);
  assert.notEqual(parseDeck('{bad').active, '');
  assert.equal(parseDeck(JSON.stringify({ tabs: Array(11).fill({}) })).tabs.length, 1);
});
test('splitting stops at eight panes', () => {
  let root = newDeck().tabs[0]!.root;
  while (panes(root).length < 8) root = splitNode(root, panes(root).at(-1)!.id, 'horizontal');
  assert.equal(splitNode(root, panes(root)[0]!.id, 'vertical'), root);
});

test('grid migration preserves pane identities, views and freeform geometry', () => {
  const saved = newDeck();
  const root = splitNode(saved.tabs[0]!.root, saved.tabs[0]!.root.id, 'vertical');
  saved.tabs[0] = { id: saved.tabs[0]!.id, name: 'Existing layout', root };
  const migrated = parseDeck(JSON.stringify(saved));
  assert.equal(migrated.tabs[0]!.layout, 'grid');
  assert.equal(migrated.tabs[0]!.columns, 2);
  assert.equal(migrated.tabs[0]!.density, 'auto');
  const manual = parseDeck(
    JSON.stringify({ ...saved, tabs: [{ ...saved.tabs[0], density: 'fixed', columns: 4 }] }),
  );
  assert.equal(manual.tabs[0]!.columns, 4);
  assert.equal(manual.tabs[0]!.density, 'fixed');
  assert.deepEqual(migrated.tabs[0]!.root, root);
  assert.equal(
    parseDeck(
      JSON.stringify({ ...saved, tabs: [{ ...saved.tabs[0], layout: 'split', columns: 3 }] }),
    ).tabs[0]!.layout,
    'split',
  );
});

test('grid additions and reordering preserve every task and layout node', async () => {
  const { addPane, movePane } = await import('./deck.ts');
  const first = addPane(newDeck().tabs[0]!.root, 'first');
  const second = addPane(first, 'second');
  const third = addPane(second, 'third');
  const before = panes(third);
  assert.equal(before.length, 3);
  const moved = movePane(third, before[2]!.id, before[0]!.id);
  assert.deepEqual(
    panes(moved).map((pane) => pane.taskId),
    ['third', 'first', 'second'],
  );
  assert.deepEqual(
    new Set(panes(moved).map((pane) => pane.id)),
    new Set(before.map((pane) => pane.id)),
  );
  assert.equal(movePane(third, 'missing', before[0]!.id), third);
  let bounded = moved;
  while (panes(bounded).length < 8) bounded = addPane(bounded, 'extra');
  assert.equal(addPane(bounded, 'overflow'), bounded);
});

test('decks follow live work unless panes were placed by hand', async () => {
  const { addPane } = await import('./deck.ts');
  const fresh = newDeck();
  assert.equal(fresh.tabs[0]!.mode, 'live');
  const { mode: _mode, ...legacy } = fresh.tabs[0]!;
  const parse = (tab: object) => parseDeck(JSON.stringify({ ...fresh, tabs: [tab] })).tabs[0]!;
  assert.equal(parse(legacy).mode, 'live', 'An untouched saved deck becomes live');
  const taskId = 'a5f083b8-b291-4eb4-b5b1-16679076c777';
  assert.equal(parse({ ...legacy, root: addPane(legacy.root, taskId) }).mode, 'pinned');
  assert.equal(parse({ ...legacy, layout: 'split' }).mode, 'pinned');
  assert.equal(parse({ ...legacy, mode: 'pinned' }).mode, 'pinned');
  assert.equal(parse({ ...legacy, root: addPane(legacy.root, taskId), mode: 'live' }).mode, 'live');
  assert.equal(parse({ ...legacy, mode: 'elsewhere' }).mode, 'live');
});

test('live groups put decisions first, then running work, then a short recent tail', async () => {
  const { liveGroups } = await import('./deck.ts');
  const task = (id: string, status: string, updatedAt: string, run?: string) =>
    ({ id, title: id, status, updatedAt, currentRun: run ? { status: run } : undefined }) as Task;
  const tasks = [
    task('done-old', 'completed', '2026-01-01T00:00:00Z'),
    task('done-new', 'completed', '2026-01-05T00:00:00Z'),
    task('draft', 'draft', '2026-01-03T00:00:00Z'),
    task('running', 'running', '2026-01-02T00:00:00Z', 'running'),
    task('plan', 'awaiting_plan', '2026-01-02T00:00:00Z'),
    task('blocked', 'blocked', '2026-01-04T00:00:00Z', 'running'),
    task('cancelled', 'cancelled', '2026-01-06T00:00:00Z'),
    task('finished', 'finished', '2026-01-06T00:00:00Z'),
  ];
  const ids = (rows: readonly Task[]) => rows.map((row) => row.id);
  assert.deepEqual(
    liveGroups(tasks, 2).map(([id, label, rows]) => [id, label, ids(rows)]),
    [
      ['needs', 'Needs you', ['blocked', 'plan']],
      ['running', 'Running', ['running']],
      ['recent', 'Recently updated', ['done-new', 'draft']],
    ],
  );
  assert.deepEqual(
    liveGroups([
      {
        ...task('moved', 'blocked', '2026-01-04T00:00:00Z'),
        statusOverride: { value: 'completed', lane: 'done' },
      },
    ]).map(([id]) => id),
    ['recent'],
    'A task moved to Done on the board no longer needs you',
  );
  assert.deepEqual(
    liveGroups([tasks[0]!]).map(([id]) => id),
    ['recent'],
    'Empty groups are left out',
  );
  assert.deepEqual(liveGroups([tasks[6]!, tasks[7]!]), []);
});

test('a pull request check does not make old work recent', async () => {
  const { liveGroups } = await import('./deck.ts');
  const task = (id: string, activityAt: string, updatedAt: string) =>
    ({ id, title: id, status: 'completed', activityAt, updatedAt }) as Task;
  const old = task('old', '2026-01-01T00:00:00Z', '2026-02-01T00:00:00Z'),
    recent = task('recent', '2026-01-20T00:00:00Z', '2026-01-20T00:00:00Z');
  assert.deepEqual(
    liveGroups([old, recent])[0]![2].map((row) => row.id),
    ['recent', 'old'],
  );
});

test('pinning a live deck carries over at most eight tasks', async () => {
  const { seedPanes } = await import('./deck.ts');
  const many = Array.from({ length: 10 }, (_, index) => `task-${index}`);
  assert.deepEqual(
    panes(seedPanes(many)).map((pane) => pane.taskId),
    many.slice(0, 8),
  );
  assert.deepEqual(
    panes(seedPanes([])).map((pane) => pane.taskId),
    [''],
  );
});

test('queued follow-ups and checkout waits stay visible even without recent history', async () => {
  const { liveGroups, isLive } = await import('./deck.ts');
  const tasks: Task[] = [
    {
      id: 'checkout',
      title: 'Checkout',
      status: 'running',
      waitingFor: { reason: 'Checkout in use' },
    },
    {
      id: 'followup',
      title: 'Follow-up',
      status: 'completed',
      currentRun: { id: 'run', stage: 'followup', status: 'queued' },
    },
    { id: 'done', title: 'Done', status: 'completed' },
  ];
  assert.equal(tasks.some(isLive), false);
  const groups = liveGroups(tasks, 0);
  assert.deepEqual(
    groups.map(([id]) => id),
    ['queued'],
  );
  assert.deepEqual(groups[0]![2].map((task) => task.id).sort(), ['checkout', 'followup']);
});
