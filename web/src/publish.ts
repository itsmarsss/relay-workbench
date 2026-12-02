// What a publish preview says will be pushed and opened, and the plan a person confirms from it.
// GET /api/tasks/<id>/publish-preview?repositoryId=<repo> returns a PublishPreview; POST
// /api/tasks/<id>/publish with { taskRevision, repositoryId, confirmed: PublishPlan } publishes it.

export type PublishPlan = {
  branch: string;
  commitMessage: string;
  title: string;
  body: string;
  base: string;
  draft: boolean;
};
export type FileStat = {
  path: string;
  additions: number;
  deletions: number;
  binary?: boolean;
  untracked?: boolean;
};
export type CommitInfo = { commit: string; subject: string; merge?: boolean };
export type PublishPreview = {
  taskId: string;
  taskRevision: string;
  repository: { id: string; name: string };
  provider: { kind: 'gh' | 'agent'; label: string; repository?: string };
  remote: string;
  mainline: string;
  localBranch: string;
  head: string;
  baseCommit: string;
  branchPrefix: string;
  plan: PublishPlan;
  defaults: PublishPlan;
  savedPlan: boolean;
  uncommitted: boolean;
  diff?: {
    files: number;
    additions: number;
    deletions: number;
    paths: FileStat[];
    truncated?: boolean;
  } | null;
  commits?: CommitInfo[];
  commitCount?: number;
  blockers: string[];
  warnings: string[];
  ready: boolean;
};

export const publishPreviewPath = (taskId: string, repositoryId: string) =>
  `/api/tasks/${taskId}/publish-preview?repositoryId=${encodeURIComponent(repositoryId)}`;

export function publishBody(preview: PublishPreview, plan: PublishPlan) {
  return {
    taskRevision: preview.taskRevision,
    repositoryId: preview.repository.id,
    confirmed: {
      branch: plan.branch.trim(),
      commitMessage: plan.commitMessage.trim(),
      title: plan.title.trim(),
      body: plan.body.trim(),
      base: plan.base.trim(),
      draft: plan.draft,
    },
  };
}

// The same rules the server applies, so the sheet can say what is wrong before sending.
export function branchProblem(name: string, base = ''): string {
  const value = name.trim();
  if (!value) return 'Choose a branch name.';
  if (!/^[A-Za-z0-9._/-]{1,200}$/.test(value))
    return "Use only letters, digits, '.', '_', '-' and '/'.";
  if (
    value.includes('..') ||
    value.includes('//') ||
    value.startsWith('-') ||
    value.startsWith('/') ||
    value.endsWith('/') ||
    value.endsWith('.') ||
    value.endsWith('.lock')
  )
    return 'That is not a valid branch name.';
  if (base && value === base.trim()) return 'The branch must differ from its base.';
  return '';
}

export function planProblem(plan: PublishPlan, needsCommit: boolean): string {
  const branch = branchProblem(plan.branch, plan.base);
  if (branch) return branch;
  if (branchProblem(plan.base)) return 'Choose a valid base branch.';
  if (!plan.title.trim()) return 'Give the pull request a title.';
  if (/[\r\n]/.test(plan.title)) return 'Keep the title on one line.';
  if ([...plan.title.trim()].length > 256) return 'Keep the title under 256 characters.';
  if (needsCommit && !plan.commitMessage.trim()) return 'Write a commit message.';
  return '';
}

export function diffSummary(diff: PublishPreview['diff']): string {
  if (!diff) return 'Changes could not be summarized';
  const files = `${diff.files} ${diff.files === 1 ? 'file' : 'files'}`;
  return `${files} · +${diff.additions} −${diff.deletions}`;
}

// What changed against the drafted plan, for "you edited" hints.
export function editedFields(plan: PublishPlan, defaults: PublishPlan): (keyof PublishPlan)[] {
  return (Object.keys(defaults) as (keyof PublishPlan)[]).filter(
    (key) => String(plan[key]).trim() !== String(defaults[key]).trim(),
  );
}

export const shortCommit = (value: string) => value.slice(0, 12);

