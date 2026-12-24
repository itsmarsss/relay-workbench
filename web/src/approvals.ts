// Decisions waiting on the person, as the approval inbox, chat proposals and operator
// confirmations show them. Pure helpers; the components are in Decisions.tsx.
import type { Approval } from './chat-transcript.ts';

export type Effect = {
  type?: string;
  taskTitle?: string;
  status?: string;
  stage?: string;
  option?: { id?: string; title?: string; description?: string; tradeoffs?: string };
  recommended?: boolean;
  recommendationReason?: string;
  optionCount?: number;
  note?: string;
  summary?: string;
  verification?: Evidence;
  review?: Evidence;
  diff?: DiffSummary | null;
  repository?: string;
  branch?: string;
  title?: string;
  draft?: boolean;
  ticket?: string;
  blocker?: string;
  resolution?: string;
  run?: { stage?: string; harness?: string; model?: string };
  message?: string;
  repositories?: string[];
  remote?: string;
  remoteHead?: string;
  ahead?: number;
  uncommitted?: boolean;
  commitMessage?: string;
  pullRequest?: string;
  blockers?: string[];
};
export type Evidence = {
  current?: boolean;
  status?: string;
  checks?: number;
  failing?: number;
  waived?: boolean;
  verdict?: string;
  summary?: string;
};
export type DiffSummary = { files?: string[]; summary?: string; error?: string };
export type Proposal = {
  id: string;
  chatId?: string;
  messageId?: string;
  kind: string;
  taskId?: string;
  taskTitle?: string;
  operation?: string;
  reason: string;
  status: string;
  createdAt?: string;
  body: Record<string, unknown>;
  before?: Record<string, unknown>;
  effect?: Effect;
  changes?: string[];
  error?: string;
};
export type GatedItem = {
  taskId: string;
  title: string;
  operation: string;
  effect: Effect;
  selected: boolean;
};
export type Preview = { operation?: string; items?: GatedItem[] };
export type InboxItem = {
  id: string;
  kind:
    | 'plan'
    | 'final'
    | 'blocker'
    | 'publish'
    | 'branch-update'
    | 'push-update'
    | 'status-script'
    | 'stopped'
    | 'proposal'
    | 'confirmation'
    | string;
  taskId?: string;
  taskIds?: string[];
  taskRevision?: string;
  title?: string;
  status?: string;
  stage?: string;
  at?: string;
  summary?: string | null;
  repositories?: string[];
  repositoryId?: string;
  repository?: string;
  branch?: string;
  pullRequest?: string;
  plan?: {
    planAttemptId?: string;
    summary?: string;
    optionCount?: number;
    recommendationReason?: string;
    recommended?: { id: string; title?: string; description?: string; tradeoffs?: string };
  };
  verification?: Evidence;
  review?: Evidence;
  diff?: DiffSummary | null;
  diffPending?: boolean;
  diffUnavailable?: boolean;
  decision?: { id: string; summary?: string };
  chatId?: string;
  chatName?: string;
  operation?: string;
  stale?: string;
  proposal?: Proposal;
  approval?: Approval & { preview?: Preview };
  // Chat items folded into this task's card.
  proposals?: InboxItem[];
  confirmation?: InboxItem;
};

export const operationLabels: Record<string, string> = {
  approve: 'Approve plan',
  accept: 'Accept result',
  publish: 'Publish draft PR',
  'push-update': 'Push accepted update',
  resolve: 'Decide blocker',
  start: 'Start',
  resume: 'Resume',
  pause: 'Pause',
  message: 'Send direction',
  'request-changes': 'Request changes',
  replan: 'Ask for a new plan',
  followup: 'Follow up',
  edit: 'Edit task',
  delete: 'Delete task',
  cleanup: 'Clean up worktrees',
  recreate: 'Recreate workspace',
  automation: 'Change Auto',
  monitor: 'Check pull request',
  publication: 'Pull request monitoring',
  feedback: 'Pull request feedback',
  checkpoint: 'Continue from checkpoint',
  'review-comment': 'Review comment',
};

export const kindLabels: Record<string, string> = {
  plan: 'Approve a plan',
  final: 'Final approval',
  blocker: 'Blocker decision',
  publish: 'Ready to publish',
  'branch-update': 'Branch update to push',
  'push-update': 'Accepted update to push',
  'status-script': 'Status script to approve',
  stopped: 'Stopped',
  proposal: 'Chat proposal',
  confirmation: 'Waiting in a chat',
};

