// How an operator answer reads as a transcript: its text and tool calls in the order they
// happened, each call as one line, and the steps that waited for the person.
export type Call = {
  id: string;
  name: string;
  status: string;
  input: unknown;
  output?: string;
  parent?: string;
};
export type Part = { type: 'text' | 'tool'; text?: string; toolId?: string };
// One thing a waiting call would do: what, where, and whether it can be undone.
export type AskStep = { rule: string; what: string; where?: string; undo?: string };
export type AskScope = 'task' | 'repository' | 'chat';
export type Approval = {
  id: string;
  toolId?: string;
  tool: string;
  rule: string;
  reason: string;
  command?: string;
  input?: unknown;
  cwd?: string;
  status: 'pending' | 'allowed' | 'denied' | 'blocked' | 'expired' | 'cancelled' | string;
  note?: string;
  remember?: boolean;
  steps?: AskStep[];
  // How widely steps like these may be let through for a while; none for one that always asks.
  scopes?: AskScope[];
  // The command the person may stop being asked about, exactly as Relay would save it.
  trust?: string;
  createdAt: string;
  decidedAt?: string;
};
export type Step =
  { kind: 'text'; key: string; text: string } | { kind: 'tools'; key: string; calls: Call[] };

// steps orders an answer. Without recorded parts (older answers, Ask chats) the tool calls come
// first and the answer after them.
export function steps(parts: Part[] | undefined, calls: Call[], answer: string): Step[] {
  const byId = new Map(calls.map((call) => [call.id, call]));
  const out: Step[] = [];
  const push = (call: Call | undefined, key: string) => {
    if (!call) return;
    const last = out.at(-1);
    if (last?.kind === 'tools') last.calls.push(call);
    else out.push({ kind: 'tools', key, calls: [call] });
  };
  if (parts?.length) {
    parts.forEach((part, index) => {
      if (part.type === 'tool') push(byId.get(part.toolId || ''), `tools-${index}`);
      else if (part.text?.trim()) out.push({ kind: 'text', key: `text-${index}`, text: part.text });
    });
    return out;
  }
  calls.filter((call) => !call.parent).forEach((call, index) => push(call, `tools-${index}`));
  if (answer.trim()) out.push({ kind: 'text', key: 'answer', text: answer });
  return out;
}

function field(input: unknown, key: string): string {
  if (!input || typeof input !== 'object') return '';
  const value = (input as Record<string, unknown>)[key];
  return typeof value === 'string' ? value : typeof value === 'number' ? String(value) : '';
}
const firstLine = (text: string) => {
  const line = text.trim().split('\n')[0] || '';
  return text.trim().includes('\n') ? line + ' …' : line;
};
const words = (name: string) => name.replace(/[_-]+/g, ' ').trim();

export type ToolSummary = { verb: string; detail: string; path?: string };

// toolSummary is the one line a tool call shows: what it did and to what.
export function toolSummary(call: Pick<Call, 'name' | 'input'>): ToolSummary {
  const input = call.input,
    path = field(input, 'file_path') || field(input, 'notebook_path');
  switch (call.name) {
    case 'Bash':
    case 'PowerShell':
      return { verb: 'Run', detail: firstLine(field(input, 'command')) };
    case 'Read':
      return { verb: 'Read', detail: path, path };
    case 'Edit':
    case 'MultiEdit':
      return { verb: 'Edit', detail: path, path };
    case 'Write':
      return { verb: 'Write', detail: path, path };
    case 'NotebookEdit':
      return { verb: 'Edit notebook', detail: path, path };
    case 'Grep': {
      const where = field(input, 'path') || field(input, 'glob');
      return { verb: 'Search', detail: field(input, 'pattern') + (where ? ` in ${where}` : '') };
    }
    case 'Glob':
      return { verb: 'Find files', detail: field(input, 'pattern') };
    case 'WebFetch':
      return { verb: 'Fetch', detail: field(input, 'url') };
    case 'WebSearch':
      return { verb: 'Search the web', detail: field(input, 'query') };
    case 'Task':
    case 'Agent':
      return { verb: 'Agent', detail: field(input, 'description') || field(input, 'prompt') };
    case 'TodoWrite':
      return { verb: 'Update plan', detail: '' };
    case 'ToolSearch':
      return { verb: 'Load tools', detail: field(input, 'query') };
    case 'Skill':
      return { verb: 'Skill', detail: field(input, 'skill') };
  }
  const mcp = call.name.match(/^mcp__([^_]+(?:_[^_]+)*?)__(.+)$/);
  if (mcp) {
    const [, server, tool] = mcp;
    if (server === 'relay') {
      const action = field(input, 'action');
      return {
        verb: 'Relay',
        detail: words(tool!) + (action ? ` · ${words(action)}` : ''),
      };
    }
    return { verb: words(server!), detail: words(tool!) };
  }
  return { verb: words(call.name), detail: '' };
}

