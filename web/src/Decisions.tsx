import { useState } from 'react';
import { Markdown } from './Markdown';
import { ReviewChanges } from './ReviewChanges';
import { Notice } from './Session';
import { Icon } from './UI';
import {
  effectHeadline,
  evidenceLine,
  operationLabels,
  type DiffSummary,
  type Effect,
  type GatedItem,
  type Proposal,
} from './approvals';

// The artefact a decision acts on, shown wherever the person is asked: the chat proposal card,
// the operator's confirmation card and the approval inbox.

export function DiffLines({ diff }: { diff?: DiffSummary | null }) {
  if (!diff) return null;
  if (diff.error) return <p className="muted">Changes could not be read: {diff.error}</p>;
  if (!diff.summary && !diff.files?.length) return <p className="muted">No file changes.</p>;
  return (
    <details className="decision-diff">
      <summary>{diff.summary || `${diff.files?.length} files`}</summary>
      <pre>
        <code>{(diff.files || []).join('\n')}</code>
      </pre>
    </details>
  );
}

// Tradeoffs are Markdown, often a list of pros and cons.
export function Tradeoffs({ text }: { text?: string }) {
  if (!text) return null;
  return (
    <div className="decision-tradeoffs">
      <span>Tradeoffs</span>
      <Markdown text={text} />
    </div>
  );
}

export function Gates({ effect }: { effect: Pick<Effect, 'verification' | 'review'> }) {
  const verified = evidenceLine('Verified', effect.verification),
    reviewed = evidenceLine('Reviewed', effect.review);
  const met = (line: string) => !line.startsWith('Not') && !line.includes('failing');
  return (
    <div className="result-evidence">
      <span className={met(verified) ? 'gate is-met' : 'gate is-failing'}>{verified}</span>
      <span className={met(reviewed) ? 'gate is-met' : 'gate is-failing'}>{reviewed}</span>
    </div>
  );
}

export function EffectView({
  operation,
  effect,
  before,
  body,
}: {
  operation: string;
  effect?: Effect;
  before?: Record<string, unknown>;
  body?: Record<string, unknown>;
}) {
  const e = effect || {};
  switch (operation) {
    case 'approve':
      return (
        <div className="decision-effect">
          <strong>{e.option?.title || e.option?.id}</strong>
          {e.recommended && <span className="gate is-met">Recommended</span>}
          {e.option?.description && <Markdown text={e.option.description} />}
          <Tradeoffs text={e.option?.tradeoffs} />
          {!!e.optionCount && e.optionCount > 1 && (
            <small className="muted">
              {e.recommended && e.recommendationReason ? `${e.recommendationReason} · ` : ''}
              {e.optionCount - 1} other {e.optionCount === 2 ? 'option' : 'options'} on the task
              page
            </small>
          )}
          {e.note && <p className="muted">Note: {e.note}</p>}
        </div>
      );
    case 'accept':
      return (
        <div className="decision-effect">
          {e.summary && <Markdown text={e.summary} />}
          <Gates effect={e} />
          <DiffLines diff={e.diff} />
        </div>
      );
    case 'publish':
      return (
        <div className="decision-effect">
          <dl className="decision-facts">
            {e.repository && (
              <>
                <dt>Repository</dt>
                <dd>{e.repository}</dd>
              </>
            )}
            {e.branch && (
              <>
                <dt>Branch</dt>
                <dd>
                  <code>{e.branch}</code>
                </dd>
              </>
            )}
            <dt>Pull request</dt>
            <dd>Draft · {e.title || e.taskTitle}</dd>
          </dl>
          <DiffLines diff={e.diff} />
        </div>
      );
    case 'push-update':
      return (
        <div className="decision-effect">
          <dl className="decision-facts">
            {e.repository && (
              <>
                <dt>Repository</dt>
                <dd>{e.repository}</dd>
              </>
            )}
            <dt>Pushes to</dt>
            <dd>
              <code>
                {e.remote || 'origin'}/{e.branch || '…'}
              </code>
              {e.remoteHead && <span className="muted"> at {e.remoteHead.slice(0, 12)}</span>}
            </dd>
            <dt>Adds</dt>
            <dd>
              {e.uncommitted
                ? 'A new commit with the accepted changes'
                : `${e.ahead || 0} ${e.ahead === 1 ? 'commit' : 'commits'}`}
              {e.diff?.summary ? ` · ${e.diff.summary}` : ''}
            </dd>
            {e.uncommitted && e.commitMessage && (
              <>
                <dt>Commit message</dt>
                <dd>
                  <code>{e.commitMessage.split('\n')[0]}</code>
                </dd>
              </>
            )}
            <dt>Description</dt>
            <dd>Left as it is. Never forced; no comments are posted.</dd>
          </dl>
          {e.blockers?.map((text) => (
            <p key={text} className="form-note publish-warning">
              {text}
            </p>
          ))}
        </div>
      );
    case 'resolve':
      return (
        <div className="decision-effect">
          {e.blocker && <Markdown text={e.blocker} />}
          {e.option?.title && (
            <p>
              <strong>{e.option.title}</strong>
              {e.option.tradeoffs && <span className="muted"> · {e.option.tradeoffs}</span>}
            </p>
          )}
          {e.note && <p className="muted">Note: {e.note}</p>}
        </div>
      );
    case 'message':
    case 'request-changes':
    case 'replan':
    case 'followup':
      return (
        <blockquote className="decision-message">
          <Markdown text={e.message || String(body?.message || '')} />
        </blockquote>
      );
    case 'start':
    case 'resume':
    case 'pause':
      return null;
    case 'delete':
      return (
        <p className="muted">
          Removes “{e.taskTitle}”{e.repositories?.length ? ` (${e.repositories.join(', ')})` : ''}{' '}
          from Relay.
        </p>
      );
  }
  return <ReviewChanges before={before} after={body || {}} />;
}

