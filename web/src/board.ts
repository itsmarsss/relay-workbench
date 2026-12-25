import { lastActivity, type Task } from './types.ts';
// Exceptions that need a person lead; the rest follow workflow order.
export const columns = [
  ['attention', 'Needs attention', 'blocked'],
  ['backlog', 'Backlog', 'draft'],
  ['parked', 'Parked', 'parked'],
  ['discovery', 'Investigation & design', 'running'],
  ['approach', 'Approach approval', 'awaiting_plan'],
  ['progress', 'In progress', 'running'],
  ['review', 'In review', 'review'],
  ['final', 'Final approval', 'awaiting_final'],
  ['investigated', 'Investigated', 'completed'],
  ['done', 'Accepted', 'completed'],
  ['finished', 'Shipped', 'finished'],
  ['cancelled', 'Cancelled', 'cancelled'],
] as const;
export const laneHints: Record<string, string> = {
  backlog: 'Ready when you are',
  parked: 'Set aside for later',
  discovery: 'Evidence and possible approaches',
  approach: 'Your decision before coding',
  progress: 'Implementation and verification',
  review: 'Independent agent review',
  final: 'Your final look',
  investigated: 'Findings ready, no code changed',
  done: 'Accepted · publish or merge next',
  finished: 'Merged or closed out',
  attention: 'Blocked, paused, or in your hands',
  cancelled: 'Retained for reference',
};
export function taskLane(task: Task): string {
  const override = task.statusOverride;
  if (override) {
    const column = columns.find(([lane, , status]) =>
      override.lane ? lane === override.lane : status === override.value && lane !== 'investigated',
    );
    if (column) return column[0];
  }
  const known: Record<string, string> = {
    draft: 'backlog',
    imported: 'done',
    awaiting_plan: 'approach',
    awaiting_final: 'final',
    completed: 'done',
    finished: 'finished',
    cancelled: 'cancelled',
    blocked: 'attention',
    paused: 'attention',
    manual: 'attention',
    interrupted: 'attention',
  };
  // An investigation that has reported back is finished as a workflow, but nothing was built:
  // it gets its own column so it is not read as delivered work.
  if (task.status === 'completed' && task.preset === 'investigate') return 'investigated';
  // Work whose pull requests have all merged has landed, even if its Relay record was left paused
  // or blocked after being finished by hand. Only something actively running keeps it in place.
  const pulls = task.pullRequests || [];
  if (
    !['running', 'queued', 'manual', 'draft'].includes(task.status) &&
    pulls.length > 0 &&
    pulls.every((pr) => pr.state === 'merged')
  )
    return 'finished';
  return (
    known[task.status] ||
    (task.stage === 'review'
      ? 'review'
      : ['implement', 'verify'].includes(task.stage || '')
        ? 'progress'
        : 'discovery')
  );
}
// Stages folded into a strip on the board. Saved ids that no longer name a column are dropped.
export function foldedLanes(saved: string | null): string[] {
  try {
    const ids: unknown = JSON.parse(saved || '[]');
    return Array.isArray(ids)
      ? columns.map(([lane]) => lane as string).filter((lane) => ids.includes(lane))
      : [];
  } catch {
    return [];
  }
}
export const toggleLane = (folded: string[], lane: string) =>
  folded.includes(lane) ? folded.filter((id) => id !== lane) : [...folded, lane];
export function boardFilters(
  hash: string,
  defaults: { layout?: 'list' | 'board'; showEmpty?: boolean; hideFinished?: boolean } = {},
) {
  const q = new URLSearchParams(hash.split('?')[1]);
  return {
    query: q.get('q') || '',
    project: q.get('project') || '',
    repositories: [...new Set(q.getAll('repo').filter(Boolean))],
    cross: q.get('cross') === '1',
    agent: q.get('agent') || '',
    layout: ['board', 'list'].includes(q.get('view') || '')
      ? (q.get('view') as 'board' | 'list')
      : defaults.layout || 'list',
    // Links saved when Shipped was its own tab open Archived.
    scope: taskScopes.some(([id]) => id === q.get('scope'))
      ? q.get('scope')!
      : q.get('scope') === 'finished'
        ? 'archived'
        : 'all',
    stage: columns.some(([id]) => id === q.get('stage')) ? q.get('stage')! : '',
    sort: ['priority', 'recent', 'title'].includes(q.get('sort') || '')
      ? q.get('sort')!
      : 'priority',
    hideFinished: q.has('hideFinished')
      ? q.get('hideFinished') === '1'
      : (defaults.hideFinished ?? false),
    showEmpty: q.has('empty') ? q.get('empty') === '1' : (defaults.showEmpty ?? false),
  };
}

