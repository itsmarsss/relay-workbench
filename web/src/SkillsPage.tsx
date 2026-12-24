import { useMemo, useRef, useState } from 'react';
import { Markdown } from './Markdown';
import { Modal } from './Modal';
import { Notice, useMutation, useResource, useSession } from './Session';
import { SkillEditor, type SkillEdit } from './SkillEditor';
import { GivenList } from './TaskSkills';
import { Icon, Select, matchesQuery } from './UI';
import { ago } from './presentation';
import {
  isOn,
  parseSkillFile,
  placeNames,
  placesText,
  reviewed,
  useText,
  type GivenSkills,
  type SkillEntry,
  type SkillLibrary,
  type SkillProposal,
} from './skills';
import type { Task } from './types';

export function SkillsPage({ tasks }: { tasks: Task[] }) {
  const taskId = new URLSearchParams(location.hash.split('?')[1]).get('task') || '';
  return taskId ? (
    <SkillPreview key={taskId} tasks={tasks} taskId={taskId} />
  ) : (
    <SkillLibraryView tasks={tasks} />
  );
}

function TaskSelect({ tasks, value }: { tasks: Task[]; value: string }) {
  return (
    <Select
      label="Preview for task"
      value={value}
      options={[
        { value: '', label: 'Preview for a task…', detail: 'See what its next stage receives' },
        ...tasks.map((task) => ({
          value: task.id,
          label: task.title,
          detail: [task.repository?.name, task.id.slice(0, 8)].filter(Boolean).join(' · '),
        })),
      ]}
      onChange={(id) => {
        location.hash = id ? 'skills?task=' + id : 'skills';
      }}
    />
  );
}

// The exact text one run would receive now, from the same code that builds the prompt.
function SkillPreview({ tasks, taskId }: { tasks: Task[]; taskId: string }) {
  const [place, setPlace] = useState('');
  const preview = useResource<GivenSkills & { place: string; prompt: string; bytes: number }>(
    '/api/tasks/' + encodeURIComponent(taskId) + '/skills' + (place ? '?place=' + place : ''),
  );
  const data = preview.data;
  return (
    <section className="memory-library skills-page">
      <div className="page-title">
        <h1>Skills</h1>
        <p>What a run on this task receives now. A running stage keeps what it started with.</p>
      </div>
      <div className="memory-tools">
        <TaskSelect tasks={tasks} value={taskId} />
        <Select
          label="Stage"
          value={place || data?.place || ''}
          options={Object.entries(placeNames).map(([value, label]) => ({ value, label }))}
          onChange={setPlace}
        />
        <a href={'#task/' + taskId + '/overview'}>
          Open task <Icon name="arrow" size={14} />
        </a>
        <a href="#skills">View all skills</a>
      </div>
      {preview.error && <Notice>{preview.error}</Notice>}
      {data &&
        (data.prompt ? (
          <>
            {!!data.omitted?.length && (
              <p className="skill-note" role="status">
                {data.omitted.length} left out. The agent is told which and why.
              </p>
            )}
            <div className="surface skill-given">
              <GivenList value={data} />
            </div>
            <h2 className="skills-heading">
              Exact text <span>{data.bytes.toLocaleString()} bytes</span>
            </h2>
            <pre className="skill-text" tabIndex={0} aria-label="Exact text">
              {data.prompt}
            </pre>
          </>
        ) : (
          <div className="empty-state">
            <h2>Nothing applies here</h2>
            <p>No custom instruction or skill that is on fits this task and stage.</p>
          </div>
        ))}
    </section>
  );
}

