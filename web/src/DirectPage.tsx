import { ContextDrop } from './ContextDrop';
import { useState } from 'react';
import { projectFields, projectOptions } from './project-links';
import { canTalkToAgent, type Project } from './projects';
import { matchTasks, taskOption } from './TaskPicker';
import { Icon, Select } from './UI';
import type { RelayConfig, Task } from './types';
import './direct.css';

export function DirectPage({
  tasks,
  projects,
  config,
  projectId,
  onCreate,
  onTalk,
  onNavigate,
}: {
  tasks: Task[];
  projects: Project[];
  config?: RelayConfig;
  projectId: string;
  onCreate: (data: Record<string, unknown>) => Promise<Task>;
  onTalk: (task: Task, choose?: boolean) => void;
  onNavigate: (hash: string) => void;
}) {
  const repos = config?.repositories || [];
  const [repository, setRepository] = useState(''),
    [title, setTitle] = useState(''),
    [ticket, setTicket] = useState(''),
    [description, setDescription] = useState(''),
    [showContext, setShowContext] = useState(false),
    [query, setQuery] = useState(''),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(''),
    [limit, setLimit] = useState(12);
  const repo =
    repos.find((r) => r.id === repository) ||
    (!repository && repos.length === 1 ? repos[0] : undefined);
  const eligible = tasks.filter(
    (t) =>
      repos.some((r) => r.id === t.repository?.id) &&
      canTalkToAgent(t) &&
      (!projectId || t.workProjects?.some((p) => p.id === projectId)),
  );
  const hits = matchTasks(eligible, query).sort(
    (a, b) => Number(!!b.directTerminal) - Number(!!a.directTerminal),
  );
  async function open(form: HTMLFormElement) {
    if (!repo || busy) return;
    const visit = location.hash;
    setError('');
    setBusy(true);
    try {
      const task = await onCreate({
        title: title.trim() || ('Session in ' + repo.name).slice(0, 240),
        repositoryId: repo.id,
        ...(ticket.trim() ? { ticket: ticket.trim() } : {}),
        ...(description.trim() ? { description } : {}),
        ...projectFields(projects, projectId),
      });
      // A late response still creates the draft. Leave the person on their
      // current page if they already moved to another task or project.
      if (form.isConnected && visit === location.hash) onTalk(task, true);
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not create session.');
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="direct-page">
      <div>
        <h1>Direct agent</h1>
        <p>
          Work in your coding agent’s own terminal. Your messages go straight to the CLI. Relay
          keeps the workspace available and waits for you to start any workflow.
        </p>
      </div>
      {(projects.some((p) => !p.archived) || projectId) && (
        <div className="direct-scope">
          <Select
            label="Direct agent project"
            value={projectId}
            options={projectOptions(projects, projectId, 'All projects')}
            onChange={(v) => {
              setLimit(12);
              onNavigate(v ? '#direct?project=' + v : '#direct');
            }}
          />
          <span>
            {projectId
              ? 'New sessions join this project.'
              : 'Choose a project to include its goals and notes.'}
          </span>
        </div>
      )}
      <form
        className="surface direct-start"
        onSubmit={(e) => {
          e.preventDefault();
          void open(e.currentTarget);
        }}
      >
        <h2>Start a conversation</h2>
        {!config ? (
          <p>Connecting…</p>
        ) : !repos.length ? (
          <>
            <p>Add a repository to give your agent a workspace.</p>
            <button type="button" onClick={() => onNavigate('#repositories')}>
              Add repository
            </button>
          </>
        ) : (
          <>
            <ContextDrop
              kind="task"
              subject="direct session"
              current={{ title, ticket, description }}
              disabled={busy}
              onFill={(fields) => {
                if (fields.title) setTitle(fields.title);
                if (fields.ticket) setTicket(fields.ticket);
                if (fields.description) setDescription(fields.description);
                setShowContext(true);
              }}
            />
            {showContext && (
              <>
                <label className="field">
                  Issue link or reference
                  <input
                    maxLength={2000}
                    value={ticket}
                    onChange={(event) => setTicket(event.target.value)}
                  />
                </label>
                <label className="field">
                  Task description
                  <textarea
                    maxLength={50000}
                    value={description}
                    onChange={(event) => setDescription(event.target.value)}
                  />
                </label>
              </>
            )}
            <div className="direct-fields">
              <div className="field">
                Repository
                <Select
                  label="Session repository"
                  value={repo?.id || ''}
                  options={[
                    { value: '', label: 'Choose a repository', disabled: true },
                    ...repos.map((r) => ({ value: r.id, label: r.name, detail: r.path })),
                  ]}
                  onChange={setRepository}
                />
              </div>
              <label className="field">
                Session name{' '}
                <input
                  aria-label="Session name"
                  placeholder="Optional"
                  maxLength={240}
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                />
              </label>
              <button className="primary" disabled={busy || !repo}>
                <Icon name="terminal" size={16} />
                {busy ? 'Creating…' : 'Choose agent'}
              </button>
            </div>
            <p>
              Creates a draft to hold your work. Choose your CLI and confirm before repository setup
              runs. You can return to the draft later.
            </p>
            {error && (
              <p role="alert" className="error">
                {error}
              </p>
            )}
          </>
        )}
      </form>
      <div className="direct-resume">
        <div>
          <h2>Continue in a task</h2>
          <input
            aria-label="Find a task for direct chat"
            placeholder="Search by task, ticket or repository"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setLimit(12);
            }}
          />
        </div>
        <p>Open a fresh terminal or rejoin an open one. Pause running tasks before taking over.</p>
        {hits.length ? (
          <div className="surface">
            {hits.slice(0, limit).map((task) => (
              <button key={task.id} onClick={() => onTalk(task)}>
                <Icon name="terminal" size={18} />
                <span>
                  <strong>{task.title}</strong>
                  <small>
                    {task.directTerminal === 'opening'
                      ? 'Opening terminal · '
                      : task.directTerminal
                        ? 'Rejoin terminal · '
                        : ''}
                    {taskOption(task).detail}
                  </small>
                </span>
                <Icon name="arrow" size={16} />
              </button>
            ))}
          </div>
        ) : (
          <p role="status">{query ? 'No matching tasks.' : 'No available tasks in this view.'}</p>
        )}
        {hits.length > limit && (
          <button type="button" onClick={() => setLimit((l) => l + 20)}>
            Show more
          </button>
        )}
      </div>
    </section>
  );
}
