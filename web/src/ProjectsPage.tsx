import { NotebookButton } from './Notebook';
import { ContextDrop } from './ContextDrop';
import { useEffect, useRef, useState } from 'react';
import { columns, inTaskScope, isQueued, taskLane, taskProjects } from './board';
import { Modal } from './Modal';
import { Notice, useMutation } from './Session';
import { Icon, matchesQuery } from './UI';
import {
  canTalkToAgent,
  projectNames,
  projectPeople,
  projectProgress,
  projectTaskText,
  reviewProjectEdits,
  type Project,
} from './projects';
import type { Task } from './types';
import './projects.css';

type Props = {
  projects: Project[];
  tasks: Task[];
  loading: boolean;
  error: string;
  onNavigate: (hash: string) => void;
  onSaved?: (project: Project) => void;
  onCreateTask: (project: Project) => void;
  onTalk: (task: Task) => void;
};
type Action =
  | { kind: 'edit'; project: Project; review?: ReturnType<typeof reviewProjectEdits> }
  | { kind: 'link'; project: Project }
  | { kind: 'assign' | 'unlink'; project: Project; taskId: string };

const blank: Project = {
  id: '',
  revision: 0,
  name: '',
  goal: '',
  owner: '',
  people: [],
  teams: [],
  notes: '',
  archived: false,
  tasks: [],
};
const projectURL = (id: string) => '#projects?id=' + encodeURIComponent(id);

function Progress({ project, tasks }: { project: Project; tasks: Map<string, Task> }) {
  const { total, done, attention, running, missing } = projectProgress(project, tasks);
  if (!total) return <span className="project-muted">No linked tasks</span>;
  return (
    <span className="project-progress">
      <span className="project-bar" aria-hidden="true">
        <span style={{ width: (done / total) * 100 + '%' }} />
        <span style={{ width: (running / total) * 100 + '%' }} />
        <span style={{ width: (attention / total) * 100 + '%' }} />
      </span>
      <span>
        {done} of {total} done
      </span>
      {!!running && <span>{running} active</span>}
      {!!attention && (
        <strong>
          {attention} need{attention === 1 ? 's' : ''} you
        </strong>
      )}
      {!!missing && <span>{missing} unavailable</span>}
    </span>
  );
}

function TaskLabel({ task }: { task: Task }) {
  const lane = taskLane(task);
  const label = task.directTerminal
    ? 'Direct terminal'
    : isQueued(task)
      ? 'Queued'
      : columns.find(([id]) => id === lane)?.[1];
  return (
    <span className="project-task-label">
      <strong>{task.title}</strong>
      <small>
        <span data-attention={inTaskScope(task, 'attention')}>{label}</span>
        {' · '}
        {taskProjects(task)
          .map((r) => r.name)
          .join(', ') || 'No repository'}
        {' · '}
        {task.id.slice(0, 8)}
      </small>
    </span>
  );
}

function Search({
  label,
  placeholder,
  value,
  onChange,
}: {
  label: string;
  placeholder: string;
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <label className="project-search">
      <Icon name="search" size={16} />
      <input
        type="search"
        aria-label={label}
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </label>
  );
}

