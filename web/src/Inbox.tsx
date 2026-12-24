import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { Markdown } from './Markdown';
import { DiffLines, EffectView, Gates, GatedPreview, Tradeoffs } from './Decisions';
import { request, useResource, useSession, Notice } from './Session';
import { PublishSheet } from './PublishSheet';
import { PushUpdateSheet } from './PushUpdateSheet';
import { StatusScriptSheet } from './StatusScript';
import { Icon } from './UI';
import { AskSteps, ScopeButtons } from './Asks';
import { approvalText, type AskScope } from './chat-transcript';
import { ago, plainSummary, stageNames } from './presentation';
import {
  decisionKey,
  selectedDecisions,
  effectHeadline,
  kindLabels,
  operationLabels,
  primaryLabel,
  primaryRequest,
  selectable,
  type InboxItem,
} from './approvals';

// The approval inbox: every decision waiting on the person, oldest first, each with its primary
// action on the card. Chat proposals and operator confirmations about a task's current gate are
// folded into that task's card, so a decision appears once.

const emptyInbox: InboxItem[] = [];

// useInbox loads the inbox for the whole app (the nav badge, the page title and the page share
// one list, so their counts agree) and reloads it whenever Relay reports a change.
export function useInbox(token: string | undefined) {
  const { data, loading, error } = useResource<{
    items: InboxItem[];
    memoryReview?: number;
    skillReview?: number;
  }>('/api/inbox', token);
  return {
    items: data?.items ?? emptyInbox,
    loading,
    error,
    memoryReview: data?.memoryReview ?? 0,
    skillReview: data?.skillReview ?? 0,
  };
}

const clipName = (name = '') => (name.length > 48 ? name.slice(0, 47) + '…' : name);

// A confirmation card is named for what it decides: "Approve plan · 2 tasks", or the command.
function confirmationTitle(item: InboxItem) {
  const preview = item.approval?.preview,
    count = preview?.items?.length || 0;
  if (count)
    return `${operationLabels[preview?.operation || ''] || preview?.operation}${count > 1 ? ` · ${count} tasks` : ''}`;
  return item.approval ? 'Allow this step?' : item.title || 'Confirmation';
}

function changed() {
  window.dispatchEvent(new Event('relay-data-change'));
}

