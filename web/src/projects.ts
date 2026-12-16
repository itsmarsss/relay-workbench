import { inTaskScope, taskLane, taskProjects } from './board.ts';
import type { Task } from './types.ts';

export type Project = {
  id: string;
  revision: number;
  name: string;
  goal: string;
  owner: string;
  teams: string[];
  people: string[];
  notes: string;
  archived: boolean;
  tasks: { taskId: string; assignee: string }[];
};

export const canTalkToAgent = (task: Task) =>
  !!task.repository?.id &&
  !task.demo &&
  task.terminalWorkspace !== false &&
  !['running', 'queued', 'manual'].includes(task.status) &&
  !task.waitingFor &&
  !['running', 'queued'].includes(task.currentRun?.status || '');

export function projectNames(value: string) {
  return [
    ...new Set(
      value
        .split(/[,\n]/)
        .map((name) => name.trim())
        .filter(Boolean),
    ),
  ];
}

export function projectPeople(project: Project) {
  return [
    ...new Set(
      [project.owner, ...project.people, ...project.tasks.map((row) => row.assignee)].filter(
        Boolean,
      ),
    ),
  ];
}

export function projectTaskText(task: Task) {
  return [task.title, task.ticket, task.id, ...taskProjects(task).map((repo) => repo.name)].join(
    ' ',
  );
}

export function projectProgress(project: Project, tasks: ReadonlyMap<string, Task>) {
  let done = 0,
    attention = 0,
    running = 0,
    missing = 0;
  for (const { taskId } of project.tasks) {
    const task = tasks.get(taskId);
    if (!task) missing++;
    else if (['investigated', 'done', 'finished'].includes(taskLane(task))) done++;
    else if (inTaskScope(task, 'attention')) attention++;
    else if (inTaskScope(task, 'active')) running++;
  }
  return { total: project.tasks.length, done, attention, running, missing };
}

// Only editable text can move across revisions. Links, assignments and archive state
// always come from the server. The person sees any competing values before saving.
export function reviewProjectEdits(base: Project, local: Project, latest: Project) {
  const draft = { ...latest };
  const conflicts: { field: string; value: string }[] = [];
  for (const key of ['name', 'goal', 'owner', 'teams', 'people', 'notes'] as const) {
    const before = JSON.stringify(base[key]);
    const edited = JSON.stringify(local[key]);
    if (edited === before) continue;
    const saved = JSON.stringify(latest[key]);
    if (saved !== before && saved !== edited) {
      const value = latest[key];
      conflicts.push({
        field: key === 'notes' ? 'Agent notes' : key,
        value: Array.isArray(value) ? value.join(', ') : value,
      });
    }
    Object.assign(draft, { [key]: local[key] });
  }
  return { draft, conflicts };
}
