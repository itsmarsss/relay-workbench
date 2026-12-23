import { useMemo } from 'react';
import { CatchUp } from './CatchUp';
import type { Project } from './projects';
import { GettingStarted } from './GettingStarted';
import { Icon } from './UI';
import { projectLoad } from './switcher';
import { taskLane, taskProjects } from './board';
import { TaskFacts } from './AttentionList';
import { ago } from './presentation';
import { statusLabel, type Task } from './types';

const newest = (a: Task, b: Task) => (b.updatedAt || '').localeCompare(a.updatedAt || '');
const plural = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`;
export function OverviewPage({
  projects: planning = [],
  tasks,
  loading,
  onNavigate,
  onCreate,
  decisions,
}: {
  projects?: Project[];
  tasks: Task[];
  loading: boolean;
  // Decisions in the approval inbox, the same count as its nav badge.
  decisions?: number;
  onNavigate: (hash: string) => void;
  onCreate: () => void;
}) {
  const params = new URLSearchParams(
    typeof location === 'undefined' ? '' : location.hash.split('?')[1],
  );
  const focus = params.get('project') || '';
  const project = params.get('repo');
  const activeProjects = planning.filter((p) => !p.archived);
  const selectedProject = activeProjects.find((p) => p.id === focus);
  const inProject = useMemo(
    () => (focus ? tasks.filter((t) => t.workProjects?.some((p) => p.id === focus)) : tasks),
    [tasks, focus],
  );
  function setProject(id: string) {
    if (id === (project || '')) return;
    const q = new URLSearchParams();
    if (focus) q.set('project', focus);
    if (id) q.set('repo', id);
    onNavigate('#overview' + (q.size ? '?' + q.toString() : ''));
  }
  const projects = useMemo(() => projectLoad(inProject), [inProject]);
  const selected = projects.find((item) => item.id === project);
  const scoped = selected
    ? inProject.filter((t) => taskProjects(t).some((p) => p.id === selected.id))
    : inProject;
  const target = (scope: string) =>
    '#tasks?scope=' +
    scope +
    (focus ? '&project=' + encodeURIComponent(focus) : '') +
    (selected ? '&repo=' + encodeURIComponent(selected.id) : '');
  const backlog = scoped.filter((task) => taskLane(task) === 'backlog').sort(newest);
  const finished = scoped.filter((task) => taskLane(task) === 'done').sort(newest);
  const hour = new Date().getHours();
  const greeting = hour < 12 ? 'Good morning' : hour < 18 ? 'Good afternoon' : 'Good evening';
  const open = (task: Task) => onNavigate(`#task/${task.id}/overview`);
  return (
    <section className="overview-page" aria-busy={loading}>
      <div className="overview-heading">
        <div>
          <h1>{greeting}</h1>
          {!!tasks.length && (
            <p>
              {plural(scoped.length, 'task', 'tasks')} ·{' '}
              {selected ? selected.name : plural(projects.length, 'repository', 'repositories')}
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
      {(activeProjects.length > 0 || focus) && (
        <div className="project-strip" role="group" aria-label="Focus on a project">
          <button aria-pressed={!focus} onClick={() => onNavigate('#overview')}>
            All projects
          </button>
          {activeProjects.map((p) => (
            <button
              key={p.id}
              aria-pressed={p.id === focus}
              onClick={() => {
                onNavigate('#overview?project=' + p.id);
              }}
            >
              <Icon name="graph" size={15} />
              <span>{p.name}</span>
              <small>{p.tasks.length}</small>
            </button>
          ))}
        </div>
      )}
      {focus && (
        <div className="project-queue-filter">
          {selectedProject ? (
            <>
              <a href={'#projects?id=' + focus}>View project</a>
              <span>
                {[selectedProject.owner, ...selectedProject.teams].filter(Boolean).join(' · ')}
              </span>
              <a href={'#direct?project=' + focus}>Talk to agent</a>
            </>
          ) : (
            <span>Project unavailable</span>
          )}
        </div>
      )}
      {projects.length > 1 && (
        <div className="project-strip" role="group" aria-label="Focus on a repository">
          <button aria-pressed={!selected} onClick={() => setProject('')}>
            All repositories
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
      {(loading || !!tasks.length) && (
        <CatchUp tasks={scoped} narrowed={!!focus || !!selected} boardLink={target('attention')} />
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
                  <h2 id="projects-heading">Repository activity</h2>
                  <button className="text-button" onClick={() => onNavigate('#repositories')}>
                    Repositories <Icon name="arrow" size={16} />
                  </button>
                </div>
                <div className="quiet-list">
                  {(selected ? [selected] : projects.slice(0, 6)).map((p) => (
                    <button
                      key={p.id}
                      className="quiet-row"
                      onClick={() =>
                        onNavigate(
                          '#tasks?repo=' +
                            encodeURIComponent(p.id) +
                            (focus ? '&project=' + encodeURIComponent(focus) : ''),
                        )
                      }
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