// ProposalCard is one chat proposal, or several made by the same answer for the same operation:
// those are decided together, each with its own checkbox.
export function ProposalCard({
  group,
  busy,
  onDecide,
}: {
  group: Proposal[];
  busy: boolean;
  onDecide: (ids: string[], decision: 'approve' | 'reject' | 'retry') => void;
}) {
  const pending = group.filter((p) => p.status === 'pending');
  const [unchecked, setUnchecked] = useState<string[]>([]);
  const chosen = pending.filter((p) => !unchecked.includes(p.id)).map((p) => p.id);
  const first = group[0]!;
  const operation = first.operation || '';
  const batch = group.length > 1;
  const heading =
    first.kind === 'configuration'
      ? 'Settings change'
      : first.kind === 'storage'
        ? 'Storage policy'
        : batch
          ? `${operationLabels[operation] || operation} · ${group.length} tasks`
          : first.taskTitle || 'Task change';
  return (
    <article className="chat-proposal surface" aria-label={`Proposal: ${heading}`}>
      <div className="section-heading">
        <h3>{heading}</h3>
        {!batch && <span className={`task-status proposal-${first.status}`}>{first.status}</span>}
      </div>
      <Markdown text={first.reason} />
      {batch ? (
        <ul className="decision-batch">
          {group.map((p) => (
            <li key={p.id}>
              <label>
                <input
                  type="checkbox"
                  disabled={p.status !== 'pending'}
                  checked={p.status === 'pending' && !unchecked.includes(p.id)}
                  onChange={(event) =>
                    setUnchecked((current) =>
                      event.target.checked
                        ? current.filter((id) => id !== p.id)
                        : [...current, p.id],
                    )
                  }
                />
                <span>
                  <strong>{p.taskTitle}</strong>
                  <small>{effectHeadline(operation, p.effect)}</small>
                </span>
                {p.status !== 'pending' && (
                  <span className={`task-status proposal-${p.status}`}>{p.status}</span>
                )}
              </label>
              {p.error && <Notice>{p.error}</Notice>}
            </li>
          ))}
        </ul>
      ) : (
        <>
          {first.kind === 'task' && (
            <p className="decision-headline">{effectHeadline(operation, first.effect)}</p>
          )}
          <EffectView
            operation={first.kind === 'task' ? operation : 'settings'}
            effect={first.effect}
            before={first.before}
            body={first.body}
          />
        </>
      )}
      {!!first.changes?.length && !batch && (
        <div className="decision-changes" role="status">
          <strong>Changed since it was proposed</strong>
          <ul>
            {first.changes.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
      )}
      {!batch && first.error && <Notice>{first.error}</Notice>}
      {first.status === 'applying' && !batch && (
        <p className="muted" role="status">
          Applying… this carries on if you close the page.
        </p>
      )}
      {!!pending.length && (
        <div className="record-actions">
          <button disabled={busy} onClick={() => onDecide(batch ? chosen : [first.id], 'reject')}>
            Decline
          </button>
          <button
            className="primary"
            disabled={busy || !chosen.length}
            onClick={() => onDecide(chosen, 'approve')}
          >
            <Icon name="check" size={15} />
            {batch ? `Approve ${chosen.length} selected` : 'Approve'}
          </button>
        </div>
      )}
      {!batch && ['failed', 'interrupted'].includes(first.status) && first.kind === 'task' && (
        <div className="record-actions">
          <button disabled={busy} onClick={() => onDecide([first.id], 'reject')}>
            Dismiss
          </button>
          <button className="primary" disabled={busy} onClick={() => onDecide([first.id], 'retry')}>
            Refresh and retry
          </button>
        </div>
      )}
    </article>
  );
}

// GatedPreview is a confirmation's artefact; with several tasks each has a checkbox.
export function GatedPreview({
  operation,
  items,
  selected,
  onSelect,
}: {
  operation: string;
  items: GatedItem[];
  selected: string[];
  onSelect?: (ids: string[]) => void;
}) {
  if (items.length === 1) {
    const item = items[0]!;
    return (
      <div className="confirm-what">
        <small>
          {item.title} · {effectHeadline(operation, item.effect)}
        </small>
        <EffectView operation={operation} effect={item.effect} />
      </div>
    );
  }
  return (
    <ul className="decision-batch">
      {items.map((item) => (
        <li key={item.taskId}>
          <label>
            <input
              type="checkbox"
              disabled={!onSelect}
              checked={selected.includes(item.taskId)}
              onChange={(event) =>
                onSelect?.(
                  event.target.checked
                    ? [...selected, item.taskId]
                    : selected.filter((id) => id !== item.taskId),
                )
              }
            />
            <span>
              <strong>{item.title}</strong>
              <small>{effectHeadline(operation, item.effect)}</small>
            </span>
          </label>
          <details>
            <summary>Details</summary>
            <EffectView operation={operation} effect={item.effect} />
          </details>
        </li>
      ))}
    </ul>
  );
}