export function ProjectsPage({
  projects,
  tasks,
  loading,
  error,
  onNavigate,
  onSaved,
  onCreateTask,
  onTalk,
}: Props) {
  const id =
    new URLSearchParams(typeof location === 'undefined' ? '' : location.hash.split('?')[1]).get(
      'id',
    ) || '';
  const [query, setQuery] = useState('');
  const [archived, setArchived] = useState(false);
  const [action, setAction] = useState<Action | null>(null);
  const [recent, setRecent] = useState<Project | null>(null);
  const mutation = useMutation();
  const active = useRef(true);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);
  useEffect(() => {
    setAction(null);
    mutation.clearError();
  }, [id]);
  // The list refresh is asynchronous. A newly created project can be opened immediately.
  const all =
    recent && !projects.some((p) => p.id === recent.id && p.revision >= recent.revision)
      ? [recent, ...projects.filter((p) => p.id !== recent.id)]
      : projects;
  const project = all.find((p) => p.id === id);
  const byId = new Map(tasks.map((task) => [task.id, task]));
  const filtered = all.filter(
    (p) =>
      p.archived === archived &&
      matchesQuery([p.name, p.goal, ...p.teams, ...projectPeople(p)].join(' '), query),
  );
  function open(next: Action) {
    mutation.clearError();
    setAction(next);
  }
  async function save(next: Project) {
    const { id: target, revision, ...fields } = next;
    const origin = location.hash;
    try {
      const result = await mutation.run<Project>(
        target ? '/api/projects/' + encodeURIComponent(target) : '/api/projects',
        target ? { revision, ...fields } : fields,
        target ? 'PATCH' : 'POST',
      );
      onSaved?.(result);
      if (!active.current || location.hash !== origin) return;
      setRecent(result);
      setAction(null);
      setArchived(result.archived);
      if (!target) {
        setQuery('');
        onNavigate(projectURL(result.id));
      }
    } catch {
      window.dispatchEvent(new Event('relay-data-change'));
    }
  }
  const back = (
    <button className="text-button" onClick={() => onNavigate('#projects')}>
      <Icon name="back" size={15} />
      All projects
    </button>
  );
  return (
    <section className="projects-page" aria-label="Projects">
      {error && <Notice>{error}</Notice>}
      {!action && mutation.error && <Notice>{mutation.error}</Notice>}
      {id ? (
        project ? (
          <>
            <div className="project-toolbar">
              {back}
              <h1>{project.name}</h1>
              {project.archived && <span className="project-muted">Archived</span>}
              <div>
                <NotebookButton address={'project:' + project.id} name={project.name} />
                {!project.archived && (
                  <button onClick={() => onNavigate('#relay?project=' + project.id)}>
                    <Icon name="relay" size={16} />
                    Project agent
                  </button>
                )}
                <button
                  className="text-button"
                  disabled={mutation.busy}
                  onClick={() => void save({ ...project, archived: !project.archived })}
                >
                  {project.archived ? 'Restore project' : 'Archive project'}
                </button>
                <button disabled={mutation.busy} onClick={() => open({ kind: 'edit', project })}>
                  <Icon name="edit" size={15} />
                  Edit project
                </button>
              </div>
            </div>
            {project.goal && <p className="project-goal">{project.goal}</p>}
            <div className="project-layout">
              <section aria-label="Project details" className="project-box project-summary">
                <h2>Project details</h2>
                <dl>
                  <dt>Owner</dt>
                  <dd>{project.owner || 'Unassigned'}</dd>
                  <dt>Teams</dt>
                  <dd>{project.teams.join(', ') || 'None'}</dd>
                  <dt>People</dt>
                  <dd>{project.people.join(', ') || 'None'}</dd>
                </dl>
                <h3>
                  <Icon name="memory" size={16} /> Agent notes
                </h3>
                <p>
                  {project.notes || 'Add decisions, constraints or useful links in Edit project.'}
                </p>
                <small>
                  {project.archived
                    ? 'Restore the project to share context again.'
                    : 'Agents on linked tasks receive a summary. Put the key details first.'}
                </small>
              </section>
              <ProjectTasks
                key={project.id}
                project={project}
                tasks={byId}
                onNavigate={onNavigate}
                onCreateTask={onCreateTask}
                onTalk={onTalk}
                open={open}
                busy={mutation.busy}
              />
            </div>
          </>
        ) : (
          <>
            {back}
            <h1>{loading ? 'Loading project…' : 'Project unavailable'}</h1>
            {!loading && !error && <p>Check the project link or return to the project list.</p>}
          </>
        )
      ) : (
        <>
          <div className="page-title">
            <h1>Projects</h1>
            {all.length ? (
              <>
                <Search
                  label="Search projects"
                  placeholder="Search projects, people or teams"
                  value={query}
                  onChange={setQuery}
                />
                <div className="project-switch">
                  {[false, true].map((state) => (
                    <button
                      key={String(state)}
                      aria-pressed={archived === state}
                      onClick={() => setArchived(state)}
                    >
                      {state ? 'Archived' : 'Active'}{' '}
                      <span>{all.filter((p) => p.archived === state).length}</span>
                    </button>
                  ))}
                </div>
              </>
            ) : (
              <span />
            )}
            <button
              className="primary"
              onClick={() => open({ kind: 'edit', project: blank })}
              disabled={mutation.busy || loading}
            >
              <Icon name="plus" size={16} />
              New project
            </button>
          </div>
          {filtered.length > 0 ? (
            <div className="quiet-list">
              {filtered.map((p) => (
                <button
                  className="quiet-row project-entry"
                  key={p.id}
                  onClick={() => onNavigate(projectURL(p.id))}
                >
                  <span className="project-entry-name">
                    <strong>{p.name}</strong>
                    {p.goal && <small>{p.goal}</small>}
                  </span>
                  <span className="project-entry-owner">
                    {p.owner || 'Unassigned'}
                    <small>{p.teams.join(', ')}</small>
                  </span>
                  <Progress project={p} tasks={byId} />
                  <Icon name="chevron" size={16} />
                </button>
              ))}
            </div>
          ) : loading ? (
            <p role="status">Loading projects…</p>
          ) : (
            !error && (
              <div className="project-box project-empty">
                <Icon name="graph" size={28} />
                <h2>
                  {!all.length
                    ? 'Start with a goal'
                    : query
                      ? 'No matching projects'
                      : archived
                        ? 'No archived projects'
                        : 'No active projects'}
                </h2>
                {!all.length ? (
                  <p>
                    Create a project, then link new or existing tasks. Add an owner and shared notes
                    whenever you’re ready.
                  </p>
                ) : query ? (
                  <button onClick={() => setQuery('')}>Clear search</button>
                ) : (
                  <button onClick={() => setArchived(!archived)}>
                    {archived ? 'View active projects' : 'View archived projects'}
                  </button>
                )}
              </div>
            )
          )}
        </>
      )}
      {action && (
        <ProjectDialog
          key={action.project.revision}
          action={action}
          latest={project}
          open={open}
          tasks={tasks}
          busy={mutation.busy}
          error={mutation.error}
          save={save}
          close={() => {
            if (!mutation.busy) {
              setAction(null);
              mutation.clearError();
            }
          }}
        />
      )}
    </section>
  );
}

