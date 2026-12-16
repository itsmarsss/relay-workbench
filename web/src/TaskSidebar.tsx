import { scopeNames, type Memory } from './memory';
import { TaskHandoff } from './TaskHandoff';
import { useState } from 'react';
import { useSession } from './Session';
import { Markdown } from './Markdown';
import { Modal } from './Modal';
import { ExecutionGraph, type FullTask } from './TaskExtras';
import { CopyButton, Icon, providerName } from './UI';
import { asObject, asText, type ObjectValue } from './task-data';
import { shortDate, stageNames } from './presentation';

const stages = ['triage', 'investigate', 'plan', 'implement', 'verify', 'review', 'publish'];
type Run = ObjectValue | null;
// A run that finished without doing its job is not "complete" to the person reading the list.
function runState(run: Run): { key: string; label: string } {
  const verdict = asText(asObject(run?.handoff)?.verdict),
    status = asText(run?.status);
  if (status === 'running') return { key: 'running', label: 'Running' };
  if (status === 'queued') return { key: 'pending', label: 'Queued' };
  if (status === 'failed' || run?.error) return { key: 'failed', label: 'Failed' };
  if (verdict === 'blocked' || status === 'blocked') return { key: 'failed', label: 'Blocked' };
  if (['changes_requested', 'repair_requested'].includes(verdict))
    return { key: 'failed', label: 'Changes requested' };
  if (['interrupted', 'paused'].includes(status)) return { key: 'paused', label: 'Paused' };
  if (status === 'complete') return { key: 'complete', label: 'Complete' };
  return { key: 'pending', label: 'Pending' };
}
const memoryEntries = (value: unknown): unknown[] =>
  Array.isArray(value)
    ? value
    : Array.isArray(asObject(value)?.entries)
      ? (asObject(value)!.entries as unknown[])
      : [];
