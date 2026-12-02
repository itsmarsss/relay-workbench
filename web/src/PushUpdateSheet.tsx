import { useEffect, useState } from 'react';
import { Markdown } from './Markdown';
import { Modal } from './Modal';
import { ChangedFiles } from './PublishSheet';
import { Notice, request, useMutation, useSession } from './Session';
import {
  branchProblem,
  diffSummary,
  pushPlanProblem,
  pushUpdateBody,
  pushUpdatePreviewPath,
  shortCommit,
  type PushUpdatePlan,
  type PushUpdatePreview,
} from './publish';

function usePushUpdatePreview(
  taskId: string,
  repositoryId: string,
  branch: string,
  reload: number,
) {
  const { bootstrap } = useSession();
  const [preview, setPreview] = useState<PushUpdatePreview | null>(null),
    [error, setError] = useState('');
  useEffect(() => {
    if (!bootstrap?.token) return;
    const controller = new AbortController();
    setError('');
    request<PushUpdatePreview>(
      pushUpdatePreviewPath(taskId, repositoryId, branch),
      bootstrap.token,
      undefined,
      'GET',
      controller.signal,
    )
      .then(setPreview)
      .catch((failure) => {
        if (!(failure instanceof DOMException && failure.name === 'AbortError'))
          setError(failure instanceof Error ? failure.message : 'Could not prepare the preview');
      });
    return () => controller.abort();
  }, [taskId, repositoryId, branch, reload, bootstrap?.token]);
  return { preview, error };
}

