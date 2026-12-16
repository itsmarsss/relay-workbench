import type { Project } from './projects.ts';
import type { Task } from './types.ts';

// The board is a join, not a second source of truth for assignments.
export function withProjects(tasks: Task[], projects: Project[]) {
  const byTask = new Map<string, NonNullable<Task['workProjects']>>();
  for (const p of projects) {
    if (p.archived) continue;
    for (const { taskId, assignee } of p.tasks) {
      const linked = byTask.get(taskId) || [];
      linked.push({ id: p.id, name: p.name, owner: p.owner, teams: p.teams, assignee });
      byTask.set(taskId, linked);
    }
  }
  return byTask.size
    ? tasks.map((task) =>
        byTask.has(task.id) ? { ...task, workProjects: byTask.get(task.id) } : task,
      )
    : tasks;
}

export function projectFields(projects: Project[], id: string) {
  if (!id) return {};
  const project = projects.find((p) => p.id === id && !p.archived);
  if (!project)
    throw Error('This project is unavailable. Select another project or choose No project.');
  return { projectId: id, projectRevision: project.revision };
}

export function projectOptions(projects: Project[], id: string, empty = 'No project') {
  const options = projects
    .filter((p) => !p.archived)
    .map((p) => ({
      value: p.id,
      label: p.name,
      detail: [p.owner, ...p.teams].filter(Boolean).join(' · '),
    }));
  if (id && !options.some((o) => o.value === id))
    options.push({ value: id, label: 'Unavailable project', detail: '' });
  return [{ value: '', label: empty }, ...options];
}
