import { useEffect, useState } from 'react';
import { Modal } from './Modal';
import { Notice, useMutation, useResource } from './Session';
import { ago } from './presentation';
import {
  awaitingApproval,
  scriptState,
  statusScriptPath,
  type ScriptTest,
  type ScriptView,
} from './status-script';
import './status-script.css';

// The pull request section's one line about the script that watches it, and the way to its sheet.
export function StatusScript({
  taskId,
  repositoryId,
  watching,
}: {
  taskId: string;
  repositoryId: string;
  watching: boolean;
}) {
  const { data, error } = useResource<ScriptView>(statusScriptPath(repositoryId, taskId));
  const [open, setOpen] = useState(false);
  if (error && watching) return <Notice>Could not read the status script: {error}</Notice>;
  if (!data || data.direct) return null;
  const { approved, proposed } = data.script;
  // Nothing to say while nobody watches and there is no script to manage.
  if (!watching && !approved && !proposed) return null;
  const state = scriptState(data, ago);
  return (
    <div className="status-script" role="group" aria-label="Status script">
      <p>
        <strong>Status script</strong>{' '}
        <span className="status-script-state" data-tone={state.tone}>
          {state.label}
        </span>{' '}
        <span className="muted">{state.detail}</span>
      </p>
      {state.key !== 'writing' && (
        <button className={state.key === 'review' ? 'primary' : ''} onClick={() => setOpen(true)}>
          {state.key === 'review'
            ? 'Review script…'
            : approved || proposed
              ? 'View script…'
              : 'Ask for a script…'}
        </button>
      )}
      {open && (
        <StatusScriptSheet
          taskId={taskId}
          repositoryId={repositoryId}
          onClose={() => setOpen(false)}
        />
      )}
    </div>
  );
}

function TestResult({ test }: { test: ScriptTest }) {
  return (
    <section className="publish-summary" aria-label="Test result">
      <dl className="publish-facts">
        <dt>Test</dt>
        <dd>
          {test.ok ? 'Passed' : 'Failed'} {ago(test.at).toLowerCase()}
        </dd>
        <dt>Read</dt>
        <dd>{test.url}</dd>
        <dt>Result</dt>
        <dd>{test.ok ? test.summary : test.error}</dd>
      </dl>
      {test.output && (
        <details className="publish-files">
          <summary>What it printed</summary>
          <pre className="status-script-text" role="region" aria-label="Test output">
            {test.output}
          </pre>
        </details>
      )}
    </section>
  );
}