// The push sheet for work accepted again after its pull request opened: which branch it goes to,
// what that branch gains, the commit message, and optionally a new description. Nothing is pushed
// until the person confirms, and it is never forced.
export function PushUpdateSheet({
  taskId,
  repositoryId,
  onClose,
}: {
  taskId: string;
  repositoryId: string;
  onClose: () => void;
}) {
  const [branch, setBranch] = useState(''),
    [branchDraft, setBranchDraft] = useState(''),
    [reload, setReload] = useState(0);
  const { preview, error } = usePushUpdatePreview(taskId, repositoryId, branch, reload);
  const mutation = useMutation();
  const [plan, setPlan] = useState<PushUpdatePlan | null>(null);
  useEffect(() => {
    if (!preview) return;
    setPlan((current) =>
      current
        ? { ...current, remoteBranch: preview.remoteBranch, remoteHead: preview.remoteHead }
        : preview.plan,
    );
    setBranchDraft((current) => current || preview.remoteBranch);
  }, [preview]);
  const set = <K extends keyof PushUpdatePlan>(key: K, value: PushUpdatePlan[K]) =>
    setPlan((current) => (current ? { ...current, [key]: value } : current));
  const problem = preview && plan ? pushPlanProblem(plan, preview) : '';
  const branchChanged =
    !!preview?.remoteBranchEditable && branchDraft.trim() !== preview.remoteBranch;
  const blocked = !preview || !plan || !preview.ready || !!problem || branchChanged;
  const commits = preview?.commits || [];
  return (
    <Modal
      title="Push update to pull request"
      variant="drawer"
      className="publish-sheet"
      onClose={() => {
        if (!mutation.busy) onClose();
      }}
      onSubmit={(event) => {
        event.preventDefault();
        if (blocked || !preview || !plan) return;
        void mutation
          .run(`/api/tasks/${taskId}/push-update`, pushUpdateBody(preview, plan))
          .then(onClose)
          // What changed (a moved branch, a new commit) shows in a fresh preview.
          .catch(() => setReload((n) => n + 1));
      }}
      footer={
        <>
          <button type="button" disabled={mutation.busy} onClick={onClose}>
            Cancel
          </button>
          {preview?.updateBranchFirst && (
            <button
              type="button"
              disabled={mutation.busy}
              title="Merge the pull request's new commits and the latest main locally; you check what will be pushed before it is"
              onClick={() =>
                void mutation
                  .run(`/api/tasks/${taskId}/update-branch`, {
                    taskRevision: preview.taskRevision,
                    repositoryId: preview.repository.id,
                    action: 'start',
                  })
                  .then(onClose)
                  .catch(() => {})
              }
            >
              Update branch first
            </button>
          )}
          <button className="primary" disabled={blocked || mutation.busy}>
            {mutation.busy ? 'Pushing…' : 'Push update'}
          </button>
        </>
      }
    >
      {error && <Notice>{error}</Notice>}
      {!preview && !error && <p className="muted">Reading the branch and the pull request…</p>}
      {preview && plan && (
        <>
          <p className="form-note">
            Nothing is pushed until you confirm. Relay pushes exactly what is below, never forced,
            and posts no comments.
          </p>
          {preview.blockers.map((text) => (
            <Notice key={text}>{text}</Notice>
          ))}
          {preview.warnings.map((text) => (
            <p key={text} className="form-note publish-warning">
              {text}
            </p>
          ))}
          <section className="publish-summary" aria-label="What will be pushed">
            <dl className="publish-facts">
              <dt>Repository</dt>
              <dd>{preview.repository.name}</dd>
              <dt>Pull request</dt>
              <dd>
                <a href={preview.pullRequest.url} target="_blank" rel="noopener noreferrer">
                  {preview.pullRequest.title ||
                    `Pull request ${preview.pullRequest.number || ''}`.trim()}{' '}
                  ↗
                </a>
                {preview.pullRequest.linked && (
                  <span className="muted"> · opened outside Relay</span>
                )}
              </dd>
              <dt>Pushes</dt>
              <dd>
                {preview.uncommitted ? 'A new commit on ' : ''}
                <code>{preview.localBranch || 'task branch'}</code> to{' '}
                <code>
                  {preview.remote || 'origin'}/{preview.remoteBranch || '…'}
                </code>
                {preview.remoteFound && (
                  <span className="muted"> (now at {shortCommit(preview.remoteHead)})</span>
                )}
              </dd>
              <dt>Adds</dt>
              <dd>
                {preview.ahead > 0 &&
                  `${preview.ahead} ${preview.ahead === 1 ? 'commit' : 'commits'}${
                    preview.uncommitted ? ' and ' : ''
                  }`}
                {preview.uncommitted ? 'one new commit of the accepted changes' : ''}
                {!preview.ahead && !preview.uncommitted ? 'Nothing' : ''}
                {' · '}
                {diffSummary(preview.diff)}
                {preview.behind > 0 && (
                  <span className="muted">
                    {' '}
                    · the pull request has {preview.behind} commit{preview.behind === 1 ? '' : 's'}{' '}
                    this workspace does not
                  </span>
                )}
              </dd>
              <dt>Done by</dt>
              <dd>
                {preview.provider.kind === 'gh'
                  ? 'Relay, with git and the GitHub CLI. No agent runs.'
                  : "The publication agent, following the repository's instructions, told to use exactly these values; Relay then checks the remote branch."}
              </dd>
            </dl>
            <ChangedFiles diff={preview.diff} />
            {commits.length > 0 && (
              <details className="publish-files">
                <summary>Commits the pull request gains · {preview.commitCount}</summary>
                <ul>
                  {commits.map((commit) => (
                    <li key={commit.commit}>
                      <code>{shortCommit(commit.commit)}</code> {commit.subject}
                    </li>
                  ))}
                </ul>
              </details>
            )}
          </section>
          {preview.remoteBranchEditable && (
            <label className="field">
              Pull request branch
              <span className="inline">
                <input
                  aria-label="Pull request branch"
                  value={branchDraft}
                  maxLength={200}
                  spellCheck={false}
                  onChange={(event) => setBranchDraft(event.target.value)}
                />
                <button
                  type="button"
                  disabled={!!branchProblem(branchDraft) || !branchChanged}
                  onClick={() => setBranch(branchDraft.trim())}
                >
                  Check branch
                </button>
              </span>
              <small className="form-note">
                Relay cannot read this pull request's branch. Name the branch it was opened from;
                Relay checks the remote has it and that it is this task's branch before pushing.
              </small>
            </label>
          )}
          {preview.uncommitted && (
            <label className="field">
              Commit message
              <textarea
                aria-label="Commit message"
                rows={4}
                value={plan.commitMessage}
                maxLength={10000}
                onChange={(event) => set('commitMessage', event.target.value)}
              />
              {plan.commitMessage !== preview.defaults.commitMessage && (
                <small className="form-note">
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => set('commitMessage', preview.defaults.commitMessage)}
                  >
                    Use the drafted message
                  </button>
                </small>
              )}
            </label>
          )}
          <label className="check-row">
            <input
              type="checkbox"
              checked={plan.updateDescription}
              onChange={(event) => set('updateDescription', event.target.checked)}
            />
            Update the pull request description
          </label>
          {plan.updateDescription && (
            <>
              <label className="field">
                New description
                <textarea
                  aria-label="New description"
                  rows={10}
                  value={plan.body}
                  maxLength={60000}
                  onChange={(event) => set('body', event.target.value)}
                />
              </label>
              {plan.body.trim() && (
                <details className="publish-files">
                  <summary>Preview new description</summary>
                  <div className="publish-body-preview">
                    <Markdown text={plan.body} />
                  </div>
                </details>
              )}
              {preview.pullRequest.body !== undefined && (
                <details className="publish-files">
                  <summary>Current description</summary>
                  <div className="publish-body-preview">
                    {preview.pullRequest.body.trim() ? (
                      <Markdown text={preview.pullRequest.body} />
                    ) : (
                      <p className="muted">Empty.</p>
                    )}
                  </div>
                </details>
              )}
            </>
          )}
          {problem && <Notice>{problem}</Notice>}
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </>
      )}
    </Modal>
  );
}
