import { useState } from 'react';
import { Markdown } from './Markdown';
import { Icon } from './UI';
import { AskSteps, ScopeButtons } from './Asks';
import { GatedPreview } from './Decisions';
import { operationLabels, type Preview } from './approvals';
import {
  approvalOutcome,
  approvalText,
  liveStatus,
  steps,
  toolSummary,
  type Approval,
  type AskScope,
  type Call,
  type Part,
} from './chat-transcript';

export type TranscriptMessage = {
  id: string;
  answer: string;
  status: string;
  toolCalls: Call[];
  parts?: Part[];
  approvals?: Approval[];
};
export type Decide = (
  approval: Approval,
  decision: 'allow' | 'remember' | 'trust' | 'deny',
  more?: { reason?: string; selected?: string[]; scope?: AskScope; trust?: string },
) => Promise<void>;

function pretty(value: unknown) {
  if (value === undefined || value === null) return '';
  if (typeof value === 'string') return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

// What a call was given, as a person reads it: the command, the edit, or the input.
function CallInput({ call }: { call: Call }) {
  const input = (call.input && typeof call.input === 'object' ? call.input : {}) as Record<
    string,
    unknown
  >;
  if ((call.name === 'Bash' || call.name === 'PowerShell') && typeof input.command === 'string')
    return (
      <>
        {typeof input.description === 'string' && <p className="tool-note">{input.description}</p>}
        <pre className="tool-command">
          <code>{input.command}</code>
        </pre>
      </>
    );
  if (call.name === 'Edit' && typeof input.old_string === 'string')
    return (
      <pre className="tool-edit">
        {String(input.old_string)
          .split('\n')
          .map((line, i) => (
            <span key={'o' + i} className="removed">
              {'- ' + line + '\n'}
            </span>
          ))}
        {String(input.new_string ?? '')
          .split('\n')
          .map((line, i) => (
            <span key={'n' + i} className="added">
              {'+ ' + line + '\n'}
            </span>
          ))}
      </pre>
    );
  if (call.name === 'Write' && typeof input.content === 'string')
    return <pre className="tool-output">{input.content.slice(0, 4000)}</pre>;
  const text = pretty(call.input);
  return text && text !== '{}' ? <pre className="tool-output">{text}</pre> : null;
}

function ToolRow({
  call,
  calls,
  approvals,
  fileHref,
}: {
  call: Call;
  calls: Call[];
  approvals: Approval[];
  fileHref?: (path: string) => string | null;
}) {
  const summary = toolSummary(call),
    children = calls.filter((item) => item.parent === call.id),
    decided = approvals.filter((a) => a.toolId === call.id && a.status !== 'pending'),
    href = summary.path && fileHref ? fileHref(summary.path) : null;
  const status = decided.some(
    (a) =>
      a.status === 'denied' ||
      a.status === 'blocked' ||
      a.status === 'expired' ||
      a.status === 'cancelled',
  )
    ? 'failed'
    : call.status;
  return (
    <li className={`tool-row ${status}`}>
      <details>
        <summary>
          <span className={`tool-dot ${status}`} aria-hidden="true" />
          <strong>{summary.verb}</strong>
          {summary.detail && (
            <code className="tool-detail" title={summary.detail}>
              {summary.detail}
            </code>
          )}
          {children.length > 0 && <small>{children.length} steps</small>}
          {decided.map((a) => (
            <small key={a.id} className={`tool-approval ${a.status}`}>
              {approvalOutcome(a)}
            </small>
          ))}
          {status === 'running' && <span className="sr-only">running</span>}
          {status === 'failed' && <span className="sr-only">failed</span>}
        </summary>
        <div className="tool-body">
          {href && (
            <a className="text-button tool-open" href={href}>
              <Icon name="external" size={13} />
              Open in Changes
            </a>
          )}
          <CallInput call={call} />
          {call.output && <pre className="tool-output result">{call.output}</pre>}
          {children.length > 0 && (
            <ol className="tool-children">
              {children.map((child) => {
                const s = toolSummary(child);
                return (
                  <li key={child.id}>
                    <span className={`tool-dot ${child.status}`} aria-hidden="true" />
                    <strong>{s.verb}</strong> <code>{s.detail}</code>
                  </li>
                );
              })}
            </ol>
          )}
        </div>
      </details>
    </li>
  );
}

// ConfirmCard is a step waiting for the person, with exactly what will run. A Relay decision
// (approve, accept, publish…) shows its artefact instead of the raw call; for several tasks each
// one has a checkbox and only the checked ones run.
export function ConfirmCard({
  approval,
  onDecide,
}: {
  approval: Approval & { preview?: Preview };
  onDecide: Decide;
}) {
  const items = approval.preview?.items || [],
    operation = approval.preview?.operation || '';
  const [reason, setReason] = useState(''),
    [asking, setAsking] = useState(false),
    [busy, setBusy] = useState(false),
    [selected, setSelected] = useState(() => items.map((item) => item.taskId));
  async function decide(
    decision: 'allow' | 'remember' | 'trust' | 'deny',
    { scope, trust }: { scope?: AskScope; trust?: string } = {},
  ) {
    setBusy(true);
    try {
      await onDecide(approval, decision, {
        reason: decision === 'deny' ? reason : undefined,
        selected: items.length > 1 && decision !== 'deny' ? selected : undefined,
        scope,
        trust,
      });
    } finally {
      setBusy(false);
    }
  }
  const label = approval.command ? 'Command' : 'Tool';
  const title = items.length
    ? `${operationLabels[operation] || operation}${items.length > 1 ? ` · ${items.length} tasks` : ''}?`
    : 'Allow this step?';
  return (
    <section className="confirm-card" role="group" aria-label={`Confirm: ${approval.rule}`}>
      <header>
        <Icon name="alert" size={15} />
        <strong>{title}</strong>
      </header>
      {items.length ? <p>{approval.reason}</p> : <AskSteps approval={approval} />}
      {items.length ? (
        <GatedPreview
          operation={operation}
          items={items}
          selected={selected}
          onSelect={items.length > 1 ? setSelected : undefined}
        />
      ) : (
        <div className="confirm-what">
          <small>
            {label}
            {approval.cwd ? ` · in ${approval.cwd}` : ''}
            {!approval.command && approval.tool ? ` · ${approval.tool}` : ''}
          </small>
          <pre>
            <code>{approvalText(approval)}</code>
          </pre>
        </div>
      )}
      {asking && (
        <label className="field confirm-reason">
          Why not? (optional, Relay tells the agent)
          <input
            autoFocus
            value={reason}
            maxLength={2000}
            onChange={(e) => setReason(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                void decide('deny');
              }
              if (e.key === 'Escape') {
                e.preventDefault();
                e.stopPropagation();
                setAsking(false);
              }
            }}
            placeholder="Run the checks first"
          />
        </label>
      )}
      <div className="confirm-actions">
        <button
          type="button"
          className="primary"
          disabled={busy || (items.length > 1 && !selected.length)}
          onClick={() => void decide('allow')}
        >
          <Icon name="check" size={15} />
          {items.length > 1 ? `Allow ${selected.length} selected` : 'Allow'}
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
          className="text-button danger"
          disabled={busy}
          onClick={() => (asking ? void decide('deny') : setAsking(true))}
        >
          {asking ? 'Deny with reason' : 'Deny'}
        </button>
      </div>
    </section>
  );
}

