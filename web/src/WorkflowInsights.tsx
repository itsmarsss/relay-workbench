import { useEffect, useState } from 'react';
import { Markdown } from './Markdown';
import { Select, ProviderName } from './UI';
import { Notice, useResource } from './Session';
import { runState } from './run-state';
import { asObject, asText, currentWaiver, externalURL } from './task-data';
import type { FullTask } from './TaskExtras';
import { ago, stageNames } from './presentation';
import type { RelayConfig, TaskView } from './types';
function duration(ms: number) {
  const seconds = Math.max(0, Math.floor(ms / 1000));
  return seconds >= 3600
    ? `${Math.floor(seconds / 3600)}h ${Math.floor((seconds % 3600) / 60)}m`
    : seconds >= 60
      ? `${Math.floor(seconds / 60)}m ${seconds % 60}s`
      : `${seconds}s`;
}
export function WorkflowStatus({ task }: { task: FullTask }) {
  const [now, setNow] = useState(Date.now);
  const run = task.currentRun,
    evidence = asObject(task.health),
    active =
      run?.status === 'running' &&
      (run.auxiliary === true || task.status === 'running' || task.status === 'queued'),
    health = (active ? evidence?.attemptId === run?.id : evidence?.state === task.status)
      ? evidence
      : null;
  useEffect(() => {
    if (!active) return;
    const interval = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(interval);
  }, [active, run?.id]);
  if (!active && !health?.summary) return null;
  const started = Date.parse(asText(asObject(run)?.startedAt)),
    last = Date.parse(asText(health?.lastAt));
  return (
    <div className={`workflow-status ${health?.quiet ? 'is-quiet' : ''}`} role="status">
      {active && <span className="workflow-live" aria-hidden="true" />}
      <div className="workflow-who">
        <strong>
          {active
            ? run?.role === 'debug'
              ? 'Debugger'
              : stageNames[asText(run?.stage)] || asText(run?.stage).replaceAll('_', ' ')
            : asText(health?.summary)}
        </strong>
        {active && (
          <span>
            <ProviderName provider={run?.harness || ''} size={18} />
            <span className="workflow-model">
              {run?.actualModel || run?.model || 'Default model'}
            </span>
          </span>
        )}
      </div>
      {active && (
        <>
          <p className="workflow-now" title={asText(health?.summary)}>
            {asText(health?.summary) || 'Waiting for first output'}
          </p>
          <span className="workflow-clock">
            {Number.isFinite(started) && <strong>{duration(now - started)}</strong>}
            {Number.isFinite(last) && (
              <small>{now - last < 60000 ? 'active' : `quiet ${duration(now - last)}`}</small>
            )}
          </span>
        </>
      )}
    </div>
  );
}
// summarized: the brief above already shows this run's summary, so only its evidence is left to add.
export function TaskResult({
  task,
  onTab,
  summarized,
}: {
  task: FullTask;
  onTab?: (tab: TaskView) => void;
  summarized?: boolean;
}) {
  const attempts = (Array.isArray(task.attempts) ? task.attempts : []).map(asObject);
  const latest = attempts.findLast((run) => run?.handoff);
  const handoff = asObject(latest?.handoff);
  const entries = (
    Array.isArray(task.repositories) && task.repositories.length > 1 ? task.repositories : [task]
  ).map(asObject);
  const findStage = (stage: string) =>
    attempts.findLast((run) => run?.stage === stage && run.role !== 'debug');
  const verify = findStage('verify'),
    review = findStage('review'),
    report = asObject(verify?.handoff);
  const listed = [report?.checks, asObject(report?.verification)?.checks].find(Array.isArray);
  const checks = (Array.isArray(listed) ? listed : []).map(asObject),
    failing = checks.filter((check) => check?.code !== 0).length;
  const delivered = ['awaiting_final', 'completed', 'finished'].includes(task.status);
  const risks = Array.isArray(handoff?.risks) ? handoff.risks : [];
  // A gate is only met when the fingerprint of the current files was recorded for it. An Update
  // branch changes the files afterwards without running either again; say so until they do.
  const updatedAt = Date.parse(asText(asObject(task.updatedSinceVerification)?.at));
  const sinceUpdate = (run: Record<string, unknown> | null | undefined) =>
    Number.isFinite(updatedAt) &&
    !(Date.parse(asText(run?.finishedAt) || asText(run?.startedAt)) > updatedAt);
  const waiver = currentWaiver(task);
  // A run that finished by asking for changes did not verify or approve anything.
  const gates: [string, boolean, string, boolean][] = [
    [
      'Verified',
      !!task.verifiedFingerprint,
      verify ? runState(verify).label : '',
      sinceUpdate(verify),
    ],
    [
      'Reviewed',
      !!task.reviewedFingerprint,
      review ? runState(review).label : '',
      sinceUpdate(review),
    ],
  ];
  return (
    <>
      {handoff && (
        <section className="surface result-brief">
          <div className="section-heading">
            <h2>{summarized ? 'Evidence' : delivered ? 'Result' : 'Latest result'}</h2>
            <span className="muted">
              {latest?.role === 'debug'
                ? 'Debugger'
                : stageNames[asText(latest?.stage)] || asText(latest?.stage)}
              {asText(latest?.finishedAt) && ` · ${ago(asText(latest?.finishedAt)).toLowerCase()}`}
            </span>
          </div>
          {!summarized && <Markdown text={asText(handoff.summary)} />}
          {(!!verify || !!review || delivered) && (
            <div className="result-evidence">
              {gates.map(([label, met, status, stale]) =>
                // A waived check did not pass: say what a person decided instead of "Verified".
                label === 'Verified' && met && waiver && !stale ? (
                  <span key={label} className="gate is-waived" title={waiver.note || undefined}>
                    {waiver.type === 'verification_waiver'
                      ? `Waived as environmental${waiver.note ? `: ${waiver.note.length > 160 ? waiver.note.slice(0, 159) + '…' : waiver.note}` : ''}`
                      : 'Verified with an accepted equivalent check'}
                  </span>
                ) : (
                  <span
                    key={label}
                    className={met && !stale ? 'gate is-met' : stale ? 'gate is-stale' : 'gate'}
                    title={
                      stale
                        ? 'Update branch merged new commits after this ran; the pull request’s CI checks the merge'
                        : undefined
                    }
                  >
                    {met && stale
                      ? `${label} · not re-run since update`
                      : met
                        ? `${label} · current files`
                        : status === 'Complete'
                          ? `${label} earlier · re-run needed`
                          : `${label} · ${status.toLowerCase() || 'not yet'}`}
                  </span>
                ),
              )}
              {!!checks.length && (
                <span className={failing ? 'gate is-failing' : 'gate is-met'}>
                  {failing
                    ? `${failing} of ${checks.length} checks failing`
                    : `${checks.length} ${checks.length === 1 ? 'check' : 'checks'} passed`}
                </span>
              )}
            </div>
          )}
          {!!checks.length && (
            <details>
              <summary>Checks · {checks.length}</summary>
              <ul className="result-checks">
                {checks.map((check, index) => (
                  <li key={index}>
                    <strong className={check?.code === 0 ? 'is-met' : 'is-failing'}>
                      {check?.code === 0 ? 'Passed' : 'Failed'}
                    </strong>
                    <span>
                      {asText(check?.name) ||
                        asText(check?.summary, 400) ||
                        [
                          asText(check?.command),
                          ...(Array.isArray(check?.args) ? check.args : []),
                        ].join(' ')}
                    </span>
                  </li>
                ))}
              </ul>
            </details>
          )}
          {!!risks.length && (
            <details>
              <summary>Risks and notes · {risks.length}</summary>
              <ul>
                {risks.map((risk, i) => (
                  <li key={i}>
                    <Markdown text={asText(risk)} />
                  </li>
                ))}
              </ul>
            </details>
          )}
          {onTab && (
            <div className="result-actions">
              {/* The review banner above already carries this next to Accept. */}
              {task.status !== 'awaiting_final' &&
                (task as { attempts?: { stage?: string }[] }).attempts?.some(
                  (attempt) => attempt.stage === 'implement',
                ) && <button onClick={() => onTab('diff')}>View changes</button>}
              <button onClick={() => onTab('handoffs')}>Full reports</button>
            </div>
          )}
        </section>
      )}
      {entries.length > 1 && (
        <section className="surface">
          <h2>Repository coordination</h2>
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th>Order</th>
                  <th>Repository</th>
                  <th>Prerequisites</th>
                  <th>Delivery</th>
                </tr>
              </thead>
              <tbody>
                {entries.map((entry, index) => {
                  const repo = asObject(entry?.repository),
                    deps = (Array.isArray(task.dependencies) ? task.dependencies : [])
                      .map(asObject)
                      .filter((edge) => edge?.repositoryId === repo?.id)
                      .map((edge) =>
                        entries.find(
                          (candidate) => asObject(candidate?.repository)?.id === edge?.dependsOn,
                        ),
                      )
                      .map((candidate) => asText(asObject(candidate?.repository)?.name));
                  const pr = asObject(entry?.publication),
                    url = externalURL(pr?.url);
                  return (
                    <tr key={asText(repo?.id)}>
                      <td>{index + 1}</td>
                      <td>{asText(repo?.name)}</td>
                      <td>{deps.join(', ') || 'None'}</td>
                      <td>
                        {url ? (
                          <a href={url} target="_blank" rel="noreferrer">
                            {asText(pr?.state) || 'Pull request'}
                          </a>
                        ) : (
                          'Unpublished'
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <p className="form-note">
            Implementation and publication follow prerequisite order. An open pull request still
            needs to be merged separately.
          </p>
        </section>
      )}
    </>
  );
}
type Outcome = {
  stage: string;
  harness: string;
  model: string | null;
  settled: number;
  successful: number;
  pending: number;
  interrupted: number;
  reviewFindings: number;
  medianMs: number | null;
  eligible: boolean;
};
type Outcomes = {
  rows: Outcome[];
  recommendations: { stage: string; harness: string; model: string; samples: number }[];
};
export function RoutingEvidence({
  config,
  onApply,
}: {
  config: RelayConfig;
  onApply: (stage: string, provider: string) => void;
}) {
  const [repository, setRepository] = useState('');
  const [open, setOpen] = useState(false);
  const data = useResource<Outcomes>(
    open
      ? '/api/outcomes' + (repository ? '?repositoryId=' + encodeURIComponent(repository) : '')
      : null,
  );
  return (
    <details className="routing-evidence" onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>Routing evidence</summary>
      <p className="form-note">
        Observed results from real runs. Recommendations require three settled runs across two tasks
        with the currently configured model.
      </p>
      {open && (
        <Select
          label="Evidence repository"
          value={repository}
          onChange={setRepository}
          options={[
            { value: '', label: 'All repositories' },
            ...config.repositories.map((repo) => ({ value: repo.id, label: repo.name })),
          ]}
        />
      )}
      {data.error && <Notice>{data.error}</Notice>}
      {!data.data?.rows.length ? (
        <p className="placeholder">
          {data.loading
            ? 'Loading evidence…'
            : 'Run workflows to collect evidence. No routing changes are automatic.'}
        </p>
      ) : (
        <>
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th>Stage</th>
                  <th>Agent / model</th>
                  <th>Usable results</th>
                  <th>Median time</th>
                  <th>Findings</th>
                </tr>
              </thead>
              <tbody>
                {data.data.rows.map((row, index) => (
                  <tr key={index}>
                    <td>{row.stage}</td>
                    <td>
                      <ProviderName provider={row.harness} size={22} />
                      <small>{row.model || 'Model not recorded'}</small>
                    </td>
                    <td>
                      {row.successful} / {row.settled}
                      <small>
                        {row.pending ? `${row.pending} pending` : ''}
                        {row.interrupted ? ` · ${row.interrupted} interrupted` : ''}
                      </small>
                    </td>
                    <td>{row.medianMs === null ? '—' : duration(row.medianMs)}</td>
                    <td>{row.reviewFindings}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {data.data.recommendations.map((rec) => (
            <div className="routing-recommendation" key={rec.stage}>
              <span>
                {rec.stage} · {rec.harness} · {rec.samples} settled runs
              </span>
              <button type="button" onClick={() => onApply(rec.stage, rec.harness)}>
                Use for {rec.stage}
              </button>
            </div>
          ))}
          <p className="form-note">
            Task difficulty and check/review strictness affect these results. Finding defects is a
            usable review. Save settings to apply a recommendation.
          </p>
        </>
      )}
    </details>
  );
}