export type BoardFilters = ReturnType<typeof boardFilters>;

// A saved view restores the same URL a person can bookmark. No cached task data.
export function boardURL(filters: BoardFilters) {
  const p = new URLSearchParams();
  if (filters.project) p.set('project', filters.project);
  if (filters.query) p.set('q', filters.query);
  for (const id of filters.repositories) p.append('repo', id);
  if (filters.cross) p.set('cross', '1');
  if (filters.agent) p.set('agent', filters.agent);
  p.set('view', filters.layout);
  if (filters.scope !== 'all') p.set('scope', filters.scope);
  if (filters.stage) p.set('stage', filters.stage);
  if (filters.sort !== 'priority') p.set('sort', filters.sort);
  p.set('hideFinished', filters.hideFinished ? '1' : '0');
  p.set('empty', filters.showEmpty ? '1' : '0');
  return '#tasks?' + p.toString();
}
export type TaskViewPreset = { name: string; url: string };
export function savedTaskViews(value: string | null): TaskViewPreset[] {
  const views: TaskViewPreset[] = [];
  try {
    const input: unknown = JSON.parse(value || '[]');
    if (Array.isArray(input))
      for (const item of input) {
        if (
          typeof item?.name !== 'string' ||
          !item.name.trim() ||
          item.name.length > 60 ||
          views.some((v) => v.name === item.name.trim()) ||
          typeof item.url !== 'string' ||
          !item.url.startsWith('#tasks?')
        )
          continue;
        views.push({ name: item.name.trim(), url: boardURL(boardFilters(item.url)) });
      }
  } catch {}
  return views;
}

export const deckSelectionLimit = 8;
// Keep prior picks when switching filters. Preserve selection order when the queue refreshes.
export function pickTasks(selected: string[], ids: string[]) {
  return [...new Set([...selected, ...ids])].slice(0, deckSelectionLimit);
}

export function taskProjects(task: Task) {
  const projects = [
    task.repository,
    ...(task.repositories || []).map((row) => row.repository),
  ].filter((r): r is NonNullable<typeof r> => !!r);
  return [...new Map(projects.map((r) => [r.id, r])).values()];
}

export const taskScopes = [
  ['all', 'All tasks'],
  ['attention', 'Needs you'],
  ['active', 'Running'],
  ['backlog', 'Backlog'],
  ['parked', 'Parked'],
  ['investigated', 'Investigated'],
  ['done', 'Accepted'],
  ['archived', 'Archived'],
] as const;

export const isQueued = (task: Task) =>
  !!task.waitingFor || task.status === 'queued' || task.currentRun?.status === 'queued';

// Shipped and cancelled work is archived: it has its own tab and stays out of every other view.
// A live run is never archived, wherever its card was moved.
export const archivedLanes: readonly string[] = ['finished', 'cancelled'];
export const isArchived = (task: Task) =>
  archivedLanes.includes(taskLane(task)) && !inTaskScope(task, 'active');

// 'every' is internal: it spans All tasks and Archived, for counts and saved card order.
export function inTaskScope(task: Task, scope: string): boolean {
  if (scope === 'archived') return isArchived(task);
  if (scope === 'all') return !isArchived(task);
  const lane = taskLane(task);
  return (
    scope === 'every' ||
    (scope === 'attention'
      ? ['approach', 'final', 'attention'].includes(lane)
      : scope === 'active'
        ? isQueued(task) || task.status === 'running' || task.currentRun?.status === 'running'
        : lane === scope)
  );
}