const stages: Record<string, string> = {
  triage: 'triage',
  investigate: 'investigation',
  plan: 'planning',
  implement: 'implementation',
  verify: 'verification',
  review: 'review',
  publish: 'publication',
};

// evidenceLine is one gate's state in words: "Verified · 3 checks passed".
export function evidenceLine(label: string, evidence?: Evidence): string {
  if (!evidence) return `${label} · not yet`;
  if (label === 'Verified') {
    if (evidence.waived) return 'Verification waived';
    const checks = evidence.checks || 0;
    const counts = checks
      ? evidence.failing
        ? ` · ${evidence.failing} of ${checks} checks failing`
        : ` · ${checks} ${checks === 1 ? 'check' : 'checks'} passed`
      : '';
    return (evidence.current ? 'Verified' : 'Not verified on these files') + counts;
  }
  if (!evidence.current) return 'Not reviewed on these files';
  return evidence.verdict && evidence.verdict !== 'complete'
    ? `Reviewed · ${evidence.verdict.replaceAll('_', ' ')}`
    : 'Reviewed';
}

// effectHeadline is the one line a card leads with: exactly what clicking the primary button does.
export function effectHeadline(operation: string, effect?: Effect): string {
  const e = effect || {};
  switch (operation) {
    case 'approve':
      return `Approve “${e.option?.title || e.option?.id || 'the plan'}”${e.recommended ? ' (recommended)' : ''}`;
    case 'accept':
      return `Accept the result${e.diff?.summary ? ` · ${e.diff.summary}` : ''}`;
    case 'publish':
      return `Open a draft pull request${e.repository ? ` for ${e.repository}` : ''}${e.branch ? ` from ${e.branch}` : ''}`;
    case 'push-update':
      return `Push the accepted update${e.branch ? ` to ${e.branch}` : ''}`;
    case 'resolve':
      return `${{ retry: 'Retry', replan: 'Replan', pause: 'Pause', environmental: 'Waive as environmental' }[e.resolution || ''] || 'Decide'}${e.option?.title ? ` with “${e.option.title}”` : ''}`;
    case 'pause': {
      const stage = stages[e.run?.stage || e.stage || ''];
      return stage ? `Pause the running ${stage} stage` : 'Pause the task';
    }
    case 'start':
      return 'Start the task';
    case 'resume':
      return e.status === 'blocked'
        ? `Retry ${stages[e.stage || ''] || 'the stage'}`
        : 'Resume the task';
    case 'message':
    case 'request-changes':
    case 'replan':
    case 'followup':
      return `${operationLabels[operation]}: “${(e.message || '').slice(0, 120)}”`;
    case 'delete':
      return 'Delete the task';
  }
  return operationLabels[operation] || operation;
}

// groupProposals keeps proposals in the order they were made, folding the pending ones a single
// answer made for the same operation into one batch.
export function groupProposals(proposals: Proposal[]): Proposal[][] {
  const groups: Proposal[][] = [];
  const open = new Map<string, Proposal[]>();
  const sorted = [...proposals].sort((a, b) =>
    (a.createdAt || '').localeCompare(b.createdAt || ''),
  );
  for (const p of sorted) {
    const key = p.status === 'pending' && p.messageId ? `${p.messageId}|${p.operation}` : '';
    const group = key ? open.get(key) : undefined;
    if (group) group.push(p);
    else {
      const fresh = [p];
      groups.push(fresh);
      if (key) open.set(key, fresh);
    }
  }
  return groups;
}

// primaryLabel is the inline action an inbox card offers.
export function primaryLabel(item: InboxItem): string {
  if (item.confirmation || item.kind === 'confirmation') return 'Allow';
  switch (item.kind) {
    case 'plan':
      return item.plan?.recommended ? 'Approve recommended' : '';
    case 'final':
      return 'Accept';
    case 'publish':
      return item.diffPending && (item.repositories?.length || 0) > 1 ? '' : 'Review and publish…';
    case 'branch-update':
      return 'Push update';
    case 'push-update':
      return 'Review and push update…';
    case 'status-script':
      return 'Review script…';
    case 'proposal':
      return item.proposal?.status === 'pending'
        ? 'Approve'
        : ['failed', 'interrupted'].includes(item.proposal?.status || '')
          ? 'Refresh and retry'
          : '';
    case 'stopped':
      return item.status === 'manual' ? '' : item.status === 'blocked' ? 'Retry' : 'Resume';
  }
  return '';
}

