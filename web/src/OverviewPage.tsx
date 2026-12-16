import { useEffect, useState, useMemo } from 'react';
import { GettingStarted } from './GettingStarted';
import { Icon, ProviderIcon, providerName } from './UI';
import { projectLoad } from './switcher';
import { inTaskScope, taskLane, taskProjects } from './board';
import { AttentionList, TaskFacts } from './AttentionList';
import { ago, currentStage, stageNames } from './presentation';
import { isLive, runTime } from './TaskMonitor';
import { statusLabel, type Task } from './types';

const newest = (a: Task, b: Task) => (b.updatedAt || '').localeCompare(a.updatedAt || '');
const plural = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`;
export function OverviewPage({
  tasks,
  loading,
  onNavigate,
  onCreate,
  decisions,
}: {
  tasks: Task[];
  loading: boolean;
  // Decisions in the approval inbox, the same count as its nav badge.
  decisions?: number;
  onNavigate: (hash: string) => void;
  onCreate: () => void;
}) {
  const project = new URLSearchParams(
    typeof location === 'undefined' ? '' : location.hash.split('?')[1],
  ).get('repo');
  function setProject(id: string) {
    if (id === (project || '')) return;
    setShowAll(false);
    onNavigate(id ? '#overview?repo=' + encodeURIComponent(id) : '#overview');
  }
  const [showAll, setShowAll] = useState(false);
  const projects = useMemo(() => projectLoad(tasks), [tasks]);
  const selected = projects.find((item) => item.id === project);
  const scoped = selected
    ? tasks.filter((t) => taskProjects(t).some((p) => p.id === selected.id))
    : tasks;
  const target = (scope: string) =>
    '#tasks?scope=' + scope + (selected ? '&repo=' + encodeURIComponent(selected.id) : '');
  const waiting = scoped.filter((task) => inTaskScope(task, 'attention')).sort(newest);
  const active = scoped.filter((t) => inTaskScope(t, 'active')).sort(newest);
  const queued = active.filter(
    (t) => t.waitingFor || t.status === 'queued' || t.currentRun?.status === 'queued',
  ).length;
  const agents = new Set(
    active
      .filter(isLive)
      .map((t) => t.currentRun?.harness)
      .filter(Boolean),
  );
  const backlog = scoped.filter((task) => taskLane(task) === 'backlog').sort(newest);
  const finished = scoped.filter((task) => taskLane(task) === 'done').sort(newest);
  const [now, setNow] = useState(() => Date.now());
  const live = active.some(isLive);
  useEffect(() => {
    if (!live) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [live]);
  const hour = new Date().getHours();
  const greeting = hour < 12 ? 'Good morning' : hour < 18 ? 'Good afternoon' : 'Good evening';
  const approvals = waiting.filter((task) =>
    ['awaiting_plan', 'awaiting_final'].includes(task.status),
  ).length;
  const stats = [
    {
      scope: 'attention',
      count: waiting.length,
      label: 'Need you',
      detail: waiting.length
        ? [
            approvals && plural(approvals, 'approval', 'approvals'),
            waiting.length - approvals && `${waiting.length - approvals} stopped`,
          ]
            .filter(Boolean)
            .join(' · ')
        : 'Nothing is waiting on you',
      tone: waiting.length ? 'attention' : '',
    },
    {
      scope: 'active',
      count: active.length,
      label: 'In flight',
      detail: active.length
        ? active.length - queued + ' running · ' + queued + ' queued'
        : 'No agents working',
      tone: active.length ? 'running' : '',
    },
    {
      scope: 'backlog',
      count: backlog.length,
      label: 'Backlog',
      detail: backlog.length ? 'Ready to start' : 'Nothing queued up',
      tone: '',
    },
    {
      scope: 'done',
      count: finished.length,
      label: 'Accepted',
      detail: finished.length
        ? `Latest ${ago(finished[0]?.updatedAt).toLowerCase()}`
        : 'Nothing yet',
      tone: '',
    },
  ];
  const open = (task: Task) => onNavigate(`#task/${task.id}/overview`);
  return (
    <section className="overview-page" aria-busy={loading}>
      <div className="overview-heading">
        <div>
          <h1>{greeting}</h1>
          {!!tasks.length && (
            <p>
              {plural(scoped.length, 'task', 'tasks')} ·{' '}
              {selected ? selected.name : plural(projects.length, 'project', 'projects')}
              {!!agents.size && ' · ' + [...agents].map((id) => providerName(id!)).join(', ')}
            </p>
          )}
        </div>
        {!!tasks.length && (
          <button onClick={() => onNavigate('#inbox')}>
            <Icon name="inbox" size={16} />
            Approval inbox{decisions ? ' · ' + decisions : ''}
          </button>
        )}
      </div>
      <GettingStarted tasks={tasks} onNavigate={onNavigate} onCreate={onCreate} />
      {projects.length > 1 && (
        <div className="project-strip" role="group" aria-label="Focus on a project">
          <button aria-pressed={!selected} onClick={() => setProject('')}>
            All projects
          </button>
          {projects.map((item) => (
            <button
              key={item.id}
              aria-pressed={selected?.id === item.id}
              onClick={() => setProject(item.id)}
            >
              <Icon name="repository" size={15} />
              <span>{item.name}</span>
              <small>{item.total}</small>
            </button>
          ))}
        </div>
      )}
      <div className="overview-stats" role="group" aria-label="Workspace summary">
        {stats.map((stat) => (
          <button
            key={stat.scope}
            className="overview-stat"
            data-tone={stat.tone || undefined}
            onClick={() => onNavigate(target(stat.scope))}
          >
            <span className="overview-stat-label">
              <Icon
                name={
                  stat.scope === 'attention'
                    ? 'inbox'
                    : stat.scope === 'active'
                      ? 'bolt'
                      : stat.scope === 'backlog'
                        ? 'tasks'
                        : 'check'
                }
                size={16}
              />
              {stat.label}
            </span>
            <strong>{loading ? '–' : stat.count}</strong>
            <small>{loading ? 'Loading…' : stat.detail}</small>
          </button>
        ))}
      </div>
      {!!waiting.length && (
        <section className="overview-section" aria-labelledby="needs-you-heading">
          <div className="section-heading">
            <h2 id="needs-you-heading">
              Needs you <span className="count-chip">{waiting.length}</span>
            </h2>
            {waiting.length > 5 && (
              <button className="text-button" onClick={() => setShowAll(!showAll)}>
                {showAll ? 'Show fewer' : 'Show all ' + waiting.length}
              </button>
            )}
          </div>
          <AttentionList tasks={showAll ? waiting : waiting.slice(0, 5)} onOpen={open} />
        </section>
      )}
      {!!active.length && (
        <section className="overview-section" aria-labelledby="running-heading">
          <div className="section-heading">
            <h2 id="running-heading">
              Agent queue <span className="count-chip">{active.length}</span>
            </h2>
            <button className="text-button" onClick={() => onNavigate('#deck')}>
              Task deck
              <Icon name="arrow" size={16} />
            </button>
          </div>
          <div className="quiet-list">
            {active.map((task) => {
              const stage = currentStage(task);
              const time = runTime(task, now);
              const model = task.currentRun?.actualModel || task.currentRun?.model;
              return (
                <button className="quiet-row running-row" key={task.id} onClick={() => open(task)}>
                  <span className={`live-dot ${isLive(task) ? 'is-live' : ''}`} />
                  <span className="quiet-copy">
                    <strong>{task.title}</strong>
                    <TaskFacts
                      task={task}
                      lead={
                        task.waitingFor?.reason ||
                        (task.status === 'queued'
                          ? 'Queued'
                          : stageNames[stage] || statusLabel(task.status))
                      }
                    />
                  </span>
                  <span className="quiet-agent">
                    {task.currentRun?.harness && (
                      <>
                        <ProviderIcon provider={task.currentRun.harness} size={18} />
                        <span>
                          {providerName(task.currentRun.harness)}
                          {model && ` · ${model}`}
                        </span>
                      </>
                    )}
                  </span>
                  <time>{time ? time.label : ago(task.updatedAt)}</time>
                </button>
              );
            })}
          </div>
        </section>
      )}
      {tasks.length ? (
        <div className="overview-columns">
          <section className="overview-section" aria-labelledby="backlog-heading">
            <div className="section-heading">
              <h2 id="backlog-heading">
                Up next <span className="count-chip">{backlog.length}</span>
              </h2>
              <button className="text-button" onClick={() => onNavigate(target('backlog'))}>
                Backlog
                <Icon name="arrow" size={16} />
              </button>
            </div>
            {backlog.length ? (
              <div className="quiet-list">
                {backlog.slice(0, 8).map((task) => (
                  <button className="quiet-row" key={task.id} onClick={() => open(task)}>
                    <span className="quiet-copy">
                      <strong>{task.title}</strong>
                      <TaskFacts task={task} lead="Not started" />
                    </span>
                    <time>{ago(task.updatedAt)}</time>
                  </button>
                ))}
              </div>
            ) : (
              <p className="overview-empty">
                Nothing is queued up.{' '}
                <button className="text-button" onClick={onCreate}>
                  New task
                </button>
              </p>
            )}
          </section>
          <div className="overview-right">
            {projects.length > 0 && (
              <section className="overview-section project-load" aria-labelledby="projects-heading">
                <div className="section-heading">
                  <h2 id="projects-heading">Project activity</h2>
                  <button className="text-button" onClick={() => onNavigate('#repositories')}>
                    Repositories <Icon name="arrow" size={16} />
                  </button>
                </div>
                <div className="quiet-list">
                  {(selected ? [selected] : projects.slice(0, 6)).map((p) => (
                    <button
                      key={p.id}
                      className="quiet-row"
                      onClick={() => onNavigate('#tasks?repo=' + encodeURIComponent(p.id))}
                    >
                      <span className="project-monogram" aria-hidden="true">
                        {Array.from(p.name)[0]?.toUpperCase()}
                      </span>
                      <span className="quiet-copy">
                        <strong>{p.name}</strong>
                        <small>
                          {plural(p.waiting, 'decision', 'decisions')} · {p.running} running ·{' '}
                          {p.queued} queued
                        </small>
                      </span>
                      <time>{plural(p.total, 'task', 'tasks')}</time>
                    </button>
                  ))}
                </div>
              </section>
            )}
            <section className="overview-section" aria-labelledby="finished-heading">
              <div className="section-heading">
                <h2 id="finished-heading">
                  Recently accepted <span className="count-chip">{finished.length}</span>
                </h2>
                <button className="text-button" onClick={() => onNavigate(target('done'))}>
                  All accepted
                  <Icon name="arrow" size={16} />
                </button>
              </div>
              {finished.length ? (
                <div className="quiet-list">
                  {finished.slice(0, 8).map((task) => (
                    <button className="quiet-row" key={task.id} onClick={() => open(task)}>
                      <span className="quiet-copy">
                        <strong>{task.title}</strong>
                        <TaskFacts task={task} lead={statusLabel(task.status)} />
                        {task.latestSummary && (
                          <span className="quiet-summary">{task.latestSummary}</span>
                        )}
                      </span>
                      <time>{ago(task.updatedAt)}</time>
                    </button>
                  ))}
                </div>
              ) : (
                <p className="overview-empty">Accepted work will appear here.</p>
              )}
            </section>
          </div>
        </div>
      ) : null}
    </section>
  );
}
