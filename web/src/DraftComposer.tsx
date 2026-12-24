import { ContextDrop } from './ContextDrop';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import type { Project } from './projects';
import { projectFields, projectOptions } from './project-links';
import { Select } from './UI';
import { SkillPicker } from './SkillPicker';
import type { ChatDraft } from './Session';
import { Modal } from './Modal';
import { MarkdownEditor } from './MarkdownEditor';
import { useImageUpload } from './ImageUpload';
import { draftRequest, jsonObject } from './forms';
import {
  draftProjects,
  importMarker,
  restoredImport,
  type ImportedContext,
  recoveries,
  restoredAgents,
  saveRecovery,
  scopeChanged,
  type Recovery,
} from './draft-recovery';
import { AgentSettings, agentOptions } from './AgentSettings';
import './draft-recovery.css';
import type { ImportedIssue, RelayConfig, Task } from './types';
const lastRepositoriesKey = 'relay-last-repositories';
// A new task starts with the repositories used last time, or the only one there is.
function initialRepositories(config: RelayConfig): string[] {
  const ids = config.repositories.map((repo) => repo.id);
  if (ids.length === 1) return ids;
  try {
    const last: unknown = JSON.parse(localStorage.getItem(lastRepositoriesKey) || '[]');
    if (Array.isArray(last)) return last.filter((id): id is string => ids.includes(id));
  } catch {}
  return [];
}
const presets = [
  { id: 'bugfix', label: 'Bug fix' },
  { id: 'small', label: 'Small change' },
  { id: 'investigate', label: 'Investigate only' },
  { id: 'cross-repo', label: 'Cross-repo feature' },
  { id: '', label: 'Custom' },
];
export function DraftComposer({
  workProjects = [],
  initialProject = '',
  onTalk,
  seed,
  config,
  workflowPreview,
  issueImportPreview,
  onImport,
  onCreate,
  onStart,
  onClose,
  onCreated,
}: {
  workProjects?: Project[];
  initialProject?: string;
  onTalk?: (task: Task) => void;
  seed?: ChatDraft | null;
  config: RelayConfig;
  workflowPreview: boolean;
  issueImportPreview: boolean;
  onImport: (repositoryId: string, ticket: string, signal?: AbortSignal) => Promise<ImportedIssue>;
  onCreate: (request: Record<string, unknown>) => Promise<Task>;
  // Starts the new task's investigation straight away; offered beside Create draft.
  onStart?: (task: Task) => Promise<unknown>;
  onClose: () => void;
  onCreated: (task: Task) => void;
}) {
  const [title, setTitle] = useState(seed?.title || ''),
    [description, setDescription] = useState(seed?.description || ''),
    [ticket, setTicket] = useState(''),
    [projectId, setProjectId] = useState(initialProject),
    [demo, setDemo] = useState(false),
    [requiredSkills, setRequiredSkills] = useState<string[]>([]),
    [projects, setProjects] = useState(() =>
      draftProjects(config, seed ? seed.repositories : initialRepositories(config)),
    ),
    [primary, setPrimary] = useState(() => projects[0]?.id || ''),
    [preset, setPreset] = useState(
      seed ? (seed.repositories.length > 1 ? 'cross-repo' : 'small') : 'bugfix',
    ),
    [advanced, setAdvanced] = useState('{}'),
    [agents, setAgents] = useState(agentOptions),
    [keep, setKeep] = useState(true),
    [saved, setSaved] = useState<Recovery[]>(() => {
      try {
        return recoveries(sessionStorage);
      } catch {
        return [];
      }
    }),
    [recoveryNote, setRecoveryNote] = useState(''),
    [storageError, setStorageError] = useState(''),
    [error, setError] = useState(''),
    [busy, setBusy] = useState(false),
    [importing, setImporting] = useState(false),
    [priorImport, setPriorImport] = useState<ImportedContext | null>(null),
    [query, setQuery] = useState('');
  const changedScope = scopeChanged(projects, config);
  const selected = changedScope ? [] : projects.map((repo) => repo.id);
  const draft = useMemo(
    () => ({
      title,
      projectId,
      description,
      ticket,
      demo,
      projects,
      primary,
      preset,
      advanced,
      agents,
      imported: importMarker(description, priorImport),
    }),
    [
      title,
      projectId,
      description,
      ticket,
      demo,
      projects,
      primary,
      preset,
      advanced,
      agents,
      priorImport,
    ],
  );
  const initial = useRef(draft);
  const unchanged =
    !seed &&
    (draft === initial.current || JSON.stringify(initial.current) === JSON.stringify(draft));
  const slot = useRef<string>();
  const created = useRef(false);
  const issueId = useId();
  const titleInput = useRef<HTMLInputElement>(null);
  const unsaved = !!storageError && keep && !unchanged;
  useEffect(() => {
    if (!unsaved) return;
    const warn = (event: BeforeUnloadEvent) => {
      if (created.current) return;
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [unsaved]);
  function save() {
    if (created.current) return;
    try {
      if (!keep || unchanged) {
        if (slot.current) {
          sessionStorage.removeItem(slot.current);
          const removed = slot.current;
          setSaved((items) => items.filter((item) => item.key !== removed));
          slot.current = undefined;
          setRecoveryNote('');
        }
      } else {
        slot.current = saveRecovery(sessionStorage, draft, slot.current);
      }
      setStorageError('');
    } catch {
      setStorageError(
        keep
          ? 'This tab could not save your changes. Copy your work before closing.'
          : 'This tab could not remove the recovery copy.',
      );
    }
  }
  useEffect(save, [draft, unchanged, keep]);
  function discard(item: Recovery) {
    try {
      sessionStorage.removeItem(item.key);
      setSaved((items) => items.filter((row) => row.key !== item.key));
      setStorageError('');
    } catch {
      setStorageError('This tab could not discard the saved draft.');
    }
  }
  function restore(item: Recovery) {
    slot.current = item.key;
    setKeep(true);
    const row = item.draft;
    setPriorImport(scopeChanged(row.projects, config) ? null : restoredImport(row));
    setTitle(row.title);
    setProjectId(row.projectId || '');
    setDescription(row.description);
    setTicket(row.ticket);
    setDemo(row.demo);
    setProjects(row.projects);
    setPrimary(row.primary);
    setPreset(row.preset);
    setAdvanced(row.advanced);
    const restored = restoredAgents(row.agents, config);
    setAgents(restored.agents);
    setSaved((items) => items.filter((entry) => entry.key !== item.key));
    setRecoveryNote(
      restored.changed
        ? 'An agent was disabled. Review the default routing before creating this task.'
        : 'Restored from this tab. Review the draft before creating the task.',
    );
    setError('');
    setQuery('');
    titleInput.current?.focus();
  }
  const importController = useRef<AbortController | null>(null);
  const uploads = useImageUpload((text) => setDescription((value) => value + text));
  function close() {
    if (busy) return;
    if (
      unsaved &&
      !window.confirm('This tab could not save your latest changes. Close and lose those edits?')
    )
      return;
    importController.current?.abort();
    onClose();
  }
  const current = useRef({ title, description, ticket, primary });
  current.current = { title, description, ticket, primary };
  useEffect(() => () => importController.current?.abort(), []);
  const primaryProfile = !changedScope
    ? config.repositories.find((repository) => repository.id === primary)
    : undefined;
  const hasImporter =
    !!primaryProfile?.issueCommand && typeof primaryProfile.issueCommand === 'object';
  async function importContext() {
    if (!primary || !ticket.trim() || importing || busy) return;
    const repositoryId = primary,
      reference = ticket.trim(),
      controller = new AbortController();
    importController.current = controller;
    setImporting(true);
    setError('');

    try {
      const result = await onImport(repositoryId, reference, controller.signal);
      if (current.current.primary !== repositoryId || current.current.ticket.trim() !== reference) {
        throw new Error('Repository or issue changed while importing. Try again.');
      }
      const previous = priorImport;
      const sameIssue =
        previous?.repositoryId === repositoryId && previous.references.includes(reference);
      const existing = current.current.description;
      const prefix =
        sameIssue && previous?.description && existing.endsWith(previous.description)
          ? existing.slice(0, -previous.description.length)
          : existing.trim() && result.description
            ? `${existing.trimEnd()}\n\n---\n\n`
            : existing;
      const nextDescription = prefix + result.description;
      if (nextDescription.length > 50000)
        throw new Error('Combined description exceeds 50,000 characters. Existing text was kept.');
      if (!current.current.title.trim() || (sameIssue && current.current.title === previous?.title))
        setTitle(result.title);
      setDescription(nextDescription);
      setTicket(result.ticket);
      setPriorImport({
        repositoryId,
        references: [reference, result.ticket],
        description: result.description,
        title: result.title,
        warnings: result.warnings,
      });
    } catch (failure) {
      if (!(failure instanceof DOMException && failure.name === 'AbortError'))
        setError(failure instanceof Error ? failure.message : 'Could not import issue context.');
    } finally {
      if (importController.current === controller) importController.current = null;
      setImporting(false);
    }
  }
  function choose(id: string, checked: boolean) {
    const next = checked ? [...selected, id] : selected.filter((item) => item !== id);
    setProjects(draftProjects(config, next));
    if (!next.includes(primary)) setPrimary(next[0] || '');
  }
  return (
    <Modal
      title="New task"
      onClose={close}
      onSubmit={async (event) => {
        event.preventDefault();
        const talk =
          (event.nativeEvent as SubmitEvent).submitter?.getAttribute('data-direct') === 'true';
        const start =
          (event.nativeEvent as SubmitEvent).submitter?.getAttribute('data-start') === 'true';
        if (busy || importing || uploads.busy) return;
        const fields = event.currentTarget.querySelector<HTMLElement>('.editor-modal-body');
        setError('');
        try {
          if (changedScope && !demo) throw new Error('Choose your repositories again.');
          const request = draftRequest(
            {
              title,
              description,
              ticket,
              demo,
              repositories: selected,
              primary,
              preset: preset || null,
              advanced: JSON.stringify({ ...jsonObject(advanced), ...agents }),
            },
            config,
          );
          setBusy(true);
          // A late edit must never be cleared with the submitted version.
          if (fields) fields.inert = true;
          const task = await onCreate({
            ...request,
            ...projectFields(workProjects, projectId),
            ...(requiredSkills.length ? { requiredSkills } : {}),
          });
          created.current = true;
          try {
            if (slot.current) sessionStorage.removeItem(slot.current);
          } catch {}
          try {
            if (!demo) localStorage.setItem(lastRepositoriesKey, JSON.stringify(selected));
          } catch {}
          if (talk && onTalk && !demo) {
            onTalk(task);
            return;
          }
          if (start && onStart) await onStart(task).catch(() => {});
          onCreated(task);
        } catch (failure) {
          setError(failure instanceof Error ? failure.message : 'Could not create task.');
        } finally {
          if (fields) fields.inert = false;
          setBusy(false);
        }
      }}
      footer={
        <>
          <span className="form-note">
            {keep && !unchanged && !storageError && 'Saved in this tab. '}
            {workflowPreview
              ? 'Plans and results wait for your approval.'
              : 'Creates a draft. Agent execution is still being ported.'}
          </span>
          <button type="button" onClick={close} disabled={busy}>
            Cancel
          </button>
          {/* First in the form, so Enter does what the highlighted button says; shown last. */}
          {onStart && workflowPreview && (
            <button
              className="primary draft-start"
              type="submit"
              data-start="true"
              disabled={busy || importing || uploads.busy || (changedScope && !demo)}
            >
              {busy ? 'Starting…' : 'Create and start'}
            </button>
          )}
          {onTalk && workflowPreview && !demo && selected.length > 0 && (
            <button
              type="submit"
              data-direct="true"
              disabled={busy || importing || uploads.busy || changedScope}
              title="Create a draft and talk to your CLI directly, with its own permissions, instead of starting the workflow"
            >
              Create and chat
            </button>
          )}
          <button
            type="submit"
            className={onStart && workflowPreview ? undefined : 'primary'}
            disabled={busy || importing || uploads.busy || (changedScope && !demo)}
          >
            {busy ? 'Creating…' : 'Create draft'}
          </button>
        </>
      }
    >
      {seed && (
        <p className="form-note">
          From a conversation. Review the suggested work, remove any private details and check the
          repositories before starting.
        </p>
      )}
      {unchanged && !!saved.length && (
        <fieldset className="draft-recoveries">
          <legend>Unfinished in this tab</legend>
          <p className="form-note">
            Restore a draft or start a separate one below. Only this tab keeps unfinished work.
          </p>
          <div className="draft-recovery-list">
            {saved.map((item) => (
              <div
                key={item.key}
                role="group"
                aria-label={item.draft.title || item.draft.ticket || 'Untitled draft'}
                className="draft-recovery-row"
              >
                <div>
                  <strong>{item.draft.title || item.draft.ticket || 'Untitled draft'}</strong>
                  {item.draft.ticket && item.draft.title && (
                    <span className="draft-preview">{item.draft.ticket}</span>
                  )}
                  {item.draft.description && (
                    <span className="draft-preview">{item.draft.description.slice(0, 160)}</span>
                  )}
                  <div className="form-note">
                    {item.draft.demo
                      ? 'Demo'
                      : item.draft.projects.map((repo) => repo.name).join(' + ') ||
                        'No repository'}{' '}
                    · {new Date(item.at).toLocaleString()}
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => restore(item)}
                  disabled={busy || importing || uploads.busy}
                >
                  Restore
                </button>
                <button type="button" onClick={() => discard(item)}>
                  Discard
                </button>
              </div>
            ))}
          </div>
        </fieldset>
      )}
      {storageError && (
        <p role="alert" className="error">
          {storageError}{' '}
          {unsaved && (
            <button type="button" onClick={save}>
              Retry save
            </button>
          )}
        </p>
      )}
      {recoveryNote && (
        <p role="status" className="form-note">
          {recoveryNote}
        </p>
      )}
      {changedScope && !demo && (
        <p className="error" role="alert">
          Repository profiles changed. Select your repositories again and review dependency
          overrides before creating this task.
        </p>
      )}
      {error && (
        <p className="error" role="status">
          {error}
        </p>
      )}
      <label className="field">
        Title
        <input
          ref={titleInput}
          value={title}
          onChange={(event) => setTitle(event.target.value)}
          maxLength={240}
          required
          autoFocus
        />
      </label>
      <ContextDrop
        kind="task"
        current={{ title, description, ticket }}
        disabled={busy || importing || uploads.busy}
        onFill={(fields) => {
          if (fields.title) setTitle(fields.title);
          if (fields.description) setDescription(fields.description);
          if (fields.ticket) setTicket(fields.ticket);
        }}
      />
      <MarkdownEditor value={description} onChange={setDescription} uploads={uploads} />
      {demo ? (
        <p className="form-note">Demo task: simulated agents, no repository.</p>
      ) : (
        <fieldset>
          <legend>{config.repositories.length === 1 ? 'Repository' : 'Repositories'}</legend>
          {config.repositories.length > 5 && (
            <input
              aria-label="Filter repositories"
              type="search"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder="Filter repositories…"
            />
          )}
          {config.repositories.length === 0 ? (
            <p className="form-note">Add a repository profile first, or create a demo draft.</p>
          ) : (
            <div className="repository-choices">
              {config.repositories
                .filter((repo) =>
                  `${repo.name} ${repo.path}`.toLowerCase().includes(query.toLowerCase()),
                )
                .map((repo) => (
                  <div key={repo.id} className="repository-choice" title={repo.path}>
                    <label className="check-row">
                      <input
                        type="checkbox"
                        checked={selected.includes(repo.id)}
                        onChange={(event) => choose(repo.id, event.target.checked)}
                      />
                      <span>
                        {repo.name}
                        {/* Two profiles with one name are told apart by their folder. */}
                        {config.repositories.some(
                          (other) => other !== repo && other.name === repo.name,
                        ) && <small> · {repo.path.split('/').filter(Boolean).pop()}</small>}
                      </span>
                    </label>
                    {selected.includes(repo.id) && selected.length > 1 && (
                      <label className="check-row">
                        <input
                          type="radio"
                          name="primary"
                          checked={primary === repo.id}
                          onChange={() => setPrimary(repo.id)}
                        />
                        Primary
                      </label>
                    )}
                  </div>
                ))}
            </div>
          )}
        </fieldset>
      )}
      <div className="form-grid">
        <div className="field">
          <label htmlFor={issueId}>Issue link or reference</label>
          <div className="issue-import">
            <input
              id={issueId}
              value={ticket}
              onChange={(event) => setTicket(event.target.value)}
              maxLength={2000}
            />
            {issueImportPreview && !demo && (
              <button
                type="button"
                aria-label={importing ? 'Importing…' : 'Import issue context'}
                title="Imports the issue and its discussion into the description"
                disabled={!primary || !hasImporter || !ticket.trim() || importing || busy}
                onClick={() => void importContext()}
              >
                {importing ? 'Importing…' : 'Import'}
              </button>
            )}
          </div>
          {issueImportPreview && !demo && ticket.trim() && (!primary || !hasImporter) && (
            <small>
              {primary
                ? 'To import it, add an issue import command to this repository.'
                : 'To import it, choose a repository.'}
            </small>
          )}
          {issueImportPreview &&
            !demo &&
            priorImport?.repositoryId === primary &&
            priorImport.references.includes(ticket.trim()) &&
            priorImport.warnings.map((warning) => (
              <small role="status" key={warning}>
                {warning}
              </small>
            ))}
        </div>
        {(workProjects.some((p) => !p.archived) || projectId) && (
          <div className="field">
            Project
            <Select
              label="Task project"
              value={projectId}
              options={projectOptions(workProjects, projectId)}
              onChange={setProjectId}
            />
          </div>
        )}
      </div>
      <fieldset>
        <legend>Workflow</legend>
        <div className="choice-row">
          {presets.map((item) => (
            <label key={item.id} className={preset === item.id ? 'choice selected' : 'choice'}>
              <input
                type="radio"
                name="preset"
                checked={preset === item.id}
                onChange={() => setPreset(item.id)}
              />
              {item.label}
            </label>
          ))}
        </div>
      </fieldset>
      <SkillPicker
        value={requiredSkills}
        repositories={demo ? [] : selected}
        onChange={setRequiredSkills}
      />
      <div className="form-folds">
        <AgentSettings
          summary="Agents and execution"
          config={config}
          value={agents}
          onChange={setAgents}
        />
        {/* Without a repository a demo is all there is to create, so its option starts in view. */}
        <details open={!config.repositories.length || undefined}>
          <summary>More options</summary>
          <label className="check-row">
            <input
              type="checkbox"
              checked={demo}
              onChange={(event) => setDemo(event.target.checked)}
            />
            Demo · simulated agents, no repository commands
          </label>
          <label className="check-row">
            <input
              type="checkbox"
              checked={keep}
              onChange={(event) => setKeep(event.target.checked)}
            />
            Keep a recovery copy in this tab
          </label>
          <label className="field">
            Repository and dependency overrides (JSON: dependencies, repositorySettings)
            <textarea
              aria-label="Advanced task options"
              className="code-input"
              rows={4}
              value={advanced}
              onChange={(event) => setAdvanced(event.target.value)}
            />
          </label>
        </details>
      </div>
    </Modal>
  );
}