// Pushing work accepted again after its pull request opened. GET
// /api/tasks/<id>/push-update-preview?repositoryId=<repo>[&remoteBranch=<name>] returns a
// PushUpdatePreview; POST /api/tasks/<id>/push-update with { taskRevision, repositoryId,
// confirmed: PushUpdatePlan } pushes exactly that.
export type PushUpdatePlan = {
  remoteBranch: string;
  remoteHead: string;
  commitMessage: string;
  updateDescription: boolean;
  body: string;
};
export type PushUpdatePreview = {
  taskId: string;
  taskRevision: string;
  repository: { id: string; name: string };
  provider: { kind: 'gh' | 'agent'; label: string; repository?: string };
  pullRequest: {
    url: string;
    linked: boolean;
    number?: string;
    title?: string;
    state?: string;
    body?: string;
  };
  remote: string;
  localBranch: string;
  head: string;
  remoteBranch: string;
  remoteBranchSource: 'publication' | 'provider' | 'confirm' | '';
  remoteBranchEditable: boolean;
  remoteHead: string;
  remoteFound: boolean;
  ahead: number;
  behind: number;
  commits: CommitInfo[];
  commitCount: number;
  uncommitted: boolean;
  diff?: PublishPreview['diff'];
  plan: PushUpdatePlan;
  defaults: PushUpdatePlan;
  blockers: string[];
  warnings: string[];
  ready: boolean;
  updateBranchFirst: boolean;
};

export const pushUpdatePreviewPath = (taskId: string, repositoryId: string, remoteBranch = '') =>
  `/api/tasks/${taskId}/push-update-preview?repositoryId=${encodeURIComponent(repositoryId)}${
    remoteBranch ? `&remoteBranch=${encodeURIComponent(remoteBranch)}` : ''
  }`;

export function pushUpdateBody(preview: PushUpdatePreview, plan: PushUpdatePlan) {
  return {
    taskRevision: preview.taskRevision,
    repositoryId: preview.repository.id,
    confirmed: {
      remoteBranch: preview.remoteBranch,
      remoteHead: preview.remoteHead,
      // With nothing left to commit the message is not used; the drafted one stands in.
      commitMessage:
        (preview.uncommitted ? plan.commitMessage : '').trim() || preview.defaults.commitMessage,
      updateDescription: plan.updateDescription,
      body: plan.updateDescription ? plan.body.trim() : '',
    },
  };
}

export function pushPlanProblem(plan: PushUpdatePlan, preview: PushUpdatePreview): string {
  if (preview.uncommitted && !plan.commitMessage.trim()) return 'Write a commit message.';
  if (plan.updateDescription && !plan.body.trim()) return 'Write the new description.';
  return '';
}

type Row = Record<string, unknown>;
const record = (value: unknown): Row | null =>
  value && typeof value === 'object' && !Array.isArray(value) ? (value as Row) : null;
const str = (value: unknown) => (typeof value === 'string' ? value : '');

function hasFinalApproval(task: Row): boolean {
  if (task.status !== 'completed' || task.demo === true || task.preset === 'investigate')
    return false;
  const reviewed = str(task.reviewedFingerprint);
  if (!reviewed || task.verifiedFingerprint !== reviewed) return false;
  const approvals = Array.isArray(task.approvals) ? task.approvals.map(record) : [];
  return (
    approvals.some((a) => a?.type === 'final') &&
    approvals.some(
      (a) =>
        (a?.type === 'final' || a?.type === 'publication_revalidation') &&
        a.fingerprint === reviewed,
    )
  );
}

// pushUpdatePending mirrors the server: a repository whose open pull request does not have the
// result accepted since Relay last pushed to it.
export function pushUpdatePending(task: Row, entry: Row): boolean {
  if (!hasFinalApproval(task) || !str(entry.acceptedFingerprint)) return false;
  const own = record(entry.publication),
    link = record(entry.pullRequestLink),
    linked = !str(own?.url) && !!str(link?.url),
    pr = linked ? link : own;
  if (!str(pr?.url) || pr?.state !== 'open') return false;
  for (const key of ['pushUpdate', 'delivery'])
    if (['queued', 'running'].includes(str(record(entry[key])?.status))) return false;
  if (['running', 'review'].includes(str(record(entry.branchUpdate)?.status))) return false;
  const pushed = str(entry.pushedFingerprint);
  if (pushed) return pushed !== str(entry.acceptedFingerprint);
  const since = linked ? str(link?.linkedAt) : str(record(entry.delivery)?.finishedAt);
  if (!linked && !since) return false;
  const finals = (Array.isArray(task.approvals) ? task.approvals.map(record) : [])
    .filter((a) => a?.type === 'final')
    .map((a) => str(a?.at))
    .sort();
  return !since || (finals.at(-1) || '') > since;
}