function Confirmation({ item, onDone }: { item: InboxItem; onDone: () => void }) {
  const { bootstrap } = useSession();
  const approval = item.approval!,
    items = approval.preview?.items || [],
    operation = approval.preview?.operation || '';
  const [selected, setSelected] = useState(() => items.map((row) => row.taskId)),
    [busy, setBusy] = useState(false),
    [error, setError] = useState('');
  async function decide(
    decision: 'allow' | 'remember' | 'trust' | 'deny',
    { scope, trust }: { scope?: AskScope; trust?: string } = {},
  ) {
    setBusy(true);
    setError('');
    try {
      await request(`/api/chats/${item.chatId}/permission`, bootstrap?.token, {
        approvalId: approval.id,
        decision,
        ...(scope ? { scope } : {}),
        ...(trust ? { trust } : {}),
        ...(items.length > 1 && decision !== 'deny' ? { selected } : {}),
      });
      onDone();
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not answer.');
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="inbox-confirmation">
      <p className="muted">
        <Icon name="chat" size={14} /> The operator in “{clipName(item.chatName)}” is waiting
        {items.length ? `: ${approval.reason}` : '.'}
      </p>
      {!items.length && <AskSteps approval={approval} />}
      {items.length ? (
        <GatedPreview
          operation={operation}
          items={items}
          selected={selected}
          onSelect={items.length > 1 ? setSelected : undefined}
        />
      ) : (
        <pre className="tool-command">
          <code>{approvalText(approval)}</code>
        </pre>
      )}
      {error && <Notice>{error}</Notice>}
      <div className="record-actions">
        <button
          type="button"
          className="text-button danger"
          disabled={busy}
          onClick={() => void decide('deny')}
        >
          Deny
        </button>
        {!operation && (
          <ScopeButtons
            approval={approval}
            disabled={busy}
            onRemember={(scope) => void decide('remember', { scope })}
            onTrust={(trust) => void decide('trust', { trust })}
          />
        )}
        <button
          type="button"
          className="primary"
          disabled={busy || (items.length > 1 && !selected.length)}
          onClick={() => void decide('allow')}
        >
          <Icon name="check" size={15} />
          {items.length > 1 ? `Allow ${selected.length} selected` : 'Allow'}
        </button>
      </div>
    </div>
  );
}

function CardBody({ item }: { item: InboxItem }) {
  switch (item.kind) {
    case 'plan': {
      const option = item.plan?.recommended;
      return option ? (
        <div className="decision-effect">
          <strong>{option.title}</strong> <span className="gate is-met">Recommended</span>
          <Tradeoffs text={option.tradeoffs} />
          {!!item.plan?.optionCount && item.plan.optionCount > 1 && (
            <small className="muted">
              {item.plan.optionCount - 1} other {item.plan.optionCount === 2 ? 'option' : 'options'}{' '}
              on the task page
            </small>
          )}
        </div>
      ) : (
        <p className="muted">The planner made no recommendation; choose on the task page.</p>
      );
    }
    case 'final':
      return (
        <div className="decision-effect">
          <Gates effect={item} />
          <DiffLines diff={item.diff} />
        </div>
      );
    case 'publish':
      return (
        <EffectView
          operation="publish"
          effect={{
            repository: item.repository,
            branch: item.branch,
            title: item.title,
            diff: item.diff,
          }}
        />
      );
    case 'push-update':
      return (
        <div className="decision-effect">
          <dl className="decision-facts">
            {item.repository && (
              <>
                <dt>Repository</dt>
                <dd>{item.repository}</dd>
              </>
            )}
            <dt>Pull request</dt>
            <dd>
              {item.branch ? <code>{item.branch}</code> : 'Its branch is confirmed in the sheet'}
            </dd>
          </dl>
          <small className="muted">
            Accepted again since it was last pushed. The sheet shows the commits and changes before
            anything goes.
          </small>
        </div>
      );
    case 'status-script':
      return (
        <p className="muted">
          Relay runs it every few minutes to watch pull requests without an agent, once you have
          read it and approved it.
        </p>
      );
    case 'proposal': {
      const p = item.proposal!;
      return (
        <div className="decision-effect">
          <p className="decision-headline">
            {effectHeadline(p.operation || '', p.effect)}
            <span className="muted"> · from “{item.chatName}”</span>
          </p>
          {p.kind === 'task' && (
            <EffectView
              operation={p.operation || ''}
              effect={p.effect}
              before={p.before}
              body={p.body}
            />
          )}
          {!!p.changes?.length && (
            <ul className="decision-changes">
              {p.changes.map((line) => (
                <li key={line}>{line}</li>
              ))}
            </ul>
          )}
          {item.stale && <Notice>{item.stale}</Notice>}
          {p.error && <Notice>{p.error}</Notice>}
          {p.status === 'applying' && <p className="muted">Applying…</p>}
        </div>
      );
    }
  }
  return null;
}

// What a closed row says about the rest. A chat's proposal is never folded: the person is deciding
// on exactly what it shows.
function foldedDetails(item: InboxItem): ReactNode {
  if (item.kind === 'plan')
    return item.plan?.recommended ? (
      <>
        Recommended: <strong>{item.plan.recommended.title}</strong>
      </>
    ) : null;
  return item.kind === 'final' ? 'Checks and changes' : null;
}

function InboxCard({
  item,
  checked,
  selectingDisabled,
  onCheck,
  onOpen,
}: {
  item: InboxItem;
  checked: boolean;
  selectingDisabled: boolean;
  onCheck: (value: boolean) => void;
  onOpen: (id: string, tab?: 'overview' | 'diff') => void;
}) {
  const { bootstrap } = useSession();
  const [busy, setBusy] = useState(false),
    [error, setError] = useState(''),
    [sheet, setSheet] = useState(false);
  const label = primaryLabel(item),
    action = primaryRequest(item);
  async function run(path: string, body: Record<string, unknown>) {
    setBusy(true);
    setError('');
    try {
      await request(path, bootstrap?.token, body);
      changed();
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not record the decision.');
    } finally {
      setBusy(false);
    }
  }
  const stage = stageNames[item.stage || ''];
  const folded = item.confirmation;
  const kind =
    item.kind === 'proposal'
      ? `${kindLabels.proposal} · ${operationLabels[item.operation || ''] || item.operation}`
      : item.kind === 'publish' && item.diffPending && !label
        ? 'Checking for changes'
        : kindLabels[item.kind] || item.kind;
  // Publishing and pushing an update go to a pull request, and a status script runs on its own:
  // their sheet shows exactly what goes or runs before anything does.
  const sheetKind =
    !folded &&
    item.taskId &&
    item.repositoryId &&
    ['publish', 'push-update', 'status-script'].includes(item.kind)
      ? item.kind
      : '';
  return (
    <article className={`inbox-card surface${item.stale ? ' is-stale' : ''}`} data-kind={item.kind}>
      {selectable(item) && (
        <input
          type="checkbox"
          aria-label={`Select ${item.title || kind}`}
          disabled={selectingDisabled}
          checked={checked}
          onChange={(event) => onCheck(event.target.checked)}
        />
      )}
      <div className="inbox-card-head">
        {item.taskId ? (
          <button
            type="button"
            className="inbox-title text-button"
            onClick={() => onOpen(item.taskId!)}
          >
            {item.title || 'Task'}
          </button>
        ) : (
          <strong className="inbox-title">{confirmationTitle(item)}</strong>
        )}
        <span className="attention-meta">
          <span className="attention-kind">
            {kind}
            {stage && ` · ${stage}`}
          </span>
          {!!item.repositories?.length && <span>{item.repositories.join(', ')}</span>}
          {item.at && <time dateTime={item.at}>{ago(item.at)}</time>}
        </span>
      </div>
      {item.summary && item.kind !== 'proposal' && (
        <p className="attention-reason">{plainSummary(item.summary)}</p>
      )}
      {foldedDetails(item) ? (
        <details className="inbox-details">
          <summary>{foldedDetails(item)}</summary>
          <CardBody item={item} />
        </details>
      ) : (
        item.kind !== 'confirmation' && <CardBody item={item} />
      )}
      {item.diffPending && label && <p className="muted">Loading change summary…</p>}
      {item.diffUnavailable && (
        <p className="muted">Change summary unavailable. Open the task to review the files.</p>
      )}
      {!!item.proposals?.length && (
        <p className="muted">
          <Icon name="chat" size={14} /> Also proposed in “{item.proposals[0]!.chatName}”; deciding
          here answers it.
        </p>
      )}
      {(item.kind === 'confirmation' || folded) && (
        <Confirmation key={decisionKey(item)} item={folded || item} onDone={changed} />
      )}
      {error && <Notice>{error}</Notice>}
      {!folded && item.kind !== 'confirmation' && (
        <div className="record-actions">
          {item.kind === 'proposal' &&
            item.proposal &&
            ['pending', 'failed', 'interrupted'].includes(item.proposal.status) && (
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void run(`/api/chats/${item.chatId}/proposal`, {
                    proposalId: item.proposal!.id,
                    decision: 'reject',
                  })
                }
              >
                {item.proposal.status === 'pending' ? 'Decline' : 'Dismiss'}
              </button>
            )}
          {item.kind === 'branch-update' && (
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void run(`/api/tasks/${item.taskId}/update-branch`, {
                  taskRevision: item.taskRevision,
                  repositoryId: item.repositoryId,
                  action: 'discard',
                })
              }
            >
              Discard
            </button>
          )}
          {item.taskId && ['plan', 'final', 'blocker', 'stopped'].includes(item.kind) && (
            <button
              type="button"
              onClick={() => onOpen(item.taskId!, item.kind === 'final' ? 'diff' : 'overview')}
            >
              {item.kind === 'blocker'
                ? 'Decide'
                : item.kind === 'plan'
                  ? 'All options'
                  : item.kind === 'final'
                    ? 'Review changes'
                    : 'Open'}
            </button>
          )}
          {label && (action || sheetKind) && (
            <button
              type="button"
              className="primary"
              disabled={busy || !bootstrap}
              onClick={() =>
                sheetKind ? setSheet(true) : action && void run(action.path, action.body)
              }
            >
              {busy ? 'Working…' : label}
            </button>
          )}
        </div>
      )}
      {sheet && sheetKind === 'publish' && (
        <PublishSheet
          taskId={item.taskId!}
          repositoryId={item.repositoryId!}
          onClose={() => {
            setSheet(false);
            changed();
          }}
        />
      )}
      {sheet && sheetKind === 'push-update' && (
        <PushUpdateSheet
          taskId={item.taskId!}
          repositoryId={item.repositoryId!}
          onClose={() => {
            setSheet(false);
            changed();
          }}
        />
      )}
      {sheet && sheetKind === 'status-script' && (
        <StatusScriptSheet
          taskId={item.taskId!}
          repositoryId={item.repositoryId!}
          onClose={() => {
            setSheet(false);
            changed();
          }}
        />
      )}
    </article>
  );
}

