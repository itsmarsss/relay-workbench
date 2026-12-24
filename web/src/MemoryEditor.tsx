import { ContextDrop } from './ContextDrop';
import { useState } from 'react';
import { Modal } from './Modal';
import { Notice, useMutation } from './Session';
import { Select, type ListOption } from './UI';
import {
  localExpiry,
  memoryPayload,
  memoryState,
  newDraft,
  type Draft,
  type Memory,
} from './memory';
import type { Task } from './types';

export type Edit = { seed?: Draft; row?: Memory; mode?: 'activate' | 'promote' };

function initialDraft({ row, mode }: Edit, taskId: string, tasks: Task[]): Draft {
  if (!row) return newDraft(taskId);
  if (mode !== 'promote') return row;
  if (row.scope === 'project') return { ...row, scope: 'global', targetId: '' };
  const task = tasks.find((t) => t.id === row.targetId);
  return { ...row, scope: 'project', targetId: task?.repository?.id || '' };
}

export function MemoryEditor({
  edit,
  tasks,
  taskOptions,
  repos,
  current,
  selected,
  taskId,
  onClose,
  onSave,
}: {
  edit: Edit;
  tasks: Task[];
  taskOptions: ListOption[];
  repos: ListOption[];
  current: Memory[] | null;
  selected?: Task;
  taskId: string;
  onClose: () => void;
  onSave: () => void;
}) {
  const { row, mode } = edit;
  const [draft, setDraft] = useState(() => edit.seed ?? initialDraft(edit, taskId, tasks));
  const [expiry, setExpiry] = useState(() => localExpiry(row?.expiresAt ?? null));
  const [error, setError] = useState('');
  const mutation = useMutation();
  const latest = current?.find((r) => r.id === row?.id);
  const stale = row && current && latest?.revision !== row.revision;
  const targets = draft.scope === 'task' ? taskOptions : repos;
  const target = targets.find((item) => item.value === draft.targetId);
  const missing = draft.scope !== 'global' && !target;
  const task = draft.scope === 'task' ? tasks.find((t) => t.id === draft.targetId) : undefined;
  const activate = mode === 'activate';
  const approve = row && memoryState(row, Date.now()) === 'proposed';
  const moving = row && (row.scope !== draft.scope || row.targetId !== draft.targetId);
  const action = activate
    ? approve
      ? 'Approve memory'
      : 'Enable memory'
    : moving
      ? 'Move memory'
      : 'Save memory';
  function update(patch: Partial<Draft>) {
    setError('');
    setDraft({ ...draft, ...patch });
  }
  function save() {
    if (stale || missing || mutation.busy) return;
    try {
      const body = memoryPayload(draft, expiry, row, activate);
      void mutation
        .run(
          '/api/memories' + (row ? '/' + encodeURIComponent(row.id) : ''),
          body,
          row ? 'PATCH' : 'POST',
        )
        .then(onSave)
        .catch(() => {});
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Invalid memory.');
    }
  }
  return (
    <Modal
      title={
        activate
          ? approve
            ? 'Review suggestion'
            : 'Enable memory'
          : mode === 'promote'
            ? 'Promote memory'
            : row
              ? 'Edit memory'
              : 'Add memory'
      }
      className="memory-editor"
      onClose={() => {
        if (!mutation.busy) onClose();
      }}
      onSubmit={save}
      footer={
        <>
          <button type="button" onClick={onClose} disabled={mutation.busy}>
            Cancel
          </button>
          <button className="primary" disabled={!!stale || mutation.busy || missing}>
            {mutation.busy ? 'Saving…' : action}
          </button>
        </>
      }
    >
      {stale && (
        <>
          <Notice>
            {latest
              ? 'Another edit was saved. Copy any changes you want to keep, then reopen the latest revision.'
              : 'This memory was deleted. Copy any changes before closing.'}
          </Notice>
          {latest && (
            <details>
              <summary>Compare with revision {latest.revision}</summary>
              <strong>{latest.title}</strong>
              <p>{latest.content}</p>
              <p>{latest.evidence}</p>
            </details>
          )}
        </>
      )}
      <label className="field">
        Title
        <input required value={draft.title} onChange={(e) => update({ title: e.target.value })} />
      </label>
      {!row && (
        <ContextDrop kind="memory" current={draft} onFill={update} disabled={mutation.busy} />
      )}
      <div className="form-grid">
        <div className="field">
          Scope
          <Select
            label="Memory scope"
            value={draft.scope}
            options={[
              { value: 'global', label: 'Global · All work' },
              { value: 'project', label: 'Repository · One codebase' },
              { value: 'task', label: 'Task · One task' },
            ]}
            onChange={(value) => {
              const scope = value as Memory['scope'];
              if (scope === draft.scope) return;
              const fromTask = task || selected;
              update({
                scope,
                targetId:
                  scope === 'global'
                    ? ''
                    : scope === row?.scope
                      ? row.targetId
                      : scope === 'task'
                        ? selected?.id || ''
                        : fromTask?.repository?.id || '',
              });
            }}
          />
        </div>
        <div className="field">
          Kind
          <Select
            label="Memory kind"
            value={draft.kind}
            options={[
              { value: 'observation', label: 'Fact about the code' },
              { value: 'preference', label: 'How you like things done' },
            ]}
            onChange={(kind) => update({ kind: kind as Memory['kind'] })}
          />
        </div>
        {draft.scope !== 'global' && (
          <div className="field">
            {draft.scope === 'task' ? 'Task' : 'Repository'}
            <Select
              label={draft.scope === 'task' ? 'Memory task' : 'Memory repository'}
              value={draft.targetId}
              options={[{ value: '', label: 'Choose a target…', disabled: true }, ...targets]}
              onChange={(targetId) => update({ targetId })}
            />
            {missing && (
              <small>
                {!targets.length
                  ? 'No matching targets available.'
                  : 'Choose a target before saving.'}
              </small>
            )}
          </div>
        )}
        <label className="field">
          Expires (optional)
          <input
            type="datetime-local"
            value={expiry}
            onChange={(e) => {
              setError('');
              setExpiry(e.target.value);
            }}
          />
        </label>
      </div>
      <label className="field">
        Content
        <textarea
          rows={4}
          required
          value={draft.content}
          onChange={(e) => update({ content: e.target.value })}
        />
      </label>
      {task?.latestSummary && !draft.content && (
        <button
          type="button"
          className="text-button"
          onClick={() => update({ content: task.latestSummary! })}
        >
          Use latest task summary
        </button>
      )}
      <label className="field">
        Evidence
        <textarea
          rows={2}
          aria-label="Evidence"
          aria-describedby="memory-evidence-hint"
          placeholder="Optional source or reason, such as docs/setup.md:12"
          value={draft.evidence}
          onChange={(e) => update({ evidence: e.target.value })}
        />
        <small id="memory-evidence-hint">
          Name repository files by path. Relay flags the memory when one changes.
        </small>
      </label>
      {moving && (
        <p className="memory-move">
          This moves the original memory.{' '}
          {draft.scope === 'global'
            ? 'All work will be in scope.'
            : target && 'New scope — ' + target.label}
        </p>
      )}
      <p className="form-note">
        {row && !activate && (row.status !== 'active' || approve)
          ? 'This memory will stay inactive. '
          : row
            ? 'Saving also confirms that this is still true. '
            : ''}
        Keep credentials out. A memory is context and never grants permission.
      </p>
      {(error || mutation.error) && <Notice>{error || mutation.error}</Notice>}
    </Modal>
  );
}