// AssistantTurn is one answer as a transcript: text, compact tool lines, and confirmations where
// they happened.
export function AssistantTurn({
  message,
  onDecide,
  onDecideAll,
  fileHref,
}: {
  message: TranscriptMessage;
  onDecide: Decide;
  onDecideAll: (ids: string[], decision: 'allow' | 'deny') => Promise<void>;
  fileHref?: (path: string) => string | null;
}) {
  const approvals = message.approvals || [],
    items = steps(message.parts, message.toolCalls, message.answer),
    placed = new Set<string>();
  const pendingFor = (calls: Call[]) =>
    approvals.filter((a) => a.status === 'pending' && calls.some((c) => c.id === a.toolId));
  // Steps shown below that can be answered together; a Relay decision is answered on its own.
  const together = approvals.filter(
    (a: Approval & { preview?: Preview }) => a.status === 'pending' && !a.preview,
  );
  return (
    <div className="chat-transcript">
      {items.map((item) => {
        if (item.kind === 'text')
          return <Markdown key={item.key} text={item.text} fileHref={fileHref} />;
        const waiting = pendingFor(item.calls);
        waiting.forEach((a) => placed.add(a.id));
        return (
          <div key={item.key} className="tool-group">
            <ol className="tool-rows">
              {item.calls.map((call) => (
                <ToolRow
                  key={call.id}
                  call={call}
                  calls={message.toolCalls}
                  approvals={approvals}
                  fileHref={fileHref}
                />
              ))}
            </ol>
            {waiting.map((a) => (
              <ConfirmCard key={a.id} approval={a} onDecide={onDecide} />
            ))}
          </div>
        );
      })}
      {approvals
        .filter((a) => a.status === 'pending' && !placed.has(a.id))
        .map((a) => (
          <ConfirmCard key={a.id} approval={a} onDecide={onDecide} />
        ))}
      {together.length > 1 && (
        <div className="ask-group" role="group" aria-label="Answer all waiting steps">
          <strong>{together.length} steps are waiting</strong>
          <button
            type="button"
            className="primary"
            onClick={() =>
              void onDecideAll(
                together.map((a) => a.id),
                'allow',
              )
            }
          >
            Allow all {together.length}
          </button>
          <button
            type="button"
            className="text-button danger"
            onClick={() =>
              void onDecideAll(
                together.map((a) => a.id),
                'deny',
              )
            }
          >
            Deny all
          </button>
        </div>
      )}
      {message.status === 'running' && (
        <div className="agent-working" role="status">
          <span />
          {liveStatus(message.toolCalls, approvals)}
        </div>
      )}
    </div>
  );
}
