import { taskViews, type Task, type TaskView } from './types.ts';

// Keep the action on a single in-memory route. A URL, a history entry or a deck
// pane can reconnect to a terminal, but can never start a native process.
export type TerminalRequest = {
  taskId: string;
  take: () => 'choose' | 'talk' | undefined;
};
export function requestAgentTerminal(
  task: Pick<Task, 'id' | 'directTerminal'>,
  choose = false,
): TerminalRequest | undefined {
  if (task.directTerminal) return;
  const until = Date.now() + 30000;
  let pending = true;
  return {
    taskId: task.id,
    take() {
      if (!pending || Date.now() >= until) return;
      pending = false;
      return choose ? 'choose' : 'talk';
    },
  };
}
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
  | { kind: 'skills' }
  | { kind: 'inbox' }
  | { kind: 'relay' }
  | { kind: 'task'; id: string; tab: TaskView; terminalRequest?: TerminalRequest };
export function parseRoute(hash: string, terminalRequest?: TerminalRequest): Route {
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
      ...(tab === 'terminals' && terminalRequest?.taskId === match[1] ? { terminalRequest } : {}),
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
    path === 'skills' ||
    path === 'inbox' ||
    path === 'relay'
  )
    return { kind: path };
  return { kind: 'deck' };
}
