import { useState } from 'react';
import type { Project } from './projects';
import { Markdown } from './Markdown';
import { Modal } from './Modal';
import { Notice, useMutation, useResource, useSession } from './Session';
import { Icon, Select, matchesQuery, type ListOption } from './UI';
import { MemoryEditor, type Edit } from './MemoryEditor';
import { kindNames, memoryState, scopeNames, type Memory } from './memory';
import type { Task } from './types';

const stateNames = {
  all: 'All',
  active: 'Active',
  proposed: 'For review',
  disabled: 'Disabled',
  expired: 'Expired',
};
const stateKeys = Object.keys(stateNames) as (keyof typeof stateNames)[];

export function MemoryPage({ tasks = [] }: { tasks?: Task[] }) {
  const params = new URLSearchParams(
    typeof location === 'undefined' ? '' : location.hash.split('?')[1],
  );
  const taskId = params.get('task') || '';
  // Mount a fresh preview on navigation. Never show the previous task's response while loading.
  return (
    <MemoryLibrary
      key={taskId + '/' + params.get('add')}
      tasks={tasks}
      taskId={taskId}
      add={params.get('add') === '1'}
    />
  );
}

function MemoryLibrary({ tasks, taskId, add }: { tasks: Task[]; taskId: string; add: boolean }) {
  const { bootstrap } = useSession();
  const selected = tasks.find((t) => t.id === taskId);
  const library = useResource<Memory[]>('/api/memories');
  const preview = useResource<{
    entries: Memory[];
    omitted: number;
    projects?: (Omit<Project, 'tasks' | 'archived'> & {
      assignee: string;
      truncated?: boolean;
      omittedProjects?: number;
    })[];
  }>(selected ? '/api/tasks/' + encodeURIComponent(selected.id) + '/memories?details=1' : null);
  const mutation = useMutation();
  const [edit, setEdit] = useState<Edit | null>(add ? {} : null);
  const [remove, setRemove] = useState<Memory | null>(null);
  const [query, setQuery] = useState('');
  const [scope, setScope] = useState('');
  const [status, setStatus] = useState<keyof typeof stateNames>('all');
  const [notice, setNotice] = useState('');
  const [limit, setLimit] = useState(25);
  const taskOptions: ListOption[] = tasks.map((t) => ({
    value: t.id,
    label: t.title,
    detail: [t.repository?.name, t.id.slice(0, 8)].filter(Boolean).join(' · '),
  }));
  const repos = (bootstrap?.config.repositories || []).map((repo) => ({
    value: repo.id,
    label: repo.name,
  }));
  const titles = new Map(tasks.map((t) => [t.id, t.title]));
  const projects = new Map(repos.map((r) => [r.value, r.label]));
  function target(row: Memory) {
    if (row.scope === 'global') return 'All work';
    const label = (row.scope === 'project' ? projects : titles).get(row.targetId);
    return label || 'Unavailable · ' + row.targetId.slice(0, 8);
  }
  const now = Date.now();
  const sourceRows = selected ? preview.data?.entries : library.data;
  const memoryTasks = new Set(
    sourceRows?.filter((row) => row.scope === 'task').map((row) => row.targetId),
  );
  const matches = (sourceRows || []).filter(
    (row) =>
      (!scope || row.scope === scope || row.scope + '/' + row.targetId === scope) &&
      matchesQuery(
        [
          row.title,
          row.content,
          row.evidence,
          kindNames[row.kind],
          target(row),
          row.targetId,
          row.source?.provider,
          row.source?.stage,
          row.source?.taskId && titles.get(row.source.taskId),
        ].join(' '),
        query,
      ),
  );
  const counts = { all: matches.length, active: 0, proposed: 0, disabled: 0, expired: 0 };
  for (const row of matches) counts[memoryState(row, now)]++;
  const visible = matches.filter((row) => status === 'all' || memoryState(row, now) === status);
  const missing = !!taskId && !selected;
  const failure = preview.error || library.error;
  function reset() {
    setLimit(25);
    setQuery('');
    setScope('');
    setStatus('all');
  }
  function start(next: Edit) {
    setNotice('');
    mutation.clearError();
    setEdit(next);
  }
  function closeEditor() {
    setEdit(null);
    if (add)
      history.replaceState(
        null,
        '',
        taskId ? '#memory?task=' + encodeURIComponent(taskId) : '#memory',
      );
  }
  function updated(message: string) {
    setNotice(message);
    void library.refresh();
    if (selected) void preview.refresh();
  }
  function change(row: Memory, deleting: boolean) {
    setNotice('');
    void mutation
      .run(
        '/api/memories/' + encodeURIComponent(row.id),
        { revision: row.revision, ...(!deleting && { status: 'disabled' }) },
        deleting ? 'DELETE' : 'PATCH',
      )
      .then(() => {
        setRemove(null);
        updated(deleting ? 'Memory deleted.' : 'Memory disabled.');
      })
      .catch(() => void library.refresh());
  }
  const editor = edit;
  return (
    <section className="memory-library">
      <div className="page-title">
        <div>
          <h1>Memory</h1>
          <p>
            Approved memories apply to a task, a repository or all work. Manage shared goals and
            notes in <a href="#projects">Projects</a>.
          </p>
        </div>
        <button className="primary" disabled={missing || !bootstrap} onClick={() => start({})}>
          <Icon name="plus" size={16} />
          Add memory
        </button>
      </div>
      <div className="memory-context">
        <div>
          <strong>
            <Icon name="memory" size={17} />
            {selected ? 'Next stage' : 'Task preview'}
          </strong>
          <p>
            {selected
              ? 'The current selection in prompt order. Running stages keep their original context.'
              : 'Choose a task to see what its next stage would receive.'}
          </p>
        </div>
        <Select
          label="Preview for task"
          value={taskId}
          options={[{ value: '', label: 'All memories' }, ...taskOptions]}
          onChange={(value) => {
            location.hash = value ? 'memory?task=' + encodeURIComponent(value) : 'memory';
          }}
        />
        {selected && (
          <a href={'#task/' + selected.id + '/overview'}>
            Open task <Icon name="arrow" size={14} />
          </a>
        )}
        {taskId && <a href="#memory">View library</a>}
      </div>
      {missing ? (
        <p role="status">Waiting for a matching task. If it was removed, return to the library.</p>
      ) : (
        <>
          {selected &&
            preview.data?.projects?.map((p) => (
              <details key={p.id} className="surface project-note">
                <summary>Project · {p.name}</summary>
                {!!p.goal && <p>{p.goal}</p>}
                {!!p.assignee && <p>Assigned to {p.assignee}</p>}
                {!!p.owner && <p>Owner · {p.owner}</p>}
                {!!p.teams.length && <p>Teams · {p.teams.join(', ')}</p>}
                {!!p.people.length && <p>People · {p.people.join(', ')}</p>}
                {!!p.notes && <p>{p.notes}</p>}
                {(p.truncated || !!p.omittedProjects) && (
                  <p>Only part of the project context fits in this handoff.</p>
                )}
                <a href={'#projects?id=' + p.id}>View project</a>
              </details>
            ))}
          {selected && !!preview.data?.omitted && (
            <p role="status">
              {preview.data.omitted} lower-priority memories exceed the 128 KiB prompt budget.
              Disable outdated entries or shorten their evidence to make room.
            </p>
          )}
          <div className="memory-tools">
            <input
              type="search"
              aria-label="Search memories"
              placeholder="Search titles, details, evidence or sources…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            <Select
              label="Filter by scope"
              value={scope}
              options={[
                { value: '', label: 'All scopes' },
                { value: 'global', label: 'Global' },
                { value: 'project', label: 'All repositories' },
                { value: 'task', label: 'All tasks' },
                ...repos.map((repo) => ({
                  value: 'project/' + repo.value,
                  label: repo.label,
                  detail: 'Repository',
                })),
                ...taskOptions
                  .filter((task) => memoryTasks.has(task.value))
                  .map((task) => ({
                    ...task,
                    value: 'task/' + task.value,
                    detail: 'Task · ' + task.detail,
                  })),
              ]}
              onChange={setScope}
            />
          </div>
          {!selected && (
            <div className="memory-states" role="group" aria-label="Filter by memory status">
              {stateKeys.map((state) => (
                <button
                  key={state}
                  aria-pressed={status === state}
                  onClick={() => setStatus(state)}
                >
                  {stateNames[state]} <span>{counts[state]}</span>
                </button>
              ))}
            </div>
          )}
          {!!notice && (
            <p className="memory-notice" role="status">
              {notice}
            </p>
          )}
          {failure && <Notice>{failure}</Notice>}
          {!remove && mutation.error && <Notice>{mutation.error}</Notice>}
          {!sourceRows && !failure && <p role="status">Loading memories…</p>}
          {sourceRows && !visible.length && (
            <div className="empty-state">
              {scope || query || status !== 'all' ? (
                <>
                  <h2>No matching memories</h2>
                  <button onClick={reset}>Clear filters</button>
                </>
              ) : (
                <>
                  <h2>{selected ? 'No active memories for this task' : 'No memories yet'}</h2>
                  <p>
                    {selected
                      ? 'Add task context here or review suggestions in the library.'
                      : 'Save a repository convention, a task decision or a preference for all your work.'}
                  </p>
                </>
              )}
            </div>
          )}
          <div className="memory-list">
            {visible.slice(0, limit).map((row) => {
              const state = memoryState(row, now);
              const origin = row.source?.taskId && titles.get(row.source.taskId);
              return (
                <article className="memory-entry" key={row.id}>
                  <div className="memory-meta">
                    <span data-state={state}>{stateNames[state]}</span>
                    <b>{scopeNames[row.scope]}</b>
                    {row.scope !== 'global' && <span>{target(row)}</span>}
                    <span>{kindNames[row.kind]}</span>
                  </div>
                  <h2>{row.title}</h2>
                  {state === 'active' ? (
                    <Markdown text={row.content} breaks />
                  ) : (
                    <p className="memory-raw">{row.content}</p>
                  )}
                  {row.evidence && (
                    <details>
                      <summary>Evidence</summary>
                      <p className="memory-raw">{row.evidence}</p>
                    </details>
                  )}
                  <div className="memory-provenance">
                    <span>
                      {row.source?.type === 'agent'
                        ? 'Suggested by ' + (row.source.provider || 'an agent')
                        : row.source?.type === 'user'
                          ? 'Added by you'
                          : 'Saved memory'}
                      {row.source?.stage && ' · ' + row.source.stage}
                    </span>
                    {origin && <a href={'#task/' + row.source?.taskId + '/overview'}>{origin}</a>}
                    <span>
                      Revision {row.revision} · {new Date(row.updatedAt).toLocaleString()}
                    </span>
                    {row.expiresAt && (
                      <span>
                        {state === 'expired' ? 'Expired' : 'Expires'}{' '}
                        {new Date(row.expiresAt).toLocaleString()}
                      </span>
                    )}
                  </div>
                  <div className="memory-actions">
                    {state !== 'active' && (
                      <button
                        className="primary"
                        disabled={mutation.busy}
                        onClick={() => start({ row, mode: 'activate' })}
                      >
                        {state === 'proposed'
                          ? 'Review suggestion'
                          : state === 'expired'
                            ? 'Renew'
                            : 'Enable'}
                      </button>
                    )}
                    <button disabled={mutation.busy} onClick={() => start({ row })}>
                      Edit
                    </button>
                    {row.scope !== 'global' && state === 'active' && (
                      <button
                        disabled={mutation.busy}
                        onClick={() => start({ row, mode: 'promote' })}
                      >
                        Promote
                      </button>
                    )}
                    {state === 'active' && (
                      <button disabled={mutation.busy} onClick={() => change(row, false)}>
                        Disable
                      </button>
                    )}
                    <button
                      className="danger text-button"
                      disabled={mutation.busy}
                      onClick={() => {
                        mutation.clearError();
                        setRemove(row);
                      }}
                    >
                      Delete
                    </button>
                  </div>
                </article>
              );
            })}
          </div>
          {visible.length > limit && (
            <button className="memory-load" onClick={() => setLimit(limit + 25)}>
              Show more · {visible.length - limit} remaining
            </button>
          )}
        </>
      )}
      {editor && (
        <MemoryEditor
          edit={editor}
          tasks={tasks}
          taskOptions={taskOptions}
          repos={repos}
          current={library.data}
          selected={selected}
          taskId={taskId}
          onClose={closeEditor}
          onSave={() => {
            closeEditor();
            reset();
            updated('Memory saved.');
          }}
        />
      )}
      {remove && (
        <Modal
          title="Delete memory?"
          onClose={() => {
            if (!mutation.busy) {
              mutation.clearError();
              setRemove(null);
            }
          }}
          onSubmit={() => change(remove, true)}
          footer={
            <>
              <button
                type="button"
                disabled={mutation.busy}
                onClick={() => {
                  mutation.clearError();
                  setRemove(null);
                }}
              >
                Cancel
              </button>
              <button className="danger" disabled={mutation.busy}>
                Delete memory
              </button>
            </>
          }
        >
          <p>
            Delete “{remove.title}” from {target(remove)}? This cannot be undone.
          </p>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </section>
  );
}