export function InboxPage({
  items,
  loading,
  error,
  onOpen,
}: {
  items: InboxItem[];
  loading: boolean;
  error?: string;
  onOpen: (id: string, tab?: 'overview' | 'diff') => void;
}) {
  const { bootstrap } = useSession();
  const [picked, setPicked] = useState<string[]>([]),
    [busy, setBusy] = useState(false),
    [selectionChanged, setSelectionChanged] = useState(false),
    [failures, setFailures] = useState<string[]>([]);
  const choosable = useMemo(() => items.filter(selectable), [items]);
  const chosen = useMemo(() => new Set(selectedDecisions(items, picked)), [items, picked]);
  // A refreshed card loses its check immediately, even before this effect runs.
  // Forget vanished picks too, so they cannot be revived by a later refresh.
  useEffect(() => {
    if (!busy && chosen.size !== picked.length) {
      setPicked(Array.from(chosen, decisionKey));
      setSelectionChanged(true);
    }
  }, [busy, chosen, picked.length]);
  async function approveSelected() {
    setBusy(true);
    setSelectionChanged(false);
    setFailures([]);
    const failed: string[] = [];
    for (const item of chosen) {
      const action = primaryRequest(item);
      if (!action) continue;
      try {
        await request(action.path, bootstrap?.token, action.body);
      } catch (failure) {
        failed.push(
          `${item.title || item.id}: ${failure instanceof Error ? failure.message : 'failed'}`,
        );
      }
    }
    setFailures(failed);
    setPicked([]);
    setBusy(false);
    changed();
  }
  return (
    <section className="inbox-page" aria-busy={loading}>
      <div className="page-title">
        <div>
          <h1>Approval inbox</h1>
          <p>
            {loading && !items.length
              ? 'Loading…'
              : items.length
                ? `${items.length} ${items.length === 1 ? 'decision waits' : 'decisions wait'} on you, oldest first.`
                : 'Nothing is waiting on you.'}
          </p>
        </div>
        {!!choosable.length && (
          <div className="inbox-toolbar">
            <label className="inline">
              <input
                type="checkbox"
                disabled={busy}
                checked={chosen.size === choosable.length}
                onChange={(event) => {
                  setSelectionChanged(false);
                  setPicked(event.target.checked ? choosable.map(decisionKey) : []);
                }}
              />
              Select all
            </label>
            <button
              type="button"
              className="primary"
              disabled={busy || !chosen.size}
              onClick={() => void approveSelected()}
            >
              <Icon name="check" size={15} />
              {busy ? 'Working…' : `Approve selected${chosen.size ? ` (${chosen.size})` : ''}`}
            </button>
          </div>
        )}
      </div>
      {error && <Notice>{error}</Notice>}
      {selectionChanged && (
        <p role="status">
          Some decisions changed or left the inbox and were deselected. Review them before selecting
          again.
        </p>
      )}
      {!!failures.length && (
        <Notice>
          <Markdown text={failures.map((line) => `- ${line}`).join('\n')} />
        </Notice>
      )}
      <div className="inbox-list">
        {items.map((item) => (
          <InboxCard
            key={item.id}
            item={item}
            checked={chosen.has(item)}
            selectingDisabled={busy}
            onCheck={(value) => {
              setSelectionChanged(false);
              const key = decisionKey(item);
              setPicked((current) =>
                value ? [...current, key] : current.filter((id) => id !== key),
              );
            }}
            onOpen={onOpen}
          />
        ))}
      </div>
      {!loading && !items.length && (
        <div className="empty-state">
          <h2>All caught up</h2>
          <p>Relay will surface the next decision here.</p>
        </div>
      )}
    </section>
  );
}