// selectable is whether "Approve selected" may take the item's primary action.
// A grouped confirmation is decided with its own checkboxes, not in bulk.
export const selectable = (item: InboxItem) =>
  !!primaryLabel(item) &&
  item.kind !== 'stopped' &&
  // Pushing needs its sheet: what goes to the pull request is seen before it goes.
  item.kind !== 'push-update' &&
  item.kind !== 'publish' &&
  // A script is approved after reading it, never in bulk.
  item.kind !== 'status-script' &&
  !item.stale &&
  ((item.confirmation || item).approval?.preview?.items?.length || 0) <= 1 &&
  !!primaryRequest(item);

// A card id survives a replacement plan, a new task revision, or a folded chat
// proposal. A checkbox is consent to the exact decision displayed when picked.
export function decisionKey(item: InboxItem) {
  return JSON.stringify([
    item.id,
    item.taskRevision,
    item.plan?.planAttemptId,
    primaryRequest(item),
  ]);
}

export function selectedDecisions(items: InboxItem[], keys: string[]) {
  const picked = new Set(keys);
  return items.filter((item) => selectable(item) && picked.has(decisionKey(item)));
}

// pendingConfirmations counts operator steps waiting on the person, wherever they are shown.
export const pendingConfirmations = (items: InboxItem[]) =>
  items.filter((item) => item.kind === 'confirmation' || item.confirmation).length;

// waitingAsks are the operator steps waiting on the person, oldest first.
export const waitingAsks = (items: InboxItem[]) =>
  items
    .flatMap((item) => (item.kind === 'confirmation' ? [item] : item.confirmation || []))
    .filter((item) => item.approval && item.chatId)
    .sort((a, b) => (a.at || '').localeCompare(b.at || ''));

// answerable is whether one key may answer an ask outside its card. Relay's own decisions show a
// plan, a result or a pull request first, so those are opened instead.
export const answerable = (item: InboxItem) => !item.approval?.preview;

// pageTitle prefixes the tab title with what waits on the person.
export function pageTitle(base: string, count: number, confirmations: number): string {
  if (confirmations)
    return `(${count}) Confirm ${confirmations === 1 ? 'a step' : `${confirmations} steps`} · ${base}`;
  return count ? `(${count}) ${base}` : base;
}

// primaryRequest is the request an inbox card's primary action sends. A card a chat is waiting on
// answers that chat (its confirmation or its proposal), so the chat and the task stay in step.
export function primaryRequest(
  item: InboxItem & { taskRevision?: string },
): { path: string; body: Record<string, unknown> } | null {
  const confirmation = item.kind === 'confirmation' ? item : item.confirmation;
  if (confirmation?.approval && confirmation.chatId) {
    const items = confirmation.approval.preview?.items || [];
    return {
      path: `/api/chats/${confirmation.chatId}/permission`,
      body: {
        approvalId: confirmation.approval.id,
        decision: 'allow',
        ...(items.length > 1 ? { selected: items.map((row) => row.taskId) } : {}),
      },
    };
  }
  const proposal = item.kind === 'proposal' ? item : item.proposals?.[0];
  if (proposal?.proposal && proposal.chatId) {
    const status = proposal.proposal.status;
    if (status !== 'pending' && status !== 'failed' && status !== 'interrupted') return null;
    return {
      path: `/api/chats/${proposal.chatId}/proposal`,
      body: {
        proposalId: proposal.proposal.id,
        decision: status === 'pending' ? 'approve' : 'retry',
      },
    };
  }
  const task = `/api/tasks/${item.taskId}`;
  switch (item.kind) {
    case 'plan':
      return item.plan?.recommended
        ? {
            path: `${task}/approve-plan`,
            body: {
              optionId: item.plan.recommended.id,
              planAttemptId: item.plan.planAttemptId,
              taskRevision: item.taskRevision,
            },
          }
        : null;
    case 'final':
      return { path: `${task}/accept`, body: { taskRevision: item.taskRevision } };
    case 'branch-update':
      return {
        path: `${task}/update-branch`,
        body: { taskRevision: item.taskRevision, repositoryId: item.repositoryId, action: 'push' },
      };
    case 'stopped':
      return item.status === 'manual' ? null : { path: `${task}/resume`, body: {} };
  }
  return null;
}
