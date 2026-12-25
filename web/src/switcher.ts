import { taskProjects, isArchived, isQueued } from './board.ts';
import { lastActivity, statusLabel, taskViews, type Task, type TaskView } from './types.ts';
import { currentStage, repositoryNames, stageNames, ticketRef } from './presentation.ts';

export type Visit = { id: string; tab: TaskView };
export function readVisits(value: string): Visit[] {
  try {
    const items: unknown = JSON.parse(value);
    if (!Array.isArray(items)) return [];
    return items
      .filter(
        (v): v is Visit =>
          v && /^[a-f0-9-]{36}$/.test(v.id) && taskViews.some((t) => t.id === v.tab),
      )
      .slice(0, 12);
  } catch {
    return [];
  }
}
export function remember(visits: Visit[], current: Visit) {
  return [current, ...visits.filter((v) => v.id !== current.id)].slice(0, 12);
}

export function projectLoad(tasks: Task[]) {
  const groups = new Map<
    string,
    { id: string; name: string; running: number; queued: number; waiting: number; total: number }
  >();
  for (const task of tasks) {
    for (const { id, name } of taskProjects(task)) {
      const item = groups.get(id) ?? { id, name, running: 0, queued: 0, waiting: 0, total: 0 };
      item.total++;
      if (isQueued(task)) item.queued++;
      else if (task.currentRun?.status === 'running' || task.status === 'running') item.running++;
      else if (
        !isArchived(task) &&
        ['awaiting_plan', 'awaiting_final', 'blocked', 'interrupted'].includes(task.status)
      )
        item.waiting++;
      groups.set(id, item);
    }
  }
  return [...groups.values()].sort(
    (a, b) =>
      b.waiting - a.waiting ||
      b.running + b.queued - a.running - a.queued ||
      b.total - a.total ||
      a.name.localeCompare(b.name),
  );
}

export type Destination = { label: string; detail: string; icon: string; hash: string };
export function taskDestinations(tasks: Task[], recent: Visit[], query: string): Destination[] {
  const words = query.trim().toLowerCase().split(/\s+/);
  const indexed = new Map(recent.map((v, i) => [v.id, { tab: v.tab, i }]));
  return tasks
    .flatMap((task) => {
      const visit = indexed.get(task.id);
      const stage =
        task.status === 'running' || task.currentRun?.status === 'running'
          ? stageNames[currentStage(task)] || 'Running'
          : statusLabel(task.status);
      const detail = [
        repositoryNames(task),
        stage,
        task.currentRun?.harness,
        visit && taskViews.find((v) => v.id === visit.tab)?.label,
      ]
        .filter(Boolean)
        .join(' · ');
      const title = task.title.toLowerCase();
      const lookup = [
        title,
        task.id,
        ...(task.workProjects || []).flatMap((p) => [p.name, p.owner, p.assignee, ...p.teams]),
        task.ticket,
        ticketRef(task.ticket),
        detail,
        task.status,
        task.latestSummary?.slice(0, 400),
      ]
        .join(' ')
        .toLowerCase();
      if (!words.every((w) => lookup.includes(w))) return [];
      const rank =
        (title.startsWith(words[0]!) || task.id.startsWith(words[0]!) ? 0 : 20) + (visit?.i ?? 12);
      return [
        {
          label: task.title,
          detail,
          icon: visit ? 'clock' : 'tasks',
          hash: '#task/' + task.id + '/' + (visit?.tab || 'overview'),
          rank,
          at: lastActivity(task),
        },
      ];
    })
    .sort((a, b) => a.rank - b.rank || b.at.localeCompare(a.at))
    .slice(0, 24);
}
