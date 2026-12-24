import { useState } from 'react';
import { Markdown } from './Markdown';
import { Modal } from './Modal';
import { Notice, useMutation } from './Session';
import { Select, type ListOption } from './UI';
import {
  byteLength,
  limits,
  newSkill,
  placeNames,
  reviewed,
  skillExamples,
  skillPayload,
  styleExamples,
  type SkillDraft,
  type SkillEntry,
  type SkillKind,
  type SkillProposal,
} from './skills';

export type SkillEdit = {
  kind: SkillKind;
  row?: SkillEntry;
  proposal?: SkillProposal;
  imported?: { draft: SkillDraft; notes: string[] };
};

function initial({ kind, row, proposal, imported }: SkillEdit): SkillDraft {
  if (proposal) {
    const { scope, targetId, name, description, content } = proposal;
    return { ...newSkill('skill'), scope, targetId, name, description, content };
  }
  if (imported) return imported.draft;
  if (row) return { ...row, enabled: row.enabled || !reviewed(row) };
  return newSkill(kind);
}

const nouns = { style: 'style', instruction: 'instruction', skill: 'skill' };

export function SkillEditor({
  edit,
  current,
  repos,
  defaultStyle,
  onClose,
  onSave,
}: {
  edit: SkillEdit;
  current: SkillEntry[];
  repos: ListOption[];
  defaultStyle: string;
  onClose: () => void;
  onSave: (message: string) => void;
}) {
  const { kind, row, proposal, imported } = edit;
  const [draft, setDraft] = useState(() => initial(edit));
  const [preview, setPreview] = useState(false);
  const [error, setError] = useState('');
  const mutation = useMutation();
  const latest = current.find((item) => item.id === row?.id);
  const stale = !!row && latest?.revision !== row.revision;
  const review = !!proposal || (!!row && !reviewed(row));
  const size = byteLength(draft.content);
  const sample = styleExamples.find((item) => item.content === draft.content)?.sample;
  const noun = nouns[kind];
  function update(patch: Partial<SkillDraft>) {
    setError('');
    setDraft({ ...draft, ...patch });
  }
  function save() {
    if (stale || mutation.busy) return;
    try {
      const body = skillPayload(draft, row, proposal?.id);
      void mutation
        .run('/api/skills' + (row ? '/' + row.id : ''), body, row ? 'PATCH' : 'POST')
        .then(() =>
          onSave(
            draft.enabled
              ? 'Saved. It applies from the next run or message.'
              : 'Saved and turned off.',
          ),
        )
        .catch(() => {});
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Check the fields.');
    }
  }
  const title =
    kind === 'style'
      ? 'How agents write to you'
      : review
        ? 'Review ' + noun
        : (row ? 'Edit ' : imported ? 'Import ' : 'Add ') + noun;
  return (
    <Modal
      title={title}
      className="skill-editor"
      onClose={() => {
        if (!mutation.busy) onClose();
      }}
      onSubmit={save}
      footer={
        <>
          <label className="check-row">
            <input
              type="checkbox"
              checked={draft.enabled}
              onChange={(event) => update({ enabled: event.target.checked })}
            />
            Turned on
          </label>
          <button type="button" onClick={onClose} disabled={mutation.busy}>
            Cancel
          </button>
          <button className="primary" disabled={stale || mutation.busy}>
            {mutation.busy ? 'Saving…' : review ? 'Approve this text' : 'Save ' + noun}
          </button>
        </>
      }
    >
      {stale && (
        <Notice>
          This {noun} changed or was deleted. Copy anything you want to keep, then reopen it.
        </Notice>
      )}
      {proposal && (
        <p className="skill-note">
          <strong>
            {row ? 'An agent suggests a new version.' : 'An agent suggests this skill.'}
          </strong>{' '}
          {proposal.reason}
          {row && row.version !== proposal.baseVersion && (
            <>
              {' '}
              It was written against version {proposal.baseVersion}; yours is now {row.version}.
            </>
          )}
        </p>
      )}
      {!proposal && review && (
        <p className="skill-note">
          This came from another Relay. Read the text before you turn it on: agents will follow it.
        </p>
      )}
      {imported && (
        <div className="skill-note">
          Read the text before you turn it on: agents will follow it.
          {imported.notes.map((note) => (
            <p key={note}>{note}</p>
          ))}
        </div>
      )}
      {proposal && row && (
        <details>
          <summary>Compare with your version {row.version}</summary>
          <p>{row.description}</p>
          <pre className="skill-text">{row.content}</pre>
        </details>
      )}
      {kind === 'style' && (
        <p className="form-note">
          This replaces Relay’s built-in style for summaries, answers and questions, in every stage
          and chat. It changes wording and length, not checks, approvals or the detail agents pass
          to each other.
        </p>
      )}
      {!row && !proposal && !imported && kind !== 'instruction' && (
        <div className="field">
          Start from
          <Select
            label="Example"
            value={
              (kind === 'style'
                ? styleExamples.find((item) => item.content === draft.content)
                : skillExamples.find((item) => item.content === draft.content)
              )?.name || ''
            }
            options={[
              { value: '', label: 'Blank' },
              ...(kind === 'style' ? styleExamples : skillExamples).map((item) => ({
                value: item.name,
                label: item.name,
                ...('description' in item ? { detail: item.description } : {}),
              })),
            ]}
            onChange={(name) => {
              if (kind === 'style')
                update({
                  content: styleExamples.find((item) => item.name === name)?.content || '',
                });
              else {
                const {
                  name: slug,
                  description,
                  content,
                } = skillExamples.find((item) => item.name === name) || newSkill('skill');
                update({ name: slug, description, content });
              }
            }}
          />
        </div>
      )}
      {kind !== 'style' && (
        <>
          <div className="form-grid">
            <label className="field">
              {kind === 'skill' ? 'Name' : 'Title'}
              <input
                required
                value={draft.name}
                readOnly={!!proposal && !!row}
                placeholder={kind === 'skill' ? 'update-api-client' : ''}
                onChange={(event) => update({ name: event.target.value })}
              />
            </label>
            <div className="field">
              Applies to
              <Select
                label="Applies to"
                value={draft.scope === 'global' ? '' : draft.targetId}
                options={[
                  { value: '', label: 'All work' },
                  ...repos.map((repo) => ({ ...repo, detail: 'Repository' })),
                  ...(draft.targetId && !repos.some((repo) => repo.value === draft.targetId)
                    ? [{ value: draft.targetId, label: 'Unavailable repository' }]
                    : []),
                ]}
                onChange={(targetId) =>
                  update({ targetId, scope: targetId ? 'repository' : 'global' })
                }
              />
            </div>
          </div>
          {kind === 'skill' && (
            <label className="field">
              When to use it
              <input
                required
                value={draft.description}
                placeholder="Use when the API schema changed and the client must follow."
                onChange={(event) => update({ description: event.target.value })}
              />
              <small>
                Agents see this line and the name, and read the full text only when it fits.
              </small>
            </label>
          )}
          {kind === 'instruction' && (
            <fieldset>
              <legend>Stages · none selected means everywhere</legend>
              <div className="choice-row">
                {Object.entries(placeNames).map(([place, name]) => (
                  <label
                    key={place}
                    className={draft.stages.includes(place) ? 'choice selected' : 'choice'}
                  >
                    <input
                      type="checkbox"
                      checked={draft.stages.includes(place)}
                      onChange={(event) =>
                        update({
                          stages: event.target.checked
                            ? Object.keys(placeNames).filter(
                                (key) => key === place || draft.stages.includes(key),
                              )
                            : draft.stages.filter((key) => key !== place),
                        })
                      }
                    />
                    {name}
                  </label>
                ))}
              </div>
            </fieldset>
          )}
        </>
      )}
      <div className="field-heading skill-heading">
        <label htmlFor="skill-content">
          {kind === 'skill' ? 'How to do it' : kind === 'style' ? 'Style' : 'Instruction'}
        </label>
        <button type="button" aria-pressed={preview} onClick={() => setPreview(!preview)}>
          {preview ? 'Edit' : 'Preview'}
        </button>
      </div>
      {preview ? (
        <div className="markdown-preview">
          <Markdown text={draft.content || 'Nothing to preview.'} />
        </div>
      ) : (
        <div className="field">
          <textarea
            id="skill-content"
            required
            rows={kind === 'skill' ? 14 : 6}
            value={draft.content}
            placeholder={
              kind === 'instruction' ? 'Never add a dependency without asking me first.' : ''
            }
            onChange={(event) => update({ content: event.target.value })}
          />
        </div>
      )}
      <p className="form-note" data-over={size > limits[kind]}>
        {size.toLocaleString()} of {limits[kind].toLocaleString()} bytes. Keep credentials out.
        {kind !== 'style' &&
          ' Agents follow this as your direction. It cannot approve anything or skip a check.'}
      </p>
      {kind === 'style' &&
        (sample ? (
          <div className="skill-sample">
            <strong>Example of a result in this style</strong>
            <Markdown text={sample} />
          </div>
        ) : (
          <p className="form-note">
            Choose an example to see a sample result. Your own wording shows in the next result.
          </p>
        ))}
      {kind === 'style' && !!defaultStyle && (
        <details>
          <summary>Relay’s built-in style</summary>
          <pre className="skill-text">{defaultStyle}</pre>
        </details>
      )}
      {(error || mutation.error) && <Notice>{error || mutation.error}</Notice>}
    </Modal>
  );
}