function SkillLibraryView({ tasks }: { tasks: Task[] }) {
  const { bootstrap } = useSession();
  const library = useResource<SkillLibrary>('/api/skills');
  const mutation = useMutation();
  const file = useRef<HTMLInputElement>(null);
  const [edit, setEdit] = useState<SkillEdit | null>(null);
  const [remove, setRemove] = useState<SkillEntry | null>(null);
  const [query, setQuery] = useState('');
  const [scope, setScope] = useState('');
  const [notice, setNotice] = useState('');
  const [failure, setFailure] = useState('');
  const repos = useMemo(
    () =>
      (bootstrap?.config.repositories || []).map((repo) => ({ value: repo.id, label: repo.name })),
    [bootstrap?.config.repositories],
  );
  const titles = useMemo(() => new Map(tasks.map((task) => [task.id, task.title])), [tasks]);
  const entries = library.data?.entries || [];
  const proposals = library.data?.proposals || [];
  const target = (row: { scope: string; targetId: string }) =>
    row.scope === 'global'
      ? 'All work'
      : repos.find((repo) => repo.value === row.targetId)?.label ||
        'Unavailable · ' + row.targetId.slice(0, 8);
  const shown = entries.filter(
    (row) =>
      (!scope || (scope === 'global' ? row.scope === 'global' : row.targetId === scope)) &&
      matchesQuery([row.name, row.description, row.content, target(row)].join(' '), query),
  );
  const instructions = shown.filter((row) => row.kind === 'instruction');
  const skills = shown.filter((row) => row.kind === 'skill');
  const style = entries.find((row) => row.kind === 'style');
  const filtered = !!query || !!scope;
  function start(next: SkillEdit) {
    setNotice('');
    setFailure('');
    mutation.clearError();
    setEdit(next);
  }
  function done(message: string) {
    setEdit(null);
    setRemove(null);
    setNotice(message);
    void library.refresh();
  }
  function act(path: string, body: object, method: string, message: string) {
    setNotice('');
    void mutation
      .run(path, body, method)
      .then(() => done(message))
      .catch(() => void library.refresh());
  }
  const toggle = (row: SkillEntry) =>
    act(
      '/api/skills/' + row.id,
      { revision: row.revision, enabled: !row.enabled },
      'PATCH',
      row.enabled
        ? 'Turned off. A run already going keeps what it started with.'
        : 'Turned on. It applies from the next run or message.',
    );
  async function read(picked?: File) {
    if (!picked) return;
    try {
      if (picked.size > 256 * 1024) throw new Error('Choose a Markdown file of up to 256 KiB.');
      const text = new TextDecoder('utf-8', { fatal: true }).decode(await picked.arrayBuffer());
      start({ kind: 'skill', imported: parseSkillFile(text, picked.name) });
    } catch (error) {
      setFailure(
        error instanceof TypeError
          ? 'This file is not plain text.'
          : error instanceof Error
            ? error.message
            : 'Could not read the file.',
      );
    }
  }
  function recent(row: SkillEntry) {
    const [last] = row.uses;
    if (!last) return <span>Not used yet</span>;
    return (
      <details>
        <summary>Last used · {ago(last.at)}</summary>
        <ul>
          {row.uses.map((use, index) => (
            <li key={index}>
              {use.taskId && titles.has(use.taskId) ? (
                <a href={'#task/' + use.taskId + '/overview'}>{titles.get(use.taskId)}</a>
              ) : use.taskId ? (
                'A removed task'
              ) : (
                'Relay chat'
              )}{' '}
              · {useText(use)} · {ago(use.at)}
            </li>
          ))}
        </ul>
      </details>
    );
  }
  function entry(row: SkillEntry) {
    const on = isOn(row);
    return (
      <article className="memory-entry" key={row.id}>
        <h3>{row.kind === 'style' ? 'Your style' : row.name}</h3>
        {row.kind === 'skill' ? (
          <p className="skill-description">{row.description}</p>
        ) : (
          <Markdown text={row.content} breaks parentHeading={3} />
        )}
        <div className="memory-provenance">
          <span
            className="memory-state"
            data-state={on ? 'active' : reviewed(row) ? '' : 'proposed'}
          >
            {on ? 'On' : reviewed(row) ? 'Off' : 'Imported · needs review'}
          </span>
          {row.kind !== 'style' && <span>{target(row)}</span>}
          <span>{placesText(row)}</span>
          <span>Version {row.version}</span>
          {row.source.type === 'agent' && <span>Suggested by an agent</span>}
          {recent(row)}
          {row.kind === 'skill' && (
            <details>
              <summary>Read the text</summary>
              <Markdown text={row.content} parentHeading={3} />
            </details>
          )}
        </div>
        <div className="memory-actions">
          {reviewed(row) ? (
            <button
              disabled={mutation.busy}
              aria-label={
                row.kind === 'style' && row.enabled
                  ? undefined
                  : (row.enabled ? 'Turn off ' : 'Turn on ') + row.name
              }
              onClick={() => toggle(row)}
            >
              {row.enabled
                ? row.kind === 'style'
                  ? 'Use Relay’s default'
                  : 'Turn off'
                : 'Turn on'}
            </button>
          ) : (
            <button
              className="primary"
              disabled={mutation.busy}
              aria-label={'Review ' + row.name}
              onClick={() => start({ kind: row.kind, row })}
            >
              Review
            </button>
          )}
          {reviewed(row) && (
            <button
              disabled={mutation.busy}
              aria-label={'Edit ' + row.name}
              onClick={() => start({ kind: row.kind, row })}
            >
              Edit
            </button>
          )}
          <button
            className="danger text-button"
            disabled={mutation.busy}
            aria-label={'Delete ' + row.name}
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
  }
  function suggestion(row: SkillProposal) {
    const existing = entries.find((item) => item.id === row.skillId);
    const gone = !!row.skillId && !existing;
    return (
      <article className="memory-entry" key={row.id}>
        <h3>{row.name}</h3>
        <p className="skill-description">{row.reason}</p>
        <div className="memory-provenance">
          <span className="memory-state" data-state="proposed">
            {gone
              ? 'The skill it changes was deleted'
              : existing
                ? 'New version of your skill'
                : 'New skill'}
          </span>
          <span>{target(row)}</span>
          {row.source.taskId && titles.has(row.source.taskId) && (
            <a href={'#task/' + row.source.taskId + '/overview'}>{titles.get(row.source.taskId)}</a>
          )}
          <span>{ago(row.createdAt)}</span>
        </div>
        <div className="memory-actions">
          {!gone && (
            <button
              className="primary"
              disabled={mutation.busy}
              aria-label={'Review ' + row.name}
              onClick={() => start({ kind: 'skill', row: existing, proposal: row })}
            >
              Review
            </button>
          )}
          <button
            disabled={mutation.busy}
            aria-label={'Dismiss ' + row.name}
            onClick={() =>
              act('/api/skill-proposals/' + row.id, {}, 'DELETE', 'Suggestion dismissed.')
            }
          >
            Dismiss
          </button>
        </div>
      </article>
    );
  }
  return (
    <section className="memory-library skills-page">
      <div className="page-title">
        <h1>Skills</h1>
        <p>
          <a href="#memory">Memory</a> is what agents should know. Instructions and skills are how
          you want them to work.
        </p>
        <div className="skills-actions">
          <button disabled={!library.data} onClick={() => file.current?.click()}>
            Import SKILL.md
          </button>
          <button disabled={!library.data} onClick={() => start({ kind: 'instruction' })}>
            <Icon name="plus" size={16} />
            Add instruction
          </button>
          <button
            className="primary"
            disabled={!library.data}
            onClick={() => start({ kind: 'skill' })}
          >
            <Icon name="plus" size={16} />
            Add skill
          </button>
          <input
            ref={file}
            type="file"
            hidden
            accept=".md,.markdown,.txt,text/markdown,text/plain"
            aria-label="Skill file"
            onChange={(event) => {
              const picked = event.target.files?.[0];
              event.target.value = '';
              void read(picked);
            }}
          />
        </div>
      </div>
      <div className="memory-tools">
        <input
          type="search"
          aria-label="Search skills"
          placeholder="Search names and text…"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
        />
        <Select
          label="Filter by scope"
          value={scope}
          options={[
            { value: '', label: 'Everything' },
            { value: 'global', label: 'All work' },
            ...repos.map((repo) => ({ ...repo, detail: 'Repository' })),
          ]}
          onChange={setScope}
        />
        <TaskSelect tasks={tasks} value="" />
      </div>
      {notice && (
        <p className="memory-notice" role="status">
          {notice}
        </p>
      )}
      {(failure || library.error) && <Notice>{failure || library.error}</Notice>}
      {!remove && !edit && mutation.error && <Notice>{mutation.error}</Notice>}
      {!library.data && !library.error && <p role="status">Loading skills…</p>}
      {library.data && (
        <>
          {!!proposals.length && (
            <>
              <h2 className="skills-heading">
                Suggested by agents <span>Inactive until you approve the text</span>
              </h2>
              <div className="memory-list">{proposals.map(suggestion)}</div>
            </>
          )}
          {!filtered && (
            <>
              <h2 className="skills-heading">
                How agents write to you <span>All stages and chats</span>
              </h2>
              <div className="memory-list">
                {style ? (
                  entry(style)
                ) : (
                  <article className="memory-entry">
                    <h3>Relay’s built-in style</h3>
                    <div className="memory-actions">
                      <button onClick={() => start({ kind: 'style' })}>Write your own</button>
                    </div>
                  </article>
                )}
              </div>
            </>
          )}
          <h2 className="skills-heading">
            Instructions <span>Always followed where they apply</span>
          </h2>
          {instructions.length ? (
            <div className="memory-list">{instructions.map(entry)}</div>
          ) : (
            <p className="skills-empty">
              {filtered
                ? 'No matching instructions.'
                : 'None yet. Write a short rule for all work, one repository or chosen stages.'}
            </p>
          )}
          <h2 className="skills-heading">
            Skills <span>Read when the description fits, or type /name in a chat</span>
          </h2>
          {skills.length ? (
            <div className="memory-list">{skills.map(entry)}</div>
          ) : (
            <p className="skills-empty">
              {filtered
                ? 'No matching skills.'
                : 'None yet. Write how to do something once, start from an example or import a SKILL.md file.'}
            </p>
          )}
          <p className="form-note">
            Agents already find a repository’s own skills, AGENTS.md and CLAUDE.md through their
            CLIs. You do not need to copy them here.
          </p>
        </>
      )}
      {edit && (
        <SkillEditor
          edit={edit}
          current={entries}
          repos={repos}
          defaultStyle={library.data?.defaultStyle || ''}
          onClose={() => setEdit(null)}
          onSave={done}
        />
      )}
      {remove && (
        <Modal
          title={'Delete ' + (remove.kind === 'style' ? 'your style' : remove.kind) + '?'}
          className="is-small"
          onClose={() => {
            if (!mutation.busy) setRemove(null);
          }}
          onSubmit={() =>
            act('/api/skills/' + remove.id, { revision: remove.revision }, 'DELETE', 'Deleted.')
          }
          footer={
            <>
              <button type="button" disabled={mutation.busy} onClick={() => setRemove(null)}>
                Cancel
              </button>
              <button className="danger" disabled={mutation.busy}>
                Delete
              </button>
            </>
          }
        >
          <p>
            {remove.kind === 'style'
              ? 'Agents go back to Relay’s built-in style.'
              : `Delete “${remove.name}”? Tasks that require it run without it and say so.`}{' '}
            This cannot be undone.
          </p>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </section>
  );
}