// The exact thing a confirmation card shows: the command, or the tool and its input.
export function approvalText(approval: Approval): string {
  if (approval.command) return approval.command;
  const input =
    typeof approval.input === 'string'
      ? approval.input
      : JSON.stringify(approval.input ?? {}, null, 2);
  return input && input !== '{}' ? input : approval.tool;
}

// askSteps is what a waiting call would do. An ask made by an older Relay has one reason only.
export function askSteps(approval: Approval): AskStep[] {
  return approval.steps?.length
    ? approval.steps
    : [{ rule: approval.rule, what: approval.reason.replace(/\.$/, '') }];
}

// askLine is the whole ask in one line: "Pushes main to origin · Outside this machine · …".
export function askLine(approval: Approval): string {
  const [first, ...more] = askSteps(approval);
  const line = [first!.what, first!.where, first!.undo].filter(Boolean).join(' · ');
  return more.length ? `${line} · and ${more.length} more` : line;
}

export const scopeLabels: Record<AskScope, string> = {
  task: 'Allow in this task for 8 hours',
  repository: 'Allow in this repository for 8 hours',
  chat: 'Allow in this chat for 8 hours',
};

export function approvalOutcome(approval: Approval): string {
  switch (approval.status) {
    case 'pending':
      return 'Waiting for you';
    case 'allowed':
      return approval.remember
        ? 'Allowed for a while'
        : approval.note?.startsWith('Allowed earlier')
          ? approval.note
          : 'Allowed';
    case 'denied':
      return approval.note ? `Denied: ${approval.note}` : 'Denied';
    case 'blocked':
      return 'Blocked';
    case 'expired':
      return 'Not answered in time';
    case 'cancelled':
      return 'Stopped';
  }
  return approval.status;
}

const pathPattern =
  /^(?:~|\.{1,2})?\/?(?:[\w.@+-]+\/)*[\w@+-][\w.@+-]*\.[A-Za-z0-9]{1,10}(?::\d+(?:[:-]\d+)?)?$/;

// relativePath is a file path as the task's Changes tab names it, or null when it is not one of
// the task's files: absolute paths must lie in one of the task's checkouts.
export function relativePath(value: string, roots: string[]): string | null {
  const text = value.trim().replace(/^`|`$/g, '');
  if (!text || text.length > 300 || /\s/.test(text) || /^[a-z]+:\/\//i.test(text)) return null;
  if (!pathPattern.test(text) || (!text.includes('/') && !/\.[A-Za-z]{1,10}(?::\d+)?$/.test(text)))
    return null;
  let path = text.replace(/:\d+(?:[:-]\d+)?$/, '');
  if (path.startsWith('/') || path.startsWith('~')) {
    const root = roots
      .map((r) => r.replace(/\/+$/, ''))
      .filter(Boolean)
      .find((r) => path.startsWith(r + '/'));
    if (!root) return null;
    path = path.slice(root.length + 1);
  }
  path = path.replace(/^\.\//, '');
  if (!path || path.startsWith('../') || /^\d+(\.\d+)+$/.test(path)) return null;
  return path;
}

export function fileHref(taskId: string, value: string, roots: string[]): string | null {
  if (!/^[a-f0-9-]{36}$/.test(taskId)) return null;
  const path = relativePath(value, roots);
  return path ? `#task/${taskId}/diff?file=${encodeURIComponent(path)}` : null;
}

// What is happening now, for the live line under a running answer.
export function liveStatus(calls: Call[], approvals: Approval[] | undefined): string {
  if (approvals?.some((a) => a.status === 'pending')) return 'Waiting for your confirmation';
  const running = [...calls].reverse().find((call) => call.status === 'running' && !call.parent);
  if (running) {
    const summary = toolSummary(running);
    return summary.verb === 'Run' ? 'Running a command…' : `${summary.verb}…`;
  }
  return 'Thinking…';
}