function ProjectTasks({
  project,
  tasks,
  onNavigate,
  onCreateTask,
  onTalk,
  open,
  busy,
}: Pick<Props, 'onNavigate' | 'onCreateTask' | 'onTalk'> & {
  project: Project;
  tasks: Map<string, Task>;
  open: (action: Action) => void;
  busy: boolean;
}) {
  const [query, setQuery] = useState('');
  const rows = project.tasks.filter(({ taskId, assignee }) => {
    const task = tasks.get(taskId);
    return matchesQuery(
      [task ? projectTaskText(task) : taskId, assignee || 'Unassigned'].join(' '),
      query,
    );
  });
  return (
    <section className="project-box project-work" aria-label="Linked tasks">
      <div className="project-task-tools">
        <div className="project-toolbar">
          <h2>
            Tasks <span>{project.tasks.length}</span>
          </h2>
          {!project.archived && (
            <div>
              <button
                onClick={() => onNavigate('#tasks?project=' + encodeURIComponent(project.id))}
              >
                <Icon name="board" size={15} />
                Open board
              </button>
              <button
                disabled={busy}
                onClick={() => onNavigate('#direct?project=' + encodeURIComponent(project.id))}
              >
                <Icon name="terminal" size={15} />
                Direct agent
              </button>
              <button
                disabled={busy || project.tasks.length >= 1000}
                onClick={() => open({ kind: 'link', project })}
              >
                Link tasks
              </button>
              <button
                className="primary"
                disabled={busy || project.tasks.length >= 1000}
                onClick={() => onCreateTask(project)}
              >
                <Icon name="plus" size={15} />
                New task
              </button>
            </div>
          )}
        </div>
        {!!project.tasks.length && (
          <div className="project-find">
            <Progress project={project} tasks={tasks} />
            {(project.tasks.length > 5 || query) && (
              <Search
                label="Search linked tasks"
                placeholder="Search tasks, repositories or assignees"
                value={query}
                onChange={setQuery}
              />
            )}
          </div>
        )}
      </div>
      {!project.tasks.length ? (
        <div className="project-empty">
          <Icon name="tasks" size={24} />
          <h3>No linked tasks</h3>
          <p>
            {project.archived
              ? 'Restore the project to add work.'
              : 'Link tasks from any repository or start a new task here.'}
          </p>
        </div>
      ) : (
        !rows.length && (
          <div className="project-empty">
            <p>No matching tasks</p>
            <button onClick={() => setQuery('')}>Clear search</button>
          </div>
        )
      )}
      {rows.map(({ taskId, assignee }) => {
        const task = tasks.get(taskId);
        const title = task?.title || taskId.slice(0, 8);
        return (
          <article className="project-task" key={taskId} aria-label={title}>
            {task ? (
              <button
                className="project-task-open"
                onClick={() => onNavigate('#task/' + encodeURIComponent(task.id) + '/overview')}
              >
                <TaskLabel task={task} />
              </button>
            ) : (
              <span>Unavailable task · {title}</span>
            )}
            <div>
              {project.archived ? (
                <span>{assignee}</span>
              ) : (
                <button
                  className="project-assign"
                  disabled={busy}
                  aria-label={'Assign ' + title + ' · ' + (assignee || 'Unassigned')}
                  title={assignee || 'Assign task'}
                  onClick={() => open({ kind: 'assign', project, taskId })}
                >
                  <span>{assignee || 'Unassigned'}</span>
                  <Icon name="edit" size={13} />
                </button>
              )}
              {task && canTalkToAgent(task) && (
                <button
                  className="icon-button"
                  aria-label="Talk to agent"
                  title="Talk to agent"
                  onClick={() => onTalk(task)}
                >
                  <Icon name="chat" size={16} />
                </button>
              )}
              {!project.archived && (
                <button
                  className="icon-button"
                  disabled={busy}
                  aria-label={'Unlink ' + title}
                  title="Unlink task"
                  onClick={() => open({ kind: 'unlink', project, taskId })}
                >
                  <Icon name="close" size={15} />
                </button>
              )}
            </div>
          </article>
        );
      })}
    </section>
  );
}