// The one place to read, approve, reject or remove a repository's status script, and to ask for a
// new one. The approval names the hash of the text shown here.
export function StatusScriptSheet({
  taskId,
  repositoryId,
  onClose,
}: {
  taskId: string;
  repositoryId: string;
  onClose: () => void;
}) {
  const { data, error, refresh } = useResource<ScriptView>(statusScriptPath(repositoryId, taskId));
  const mutation = useMutation();
  const [note, setNote] = useState(''),
    [reading, setReading] = useState(''),
    [asking, setAsking] = useState(false),
    [removing, setRemoving] = useState(false);
  function decide(action: string, extra: Record<string, unknown> = {}) {
    void mutation
      .run('/api/status-script', { action, repositoryId, taskId, ...extra })
      .then(onClose)
      // A script that changed meanwhile is shown again before anything is decided.
      .catch(() => void refresh());
  }
  const approved = data?.script.approved,
    proposed = data?.script.proposed,
    shown = proposed || approved,
    waiting = !!data && awaitingApproval(data),
    state = data ? scriptState(data, ago) : null,
    writing = state?.key === 'writing',
    request = asking || (!!data && !shown),
    // The person approves what they opened. A script that replaces it needs reading first.
    replaced = !!proposed && !!reading && proposed.hash !== reading;
  useEffect(() => {
    if (proposed) setReading((current) => current || proposed.hash);
  }, [proposed?.hash]);
  return (
    <Modal
      title="Pull request status script"
      variant="drawer"
      className="publish-sheet"
      onClose={() => {
        if (!mutation.busy) onClose();
      }}
      footer={
        removing ? (
          <>
            <button type="button" disabled={mutation.busy} onClick={() => setRemoving(false)}>
              Keep it
            </button>
            <button
              type="button"
              className="danger"
              disabled={mutation.busy}
              onClick={() => decide('remove')}
            >
              Remove script
            </button>
          </>
        ) : request ? (
          <>
            <button
              type="button"
              disabled={mutation.busy}
              onClick={() => (shown ? setAsking(false) : onClose())}
            >
              Cancel
            </button>
            <button
              type="button"
              className="primary"
              disabled={mutation.busy || writing || !data?.canWrite}
              onClick={() => decide('request', { note })}
            >
              {mutation.busy ? 'Starting…' : 'Start one agent run'}
            </button>
          </>
        ) : (
          <>
            {shown && (
              <button
                type="button"
                className="danger"
                disabled={mutation.busy}
                onClick={() => setRemoving(true)}
              >
                Remove…
              </button>
            )}
            <button
              type="button"
              disabled={mutation.busy || writing || !data}
              onClick={() => setAsking(true)}
            >
              Ask for a new one…
            </button>
            {waiting && proposed && (
              <>
                <button
                  type="button"
                  disabled={mutation.busy}
                  onClick={() => decide('reject', { hash: proposed.hash })}
                >
                  Reject
                </button>
                <button
                  type="button"
                  className="primary"
                  disabled={mutation.busy || replaced}
                  onClick={() => decide('approve', { hash: proposed.hash })}
                >
                  Approve this script
                </button>
              </>
            )}
          </>
        )
      }
    >
      {(mutation.error || error) && <Notice>{mutation.error || error}</Notice>}
      {!data && !error && <p className="muted">Reading the script…</p>}
      {data && state && (
        <>
          <p>
            Relay runs this script every few minutes to read this repository’s pull requests, so
            checks use no AI. An agent wrote it once. It runs on its own with your access on this
            machine, so read it first: it should only read, and should contain no passwords or
            tokens. Any change needs your approval again.
          </p>
          <p>
            <span className="status-script-state" data-tone={state.tone}>
              {state.label}
            </span>{' '}
            {state.detail}
          </p>
          {replaced && (
            <Notice>
              The script changed while this was open. Read the new text below.{' '}
              <button type="button" onClick={() => setReading(proposed.hash)}>
                I have read it
              </button>
            </Notice>
          )}
          {removing && (
            <Notice>
              Remove the script? Relay stops checking every pull request of this repository on its
              own until there is a new one.
            </Notice>
          )}
          {request && !data.canWrite && (
            <Notice>
              This task’s workspace was removed, so an agent cannot write a script from here. Ask
              from another task of this repository that still has its workspace.
            </Notice>
          )}
          {request && data.canWrite && (
            <label className="field">
              Anything the agent should know (optional)
              <textarea
                rows={3}
                maxLength={4000}
                value={note}
                placeholder="For example, which command line tool reads pull requests here"
                onChange={(event) => setNote(event.target.value)}
              />
              <small className="form-note">
                One agent writes the script and tries it on this pull request. Relay runs it only
                after you approve it.
              </small>
            </label>
          )}
          {shown && !request && (
            <>
              {shown.summary && <p>{shown.summary}</p>}
              <p className="form-note">
                Written {ago(shown.writtenAt).toLowerCase()}
                {shown.approvedAt && ` · approved ${ago(shown.approvedAt).toLowerCase()}`} ·
                fingerprint <code>{shown.hash.slice(0, 12)}</code>
              </p>
              {shown.test && !shown.approvedAt && <TestResult test={shown.test} />}
              <pre className="status-script-text" role="region" aria-label="Script text">
                {shown.text}
              </pre>
              {proposed && approved && (
                <details className="publish-files">
                  <summary>The script approved now</summary>
                  <pre className="status-script-text" role="region" aria-label="Approved script">
                    {approved.text}
                  </pre>
                </details>
              )}
            </>
          )}
        </>
      )}
    </Modal>
  );
}
