import { MarkdownEditor } from './MarkdownEditor';
import { useEffect, useRef, useState } from 'react';
import { motion } from 'motion/react';
import { Markdown } from './Markdown';
import { useImageUpload } from './ImageUpload';
import { Modal } from './Modal';
import { Icon, Select, ProviderName } from './UI';
import { ModelSelect, EffortSelect } from './WorkspacePages';
import { AgentSettings, agentOptions } from './AgentSettings';
import { Notice, useMutation, useSession, request } from './Session';
import { asObject, asText, externalURL, pendingDirections } from './task-data';
import type { Task } from './types';
import { ago, stageNames } from './presentation';
export type FullTask = Task & Record<string, unknown>;
export function TaskMenu({
  task,
  onDeleted,
  onDeck,
}: {
  task: Task;
  onDeleted?: () => void;
  onDeck?: () => void;
}) {
  const mutation = useMutation(),
    { bootstrap } = useSession();
  const [confirm, setConfirm] = useState(false),
    [editing, setEditing] = useState<FullTask | null>(null),
    [loadError, setLoadError] = useState(''),
    [open, setOpen] = useState(false),
    [fromStart, setFromStart] = useState(false);
  const root = useRef<HTMLDivElement>(null),
    trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => {
      if (event.target instanceof Node && !root.current?.contains(event.target)) setOpen(false);
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      setOpen(false);
      trigger.current?.focus();
    };
    document.addEventListener('pointerdown', outside);
    document.addEventListener('keydown', escape);
    root.current
      ?.querySelector<HTMLButtonElement>('.task-more-menu button:not(:disabled)')
      ?.focus();
    return () => {
      document.removeEventListener('pointerdown', outside);
      document.removeEventListener('keydown', escape);
    };
  }, [open]);
  async function edit() {
    try {
      const value = await request<FullTask>(`/api/tasks/${task.id}`);
      setEditing(value);
      setLoadError('');
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : 'Could not load task');
    }
  }
  async function remove() {
    try {
      const value = await request<FullTask>(`/api/tasks/${task.id}`);
      await mutation.run(`/api/tasks/${task.id}`, { taskRevision: value.taskRevision }, 'DELETE');
      setConfirm(false);
      onDeleted?.();
    } catch {}
  }
  return (
    <>
      {loadError && <Notice>{loadError}</Notice>}
      {/* Kept mounted while hidden so an item's own dialog survives the menu closing. */}
      <div className="task-more" ref={root}>
        <button
          ref={trigger}
          className="icon-button"
          aria-label="More task actions"
          aria-expanded={open}
          onClick={(event) => {
            // The menu hangs from the button's right edge unless that would push it off screen,
            // as when the actions wrap and the button lands on the left.
            setFromStart(event.currentTarget.getBoundingClientRect().right < 232);
            setOpen((value) => !value);
          }}
        >
          <Icon name="more" />
        </button>
        <div
          className="task-more-menu surface"
          data-align={fromStart ? 'start' : undefined}
          role="group"
          aria-label="More task actions"
          hidden={!open}
          onClick={(event) => {
            if ((event.target as Element).closest('button')) setOpen(false);
          }}
        >
          <button
            onClick={() => void edit()}
            disabled={!bootstrap || asObject((task as FullTask).migration)?.readOnly === true}
          >
            <Icon name="edit" size={15} />
            Edit task
          </button>
          {onDeck && (
            <button onClick={onDeck}>
              <Icon name="grid" size={15} />
              Open in task deck
            </button>
          )}
          <WorkspaceCleanup task={task as FullTask} />
          <hr />
          <button className="danger" onClick={() => setConfirm(true)}>
            <Icon name="trash" size={15} />
            Delete task
          </button>
        </div>
      </div>
      {editing && <TaskEditor task={editing} onClose={() => setEditing(null)} />}{' '}
      {confirm && (
        <Modal
          title="Delete task?"
          onClose={() => setConfirm(false)}
          onSubmit={(e) => {
            e.preventDefault();
            void remove();
          }}
          footer={
            <>
              <button type="button" onClick={() => setConfirm(false)}>
                Cancel
              </button>
              <button className="danger" disabled={mutation.busy}>
                Delete task
              </button>
            </>
          }
        >
          <p>Delete “{task.title}” and its activity? Workspace files are retained.</p>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </>
  );
}
function TaskEditor({ task, onClose }: { task: FullTask; onClose: () => void }) {
  const [title, setTitle] = useState(task.title),
    [description, setDescription] = useState(asText(task.description, 50000)),
    [ticket, setTicket] = useState(asText(task.ticket, 2000)),
    [agents, setAgents] = useState(() => agentOptions(task));
  const { bootstrap } = useSession();
  const entries = (
    Array.isArray(task.repositories) && task.repositories.length > 1 ? task.repositories : [task]
  ).map(asObject);
  const scopeFixed =
    !!task.workspaceRoot ||
    !!task.workspaceDraft ||
    entries.some((entry) => !!entry?.workspaceRoot || !!entry?.workspaceDraft);
  const [repositoryIds, setRepositoryIds] = useState(() =>
      entries.map((entry) => asText(asObject(entry?.repository)?.id)).filter(Boolean),
    ),
    [preset, setPreset] = useState(asText(task.preset) || 'bugfix'),
    [smartRouting, setSmartRouting] = useState(task.smartRouting === true),
    [dependencies, setDependencies] = useState(() =>
      (Array.isArray(task.dependencies) ? task.dependencies : [])
        .map(asObject)
        .filter((edge): edge is Record<string, unknown> => !!edge),
    );
  const mutation = useMutation();
  const uploads = useImageUpload((text) => setDescription((value) => value + text));
  const [parseError, setParseError] = useState('');
  return (
    <Modal
      title="Edit task"
      variant="drawer"
      onClose={() => {
        if (!mutation.busy) onClose();
      }}
      onSubmit={(e) => {
        e.preventDefault();
        if (uploads.busy) return;
        try {
          const body = {
            taskRevision: task.taskRevision,
            title,
            description,
            ticket,
            ...agents,
            smartRouting,
            // An investigation with a workspace can still be turned into a full task.
            ...(scopeFixed && task.preset === 'investigate' && preset !== 'investigate'
              ? { preset }
              : {}),
            ...(!scopeFixed
              ? {
                  preset,
                  dependencies: dependencies.filter(
                    (edge) =>
                      repositoryIds.includes(asText(edge.repositoryId)) &&
                      repositoryIds.includes(asText(edge.dependsOn)),
                  ),
                  ...(task.demo === true ? {} : { repositoryIds, repositoryId: repositoryIds[0] }),
                }
              : {}),
          };
          void mutation
            .run(`/api/tasks/${task.id}`, body, 'PATCH')
            .then(onClose)
            .catch(() => {});
        } catch {
          setParseError('Could not save the task settings.');
        }
      }}
      footer={
        <>
          <button type="button" onClick={onClose}>
            Cancel
          </button>
          <button className="primary" disabled={mutation.busy || uploads.busy}>
            Save changes
          </button>
        </>
      }
    >
      {(mutation.error || parseError) && <Notice>{mutation.error || parseError}</Notice>}
      <label className="field">
        Title
        <input required value={title} maxLength={240} onChange={(e) => setTitle(e.target.value)} />
      </label>
      <label className="field">
        Issue reference
        <input value={ticket} maxLength={2000} onChange={(e) => setTicket(e.target.value)} />
      </label>
      <MarkdownEditor value={description} onChange={setDescription} uploads={uploads} />
      {scopeFixed && task.preset === 'investigate' && (
        <label className="field">
          Workflow
          <Select
            label="Workflow preset"
            value={preset}
            onChange={setPreset}
            options={[
              { value: 'investigate', label: 'Investigate only' },
              { value: 'bugfix', label: 'Bug fix', detail: 'Continue to solution design' },
              { value: 'small', label: 'Small change', detail: 'Continue to solution design' },
              {
                value: 'cross-repo',
                label: 'Cross-repo feature',
                detail: 'Continue to solution design',
              },
            ]}
          />
          <small className="form-note">
            Choosing another workflow keeps the findings and lets the task carry on past
            investigation. This cannot be undone.
          </small>
        </label>
      )}
      {!scopeFixed && (
        <>
          <label className="field">
            Workflow
            <Select
              label="Workflow preset"
              value={preset}
              onChange={setPreset}
              options={[
                { value: 'bugfix', label: 'Bug fix' },
                { value: 'small', label: 'Small change' },
                { value: 'investigate', label: 'Investigate only' },
                { value: 'cross-repo', label: 'Cross-repo feature' },
              ]}
            />
          </label>
          {task.demo !== true && bootstrap && (
            <fieldset>
              <legend>Repositories</legend>
              {bootstrap.config.repositories.map((repo) => (
                <label className="check-row" key={repo.id}>
                  <input
                    type="checkbox"
                    checked={repositoryIds.includes(repo.id)}
                    onChange={(event) =>
                      setRepositoryIds((current) =>
                        event.target.checked
                          ? [...current, repo.id]
                          : current.filter((id) => id !== repo.id),
                      )
                    }
                  />
                  {repo.name}
                </label>
              ))}
            </fieldset>
          )}
        </>
      )}
      {!scopeFixed && repositoryIds.length > 1 && (
        <details>
          <summary>Repository prerequisites</summary>
          <p className="form-note">
            Choose which repositories must be implemented and published first. Cycles are rejected
            when saving.
          </p>
          {repositoryIds.map((id) => (
            <fieldset key={id}>
              <legend>
                {bootstrap?.config.repositories.find((repo) => repo.id === id)?.name || id} depends
                on
              </legend>
              {repositoryIds
                .filter((other) => other !== id)
                .map((other) => (
                  <label className="check-row" key={other}>
                    <input
                      type="checkbox"
                      checked={dependencies.some(
                        (edge) => edge.repositoryId === id && edge.dependsOn === other,
                      )}
                      onChange={(event) =>
                        setDependencies((current) =>
                          event.target.checked
                            ? [...current, { repositoryId: id, dependsOn: other }]
                            : current.filter(
                                (edge) => edge.repositoryId !== id || edge.dependsOn !== other,
                              ),
                        )
                      }
                    />
                    {bootstrap?.config.repositories.find((repo) => repo.id === other)?.name ||
                      other}
                  </label>
                ))}
            </fieldset>
          ))}
        </details>
      )}
      <label className="check-row">
        <input
          type="checkbox"
          checked={smartRouting}
          onChange={(event) => setSmartRouting(event.target.checked)}
        />
        Let a routing agent choose specialists
      </label>
      {scopeFixed && (
        <p className="form-note">
          Repository scope is fixed after workspace preparation. Changing requirements returns the
          workflow to planning for a new approval.
        </p>
      )}
      <details>
        <summary>Agent and execution overrides</summary>
        {bootstrap && (
          <AgentSettings config={bootstrap.config} value={agents} onChange={setAgents} />
        )}
      </details>
    </Modal>
  );
}
export function ContinueWork({ task }: { task: FullTask }) {
  const { bootstrap } = useSession(),
    mutation = useMutation();
  const [open, setOpen] = useState(false),
    [message, setMessage] = useState(''),
    [provider, setProvider] = useState(asText(asObject(task.routing)?.implement) || 'codex'),
    [model, setModel] = useState(''),
    [effort, setEffort] = useState('');
  const active = ['queued', 'running', 'manual'].includes(task.status);

  const followupBusy =
    Array.isArray(task.deliveryRuns) &&
    task.deliveryRuns.some((item) => {
      const run = asObject(item);
      return run?.stage === 'followup' && ['queued', 'running'].includes(String(run.status));
    });
  const uploads = useImageUpload((text) => setMessage((value) => value + text));
  // Direction already sent and still waiting, with when it reaches an agent.
  const pending = active ? pendingDirections(task) : [];
  const run = task.currentRun?.status === 'running' ? task.currentRun : null;
  const runStage = run ? stageNames[run.stage || ''] || 'this stage' : '';
  // Restarting the running stage hands it the queued direction now. Verification takes no
  // direction, so there is nothing to gain by restarting it.
  const canRestart =
    task.status === 'running' &&
    !!run &&
    run.stage !== 'verify' &&
    pending.some((item) => item.state === 'queued');
  const [confirmRestart, setConfirmRestart] = useState(false);
  async function restartWithDirection() {
    setConfirmRestart(false);
    await mutation.run(`/api/tasks/${task.id}/pause`, {});
    await mutation.run(`/api/tasks/${task.id}/resume`, {});
  }
  if (asObject(task.workspaceCleanup)?.status === 'removed')
    return (
      <section className="surface">
        <h2>Workspace removed</h2>
        <p>Continue from a saved checkpoint to reopen this work in a new workspace.</p>
      </section>
    );
  return (
    <section className="surface continuation">
      <div className="section-heading">
        <div>
          <h2>Continue work</h2>
          <p className="muted">Give the next agent direction.</p>
        </div>
        <button className="disclosure-button" onClick={() => setOpen(!open)} aria-expanded={open}>
          {open ? 'Hide' : 'Give direction'}
          <Icon name="chevron" size={14} />
        </button>
      </div>
      {pending.length > 0 && (
        <div className="direction-queue" aria-label="Direction waiting for an agent">
          <ul>
            {pending.map((item) => (
              <li key={item.id} data-state={item.state}>
                <p>{item.text}</p>
                <small>
                  {item.state === 'delivering'
                    ? `With the running ${runStage} agent`
                    : run
                      ? `Queued · will be delivered when ${runStage} hands off`
                      : 'Queued · will be delivered at the next agent turn'}
                </small>
              </li>
            ))}
          </ul>
          {canRestart &&
            (confirmRestart ? (
              <div className="inline">
                <span className="muted">
                  Stops the running {runStage} agent; its unfinished turn is discarded.
                </span>
                <button type="button" onClick={() => setConfirmRestart(false)}>
                  Keep it running
                </button>
                <button
                  type="button"
                  className="primary"
                  disabled={mutation.busy}
                  onClick={() => void restartWithDirection().catch(() => {})}
                >
                  {mutation.busy ? 'Restarting…' : 'Interrupt and restart'}
                </button>
              </div>
            ) : (
              <button
                type="button"
                disabled={mutation.busy}
                onClick={() => setConfirmRestart(true)}
              >
                Interrupt and restart {runStage} with this direction
              </button>
            ))}
          {!open && mutation.error && <Notice>{mutation.error}</Notice>}
        </div>
      )}
      {open && (
        <motion.div initial={{ opacity: 0, height: 0 }} animate={{ opacity: 1, height: 'auto' }}>
          <form
            {...uploads.zone}
            className="direction-composer"
            onSubmit={(e) => {
              e.preventDefault();
              if (uploads.busy) return;
              void mutation
                .run(
                  `/api/tasks/${task.id}/${active ? 'message' : task.status === 'completed' ? 'followup' : 'request-changes'}`,
                  {
                    taskRevision: task.taskRevision,
                    message,
                    ...(active ? {} : { provider, model, effort }),
                  },
                )
                .then(() => setMessage(''))
                .catch(() => {});
            }}
          >
            <textarea
              aria-label="Agent direction"
              onPaste={uploads.onPaste}
              placeholder={
                active
                  ? 'Direction for the next turn…'
                  : task.status === 'completed'
                    ? 'Ask a question, request an edit, or update the PR…'
                    : 'What should the agent change?'
              }
              value={message}
              onChange={(e) => setMessage(e.target.value)}
              rows={2}
              required
              maxLength={20000}
            />
            {!active && (
              <div className="agent-composer-options">
                <div className="segmented">
                  {['codex', 'claude', 'pi'].map((id) => (
                    <button
                      type="button"
                      key={id}
                      aria-pressed={provider === id}
                      disabled={
                        asObject(asObject(bootstrap?.config.harnesses)?.[id])?.enabled === false
                      }
                      onClick={() => {
                        setProvider(id);
                        setModel('');
                        setEffort('');
                      }}
                    >
                      <ProviderName provider={id} size={22} />
                    </button>
                  ))}
                </div>
                <ModelSelect provider={provider} value={model} onChange={setModel} />
                <EffortSelect provider={provider} value={effort} onChange={setEffort} />
              </div>
            )}
            {uploads.control}
            {mutation.error && <Notice>{mutation.error}</Notice>}
            <div className="composer-footer">
              <small>
                {active
                  ? run
                    ? `The running ${runStage} agent won't see it; it is delivered when that stage hands off.`
                    : 'Delivered at the next agent turn.'
                  : task.status === 'completed'
                    ? 'A working agent uses the retained workspace. Source changes return through checks and review.'
                    : 'Uses the approved approach, then verifies and reviews the changes.'}
              </small>
              <button
                className="primary"
                disabled={mutation.busy || followupBusy || uploads.busy || !message.trim()}
              >
                {followupBusy
                  ? 'Agent working…'
                  : mutation.busy
                    ? 'Sending…'
                    : active
                      ? 'Send direction'
                      : 'Run agent'}
              </button>
            </div>
          </form>
        </motion.div>
      )}
    </section>
  );
}
function entries(task: FullTask): Record<string, unknown>[] {
  return Array.isArray(task.repositories) && task.repositories.length > 1
    ? task.repositories.map(asObject).filter((x): x is Record<string, unknown> => !!x)
    : [task];
}
export function PublicationPanel({ task }: { task: FullTask }) {
  const mutation = useMutation();
  const rows = entries(task);
  if (task.demo === true) return null;
  if (
    task.status !== 'completed' &&
    !rows.some((row) => row.publication || row.delivery || asObject(row.pullRequestLink)?.url)
  )
    return null;
  return (
    <section className="surface publication-panel">
      <div className="section-heading">
        <h2>Pull requests</h2>
        <span className="muted">
          {rows.length} {rows.length === 1 ? 'repository' : 'repositories'}
        </span>
      </div>
      {rows.map((row) => {
        const repo = asObject(row.repository),
          // A pull request opened by hand is watched the same way, read-only.
          linked =
            !row.publication && asObject(row.pullRequestLink)?.url
              ? asObject(row.pullRequestLink)
              : null,
          publication = asObject(row.publication) || linked,
          delivery = asObject(row.delivery),
          monitor = asObject(row.publicationMonitor),
          update = asObject(row.branchUpdate),
          updating = update?.status === 'running',
          taskActive = ['running', 'queued', 'manual'].includes(task.status),
          feedback = Array.isArray(row.feedback) ? row.feedback : [];
        const url = externalURL(publication?.url);
        const busy =
          asObject(task.migration)?.readOnly === true ||
          delivery?.status === 'running' ||
          delivery?.status === 'queued' ||
          monitor?.status === 'running' ||
          updating;
        function act(operation: string, extra: Record<string, unknown> = {}) {
          void mutation
            .run(`/api/tasks/${task.id}/${operation}`, {
              taskRevision: task.taskRevision,
              repositoryId: repo?.id,
              ...extra,
            })
            .catch(() => {});
        }
        return (
          <article className="pr-row" key={asText(repo?.id)}>
            <div className="section-heading pr-row-heading">
              <div>
                <strong>{asText(repo?.name) || 'Repository'}</strong>
                {url ? (
                  <a href={url} target="_blank" rel="noopener noreferrer">
                    {asText(publication?.title) || `Pull request ${asText(publication?.number)}`} ↗
                  </a>
                ) : (
                  <p className="muted">
                    {asText(delivery?.summary) || 'Ready to publish accepted changes.'}
                  </p>
                )}
              </div>
              <div className="inline pr-row-actions">
                {publication && (
                  <span className={`task-status pr-state pr-state-${asText(publication.state)}`}>
                    {asText(publication.state) || 'unknown'}
                  </span>
                )}
                {task.status === 'completed' && !publication && (
                  <button
                    className="primary"
                    disabled={mutation.busy || busy}
                    onClick={() => act('publish')}
                  >
                    {busy ? 'Publishing…' : 'Publish draft PR'}
                  </button>
                )}
                {publication && !!row.workspaceRoot && (
                  <button
                    // A pull request check in progress does not block this: Relay stops it.
                    disabled={
                      mutation.busy ||
                      (busy && monitor?.status !== 'running') ||
                      taskActive ||
                      update?.status === 'review'
                    }
                    title={
                      taskActive
                        ? 'Pause the task to update its branch'
                        : 'Merge the latest main into this branch and push it'
                    }
                    onClick={() => act('update-branch', { action: 'start' })}
                  >
                    {updating ? 'Updating…' : 'Update branch'}
                  </button>
                )}
                {publication && (
                  <button disabled={mutation.busy || busy} onClick={() => act('monitor')}>
                    {monitor?.status === 'running' ? 'Refreshing…' : 'Refresh'}
                  </button>
                )}
              </div>
            </div>
            {update && update.status !== 'discarded' && (
              <BranchUpdate
                update={update}
                busy={mutation.busy || busy}
                act={(action) => act('update-branch', { action })}
              />
            )}
            {publication && (
              <div className="pr-status">
                {asText(publication.checks) && (
                  <span>
                    Checks <strong>{asText(publication.checks)}</strong>
                  </span>
                )}
                {asText(publication.review) && (
                  <span>
                    Review <strong>{asText(publication.review)}</strong>
                  </span>
                )}
                <span>{publication.draft === true ? 'Draft' : 'Ready for review'}</span>
                {linked && <span className="muted">Opened outside Relay</span>}
                {linked && (
                  <span className="muted">
                    {asText(linked.checkedAt)
                      ? `Checked ${ago(asText(linked.checkedAt)).toLowerCase()}`
                      : 'Not checked yet'}
                  </span>
                )}
                {!linked && monitor?.status === 'complete' && asText(monitor.finishedAt) && (
                  <span className="muted">
                    Checked {ago(asText(monitor.finishedAt)).toLowerCase()}
                  </span>
                )}
              </div>
            )}
            {publication && monitor?.status === 'blocked' && (
              <Notice>
                Couldn't refresh this pull request: {asText(monitor.summary)}. What's shown is from
                the last check that worked.
              </Notice>
            )}
            {delivery?.status === 'blocked' && <Notice>{asText(delivery.summary)}</Notice>}
            {publication && (
              <details>
                <summary>
                  Feedback &amp; automation {feedback.length > 0 && `(${feedback.length})`}
                </summary>
                <label className="check-row">
                  <input
                    type="checkbox"
                    checked={monitor?.enabled === true}
                    disabled={mutation.busy || busy}
                    onChange={(e) => act('publication', { enabled: e.target.checked })}
                  />
                  Monitor PR status
                </label>
                {/* Acting on feedback needs the monitoring that finds it. */}
                <label className="check-row is-dependent">
                  <input
                    type="checkbox"
                    checked={asObject(row.feedbackAutomation)?.enabled === true}
                    disabled={mutation.busy || busy || !!linked || monitor?.enabled !== true}
                    onChange={(e) => act('feedback', { enabled: e.target.checked })}
                  />
                  Let agents address actionable feedback
                </label>
                {linked && (
                  <p className="form-note">
                    This pull request was opened outside Relay, so monitoring only reads it. Agents
                    act on feedback only for pull requests Relay published.
                  </p>
                )}
                {feedback.map((item, i) => {
                  const f = asObject(item);
                  return (
                    <article className="feedback-item" key={i}>
                      <strong>{asText(f?.summary)}</strong>
                      <Markdown text={asText(f?.details)} />
                    </article>
                  );
                })}
                {feedback.length === 0 && <p className="muted">No actionable feedback observed.</p>}
              </details>
            )}
          </article>
        );
      })}
      {mutation.error && <Notice>{mutation.error}</Notice>}
    </section>
  );
}
export { ExecutionGraph } from './ExecutionGraph';

// What the last Update branch did, and what it needs: a conflict resolution waits for a person
// to push it; a half-finished merge can be dropped.
function BranchUpdate({
  update,
  busy,
  act,
}: {
  update: Record<string, unknown>;
  busy: boolean;
  act: (action: 'push' | 'discard') => void;
}) {
  const status = asText(update.status),
    conflicts = Array.isArray(update.conflicts) ? update.conflicts.map(asText) : [],
    handoff = asObject(update.handoff),
    stale = status === 'complete' && Date.now() - Date.parse(asText(update.finishedAt)) > 86400000;
  if (stale) return null;
  const tone =
    status === 'failed' || status === 'interrupted'
      ? 'error'
      : status === 'review'
        ? 'warning'
        : '';
  return (
    <div className={`branch-update ${tone}`} role="status">
      <p>
        <strong>
          {status === 'running'
            ? 'Updating branch'
            : status === 'review'
              ? 'Resolution ready to push'
              : status === 'complete'
                ? 'Branch updated'
                : 'Branch update stopped'}
        </strong>{' '}
        {asText(update.summary)}
      </p>
      {conflicts.length > 0 && (
        <p className="muted">
          Conflicts in {conflicts.slice(0, 6).join(', ')}
          {conflicts.length > 6 && ` and ${conflicts.length - 6} more`}
        </p>
      )}
      {handoff && status !== 'running' && asText(handoff.details) && (
        <details>
          <summary>How the conflicts were resolved</summary>
          <Markdown text={asText(handoff.details)} />
        </details>
      )}
      {(status === 'review' ||
        ((status === 'failed' || status === 'interrupted') && !!update.from)) && (
        <div className="inline">
          {status === 'review' && (
            <button className="primary" disabled={busy} onClick={() => act('push')}>
              Push update
            </button>
          )}
          <button disabled={busy} onClick={() => act('discard')}>
            {status === 'review' ? 'Discard' : 'Discard merge'}
          </button>
        </div>
      )}
    </div>
  );
}

function WorkspaceCleanup({ task }: { task: FullTask }) {
  const mutation = useMutation();
  const [open, setOpen] = useState(false),
    [includeIgnored, setIncludeIgnored] = useState(false);
  if (
    task.status !== 'completed' ||
    !task.workspaceRoot ||
    asObject(task.migration)?.readOnly === true
  )
    return null;
  return (
    <>
      <button onClick={() => setOpen(true)}>
        <Icon name="storage" size={15} />
        Clean up workspace
      </button>
      {open && (
        <Modal
          title="Remove published worktrees?"
          onClose={() => {
            if (!mutation.busy) setOpen(false);
          }}
          onSubmit={(event) => {
            event.preventDefault();
            void mutation
              .run(`/api/tasks/${task.id}/cleanup`, {
                taskRevision: task.taskRevision,
                includeIgnored,
              })
              .then(() => setOpen(false))
              .catch(() => {});
          }}
          footer={
            <>
              <button type="button" disabled={mutation.busy} onClick={() => setOpen(false)}>
                Cancel
              </button>
              <button className="danger" disabled={mutation.busy}>
                Remove clean worktrees
              </button>
            </>
          }
        >
          <p>
            Removes this instance’s clean worktrees after every repository is published. Branches,
            pull requests and checkpoints stay available. Continue from a checkpoint to work again.
          </p>
          <label className="check-row">
            <input
              type="checkbox"
              checked={includeIgnored}
              onChange={(event) => setIncludeIgnored(event.target.checked)}
            />
            Also remove ignored files, including generated builds and dependencies
          </label>
          <p className="muted">
            Local changes block cleanup. Attached and externally managed checkouts are excluded.
          </p>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </>
  );
}