function Fact({ label, value, copy }: { label: string; value: string; copy?: string }) {
  return (
    <div className={copy ? 'task-fact is-copyable' : 'task-fact'}>
      <dt>{label}</dt>
      <dd>
        <span title={copy || value}>{value}</span>
        {copy && <CopyButton text={copy} />}
      </dd>
    </div>
  );
}
function WorkspaceCard({ task }: { task: FullTask }) {
  const rows = (
    Array.isArray(task.repositories) && task.repositories.length > 1 ? task.repositories : [task]
  ).map(asObject);
  const imported = asText(asObject(task.migration)?.originalWorkspace);
  return (
    <section className="surface task-facts" aria-label="Workspace">
      <div className="section-heading">
        <h2>Workspace</h2>
      </div>
      {rows.map((row, index) => {
        const repository = asObject(row?.repository),
          strategy = asText(repository?.strategy),
          branch = asText(row?.branch) || asText(task.branch),
          directory = asText(row?.workspace) || asText(task.workspace) || imported,
          base = asText(row?.baseCommit) || asText(task.baseCommit);
        const needs = (Array.isArray(task.dependencies) ? task.dependencies : [])
          .map(asObject)
          .filter((edge) => edge?.repositoryId === repository?.id)
          .map((edge) =>
            asText(
              asObject(
                rows.find((other) => asObject(other?.repository)?.id === edge?.dependsOn)
                  ?.repository,
              )?.name,
            ),
          )
          .filter(Boolean);
        return (
          <dl key={asText(repository?.id) || index}>
            <Fact
              label="Repository"
              value={`${asText(repository?.name) || 'Unspecified'}${
                strategy
                  ? ` · ${strategy === 'attach' ? 'existing checkout' : strategy === 'managed' ? 'managed worktree' : 'isolated worktree'}`
                  : ''
              }`}
            />
            <Fact
              label="Branch"
              value={branch || 'Assigned when started'}
              copy={branch || undefined}
            />
            <Fact
              label={directory && directory === imported ? 'Original directory' : 'Directory'}
              value={directory || 'Created when started'}
              copy={directory || undefined}
            />
            {base && <Fact label="Base commit" value={base.slice(0, 10)} copy={base} />}
            {!!needs.length && <Fact label="Depends on" value={needs.join(', ')} />}
          </dl>
        );
      })}
    </section>
  );
}
export function TaskSidebar({ task }: { task: FullTask }) {
  const { projects } = useSession();
  const linked = (projects || []).flatMap((p) => {
    const row = p.tasks.find((t) => t.taskId === task.id);
    return !p.archived && row ? [{ project: p, assignee: row.assignee }] : [];
  });
  const [history, setHistory] = useState(false);
  const attempts = [
    ...(Array.isArray(task.attempts) ? task.attempts : []),
    ...(Array.isArray(task.deliveryRuns) ? task.deliveryRuns : []),
  ].map(asObject);
  const snapshots = memoryEntries(task.memorySnapshot);
  const memories = snapshots.length
    ? snapshots
    : memoryEntries(attempts.findLast((run) => run?.memorySnapshot)?.memorySnapshot);
  const failed = attempts.filter((run) => runState(run).key === 'failed'),
    debugging = attempts.filter((run) => run?.role === 'debug');
  const settled = ['completed', 'finished', 'awaiting_final'].includes(task.status);
  const approach = asObject(task.chosenApproach),
    execution = asObject(task.execution);
  return (
    <aside className="task-sidebar" aria-label="Task context">
      <TaskHandoff task={task} />
      {!!linked.length && (
        <section className="surface task-project-links">
          <div className="section-heading">
            <h2>Projects</h2>
          </div>
          {linked.map(({ project: p, assignee }) => (
            <div key={p.id}>
              <a href={'#projects?id=' + p.id}>{p.name}</a>
              <p>
                {[
                  assignee ? 'Assigned to ' + assignee : '',
                  p.owner ? 'Owner · ' + p.owner : '',
                  ...p.teams,
                ]
                  .filter(Boolean)
                  .join(' · ')}
              </p>
            </div>
          ))}
        </section>
      )}
      <section className="surface workflow-sidebar">
        <div className="section-heading">
          <h2>Workflow</h2>
          <button
            className="text-button"
            aria-label="Execution history"
            onClick={() => setHistory(true)}
          >
            History
          </button>
        </div>
        <ol>
          {(task.preset === 'investigate' ? stages.slice(0, 2) : stages).map((stage, index) => {
            // A pull request opened by hand, outside Relay's publish step.
            const linked =
              stage === 'publish' && !task.publication
                ? asObject(
                    (Array.isArray(task.repositories) && task.repositories.length > 1
                      ? asObject(task.repositories[0])
                      : task
                    )?.pullRequestLink,
                  )
                : null;
            const runs = attempts.filter((row) => row?.stage === stage && row?.role !== 'debug');
            const run = runs.at(-1),
              current = task.currentRun?.stage === stage && task.currentRun.status === 'running';
            const unused = stage === 'triage' && task.smartRouting !== true && !runs.length;
            const state = current
              ? {
                  key: 'running',
                  label: task.currentRun?.role === 'debug' ? 'Debugging' : 'Running',
                }
              : unused
                ? { key: 'skipped', label: 'Not used' }
                : stage === 'plan' && task.status === 'awaiting_plan' && run
                  ? { key: 'waiting', label: 'Awaiting approval' }
                  : stage === 'publish' && run?.status === 'complete'
                    ? { key: 'complete', label: 'Published' }
                    : linked?.url
                      ? {
                          key: 'complete',
                          label: linked.state === 'merged' ? 'Merged' : 'Published by hand',
                        }
                      : runState(run || null);
            const seconds = runs.reduce((total, row) => {
              const start = Date.parse(asText(row?.startedAt)),
                end = row?.status === 'running' ? Date.now() : Date.parse(asText(row?.finishedAt));
              return (
                total +
                (Number.isFinite(start) && Number.isFinite(end)
                  ? Math.max(0, (end - start) / 1000)
                  : 0)
              );
            }, 0);
            const duration =
              seconds >= 60
                ? `${Math.floor(seconds / 60)}m ${Math.floor(seconds % 60)}s`
                : seconds > 0
                  ? `${Math.floor(seconds)}s`
                  : '';
            return (
              <li key={stage} className={`workflow-step step-${state.key}`}>
                <span className="workflow-step-dot">
                  {state.key === 'complete' ? (
                    <Icon name="check" size={12} />
                  ) : state.key === 'failed' ? (
                    <Icon name="close" size={11} />
                  ) : unused ? (
                    <Icon name="minus" size={10} />
                  ) : current ? (
                    <span className="working-dot" />
                  ) : (
                    index + 1
                  )}
                </span>
                <button onClick={() => setHistory(true)}>
                  <span>
                    <strong>{stageNames[stage]}</strong>
                    <small>{state.label}</small>
                  </span>
                  {run?.harness ? (
                    <span className="workflow-step-agent">
                      <span>
                        {providerName(asText(run.harness))}
                        {duration && ` · ${duration}`}
                      </span>
                      {runs.length > 1 && <small>{runs.length} runs</small>}
                    </span>
                  ) : (
                    <span className="workflow-step-agent">
                      {unused
                        ? 'Configured routing'
                        : stage === 'verify'
                          ? 'Required checks'
                          : stage === 'publish'
                            ? linked?.url
                              ? `Outside Relay · #${asText(linked.number)}`
                              : 'After acceptance'
                            : 'Not started'}
                    </span>
                  )}
                </button>
              </li>
            );
          })}
        </ol>
        {(!!failed.length || !!debugging.length) && (
          <details className="run-health">
            <summary>
              <span>
                {[
                  failed.length && `${failed.length} failed`,
                  debugging.length &&
                    `${debugging.length} debug ${debugging.length === 1 ? 'run' : 'runs'}`,
                ]
                  .filter(Boolean)
                  .join(' · ')}
              </span>
              <small>
                {settled ? 'Recovered' : task.status === 'running' ? 'Recovering' : 'Needs you'}
              </small>
            </summary>
            <ul>
              {failed.slice(-3).map((run, index) => (
                <li key={asText(run?.id) || index}>
                  <strong>
                    {run?.role === 'debug' ? 'Debugger' : stageNames[asText(run?.stage)] || 'Run'}
                  </strong>
                  <span>
                    {asText(asObject(run?.handoff)?.summary, 400) ||
                      asText(run?.error, 400) ||
                      'No summary recorded.'}
                  </span>
                </li>
              ))}
            </ul>
          </details>
        )}
        <button className="text-button diagnostic-history" onClick={() => setHistory(true)}>
          Execution graph and checkpoints
          <Icon name="arrow" size={14} />
        </button>
      </section>
      {/* A simulated task never gets a workspace, so there is nothing to show. */}
      {!task.demo && <WorkspaceCard task={task} />}
      {asText(approach?.title) && (
        <section className="surface approved-approach" aria-label="Approved approach">
          <div className="section-heading">
            <h2>Approved approach</h2>
          </div>
          <strong>{asText(approach?.title)}</strong>
          {asText(approach?.description) && (
            <details>
              <summary>Description and tradeoffs</summary>
              <Markdown text={asText(approach?.description)} />
              {asText(approach?.tradeoffs) && <Markdown text={asText(approach?.tradeoffs)} />}
            </details>
          )}
        </section>
      )}
      <section className="surface task-memory-summary">
        <div className="section-heading">
          <h2>Memory</h2>
          <a href={'#memory?task=' + task.id + '&add=1'}>
            <Icon name="plus" size={14} /> Add memory
          </a>
        </div>
        {memories.length ? (
          <details>
            <summary>{memories.length} in latest run</summary>
            <ul>
              {memories.map((entry, index) => (
                <li key={index}>
                  {asText(asObject(entry)?.title) || 'Untitled memory'}{' '}
                  <small>{scopeNames[asText(asObject(entry)?.scope) as Memory['scope']]}</small>
                </li>
              ))}
            </ul>
          </details>
        ) : (
          <p>
            {attempts.length
              ? 'No memories recorded for the latest run.'
              : 'Preview the context agents will receive.'}
          </p>
        )}
        {typeof task.omittedMemories === 'number' && task.omittedMemories > 0 && (
          <p>{task.omittedMemories} more exceeded the context limit.</p>
        )}
        <a href={'#memory?task=' + task.id}>
          Preview next stage <Icon name="arrow" size={14} />
        </a>
      </section>
      <section className="surface task-facts" aria-label="Task details">
        <div className="section-heading">
          <h2>Details</h2>
        </div>
        <dl>
          {shortDate(asText(task.createdAt)) && (
            <Fact label="Created" value={shortDate(asText(task.createdAt))} />
          )}
          {asText(task.preset) && (
            <Fact
              label="Workflow"
              value={
                (
                  {
                    bugfix: 'Bug fix',
                    small: 'Small change',
                    investigate: 'Investigate only',
                    'cross-repo': 'Cross-repo feature',
                  } as Record<string, string>
                )[asText(task.preset)] || asText(task.preset)
              }
            />
          )}
          <Fact label="Task ID" value={task.id.slice(0, 8)} copy={task.id} />
          {execution && (
            <Fact
              label="Limits"
              value={[
                execution.timeoutMinutes != null &&
                  `${Number(execution.timeoutMinutes)} min per stage`,
                execution.maxRepairRounds != null &&
                  `${Number(execution.maxRepairRounds)} repair rounds`,
                execution.maxRecoveryAttempts != null &&
                  `${Number(execution.maxRecoveryAttempts)} recovery attempts`,
              ]
                .filter(Boolean)
                .join(' · ')}
            />
          )}
        </dl>
      </section>
      {history && (
        <Modal
          title="Execution history"
          variant="drawer"
          className="execution-map-modal"
          onClose={() => setHistory(false)}
        >
          <ExecutionGraph task={task} />
        </Modal>
      )}
    </aside>
  );
}
