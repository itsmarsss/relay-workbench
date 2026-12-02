import { useEffect, useState } from 'react';
import { Markdown } from './Markdown';
import { Modal } from './Modal';
import { Notice, request, useMutation, useSession } from './Session';
import {
  diffSummary,
  planProblem,
  publishBody,
  publishPreviewPath,
  shortCommit,
  type PublishPlan,
  type PublishPreview,
} from './publish';

// The pull request a publication will open, said plainly: from which branch to which, what
// changes, and who pushes it. Read-only, so any confirmation (this sheet, an approval card) can
// show the same thing.
export function PublishPreviewSummary({
  preview,
  plan,
}: {
  preview: PublishPreview;
  plan: PublishPlan;
}) {
  const commits = preview.commits || [];
  return (
    <section className="publish-summary" aria-label="What will be pushed">
      <dl className="publish-facts">
        <dt>Repository</dt>
        <dd>{preview.repository.name}</dd>
        <dt>Pushes</dt>
        <dd>
          {preview.uncommitted ? 'A new commit on ' : ''}
          <code>{preview.localBranch || 'task branch'}</code>
          {!preview.uncommitted && preview.head && (
            <span className="muted"> at {shortCommit(preview.head)}</span>
          )}{' '}
          to{' '}
          <code>
            {preview.remote || 'origin'}/{plan.branch || '…'}
          </code>
        </dd>
        <dt>Opens</dt>
        <dd>
          {plan.draft ? 'A draft pull request' : 'A pull request ready for review'} into{' '}
          <code>{plan.base || '…'}</code>
        </dd>
        <dt>Changes</dt>
        <dd>
          {diffSummary(preview.diff)}
          {preview.uncommitted ? ', committed as one commit' : ''}
          {!!preview.commitCount && (
            <span className="muted">
              {' '}
              · {preview.commitCount} {preview.commitCount === 1 ? 'commit' : 'commits'} already on
              the branch
            </span>
          )}
        </dd>
        <dt>Done by</dt>
        <dd>
          {preview.provider.kind === 'gh'
            ? 'Relay, with git and the GitHub CLI. An agent only commits, and may rebase.'
            : "The publication agent, following the repository's instructions, told to use exactly these values."}
        </dd>
      </dl>
      <ChangedFiles diff={preview.diff} />
      {commits.length > 0 && (
        <details className="publish-files">
          <summary>Commits already on the branch · {preview.commitCount}</summary>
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
  );
}

// The files a push or publication carries, with their line counts. Build and cache artefacts are
// never listed: nothing commits them.
export function ChangedFiles({ diff }: { diff: PublishPreview['diff'] }) {
  if (!diff?.paths.length) return null;
  return (
    <details className="publish-files">
      <summary>Files · {diff.files}</summary>
      <ul>
        {diff.paths.map((file) => (
          <li key={file.path}>
            <code>{file.path}</code>
            <span className="diff-counts">
              {file.binary ? (
                <span className="muted">binary</span>
              ) : (
                <>
                  {file.additions > 0 && <span className="diff-plus">+{file.additions}</span>}
                  {file.deletions > 0 && <span className="diff-minus">−{file.deletions}</span>}
                </>
              )}
              {file.untracked && <span className="muted"> new file</span>}
            </span>
          </li>
        ))}
        {diff.truncated && <li className="muted">More files not listed.</li>}
      </ul>
    </details>
  );
}

export function usePublishPreview(taskId: string, repositoryId: string) {
  const { bootstrap } = useSession();
  const [preview, setPreview] = useState<PublishPreview | null>(null),
    [error, setError] = useState('');
  useEffect(() => {
    if (!bootstrap?.token) return;
    const controller = new AbortController();
    request<PublishPreview>(
      publishPreviewPath(taskId, repositoryId),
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
  }, [taskId, repositoryId, bootstrap?.token]);
  return { preview, error };
}

// The publish sheet: everything that will leave this machine, editable, then published exactly.
export function PublishSheet({
  taskId,
  repositoryId,
  onClose,
}: {
  taskId: string;
  repositoryId: string;
  onClose: () => void;
}) {
  const { preview, error } = usePublishPreview(taskId, repositoryId);
  const mutation = useMutation();
  const [plan, setPlan] = useState<PublishPlan | null>(null);
  useEffect(() => {
    if (preview && !plan) setPlan(preview.plan);
  }, [preview, plan]);
  const set = <K extends keyof PublishPlan>(key: K, value: PublishPlan[K]) =>
    setPlan((current) => (current ? { ...current, [key]: value } : current));
  const problem = preview && plan ? planProblem(plan, preview.uncommitted) : '';
  const blocked = !preview || !plan || !preview.ready || !!problem;
  return (
    <Modal
      title="Publish pull request"
      variant="drawer"
      className="publish-sheet"
      onClose={() => {
        if (!mutation.busy) onClose();
      }}
      onSubmit={(event) => {
        event.preventDefault();
        if (blocked || !preview || !plan) return;
        // A hidden commit message (nothing left to commit) keeps the drafted one.
        const confirmed = plan.commitMessage.trim()
          ? plan
          : { ...plan, commitMessage: preview.defaults.commitMessage };
        void mutation
          .run(`/api/tasks/${taskId}/publish`, publishBody(preview, confirmed))
          .then(onClose)
          .catch(() => {});
      }}
      footer={
        <>
          <button type="button" disabled={mutation.busy} onClick={onClose}>
            Cancel
          </button>
          <button className="primary" disabled={blocked || mutation.busy}>
            {mutation.busy
              ? 'Publishing…'
              : plan?.draft === false
                ? 'Push and open pull request'
                : 'Push and open draft PR'}
          </button>
        </>
      }
    >
      {error && <Notice>{error}</Notice>}
      {!preview && !error && <p className="muted">Reading the branch and its changes…</p>}
      {preview && plan && (
        <>
          <p className="form-note">
            Nothing is pushed or opened until you confirm. Relay publishes exactly what is below.
          </p>
          {preview.blockers.map((text) => (
            <Notice key={text}>{text}</Notice>
          ))}
          {preview.warnings.map((text) => (
            <p key={text} className="form-note publish-warning">
              {text}
            </p>
          ))}
          <PublishPreviewSummary preview={preview} plan={plan} />
          <label className="field">
            Branch
            <input
              aria-label="Branch"
              aria-describedby="publish-branch-note"
              value={plan.branch}
              maxLength={200}
              spellCheck={false}
              onChange={(event) => set('branch', event.target.value)}
            />
            <small className="form-note" id="publish-branch-note">
              Drafted from the task title
              {preview.branchPrefix ? (
                <>
                  {' '}
                  with this repository's <code>{preview.branchPrefix}</code> prefix
                </>
              ) : null}{' '}
              and the task's short id. The local branch <code>{preview.localBranch}</code> keeps its
              name and tracks this one.
              {plan.branch !== preview.defaults.branch && (
                <>
                  {' '}
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => set('branch', preview.defaults.branch)}
                  >
                    Use {preview.defaults.branch}
                  </button>
                </>
              )}
            </small>
          </label>
          <label className="field">
            Base branch
            <input
              aria-label="Base branch"
              value={plan.base}
              maxLength={200}
              spellCheck={false}
              onChange={(event) => set('base', event.target.value)}
            />
          </label>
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
            </label>
          )}
          <label className="field">
            Pull request title
            <input
              aria-label="Pull request title"
              value={plan.title}
              maxLength={256}
              onChange={(event) => set('title', event.target.value)}
            />
          </label>
          <label className="field">
            Description
            <textarea
              aria-label="Description"
              rows={10}
              value={plan.body}
              maxLength={60000}
              onChange={(event) => set('body', event.target.value)}
            />
          </label>
          {plan.body.trim() && (
            <details className="publish-files">
              <summary>Preview description</summary>
              <div className="publish-body-preview">
                <Markdown text={plan.body} />
              </div>
            </details>
          )}
          <label className="check-row">
            <input
              type="checkbox"
              checked={plan.draft}
              onChange={(event) => set('draft', event.target.checked)}
            />
            Open as a draft
          </label>
          {problem && <Notice>{problem}</Notice>}
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </>
      )}
    </Modal>
  );
}
