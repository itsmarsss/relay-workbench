import { taskViews, type TaskView } from './types.ts';
export type Route =
  | { kind: 'overview' }
  | { kind: 'projects' }
  | { kind: 'direct' }
  | { kind: 'agents' }
  | { kind: 'deck' }
  | { kind: 'tasks' }
  | { kind: 'repositories' }
  | { kind: 'storage' }
  | { kind: 'settings' }
  | { kind: 'memory' }
  | { kind: 'inbox' }
  | { kind: 'relay' }
  | { kind: 'task'; id: string; tab: TaskView };
export function parseRoute(hash: string): Route {
  const path = hash.replace(/^#/, '').split('?')[0] || 'overview';
  if (path === 'assistant') return { kind: 'relay' };
  if (path === 'harnesses') return { kind: 'agents' };
  const match = path.match(/^task\/([a-f0-9-]{36})(?:\/([a-z]+))?$/);
  if (match) {
    // The tab is labelled "Terminal", so #task/<id>/terminal is the natural link to it.
    const tab = match[2] === 'terminal' ? 'terminals' : match[2];
    return {
      kind: 'task',
      id: match[1]!,
      tab: taskViews.some((view) => view.id === tab) ? (tab as TaskView) : 'overview',
    };
  }
  if (
    path === 'tasks' ||
    path === 'direct' ||
    path === 'projects' ||
    path === 'overview' ||
    path === 'agents' ||
    path === 'repositories' ||
    path === 'storage' ||
    path === 'settings' ||
    path === 'memory' ||
    path === 'inbox' ||
    path === 'relay'
  )
    return { kind: path };
  return { kind: 'deck' };
}
