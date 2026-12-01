import { useState } from 'react';
import { Markdown } from './Markdown';
import { Icon } from './UI';
import {
  approvalOutcome,
  approvalText,
  liveStatus,
  steps,
  toolSummary,
  type Approval,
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
  decision: 'allow' | 'always' | 'deny',
  reason?: string,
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

// ConfirmCard is a step waiting for the person, with exactly what will run.
export function ConfirmCard({ approval, onDecide }: { approval: Approval; onDecide: Decide }) {
  const [reason, setReason] = useState(''),
    [asking, setAsking] = useState(false),
    [busy, setBusy] = useState(false);
  async function decide(decision: 'allow' | 'always' | 'deny') {
    setBusy(true);
    try {
      await onDecide(approval, decision, decision === 'deny' ? reason : undefined);
    } finally {
      setBusy(false);
    }
  }
  const label = approval.command ? 'Command' : 'Tool';
  return (
    <section className="confirm-card" role="group" aria-label={`Confirm: ${approval.rule}`}>
      <header>
        <Icon name="alert" size={15} />
        <strong>Allow {approval.rule}?</strong>
      </header>
      <p>{approval.reason}</p>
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
          disabled={busy}
          onClick={() => void decide('allow')}
        >
          <Icon name="check" size={15} />
          Allow
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={() => void decide('always')}
          title={`Run "${approval.rule}" without asking for the rest of this chat`}
        >
          Allow for this chat
        </button>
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
  fileHref,
}: {
  message: TranscriptMessage;
  onDecide: Decide;
  fileHref?: (path: string) => string | null;
}) {
  const approvals = message.approvals || [],
    items = steps(message.parts, message.toolCalls, message.answer),
    placed = new Set<string>();
  const pendingFor = (calls: Call[]) =>
    approvals.filter((a) => a.status === 'pending' && calls.some((c) => c.id === a.toolId));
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
      {message.status === 'running' && (
        <div className="agent-working" role="status">
          <span />
          {liveStatus(message.toolCalls, approvals)}
        </div>
      )}
    </div>
  );
}