function ProjectDialog({
  action,
  latest,
  open,
  tasks,
  busy,
  error,
  save,
  close,
}: {
  action: Action;
  latest?: Project;
  open: (action: Action) => void;
  tasks: Task[];
  busy: boolean;
  error: string;
  save: (project: Project) => Promise<void>;
  close: () => void;
}) {
  // Keep the revision from when the dialog opened. A refresh must never silently authorize
  // replacing someone else's newer edits with the contents of this form.
  const { kind } = action;
  const review = kind === 'edit' ? action.review : undefined;
  const project = review?.draft || action.project;
  const changed =
    kind === 'edit' && error && latest?.id === project.id && latest.revision > project.revision
      ? latest
      : undefined;
  const taskId = 'taskId' in action ? action.taskId : '';
  const title = tasks.find((t) => t.id === taskId)?.title || taskId.slice(0, 8);
  const [query, setQuery] = useState('');
  const [picked, setPicked] = useState<string[]>([]);
  const [assignee, setAssignee] = useState(
    project.tasks.find((t) => t.taskId === taskId)?.assignee || '',
  );
  const [name, setName] = useState(project.name);
  const [profile, setProfile] = useState({
    goal: project.goal,
    owner: project.owner,
    teams: project.teams.join(', '),
    people: project.people.join(', '),
    notes: project.notes,
  });
  const linked = new Set(project.tasks.map((t) => t.taskId));
  const available =
    kind === 'link'
      ? tasks.filter((task) => !linked.has(task.id) && matchesQuery(projectTaskText(task), query))
      : [];
  const labels = {
    edit: project.id ? ['Edit project', 'Save changes'] : ['New project', 'Create project'],
    assign: ['Assign task', 'Save assignment'],
    unlink: ['Unlink task?', 'Unlink task'],
    link: ['Link tasks', 'Link selected'],
  } as const;
  function submit(form: HTMLFormElement) {
    const fields = new FormData(form);
    const field = (key: string) => String(fields.get(key) || '').trim();
    const names = (key: 'teams' | 'people') =>
      field(key) === project[key].join(', ') ? project[key] : projectNames(field(key));
    if (kind === 'edit') {
      const local = {
        ...project,
        name: name.trim(),
        goal: field('goal'),
        owner: field('owner'),
        notes: field('notes'),
        teams: names('teams'),
        people: names('people'),
      };
      if (changed)
        open({
          kind: 'edit',
          project: changed,
          review: reviewProjectEdits(action.project, local, changed),
        });
      else void save(local);
    } else {
      const links =
        kind === 'link'
          ? [...project.tasks, ...picked.map((taskId) => ({ taskId, assignee: '' }))]
          : kind === 'unlink'
            ? project.tasks.filter((row) => row.taskId !== taskId)
            : project.tasks.map((row) =>
                row.taskId === taskId ? { taskId, assignee: assignee.trim() } : row,
              );
      void save({ ...project, tasks: links });
    }
  }
  return (
    <Modal
      className={`project-editor ${kind === 'assign' || kind === 'unlink' ? 'is-small' : ''}`}
      title={labels[kind][0]}
      onClose={close}
      onSubmit={(e) => submit(e.currentTarget)}
      footer={
        <>
          {kind === 'link' && (
            <span className="form-note" role="status">
              {picked.length} selected
            </span>
          )}
          <button type="button" disabled={busy} onClick={close}>
            Cancel
          </button>
          <button
            className="primary"
            disabled={
              busy || (kind === 'edit' && !name.trim()) || (kind === 'link' && !picked.length)
            }
          >
            {busy ? 'Saving…' : changed ? 'Review changes' : labels[kind][1]}
          </button>
        </>
      }
    >
      {review && (
        <div className="project-review" role="status">
          <strong>Review before saving</strong>
          <p>Your edits are shown alongside the latest project changes.</p>
          {review.conflicts.length > 0 && (
            <>
              <p>
                Both versions changed these fields. Check the saved values below before replacing
                them.
              </p>
              {review.conflicts.map(({ field, value }) => (
                <p key={field}>
                  <strong>Saved {field}</strong> · {value || 'Empty'}
                </p>
              ))}
            </>
          )}
        </div>
      )}
      <fieldset disabled={busy}>
        {kind === 'edit' ? (
          <>
            <label className="field">
              Project name
              <input
                required
                maxLength={160}
                autoComplete="off"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            {!project.id && (
              <ContextDrop
                kind="project"
                current={{ name, ...profile }}
                disabled={busy}
                onFill={({ name: projectName, ...fields }) => {
                  if (projectName) setName(projectName);
                  setProfile({ ...profile, ...fields });
                }}
              />
            )}
            <label className="field">
              Goal
              <textarea
                aria-label="Goal"
                name="goal"
                maxLength={4000}
                value={profile.goal}
                onChange={(event) => setProfile({ ...profile, goal: event.target.value })}
                placeholder="What outcome are you working toward?"
              />
            </label>
            <div className="project-fields">
              <label className="field">
                Owner
                <input
                  name="owner"
                  maxLength={160}
                  value={profile.owner}
                  onChange={(event) => setProfile({ ...profile, owner: event.target.value })}
                  placeholder="Name or handle"
                />
              </label>
              <label className="field">
                Teams
                <input
                  name="teams"
                  value={profile.teams}
                  onChange={(event) => setProfile({ ...profile, teams: event.target.value })}
                  placeholder="Separate with commas"
                />
              </label>
            </div>
            <label className="field">
              People
              <input
                name="people"
                value={profile.people}
                onChange={(event) => setProfile({ ...profile, people: event.target.value })}
                placeholder="Separate names or handles with commas"
              />
            </label>
            <label className="field">
              Agent notes
              <textarea
                aria-label="Agent notes"
                name="notes"
                maxLength={16000}
                value={profile.notes}
                onChange={(event) => setProfile({ ...profile, notes: event.target.value })}
                placeholder="Decisions, constraints or links for future work"
              />
            </label>
            <small>
              Agents working on linked tasks receive project context. Keep private credentials out
              of these fields.
            </small>
          </>
        ) : kind === 'link' ? (
          <>
            <p>
              Link existing tasks to <strong>{project.name}</strong>. Agents on these tasks will
              receive project context.
            </p>
            <Search
              label="Search tasks"
              placeholder="Search by task, ticket or repository"
              value={query}
              onChange={setQuery}
            />
            <div className="project-choices">
              {available.map((task) => {
                const checked = picked.includes(task.id);
                return (
                  <label key={task.id}>
                    <input
                      type="checkbox"
                      aria-label={task.title}
                      checked={checked}
                      disabled={!checked && linked.size + picked.length >= 1000}
                      onChange={() =>
                        setPicked(
                          checked ? picked.filter((id) => id !== task.id) : [...picked, task.id],
                        )
                      }
                    />
                    <TaskLabel task={task} />
                  </label>
                );
              })}
              {!available.length && (
                <p>{query ? 'No matching tasks.' : 'No more tasks to link.'}</p>
              )}
            </div>
          </>
        ) : kind === 'assign' ? (
          <>
            <p>
              <strong>{title}</strong> · {project.name}
            </p>
            <label className="field">
              Assignee
              <input
                maxLength={160}
                value={assignee}
                onChange={(e) => setAssignee(e.target.value)}
                placeholder="Name or handle"
              />
            </label>
            <div className="project-suggestions">
              <button type="button" aria-pressed={!assignee} onClick={() => setAssignee('')}>
                Unassigned
              </button>
              {projectPeople(project).map((person) => (
                <button
                  key={person}
                  type="button"
                  aria-pressed={person === assignee}
                  onClick={() => setAssignee(person)}
                >
                  {person}
                </button>
              ))}
            </div>
          </>
        ) : (
          <p>
            Remove <strong>{title}</strong> from <strong>{project.name}</strong>? The task and its
            history will stay in Relay.
          </p>
        )}
      </fieldset>
      {error && <Notice>{error}</Notice>}
    </Modal>
  );
}