// Explicit status tabs and stage links still open their complete results. The
// preference narrows All tasks only, and a card move never conceals a live run
// or a pending approval. An accepted task with an open PR still has work to do.
export function inTaskView(
  task: Task,
  filters: Pick<BoardFilters, 'scope' | 'stage' | 'hideFinished'>,
) {
  // Asking for a stage by name opens it from All tasks, archived or not.
  if (filters.stage && taskLane(task) !== filters.stage) return false;
  if (filters.stage && filters.scope === 'all') return true;
  if (!inTaskScope(task, filters.scope)) return false;
  if (filters.stage) return true;
  if (!filters.hideFinished || filters.scope !== 'all') return true;
  if (!['investigated', 'done'].includes(taskLane(task))) return true;
  return (
    inTaskScope(task, 'active') ||
    ['awaiting_plan', 'awaiting_final', 'manual'].includes(task.status) ||
    !!task.pullRequests?.some((pr) => !['merged', 'closed'].includes(pr.state))
  );
}

// With `placed`, cards the user dragged keep their place under the default sort. Cards never
// placed lead, so new work shows up at the top of its stage.
export function filteredTasks(
  tasks: Task[],
  filters: ReturnType<typeof boardFilters>,
  placed = false,
) {
  const rank = (task: Task) =>
    inTaskScope(task, 'attention')
      ? 0
      : inTaskScope(task, 'active')
        ? 1
        : taskLane(task) === 'backlog'
          ? 2
          : 3;
  const updated = (task: Task) => Date.parse(lastActivity(task)) || 0;
  const terms = filters.query.toLowerCase().trim().split(/\s+/).filter(Boolean);
  const repositories = new Set(filters.repositories);
  return tasks
    .filter((task) => {
      if (
        (filters.project && !task.workProjects?.some((p) => p.id === filters.project)) ||
        !inTaskView(task, filters) ||
        (filters.agent && task.currentRun?.harness !== filters.agent)
      )
        return false;
      if (!repositories.size && !filters.cross && !terms.length) return true;
      const projects = taskProjects(task);
      if (filters.cross && projects.length < 2) return false;
      if (repositories.size && !projects.some((repo) => repositories.has(repo.id))) return false;
      if (!terms.length) return true;
      const text = [
        task.title,
        ...(task.workProjects || []).flatMap((p) => [p.name, p.owner, p.assignee, ...p.teams]),
        ...projects.map((repo) => repo.name),
        task.id,
        task.ticket,
        task.ticket?.match(/\/(?:issues|pulls?)\/(\d+)/)?.[1]?.replace(/^/, '#'),
        task.latestSummary,
        task.error,
        task.waitingFor?.reason,
        task.currentRun?.harness,
        task.currentRun?.actualModel || task.currentRun?.model,
        ...(task.pullRequests || []).map((pr) => '#' + pr.number),
      ]
        .join(' ')
        .toLowerCase();
      return terms.every((term) => text.includes(term));
    })
    .sort((a, b) => {
      if (placed && filters.sort === 'priority' && (a.boardRank != null || b.boardRank != null))
        return a.boardRank == null ? -1 : b.boardRank == null ? 1 : a.boardRank - b.boardRank;
      return (
        (filters.sort === 'title'
          ? a.title.localeCompare(b.title)
          : (filters.sort === 'priority' ? rank(a) - rank(b) : 0) || updated(b) - updated(a)) ||
        a.id.localeCompare(b.id)
      );
    });
}
const everything = { ...boardFilters(''), layout: 'board' as const, scope: 'every' };
// Ids of the cards the user has placed, in the order they hold on the board.
export const boardOrder = (tasks: Task[]) =>
  filteredTasks(tasks, everything, true)
    .filter((task) => task.boardRank != null)
    .map((task) => task.id);
// The order to save after dropping a card into `lane` ahead of `before`, or at the end. The whole
// stage is written out as it is shown, hidden cards included, so every card in it keeps its place.
export function placeCard(tasks: Task[], id: string, lane: string, before: string | null) {
  const shown = filteredTasks(tasks, everything, true);
  const stage = shown.filter((task) => taskLane(task) === lane && task.id !== id).map((t) => t.id);
  const at = before === null ? -1 : stage.indexOf(before);
  stage.splice(at < 0 ? stage.length : at, 0, id);
  return [
    ...shown.filter((task) => task.boardRank != null && !stage.includes(task.id)).map((t) => t.id),
    ...stage,
  ];
}
